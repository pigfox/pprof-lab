package capture

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The guards over what is actually COMMITTED. Everything else in this package
// tests the machinery; these test the shipped bytes.

func artifactsDir(t *testing.T) string {
	t.Helper()
	dir, err := ArtifactsDir()
	if err != nil {
		t.Fatalf("locate artifacts directory: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("artifacts directory is not present: %v", err)
	}
	return dir
}

// TestCommittedArtifactsLeakNoPaths is the HARD requirement of this build, run
// over the files that will be published rather than over a fixture.
//
// IT REFUSES A VACUOUS PASS. A scan that read no files reports no leaks, and
// that result is indistinguishable from a clean one — so the file and byte
// counts are asserted before the verdict is trusted. This is the failure mode
// that makes a guard worse than no guard: it looks like protection.
func TestCommittedArtifactsLeakNoPaths(t *testing.T) {
	res, err := ScanDir(artifactsDir(t))
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	// Refuse the vacuous pass, in both dimensions.
	if res.Files == 0 {
		t.Fatal("the scan read 0 files, so a clean result proves nothing")
	}
	if res.Bytes == 0 {
		t.Fatal("the scan read 0 bytes, so a clean result proves nothing")
	}
	// One artifact per grid entry, plus the manifest.
	if want := len(Grid) + 1; res.Files != want {
		t.Fatalf("the scan read %d files, want %d (one per grid entry plus the manifest)",
			res.Files, want)
	}

	for _, l := range res.Leaks {
		t.Errorf("LEAK: %s", l)
	}
	if len(res.Leaks) > 0 {
		t.Fatalf("%d leak(s) in committed artifacts — these must never be published", len(res.Leaks))
	}
}

// TestCommittedArtifactsMatchTheGridBothWays is the orphan guard.
//
// BOTH DIRECTIONS MATTER and they catch different mistakes. A grid entry with no
// artifact is a config the page offers and cannot load. An artifact with no grid
// entry is a figure nobody can regenerate — it survived a grid edit and now
// describes a run whose inputs are no longer written down anywhere.
func TestCommittedArtifactsMatchTheGridBothWays(t *testing.T) {
	dir := artifactsDir(t)

	// Grid -> artifact.
	onDisk := map[string]bool{}
	for _, e := range Grid {
		name := ArtifactFile(e.Key)
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("grid entry %q has no artifact (%s)", e.Key, name)
			continue
		}
		onDisk[name] = true
	}

	// Artifact -> grid.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var seen int
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") || de.Name() == ManifestFile {
			continue
		}
		seen++
		if !onDisk[de.Name()] {
			t.Errorf("artifact %q has no grid entry, so nothing can regenerate it", de.Name())
		}
	}
	if seen == 0 {
		t.Fatal("no artifacts found, so both directions of this guard passed vacuously")
	}
}

// TestCommittedArtifactsAreSelfDescribing checks every shipped artifact carries
// the provenance the page renders beside its figure. A tree with no environment
// or no config is a chart with no statement of what produced it.
func TestCommittedArtifactsAreSelfDescribing(t *testing.T) {
	dir := artifactsDir(t)
	for _, e := range Grid {
		var a Artifact
		readArtifact(t, dir, ArtifactFile(e.Key), &a)

		if a.SchemaVersion != SchemaVersion {
			t.Errorf("%s: schema version %d, want %d", e.Key, a.SchemaVersion, SchemaVersion)
		}
		if a.Key != e.Key {
			t.Errorf("%s: artifact carries key %q", e.Key, a.Key)
		}
		if a.Label == "" || a.Why == "" {
			t.Errorf("%s: artifact has no label or no rationale", e.Key)
		}
		if a.Env.MachineClass == "" || a.Env.GoVersion == "" {
			t.Errorf("%s: artifact has no environment", e.Key)
		}
		if a.Run.ElapsedMillis <= 0 {
			t.Errorf("%s: artifact reports no elapsed time", e.Key)
		}
		for name, tr := range map[string]*Tree{
			"block": a.Trees.Block, "cpu": a.Trees.CPU,
			"heap": a.Trees.Heap, "goroutine": a.Trees.Goroutine,
		} {
			if tr == nil || tr.Root == nil || tr.Unit == "" {
				t.Errorf("%s: %s tree is missing or incomplete", e.Key, name)
			}
		}
	}
}

// TestCommittedArtifactsMatchTheGridConfig pins each artifact to the row that
// claims to describe it. This is what stops the page's provenance line and the
// figure beside it from drifting apart: the config on screen comes from the
// artifact, and the artifact is asserted equal to the committed table.
func TestCommittedArtifactsMatchTheGridConfig(t *testing.T) {
	dir := artifactsDir(t)
	for _, e := range Grid {
		var a Artifact
		readArtifact(t, dir, ArtifactFile(e.Key), &a)

		if a.Config.Workers != e.Config.Workers ||
			a.Config.ArrivalRate != e.Config.ArrivalRate ||
			a.Config.QueueCapacity != e.Config.QueueCapacity ||
			a.Config.Policy != string(e.Config.Policy) {
			t.Errorf("%s: artifact config %+v does not match the grid row", e.Key, a.Config)
		}
		if len(a.Clamps) != 0 {
			t.Errorf("%s: artifact was clamped %+v, so it ran a config other than the grid's",
				e.Key, a.Clamps)
		}
	}
}

// TestTheBlockProfileSeesWhatTheCPUProfileCannot is the demo's central claim,
// asserted against the SHIPPED artifacts.
//
// Under the blocking policy the producer's wait must reach the block profile
// through a named application frame AND agree with the simulation's own stall
// counter. Under either drop policy the producer never waits, so both
// instruments must report nothing. If this ever fails, the page is showing a
// comparison that the artifacts do not support.
func TestTheBlockProfileSeesWhatTheCPUProfileCannot(t *testing.T) {
	dir := artifactsDir(t)

	// The rows where blocking is expected to have happened at all.
	stalling := map[string]bool{
		"overload-block":  true,
		"sweep-workers-1": true,
		"sweep-workers-2": true,
		"sweep-workers-4": true,
	}

	var checked int
	for _, e := range Grid {
		var a Artifact
		readArtifact(t, dir, ArtifactFile(e.Key), &a)

		profiled := stallDelay(a.Trees.Block.Root)
		counted := a.Run.StalledMillis

		if !stalling[e.Key] {
			if counted != 0 || profiled != 0 {
				t.Errorf("%s: expected no stall, got counter=%dms profile=%dns",
					e.Key, counted, profiled)
			}
			continue
		}
		checked++

		if counted == 0 {
			t.Errorf("%s: the simulation reported no stall, so there is nothing to attribute", e.Key)
			continue
		}
		if profiled == 0 {
			t.Errorf("%s: the block profile attributes no delay to the producer's stall path", e.Key)
			continue
		}

		// The two instruments must agree. Ten percent is loose enough for the
		// millisecond rounding on the counter and the profiler's own overhead,
		// and tight enough that reading the wrong value index would fail it.
		diff := float64(profiled)/1e6 - float64(counted)
		if diff < 0 {
			diff = -diff
		}
		if tol := float64(counted) * 0.10; diff > tol {
			t.Errorf("%s: block profile %.1fms and stall counter %dms disagree by %.1fms (tolerance %.1fms)",
				e.Key, float64(profiled)/1e6, counted, diff, tol)
		}
	}

	if checked == 0 {
		t.Fatal("no stalling rows were checked, so this guard passed vacuously")
	}
}

// stallDelay sums the delay on the producer's stall path: a Cond.Wait reached
// through (*Lab).offer. The worker pool also waits on a Cond — for work to
// arrive — and counting that as backpressure would be the easiest possible way
// to report a number that means something else.
func stallDelay(n *Node) int64 {
	return stallDelayUnder(n, false)
}

func stallDelayUnder(n *Node, inOffer bool) int64 {
	var total int64
	for _, c := range n.Children {
		under := inOffer || strings.Contains(c.Name, ".(*Lab).offer")
		if under && strings.Contains(c.Name, "sync.(*Cond).Wait") {
			total += c.Total
			continue
		}
		total += stallDelayUnder(c, under)
	}
	return total
}

func readArtifact(t *testing.T, dir, name string, into *Artifact) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
}

func TestManifestDescribesEveryArtifact(t *testing.T) {
	dir := artifactsDir(t)
	data, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Entries) != len(Grid) {
		t.Fatalf("manifest lists %d entries, grid has %d", len(m.Entries), len(Grid))
	}
	if m.CaptureSeconds != CaptureSeconds {
		t.Errorf("manifest CaptureSeconds = %d, want %d", m.CaptureSeconds, CaptureSeconds)
	}
	for i, e := range m.Entries {
		if e.Key != Grid[i].Key {
			t.Errorf("manifest entry %d is %q, grid row is %q", i, e.Key, Grid[i].Key)
		}
		if e.File != ArtifactFile(e.Key) {
			t.Errorf("%s: manifest points at %q", e.Key, e.File)
		}
	}
}

func TestModuleRootReportsFailureAtTheFilesystemRoot(t *testing.T) {
	_, err := ModuleRoot(string(filepath.Separator))
	if !errors.Is(err, ErrModuleRootNotFound) {
		t.Errorf("error = %v, want ErrModuleRootNotFound", err)
	}
}

func TestModuleRootReportsAnUnresolvableWorkingDirectory(t *testing.T) {
	orig := filepathAbs
	filepathAbs = func(string) (string, error) { return "", errUnresolvable }
	defer func() { filepathAbs = orig }()

	if _, err := ModuleRoot("."); !errors.Is(err, errUnresolvable) {
		t.Errorf("error = %v, want the seam failure", err)
	}
}

var errUnresolvable = errors.New("unresolvable working directory")

func TestArtifactsDirFromPropagatesFailure(t *testing.T) {
	if _, err := ArtifactsDirFrom(string(filepath.Separator)); !errors.Is(err, ErrModuleRootNotFound) {
		t.Errorf("error = %v, want ErrModuleRootNotFound", err)
	}
}

func TestArtifactsDirResolvesUnderTheModuleRoot(t *testing.T) {
	dir, err := ArtifactsDir()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dir) != ArtifactsDirName {
		t.Errorf("ArtifactsDir = %q, want it to end in %q", dir, ArtifactsDirName)
	}
	if !filepath.IsAbs(dir) {
		t.Errorf("ArtifactsDir = %q, want an absolute path", dir)
	}
}
