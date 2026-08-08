package capture

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bpl "github.com/pigfox/pprof-lab/internal/backpressurelab"
)

// shortEntry is a one-second overloaded config. The grid's five-second runs are
// for the shipped artifacts; the tests only need the pipeline to work.
func shortEntry(key string, policy bpl.Policy) Entry {
	return Entry{
		Key:   key,
		Label: "test",
		Why:   "a short run used only to exercise the capture pipeline end to end",
		Config: bpl.Config{
			Workers:       2,
			ArrivalRate:   200,
			ServiceTime:   50 * time.Millisecond,
			QueueCapacity: 10,
			Policy:        policy,
			Lifetime:      time.Second,
		},
	}
}

func TestArtifactFileName(t *testing.T) {
	if got := ArtifactFile("overload-block"); got != "overload-block.json" {
		t.Errorf("ArtifactFile = %q", got)
	}
}

func TestClampsJSONIsNeverNil(t *testing.T) {
	got := clampsJSON(nil)
	if got == nil {
		t.Fatal("clampsJSON(nil) returned nil; it must marshal as [] not null")
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "[]" {
		t.Errorf("empty clamps marshalled as %s, want []", b)
	}

	got = clampsJSON([]bpl.Clamp{{Field: "workers", Requested: "99", Applied: "8", Reason: "why"}})
	if len(got) != 1 || got[0].Field != "workers" || got[0].Applied != "8" {
		t.Errorf("clampsJSON dropped or mangled a clamp: %+v", got)
	}
}

// TestRunOneProducesEveryTree is the pipeline's end-to-end test: a real
// simulation, four real profiles, four converted trees.
func TestRunOneProducesEveryTree(t *testing.T) {
	art, err := RunOne(context.Background(), shortEntry("t-block", bpl.PolicyBlock))
	if err != nil {
		t.Fatal(err)
	}
	if art.SchemaVersion != SchemaVersion {
		t.Errorf("SchemaVersion = %d", art.SchemaVersion)
	}
	if art.Key != "t-block" {
		t.Errorf("Key = %q", art.Key)
	}
	for name, tr := range map[string]*Tree{
		"block": art.Trees.Block, "cpu": art.Trees.CPU,
		"heap": art.Trees.Heap, "goroutine": art.Trees.Goroutine,
	} {
		if tr == nil {
			t.Errorf("%s tree is nil", name)
			continue
		}
		if tr.Root == nil {
			t.Errorf("%s tree has no root", name)
		}
		if tr.Unit == "" {
			t.Errorf("%s tree has no unit", name)
		}
	}
	if art.Run.ElapsedMillis <= 0 {
		t.Errorf("ElapsedMillis = %d", art.Run.ElapsedMillis)
	}
	if art.Run.GoroutinesPeak < art.Run.GoroutinesBefore {
		t.Errorf("peak %d below baseline %d", art.Run.GoroutinesPeak, art.Run.GoroutinesBefore)
	}
	// The artifact's own capacity figure is checked against an independent
	// recomputation, so a wrong constant in the simulation would not simply be
	// copied into the artifact and agreed with.
	if want := computedCapacity(art.Config); art.Config.Capacity != want {
		t.Errorf("Capacity = %v, recomputed %v", art.Config.Capacity, want)
	}
}

func computedCapacity(c ConfigJSON) float64 {
	if c.ServiceMillis == 0 {
		return 0
	}
	return float64(c.Workers) * 1000 / float64(c.ServiceMillis)
}

// TestRunOneUnderBlockPolicyAttributesTheStall is the demo's central claim,
// asserted on a live capture rather than on a committed artifact: the producer's
// wait reaches the block profile through a NAMED application frame.
func TestRunOneUnderBlockPolicyAttributesTheStall(t *testing.T) {
	art, err := RunOne(context.Background(), shortEntry("t-stall", bpl.PolicyBlock))
	if err != nil {
		t.Fatal(err)
	}
	if art.Run.Stalls == 0 {
		t.Fatal("the simulation reported no stalls, so there is nothing to attribute")
	}
	if !hasFrame(art.Trees.Block.Root, ".(*Lab).offer") {
		t.Error("the block profile carries no (*Lab).offer frame, so the stall is unattributed")
	}
	if art.Trees.Block.AppFrames == 0 {
		t.Error("the block profile counted no application frames")
	}
}

// TestRunOneUnderADropPolicyHasNoStall is the other half of the comparison. The
// producer never waits, so the frame that dominates the blocking run must be
// absent — and the simulation's own counter must agree.
func TestRunOneUnderADropPolicyHasNoStall(t *testing.T) {
	art, err := RunOne(context.Background(), shortEntry("t-drop", bpl.PolicyDropNewest))
	if err != nil {
		t.Fatal(err)
	}
	if art.Run.Stalls != 0 || art.Run.StalledMillis != 0 {
		t.Errorf("a drop policy reported stalls=%d stalled=%dms; blocking is the only policy that waits",
			art.Run.Stalls, art.Run.StalledMillis)
	}
}

func hasFrame(n *Node, needle string) bool {
	for _, c := range n.Children {
		if strings.Contains(c.Name, needle) {
			return true
		}
		if hasFrame(c, needle) {
			return true
		}
	}
	return false
}

func TestRunOneReportsALabError(t *testing.T) {
	// Lifetime is clamped up, not rejected, so the only reachable New error is
	// the global worker budget. Committing it makes that path testable.
	var labs []*bpl.Lab
	defer func() {
		for _, l := range labs {
			l.Close()
		}
	}()
	for i := 0; i < bpl.MaxGlobalWorkers; i++ {
		l, err := bpl.New(bpl.Config{
			Workers: 1, ArrivalRate: 1, ServiceTime: time.Millisecond,
			QueueCapacity: 1, Policy: bpl.PolicyBlock, Lifetime: time.Second,
		}, bpl.NewRealClock())
		if err != nil {
			break
		}
		labs = append(labs, l)
	}
	if _, err := RunOne(context.Background(), shortEntry("t-budget", bpl.PolicyBlock)); err == nil {
		t.Error("RunOne succeeded with the worker budget fully committed")
	}
}

func TestWriteRoundTripsAnArtifact(t *testing.T) {
	dir := t.TempDir()
	art := &Artifact{
		SchemaVersion: SchemaVersion,
		Key:           "k",
		Label:         "l",
		Clamps:        clampsJSON(nil),
		Trees: Trees{
			Block: &Tree{Kind: KindBlock, Unit: "nanoseconds", Root: &Node{Name: "root"}},
			CPU:   &Tree{Kind: KindCPU, Unit: "nanoseconds", Root: &Node{Name: "root"}},
		},
	}
	n, err := Write(dir, art)
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Error("Write reported zero bytes")
	}
	data, err := os.ReadFile(filepath.Join(dir, "k.json"))
	if err != nil {
		t.Fatal(err)
	}
	var back Artifact
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Key != "k" {
		t.Errorf("round trip lost the key: %+v", back)
	}
}

// TestWriteRefusesALeakingArtifact proves the ordering that matters: a leaking
// artifact is never written, so it cannot be picked up by whatever runs next.
func TestWriteRefusesALeakingArtifact(t *testing.T) {
	dir := t.TempDir()
	art := &Artifact{
		Key:    "leaky",
		Label:  "/home/someone/src",
		Clamps: clampsJSON(nil),
		Trees:  Trees{Block: &Tree{Root: &Node{Name: "root"}}, CPU: &Tree{Root: &Node{Name: "root"}}},
	}
	_, err := Write(dir, art)
	if err == nil {
		t.Fatal("Write accepted an artifact containing a home directory")
	}
	var le *LeakError
	if !asLeakError(err, &le) {
		t.Fatalf("error = %T (%v), want *LeakError", err, err)
	}
	if len(le.Leaks) == 0 || !strings.Contains(le.Error(), "home-dir") {
		t.Errorf("LeakError does not name the rule: %v", le)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "leaky.json")); statErr == nil {
		t.Error("the leaking artifact was written to disk anyway")
	}
}

func asLeakError(err error, target **LeakError) bool {
	le, ok := err.(*LeakError)
	if ok {
		*target = le
	}
	return ok
}

func TestWriteReportsAMissingDirectory(t *testing.T) {
	art := &Artifact{Key: "k", Clamps: clampsJSON(nil),
		Trees: Trees{Block: &Tree{Root: &Node{Name: "root"}}, CPU: &Tree{Root: &Node{Name: "root"}}}}
	if _, err := Write(filepath.Join(t.TempDir(), "absent"), art); err == nil {
		t.Error("writing into a missing directory returned no error")
	}
}

func TestWriteManifestSummarizesEveryArtifact(t *testing.T) {
	dir := t.TempDir()
	arts := []*Artifact{
		{
			Key: "a", Label: "A", Why: "why a", Env: CurrentEnv(),
			Config: ConfigJSON{Policy: "block", Workers: 4, ArrivalRate: 300},
			Trees: Trees{
				Block: &Tree{Total: 11, AppFrames: 3, Root: &Node{Name: "root"}},
				CPU:   &Tree{Total: 22, AppFrames: 1, Root: &Node{Name: "root"}},
			},
		},
	}
	n, err := WriteManifest(dir, arts)
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Error("WriteManifest reported zero bytes")
	}
	data, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.CaptureSeconds != CaptureSeconds {
		t.Errorf("CaptureSeconds = %d", m.CaptureSeconds)
	}
	if len(m.Entries) != 1 {
		t.Fatalf("got %d entries, want 1", len(m.Entries))
	}
	e := m.Entries[0]
	if e.Key != "a" || e.File != "a.json" || e.BlockTotalNS != 11 || e.CPUTotalNS != 22 ||
		e.BlockAppFrames != 3 || e.CPUAppFrames != 1 || e.Policy != "block" {
		t.Errorf("manifest entry does not match its artifact: %+v", e)
	}
	if m.Env.MachineClass == "" {
		t.Error("manifest carries no environment")
	}
}

func TestWriteManifestWithNoArtifacts(t *testing.T) {
	dir := t.TempDir()
	if _, err := WriteManifest(dir, nil); err != nil {
		t.Fatal(err)
	}
	var m Manifest
	data, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Entries) != 0 {
		t.Errorf("got %d entries for no artifacts", len(m.Entries))
	}
}

func TestWriteManifestReportsAMissingDirectory(t *testing.T) {
	if _, err := WriteManifest(filepath.Join(t.TempDir(), "absent"), nil); err == nil {
		t.Error("writing a manifest into a missing directory returned no error")
	}
}

func TestWriteManifestRefusesALeak(t *testing.T) {
	dir := t.TempDir()
	arts := []*Artifact{{
		Key: "a", Label: "/Users/someone", Env: CurrentEnv(),
		Trees: Trees{Block: &Tree{Root: &Node{Name: "root"}}, CPU: &Tree{Root: &Node{Name: "root"}}},
	}}
	if _, err := WriteManifest(dir, arts); err == nil {
		t.Error("WriteManifest accepted a leaking label")
	}
}

func TestParseTreeRejectsGarbage(t *testing.T) {
	if _, err := parseTree([]byte("not a profile"), KindCPU); err == nil {
		t.Error("parsing garbage returned no error")
	}
}

func TestLookupTreeRejectsAnUnregisteredProfile(t *testing.T) {
	if _, err := lookupTree("no-such-profile", KindBlock); err == nil {
		t.Error("looking up an unregistered profile returned no error")
	}
}

func TestLookupTreeReadsARegisteredProfile(t *testing.T) {
	tr, err := lookupTree("goroutine", KindGoroutine)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Unit != "goroutines" {
		t.Errorf("unit = %q", tr.Unit)
	}
	if tr.Root == nil {
		t.Error("no root")
	}
}

func TestCollectTreesReportsABadCPUProfile(t *testing.T) {
	if _, err := collectTrees([]byte("not a profile")); err == nil {
		t.Error("collectTrees accepted an unparseable CPU profile")
	}
}
