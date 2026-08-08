package capture

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"time"

	"github.com/google/pprof/profile"

	bpl "github.com/pigfox/pprof-lab/internal/backpressurelab"
)

// ONE CONFIG PER PROCESS. This is not a structuring preference, it is a
// correctness requirement, and it was found by measurement rather than reasoned
// about.
//
// Go's block, mutex and heap profiles are CUMULATIVE FOR THE LIFE OF THE
// PROCESS. runtime.SetBlockProfileRate turns recording on and nothing turns the
// accumulated records off — pprof.Lookup("block") returns everything since it
// was enabled, not everything since the last read. Capturing two configs in one
// process therefore gives the second one the first one's records added to its
// own, and the resulting "comparison" is between a run and a run-plus-its-
// predecessor.
//
// Measured directly while scoping this: two policies captured in one process
// reported an identical 2.39s in the first policy's stall frame under BOTH, and
// the profile total grew from 4.84s to 9.57s instead of being replaced. The
// second tree was not wrong-looking. It was plausible, and wrong.
//
// So Run captures exactly one grid entry and the process exits. The driver
// re-execs itself once per key.

// pollInterval is how often the goroutine counter is sampled during a run.
// Frequent enough to catch the peak of a five-second run, rare enough that the
// sampler is not itself a meaningful load.
const pollInterval = 10 * time.Millisecond

// blockProfileRate of 1 records EVERY blocking event rather than sampling them.
//
// A sampled block profile is the right default for a production service, where
// the profiler must not cost more than the work. Here the run is five seconds
// long and exists only to be profiled, so the complete record is both affordable
// and necessary: the comparison the page draws is between a config whose
// producer blocks and one whose producer never does, and a sampling rate would
// put a stochastic gap between "never blocked" and "blocked but not sampled".
const blockProfileRate = 1

// RunOne captures a single grid entry and returns the artifact.
//
// It does NOT write anything; writing is Write's job, so the leak scan sits
// between producing an artifact and putting it on disk.
func RunOne(ctx context.Context, e Entry) (*Artifact, error) {
	runtime.SetBlockProfileRate(blockProfileRate)
	defer runtime.SetBlockProfileRate(0)

	var cpuBuf bytes.Buffer
	if err := pprof.StartCPUProfile(&cpuBuf); err != nil {
		return nil, fmt.Errorf("start cpu profile: %w", err)
	}

	lab, err := bpl.New(e.Config, bpl.NewRealClock())
	if err != nil {
		pprof.StopCPUProfile()
		return nil, fmt.Errorf("new lab: %w", err)
	}
	defer lab.Close()

	before := runtime.NumGoroutine()

	// Run in its own goroutine so this one can sample the goroutine count while
	// the simulation is live. Run returns when the lifetime expires.
	done := make(chan bpl.StopReason, 1)
	go func() { done <- lab.Run(ctx) }()

	peak := before
	ticker := time.NewTicker(pollInterval)
	var reason bpl.StopReason
sampling:
	for {
		select {
		case <-ticker.C:
			if n := runtime.NumGoroutine(); n > peak {
				peak = n
			}
		case reason = <-done:
			break sampling
		}
	}
	ticker.Stop()

	snap := lab.Snapshot()
	pprof.StopCPUProfile()

	// The heap profile is read after a collection so in-use reflects what the run
	// is actually holding rather than what has not been swept yet.
	runtime.GC()

	trees, err := collectTrees(cpuBuf.Bytes())
	if err != nil {
		return nil, err
	}

	cfg := lab.Config()
	art := &Artifact{
		SchemaVersion: SchemaVersion,
		Key:           e.Key,
		Label:         e.Label,
		Why:           e.Why,
		Config: ConfigJSON{
			Workers:       cfg.Workers,
			ArrivalRate:   cfg.ArrivalRate,
			ServiceMillis: int(cfg.ServiceTime / time.Millisecond),
			QueueCapacity: cfg.QueueCapacity,
			Policy:        string(cfg.Policy),
			LifetimeSecs:  int(cfg.Lifetime / time.Second),
			Capacity:      cfg.Capacity(),
		},
		Clamps: clampsJSON(lab.Clamps()),
		Env:    CurrentEnv(),
		Run: RunJSON{
			StopReason:       string(reason),
			ElapsedMillis:    snap.Elapsed.Milliseconds(),
			Offered:          snap.Offered,
			Completed:        snap.Completed,
			Shed:             snap.Shed,
			Abandoned:        snap.Abandoned,
			Stalls:           snap.Stalls,
			StalledMillis:    snap.Stalled.Milliseconds(),
			OfferedRate:      snap.OfferedRate,
			CompletionRate:   snap.CompletionRate,
			P50Millis:        snap.P50.Milliseconds(),
			P95Millis:        snap.P95.Milliseconds(),
			P99Millis:        snap.P99.Milliseconds(),
			MaxMillis:        snap.Max.Milliseconds(),
			GoroutinesBefore: before,
			GoroutinesPeak:   peak,
		},
		Trees: trees,
	}
	return art, nil
}

// clampsJSON converts the simulation's clamps for the artifact. Never nil: an
// empty slice marshals as [] and the page can iterate it without a null check.
func clampsJSON(in []bpl.Clamp) []ClampJSON {
	out := make([]ClampJSON, 0, len(in))
	for _, c := range in {
		out = append(out, ClampJSON{
			Field: c.Field, Requested: c.Requested, Applied: c.Applied, Reason: c.Reason,
		})
	}
	return out
}

// The seams. Each wraps a call whose error path is practically unreachable in
// production — a *pprof.Profile writing into a bytes.Buffer, json.Marshal over a
// struct with no channels or functions in it, os.Hostname on a working host —
// but which the code branches on anyway. A seam keeps those branches exercisable
// instead of leaving them as statements no test can reach, which is the same
// idiom the site uses for its Markdown renderer's writer-error path.
var (
	profileWriteTo = func(p *pprof.Profile, w io.Writer, debug int) error {
		return p.WriteTo(w, debug)
	}
	marshalJSON = json.Marshal
)

// lookupTree renders a named runtime profile and converts it.
func lookupTree(name string, k Kind) (*Tree, error) {
	p := pprof.Lookup(name)
	if p == nil {
		return nil, fmt.Errorf("profile %q is not registered", name)
	}
	var buf bytes.Buffer
	if err := profileWriteTo(p, &buf, 0); err != nil {
		return nil, fmt.Errorf("write %q profile: %w", name, err)
	}
	return parseTree(buf.Bytes(), k)
}

// parseTree parses raw pprof bytes and converts them to a call tree.
func parseTree(raw []byte, k Kind) (*Tree, error) {
	p, err := profile.Parse(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("parse %s profile: %w", k, err)
	}
	return ToTree(p, k)
}

// collectTrees converts the CPU profile already captured in memory plus the
// three profiles read from the runtime.
func collectTrees(cpuRaw []byte) (Trees, error) {
	var t Trees
	var err error

	if t.CPU, err = parseTree(cpuRaw, KindCPU); err != nil {
		return t, err
	}
	if t.Block, err = lookupTree("block", KindBlock); err != nil {
		return t, err
	}
	if t.Heap, err = lookupTree("heap", KindHeap); err != nil {
		return t, err
	}
	if t.Goroutine, err = lookupTree("goroutine", KindGoroutine); err != nil {
		return t, err
	}
	return t, nil
}

// ArtifactFile is the filename an artifact is written under.
func ArtifactFile(key string) string { return key + ".json" }

// ManifestFile is the index filename.
const ManifestFile = "manifest.json"

// Write marshals an artifact, REFUSES IT IF IT LEAKS A PATH, and only then puts
// it on disk.
//
// The ordering is the point. Scanning after writing would leave the disclosure
// on disk for whatever happens next to pick up, and in a repository the next
// thing is frequently `git add -A`. Nothing that fails the scan is ever written.
func Write(dir string, art *Artifact) (int, error) {
	data, err := marshalJSON(art)
	if err != nil {
		return 0, fmt.Errorf("marshal %s: %w", art.Key, err)
	}
	name := ArtifactFile(art.Key)
	if leaks := ScanBytes(name, data); len(leaks) > 0 {
		return 0, &LeakError{Leaks: leaks}
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		return 0, fmt.Errorf("write %s: %w", name, err)
	}
	return len(data), nil
}

// LeakError is a refusal to write an artifact that contains a path, a hostname
// or a username.
type LeakError struct {
	Leaks []Leak
}

func (e *LeakError) Error() string {
	s := fmt.Sprintf("capture: refusing to write artifact — %d leak(s) found", len(e.Leaks))
	for _, l := range e.Leaks {
		s += "\n  " + l.String()
	}
	return s
}

// WriteManifest builds the index from the artifacts that were captured and
// writes it, under the same leak scan.
func WriteManifest(dir string, arts []*Artifact) (int, error) {
	m := Manifest{
		SchemaVersion:  SchemaVersion,
		CaptureSeconds: CaptureSeconds,
	}
	if len(arts) > 0 {
		m.Env = arts[0].Env
	}
	for _, a := range arts {
		m.Entries = append(m.Entries, ManifestEntry{
			Key:            a.Key,
			Label:          a.Label,
			Why:            a.Why,
			File:           ArtifactFile(a.Key),
			Policy:         a.Config.Policy,
			Workers:        a.Config.Workers,
			ArrivalRate:    a.Config.ArrivalRate,
			BlockTotalNS:   a.Trees.Block.Total,
			CPUTotalNS:     a.Trees.CPU.Total,
			CPUAppFrames:   a.Trees.CPU.AppFrames,
			BlockAppFrames: a.Trees.Block.AppFrames,
		})
	}
	data, err := marshalJSON(m)
	if err != nil {
		return 0, fmt.Errorf("marshal manifest: %w", err)
	}
	if leaks := ScanBytes(ManifestFile, data); len(leaks) > 0 {
		return 0, &LeakError{Leaks: leaks}
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), data, 0o644); err != nil {
		return 0, fmt.Errorf("write manifest: %w", err)
	}
	return len(data), nil
}
