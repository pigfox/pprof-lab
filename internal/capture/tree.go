package capture

import (
	"sort"
	"strings"

	"github.com/google/pprof/profile"
)

// ModulePath is this module. It is the test for whether a profile frame belongs
// to the demo's own code or to the runtime and the standard library, which is
// the distinction the whole CPU-profile result rests on.
const ModulePath = "github.com/pigfox/pprof-lab"

// mainPackagePrefix catches the capture binary's own frames. A main package's
// functions are named "main.X" in a profile regardless of the module they were
// built from, so a module-path test alone would miss them.
const mainPackagePrefix = "main."

// Kind is which profile a tree was built from.
type Kind string

// The four profiles captured for every grid entry.
const (
	// KindBlock is the primary artifact: time spent blocked on a synchronization
	// primitive, in nanoseconds. This is the one that can see backpressure.
	KindBlock Kind = "block"

	// KindCPU is the on-CPU sampling profile. It is captured and shipped for
	// every config as a stated result — on this workload it reports almost
	// nothing and attributes none of it to application code.
	KindCPU Kind = "cpu"

	// KindHeap is in-use bytes at the end of the run.
	KindHeap Kind = "heap"

	// KindGoroutine is a count of goroutines by the stack they are sitting on.
	KindGoroutine Kind = "goroutine"
)

// valueIndex is which of a pprof profile's per-sample values a kind reads, and
// what that value is measured in.
//
// A pprof profile carries several values per sample and picking the wrong index
// silently produces a tree of the right shape holding the wrong quantity — a
// block profile read at index 0 is a CONTENTION COUNT rendered under a
// nanoseconds label, which looks entirely plausible and is wrong by orders of
// magnitude. The mapping is written down once, here, rather than at each call.
func valueIndex(k Kind) (idx int, unit string, ok bool) {
	switch k {
	case KindBlock:
		// [contentions, delay] — delay, in nanoseconds.
		return 1, "nanoseconds", true
	case KindCPU:
		// [samples, cpu] — cpu time, in nanoseconds.
		return 1, "nanoseconds", true
	case KindHeap:
		// [alloc_objects, alloc_space, inuse_objects, inuse_space] — inuse_space,
		// in bytes. In-use rather than allocated: what the run is HOLDING is the
		// number a reader can act on, and allocated-since-start on a five-second
		// run mostly measures how long the run was.
		return 3, "bytes", true
	case KindGoroutine:
		// [goroutines] — a count.
		return 0, "goroutines", true
	}
	return 0, "", false
}

// Node is one frame in the call tree.
//
// The JSON keys are single letters because there are a lot of these and the
// artifacts are committed to git and served to a browser. The struct field names
// carry the meaning; the wire format only has to be unambiguous.
type Node struct {
	Name     string  `json:"n"`
	Self     int64   `json:"s"`
	Total    int64   `json:"t"`
	Children []*Node `json:"c,omitempty"`
}

// Tree is a converted profile: a call tree plus what is needed to read it
// honestly.
type Tree struct {
	Kind Kind   `json:"kind"`
	Unit string `json:"unit"`

	// Total is the root's total — the whole quantity the profile accounts for.
	Total int64 `json:"total"`

	// Samples is how many sample records the profile carried. A tree with a large
	// Total and one sample is a different thing from the same total spread over
	// thousands, and the page says which it is looking at.
	Samples int `json:"samples"`

	// AppFrames is how many DISTINCT frames in this tree belong to the demo's own
	// module. It is computed, never asserted: the claim that the CPU profile of
	// this workload contains no application code is a number the page reads out
	// of the artifact, so it cannot drift away from the artifact it describes.
	AppFrames int `json:"appFrames"`

	Root *Node `json:"root"`
}

// IsAppFrame reports whether a profile frame belongs to this module's own code
// rather than to the runtime or the standard library.
func IsAppFrame(name string) bool {
	return strings.HasPrefix(name, ModulePath) || strings.HasPrefix(name, mainPackagePrefix)
}

// frames flattens one pprof sample into a root-first list of function names.
//
// pprof stores a sample's locations LEAF-FIRST, and stores the lines within a
// single location leaf-first too (that inner list is how inlining is
// represented — several logical frames sharing one program counter). Both have
// to be reversed to get caller-to-callee order, and missing the inner one
// produces a tree whose inlined frames are upside down relative to everything
// around them.
func frames(s *profile.Sample) []string {
	var out []string
	for i := len(s.Location) - 1; i >= 0; i-- {
		loc := s.Location[i]
		for j := len(loc.Line) - 1; j >= 0; j-- {
			if fn := loc.Line[j].Function; fn != nil && fn.Name != "" {
				out = append(out, fn.Name)
			}
		}
	}
	return out
}

// child finds or creates the named child of n, keeping children in insertion
// order until the sort at the end.
func child(n *Node, name string) *Node {
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	c := &Node{Name: name}
	n.Children = append(n.Children, c)
	return c
}

// sortTree orders every child list by descending Total, then by name.
//
// The ordering is DETERMINISTIC on purpose. These artifacts are committed, so an
// unstable order would make every regeneration a diff even when the numbers are
// identical, and a reviewer would stop reading the diffs. Ties break on name
// because two frames with equal totals are otherwise ordered by map iteration.
func sortTree(n *Node) {
	sort.SliceStable(n.Children, func(i, j int) bool {
		if n.Children[i].Total != n.Children[j].Total {
			return n.Children[i].Total > n.Children[j].Total
		}
		return n.Children[i].Name < n.Children[j].Name
	})
	for _, c := range n.Children {
		sortTree(c)
	}
}

// countAppFrames walks the tree and counts distinct application frame names.
func countAppFrames(n *Node, seen map[string]bool) {
	for _, c := range n.Children {
		if IsAppFrame(c.Name) {
			seen[c.Name] = true
		}
		countAppFrames(c, seen)
	}
}

// ToTree converts a parsed pprof profile into a call tree.
//
// A profile with no samples yields a tree with a root and no children rather
// than an error: an empty CPU profile is a RESULT here, not a failure, and the
// pipeline has to be able to carry it all the way to the page.
func ToTree(p *profile.Profile, k Kind) (*Tree, error) {
	idx, unit, ok := valueIndex(k)
	if !ok {
		return nil, &UnknownKindError{Kind: k}
	}
	if idx >= len(p.SampleType) {
		return nil, &ValueIndexError{Kind: k, Index: idx, Have: len(p.SampleType)}
	}

	root := &Node{Name: "root"}
	for _, s := range p.Sample {
		v := s.Value[idx]
		if v == 0 {
			continue
		}
		root.Total += v
		cur := root
		fs := frames(s)
		if len(fs) == 0 {
			root.Self += v
			continue
		}
		for _, name := range fs {
			cur = child(cur, name)
			cur.Total += v
		}
		cur.Self += v
	}

	sortTree(root)
	seen := map[string]bool{}
	countAppFrames(root, seen)

	return &Tree{
		Kind:      k,
		Unit:      unit,
		Total:     root.Total,
		Samples:   len(p.Sample),
		AppFrames: len(seen),
		Root:      root,
	}, nil
}
