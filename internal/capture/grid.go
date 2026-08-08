// Package capture runs the vendored queue simulation under the Go profilers and
// converts what comes back into a compact call tree the web page can read.
//
// WHY THE BLOCK PROFILE IS PRIMARY, and the CPU profile is shipped as a result
// rather than as the headline: this workload is almost entirely off-CPU by
// design. Workers sleep for their service time rather than spinning, so a CPU
// profile of a five-second run samples about six percent of the wall clock and
// every one of those samples lands in the Go runtime — the scheduler parking and
// waking goroutines. Not one application frame appears at any point in the grid.
//
// The block profile measures the opposite thing: time spent BLOCKED on a
// synchronization primitive. That is precisely what backpressure is. A producer
// stalled on a full queue shows up as a named application frame with a delay
// attached, and the same run under a drop policy has no such frame at all,
// because the producer never waits. The contrast between those two trees is the
// whole argument of the demo, and the CPU profile structurally cannot show it.
//
// Both are captured for every config. The CPU profile is not hidden — the page
// renders it beside the block profile with its sample total, because "the
// obvious instrument reports nothing here" is the finding, not an embarrassment.
package capture

import (
	"time"

	bpl "github.com/pigfox/pprof-lab/internal/backpressurelab"
)

// CaptureSeconds is how long every run in the grid lasts.
//
// It is one constant rather than a per-entry field on purpose: the artifacts are
// COMPARED against each other, and a delay total is meaningless across two runs
// of different lengths. Holding the duration fixed makes every pair in the grid
// a valid comparison without the page having to normalize anything.
const CaptureSeconds = 5

// Entry is one row of the capture grid: a named, fully-specified simulation
// config. Every field the simulation takes is written out here rather than
// defaulted, so reading this table tells you exactly what was run.
type Entry struct {
	// Key is the artifact filename stem and the identifier the page selects by.
	// Lowercase and hyphenated, because it reaches a URL and a filename.
	Key string

	// Label is what a reader sees in the config picker.
	Label string

	// Why states what this row exists to show. It is rendered on the page beside
	// the tree, so a visitor never sees a figure without knowing what question it
	// was capturing an answer to.
	Why string

	// Config is the simulation. It goes through the package's own Normalize on
	// the way in, exactly as a live session would, and any clamp is recorded in
	// the artifact rather than silently applied.
	Config bpl.Config
}

// The shared shape of the grid.
//
// THE POOL IS MADE SLOW RATHER THAN THE PRODUCER FAST, and that is a correction
// rather than a preference. The first version of this grid asked for 600/s
// against a 400/s pool and captured an artifact labelled "overload" that
// recorded zero stalls and zero shed messages — the config was not overloaded at
// all, and a figure that contradicts its own label is worse than no figure.
//
// The cause is a ceiling on the PRODUCER, not on the queue. The simulation's
// producer sleeps between arrivals and its minimum tick is one millisecond, so
// with real-timer overshoot and the pool's own goroutines competing for the
// scheduler it tops out somewhere around 300-460 messages a second on an
// eight-core machine no matter what rate is requested. That was measured, not
// inferred: the old sweep-workers-8 row asked for 800/s, was never blocked by
// anything, and still achieved only 459/s.
//
// So any pool whose capacity is near that ceiling can never be reliably
// overloaded, and a pool at exactly 400/s sits right on it — which is why the
// same config stalled 395 times in one run and not at all in the next. Holding
// the service time long keeps every overload row FAR below the achievable
// arrival rate, so overload is structural and does not depend on how loaded the
// capture machine happens to be.
const (
	// overloadServiceTime is the ceiling the simulation allows. Four workers
	// holding a message for fifty milliseconds service eighty messages a second,
	// which no plausible producer ceiling comes close to.
	overloadServiceTime = 50 * time.Millisecond

	// sweepServiceTime is shorter so the worker sweep spans a useful range:
	// pools of 1, 2, 4 and 8 service 40, 80, 160 and 320 a second. The top of
	// that range is the first row in the grid that approaches what the producer
	// can actually offer, which is the interesting end.
	sweepServiceTime = 25 * time.Millisecond

	gridQueueCapacity = 50

	// belowCapacityRate is comfortably under the overload pool's 80/s, so the
	// queue drains as fast as it fills and no policy is ever consulted.
	belowCapacityRate = 30

	// overloadRate is inside what the producer can achieve and far above what
	// any grid pool can service, so every overload row is genuinely saturated.
	overloadRate = 300

	// sweepRate matches overloadRate: the sweep varies the POOL and holds the
	// load, which is what makes its four rows comparable to each other. The
	// sweep is still distinct from the policy trio because its service time
	// differs, so no two rows in the grid share a config.
	sweepRate = 300
)

// Grid is the committed capture table.
//
// IT IS A TABLE IN SOURCE, NOT FLAGS AT A SHELL, and that is the difference
// between an artifact set someone can regenerate and one they have to be told
// about. `make capture` runs exactly this and nothing else, so a figure on the
// page can always be traced to a row here.
//
// The rows come in three groups, and each group is a comparison the page offers:
//
//   - baseline-below-capacity against any overload row: what an unloaded queue
//     looks like, which is the control for everything else.
//   - the three overload-* rows against each other: one load, three answers to a
//     full queue. This is the pair the demo is built to show.
//   - the four sweep-workers-* rows: the same overload met by pools of one, two,
//     four and eight, which is where the block profile's delay total moves in a
//     direction the CPU profile never registers.
var Grid = []Entry{
	{
		Key:   "baseline-below-capacity",
		Label: "Below capacity — 30/s into an 80/s pool",
		Why: "The control. Arrivals are well under what the pool can service, so the queue " +
			"never fills and the overflow policy is never consulted. Any delay in this " +
			"tree is the cost of an idle system, not of backpressure.",
		Config: bpl.Config{
			Workers:       4,
			ArrivalRate:   belowCapacityRate,
			ServiceTime:   overloadServiceTime,
			QueueCapacity: gridQueueCapacity,
			Policy:        bpl.PolicyBlock,
			Lifetime:      CaptureSeconds * time.Second,
		},
	},
	{
		Key:   "overload-block",
		Label: "Overload, block the producer",
		Why: "300/s into an 80/s pool with the producer made to wait. Nothing is shed; " +
			"the cost lands on the producer as blocked time, and this is the only row " +
			"in the grid where that blocked time is attributed to an application frame.",
		Config: bpl.Config{
			Workers:       4,
			ArrivalRate:   overloadRate,
			ServiceTime:   overloadServiceTime,
			QueueCapacity: gridQueueCapacity,
			Policy:        bpl.PolicyBlock,
			Lifetime:      CaptureSeconds * time.Second,
		},
	},
	{
		Key:   "overload-drop-newest",
		Label: "Overload, drop the newest",
		Why: "The same 300/s into the same 80/s pool, with the arriving message refused " +
			"when the queue is full. The producer never waits, so the stall frame that " +
			"dominates the blocking run is absent here — that absence is the comparison.",
		Config: bpl.Config{
			Workers:       4,
			ArrivalRate:   overloadRate,
			ServiceTime:   overloadServiceTime,
			QueueCapacity: gridQueueCapacity,
			Policy:        bpl.PolicyDropNewest,
			Lifetime:      CaptureSeconds * time.Second,
		},
	},
	{
		Key:   "overload-drop-oldest",
		Label: "Overload, drop the oldest",
		Why: "The same load again, discarding the longest-waiting message to make room. " +
			"The producer still never waits; what changes against drop-newest is which " +
			"work is thrown away, which costs the same in blocked time and not in the queue.",
		Config: bpl.Config{
			Workers:       4,
			ArrivalRate:   overloadRate,
			ServiceTime:   overloadServiceTime,
			QueueCapacity: gridQueueCapacity,
			Policy:        bpl.PolicyDropOldest,
			Lifetime:      CaptureSeconds * time.Second,
		},
	},
	{
		Key:   "sweep-workers-1",
		Label: "Worker sweep — 1 worker",
		Why: "300/s into a pool of one, which services 40/s. The deepest overload in the " +
			"grid and the largest blocked total; the pool is the variable and the load is held.",
		Config: bpl.Config{
			Workers:       1,
			ArrivalRate:   sweepRate,
			ServiceTime:   sweepServiceTime,
			QueueCapacity: gridQueueCapacity,
			Policy:        bpl.PolicyBlock,
			Lifetime:      CaptureSeconds * time.Second,
		},
	},
	{
		Key:   "sweep-workers-2",
		Label: "Worker sweep — 2 workers",
		Why:   "300/s into a pool of two, servicing 80/s. Still far short of the arrival rate.",
		Config: bpl.Config{
			Workers:       2,
			ArrivalRate:   sweepRate,
			ServiceTime:   sweepServiceTime,
			QueueCapacity: gridQueueCapacity,
			Policy:        bpl.PolicyBlock,
			Lifetime:      CaptureSeconds * time.Second,
		},
	},
	{
		Key:   "sweep-workers-4",
		Label: "Worker sweep — 4 workers",
		Why:   "300/s into a pool of four, servicing 160/s — a little over half the offered load.",
		Config: bpl.Config{
			Workers:       4,
			ArrivalRate:   sweepRate,
			ServiceTime:   sweepServiceTime,
			QueueCapacity: gridQueueCapacity,
			Policy:        bpl.PolicyBlock,
			Lifetime:      CaptureSeconds * time.Second,
		},
	},
	{
		Key:   "sweep-workers-8",
		Label: "Worker sweep — 8 workers",
		Why: "300/s into a pool of eight, servicing 320/s — nominally just above the offered " +
			"load, which is the interesting end of the sweep: a pool that is fast enough on " +
			"average still queues, because arrivals do not spread themselves evenly to suit it.",
		Config: bpl.Config{
			Workers:       8,
			ArrivalRate:   sweepRate,
			ServiceTime:   sweepServiceTime,
			QueueCapacity: gridQueueCapacity,
			Policy:        bpl.PolicyBlock,
			Lifetime:      CaptureSeconds * time.Second,
		},
	},
}

// Keys returns every grid key in table order.
func Keys() []string {
	out := make([]string, 0, len(Grid))
	for _, e := range Grid {
		out = append(out, e.Key)
	}
	return out
}

// ByKey returns the grid entry with the given key. The second result reports
// whether it was found, so a caller never captures a zero-value config.
func ByKey(key string) (Entry, bool) {
	for _, e := range Grid {
		if e.Key == key {
			return e, true
		}
	}
	return Entry{}, false
}
