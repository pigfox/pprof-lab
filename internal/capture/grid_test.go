package capture

import (
	"testing"
	"time"

	bpl "github.com/pigfox/pprof-lab/internal/backpressurelab"
)

func TestKeysMatchesGridOrder(t *testing.T) {
	got := Keys()
	if len(got) != len(Grid) {
		t.Fatalf("Keys() returned %d keys, grid has %d", len(got), len(Grid))
	}
	for i, k := range got {
		if k != Grid[i].Key {
			t.Errorf("Keys()[%d] = %q, want %q", i, k, Grid[i].Key)
		}
	}
}

func TestByKeyFindsEveryEntryAndRejectsUnknown(t *testing.T) {
	for _, e := range Grid {
		got, ok := ByKey(e.Key)
		if !ok {
			t.Errorf("ByKey(%q) reported not found", e.Key)
			continue
		}
		if got.Key != e.Key {
			t.Errorf("ByKey(%q) returned entry %q", e.Key, got.Key)
		}
	}
	if _, ok := ByKey("no-such-entry"); ok {
		t.Error("ByKey reported an unknown key as found")
	}
}

func TestGridKeysAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range Grid {
		if seen[e.Key] {
			t.Errorf("duplicate grid key %q", e.Key)
		}
		seen[e.Key] = true
	}
}

// TestGridHasNoDuplicateConfigs guards the failure the sweep rate was chosen to
// avoid: two rows with identical inputs read as a comparison but are a
// repeatability check, and a visitor diffing them would be told that two
// different things are the same when they were never different.
func TestGridHasNoDuplicateConfigs(t *testing.T) {
	type shape struct {
		w, r, q int
		svc, lt time.Duration
		p       bpl.Policy
	}
	seen := map[shape]string{}
	for _, e := range Grid {
		s := shape{e.Config.Workers, e.Config.ArrivalRate, e.Config.QueueCapacity,
			e.Config.ServiceTime, e.Config.Lifetime, e.Config.Policy}
		if prev, ok := seen[s]; ok {
			t.Errorf("grid entries %q and %q have identical configs", prev, e.Key)
		}
		seen[s] = e.Key
	}
}

// TestGridSurvivesNormalizeUnchanged is the guard that the committed grid is the
// grid that actually runs.
//
// Normalize clamps anything outside the simulation's ceilings, so a row written
// above one would capture a config OTHER than the one in this table — and the
// artifact would carry the clamped numbers while the page's provenance line
// carried these. Asserting the round trip is identity is what keeps the table
// readable as the specification.
func TestGridSurvivesNormalizeUnchanged(t *testing.T) {
	for _, e := range Grid {
		got, clamps := bpl.Normalize(e.Config)
		if len(clamps) != 0 {
			t.Errorf("%s: config was clamped %+v", e.Key, clamps)
		}
		if got != e.Config {
			t.Errorf("%s: Normalize changed the config\n got %+v\nwant %+v", e.Key, got, e.Config)
		}
	}
}

// TestOverloadRowsAreActuallyOverloaded is the guard for the defect that made
// this grid necessary in its current form.
//
// The first version asked for 600/s against a 400/s pool and captured an
// artifact labelled "overload" with zero stalls and zero shed messages, because
// the producer could not reach 600/s on the capture machine and the pool was
// fast enough to keep up with what it did reach. A row that claims overload in
// its label and is not overloaded in its config is the one defect a reader
// cannot detect from the page.
//
// This asserts on the CONFIG rather than on a captured artifact on purpose: it
// must fail when someone edits the table, not only after a forty-second capture.
//
// THE EXPECTATION IS PINNED PER ROW rather than derived from the key, because
// two rows are deliberately NOT overloaded and a derived rule would have to
// encode that anyway. baseline-below-capacity is the control. sweep-workers-8 is
// the far end of the sweep, where the pool finally exceeds the offered load and
// blocking disappears — the captured artifact shows exactly zero stalls there,
// and that zero is the point of the row rather than a defect in it.
func TestOverloadRowsAreActuallyOverloaded(t *testing.T) {
	// The measured ceiling on what the simulation's producer can offer, in
	// messages per second, on an eight-core machine. A pool at or above this
	// cannot be reliably saturated no matter what arrival rate is requested.
	const producerCeiling = 300.0

	// false means the row is expected NOT to be overloaded.
	expectOverloaded := map[string]bool{
		"baseline-below-capacity": false,
		"overload-block":          true,
		"overload-drop-newest":    true,
		"overload-drop-oldest":    true,
		"sweep-workers-1":         true,
		"sweep-workers-2":         true,
		"sweep-workers-4":         true,
		"sweep-workers-8":         false,
	}

	if len(expectOverloaded) != len(Grid) {
		t.Fatalf("this guard names %d rows but the grid has %d; a new row needs a decision here",
			len(expectOverloaded), len(Grid))
	}

	for _, e := range Grid {
		want, named := expectOverloaded[e.Key]
		if !named {
			t.Errorf("%s: grid row is not named in this guard", e.Key)
			continue
		}
		capacity := e.Config.Capacity()

		if want && capacity >= producerCeiling {
			t.Errorf("%s: pool capacity %.0f/s is at or above the producer ceiling %.0f/s, "+
				"so this row cannot be reliably overloaded", e.Key, capacity, producerCeiling)
		}
		if !want && float64(e.Config.ArrivalRate) >= capacity {
			t.Errorf("%s: arrival rate %d/s is not below the pool's %.0f/s, so it is not the "+
				"unsaturated row it is declared to be", e.Key, e.Config.ArrivalRate, capacity)
		}
	}
}

// TestEveryGridEntryIsDescribed keeps the page honest: Why is rendered beside
// the figure, and a blank one would put a chart on screen with no statement of
// what it was capturing.
func TestEveryGridEntryIsDescribed(t *testing.T) {
	for _, e := range Grid {
		if e.Label == "" {
			t.Errorf("%s: empty Label", e.Key)
		}
		if len(e.Why) < 40 {
			t.Errorf("%s: Why is %d chars, too short to state what the row shows", e.Key, len(e.Why))
		}
	}
}

func TestGridIsNotEmpty(t *testing.T) {
	if len(Grid) == 0 {
		t.Fatal("the grid is empty, so every guard over it would pass vacuously")
	}
}
