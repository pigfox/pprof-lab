package capture

import (
	"testing"

	"github.com/google/pprof/profile"
)

// sample builds one pprof sample from a LEAF-FIRST list of function names, the
// order pprof itself stores them in.
func sample(value int64, leafFirst ...string) *profile.Sample {
	s := &profile.Sample{Value: []int64{0, value}}
	for _, name := range leafFirst {
		s.Location = append(s.Location, &profile.Location{
			Line: []profile.Line{{Function: &profile.Function{Name: name}}},
		})
	}
	return s
}

func twoValueProfile(samples ...*profile.Sample) *profile.Profile {
	return &profile.Profile{
		SampleType: []*profile.ValueType{{Type: "contentions"}, {Type: "delay"}},
		Sample:     samples,
	}
}

func find(n *Node, name string) *Node {
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
		if got := find(c, name); got != nil {
			return got
		}
	}
	return nil
}

func TestValueIndexCoversEveryKindAndRejectsUnknown(t *testing.T) {
	for _, k := range []Kind{KindBlock, KindCPU, KindHeap, KindGoroutine} {
		if _, unit, ok := valueIndex(k); !ok || unit == "" {
			t.Errorf("kind %q has no value mapping", k)
		}
	}
	if _, _, ok := valueIndex(Kind("nonsense")); ok {
		t.Error("an unknown kind reported a mapping")
	}
}

func TestIsAppFrameSplitsModuleCodeFromRuntime(t *testing.T) {
	app := []string{
		ModulePath + "/internal/backpressurelab.(*Lab).offer",
		"main.captureOne",
	}
	notApp := []string{
		"runtime.selectgo",
		"sync.(*Cond).Wait",
		"github.com/google/pprof/profile.Parse",
		"internal/runtime/syscall/linux.Syscall6",
	}
	for _, n := range app {
		if !IsAppFrame(n) {
			t.Errorf("IsAppFrame(%q) = false, want true", n)
		}
	}
	for _, n := range notApp {
		if IsAppFrame(n) {
			t.Errorf("IsAppFrame(%q) = true, want false", n)
		}
	}
}

// TestFramesReversesBothLevels is the guard for the subtlest bug in the
// converter. pprof stores locations leaf-first AND the inlined lines within one
// location leaf-first; reversing only the outer list leaves inlined frames
// upside down relative to their neighbours, which produces a tree that looks
// right everywhere except where inlining happened.
func TestFramesReversesBothLevels(t *testing.T) {
	s := &profile.Sample{
		Value: []int64{0, 1},
		Location: []*profile.Location{
			// Leaf location, carrying two inlined frames (inner leaf first).
			{Line: []profile.Line{
				{Function: &profile.Function{Name: "leaf"}},
				{Function: &profile.Function{Name: "inlinedCaller"}},
			}},
			{Line: []profile.Line{{Function: &profile.Function{Name: "root"}}}},
		},
	}
	got := frames(s)
	want := []string{"root", "inlinedCaller", "leaf"}
	if len(got) != len(want) {
		t.Fatalf("frames() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("frames() = %v, want %v", got, want)
		}
	}
}

func TestFramesSkipsLocationsWithNoFunction(t *testing.T) {
	s := &profile.Sample{
		Value: []int64{0, 1},
		Location: []*profile.Location{
			{Line: []profile.Line{{Function: nil}}},
			{Line: []profile.Line{{Function: &profile.Function{Name: ""}}}},
			{Line: []profile.Line{{Function: &profile.Function{Name: "known"}}}},
		},
	}
	if got := frames(s); len(got) != 1 || got[0] != "known" {
		t.Errorf("frames() = %v, want [known]", got)
	}
}

func TestToTreeAccumulatesSelfAndTotal(t *testing.T) {
	p := twoValueProfile(
		sample(10, "leaf", "mid", "root"),
		sample(5, "other", "mid", "root"),
	)
	tr, err := ToTree(p, KindBlock)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Total != 15 {
		t.Errorf("Total = %d, want 15", tr.Total)
	}
	if tr.Unit != "nanoseconds" {
		t.Errorf("Unit = %q", tr.Unit)
	}
	if tr.Samples != 2 {
		t.Errorf("Samples = %d, want 2", tr.Samples)
	}
	mid := find(tr.Root, "mid")
	if mid == nil {
		t.Fatal("mid frame missing")
	}
	if mid.Total != 15 {
		t.Errorf("mid.Total = %d, want 15", mid.Total)
	}
	if mid.Self != 0 {
		t.Errorf("mid.Self = %d, want 0 — only leaves carry self", mid.Self)
	}
	leaf := find(tr.Root, "leaf")
	if leaf == nil || leaf.Self != 10 {
		t.Errorf("leaf self = %v, want 10", leaf)
	}
}

func TestToTreeSkipsZeroValuedSamples(t *testing.T) {
	p := twoValueProfile(sample(0, "leaf", "root"), sample(7, "leaf", "root"))
	tr, err := ToTree(p, KindBlock)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Total != 7 {
		t.Errorf("Total = %d, want 7", tr.Total)
	}
}

// TestToTreeOnAnEmptyProfileIsAResultNotAnError pins the behaviour the CPU
// profile depends on. An empty profile is the finding here, and a converter that
// errored on one could never carry that finding to the page.
func TestToTreeOnAnEmptyProfileIsAResultNotAnError(t *testing.T) {
	tr, err := ToTree(twoValueProfile(), KindCPU)
	if err != nil {
		t.Fatalf("empty profile returned an error: %v", err)
	}
	if tr.Total != 0 || tr.Samples != 0 || tr.AppFrames != 0 {
		t.Errorf("empty profile produced %+v", tr)
	}
	if tr.Root == nil {
		t.Error("empty profile produced no root, so the page would have nothing to render")
	}
}

func TestToTreeCountsSampleWithNoLocationsAsRootSelf(t *testing.T) {
	p := twoValueProfile(&profile.Sample{Value: []int64{0, 4}})
	tr, err := ToTree(p, KindBlock)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Root.Self != 4 || tr.Total != 4 {
		t.Errorf("root self = %d total = %d, want 4 and 4", tr.Root.Self, tr.Total)
	}
}

func TestToTreeCountsDistinctAppFrames(t *testing.T) {
	appA := ModulePath + "/internal/backpressurelab.(*Lab).offer"
	appB := "main.captureOne"
	p := twoValueProfile(
		sample(1, "runtime.selectgo", appA, appB),
		sample(1, "runtime.selectgo", appA, appB), // same frames again
	)
	tr, err := ToTree(p, KindBlock)
	if err != nil {
		t.Fatal(err)
	}
	if tr.AppFrames != 2 {
		t.Errorf("AppFrames = %d, want 2 distinct", tr.AppFrames)
	}
}

func TestToTreeSortsChildrenByDescendingTotalThenName(t *testing.T) {
	p := twoValueProfile(
		sample(1, "small", "root"),
		sample(9, "big", "root"),
		sample(1, "also", "root"),
	)
	tr, err := ToTree(p, KindBlock)
	if err != nil {
		t.Fatal(err)
	}
	root := find(tr.Root, "root")
	if root == nil {
		t.Fatal("root frame missing")
	}
	want := []string{"big", "also", "small"} // 9, then the two 1s by name
	if len(root.Children) != len(want) {
		t.Fatalf("got %d children, want %d", len(root.Children), len(want))
	}
	for i, w := range want {
		if root.Children[i].Name != w {
			t.Errorf("child %d = %q, want %q", i, root.Children[i].Name, w)
		}
	}
}

func TestToTreeRejectsAnUnknownKind(t *testing.T) {
	_, err := ToTree(twoValueProfile(), Kind("nonsense"))
	var want *UnknownKindError
	if err == nil {
		t.Fatal("no error for an unknown kind")
	}
	if _, ok := err.(*UnknownKindError); !ok {
		t.Errorf("error = %T (%v), want %T", err, err, want)
	}
}

// TestToTreeRejectsAProfileMissingItsValueIndex is the guard against silently
// relabelling a quantity. A heap profile read for index 3 against a profile that
// carries two value types would otherwise panic or, worse, read the wrong column.
func TestToTreeRejectsAProfileMissingItsValueIndex(t *testing.T) {
	thin := &profile.Profile{
		SampleType: []*profile.ValueType{{Type: "inuse_objects"}},
		Sample:     []*profile.Sample{},
	}
	_, err := ToTree(thin, KindHeap)
	if err == nil {
		t.Fatal("no error for a profile missing its value index")
	}
	if _, ok := err.(*ValueIndexError); !ok {
		t.Errorf("error = %T (%v), want *ValueIndexError", err, err)
	}
}

func TestErrorMessagesNameTheProblem(t *testing.T) {
	u := (&UnknownKindError{Kind: "zz"}).Error()
	if u == "" || !contains(u, "zz") {
		t.Errorf("UnknownKindError message = %q", u)
	}
	v := (&ValueIndexError{Kind: KindHeap, Index: 3, Have: 1}).Error()
	if !contains(v, "heap") || !contains(v, "3") || !contains(v, "1") {
		t.Errorf("ValueIndexError message = %q", v)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
