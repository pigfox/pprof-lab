package backpressurelab

import "time"

// THE CEILINGS. Every knob a visitor can turn has a hard maximum here, and the
// clamp is applied in THIS package rather than at the HTTP edge.
//
// That placement is the whole point. A ceiling checked in the handler is a
// ceiling one new caller can forget: a second entry point, a test helper, or an
// MCP surface would each have to remember it, and the first one that does not is
// where a visitor spawns eight hundred goroutines. Config values reach the
// simulation only through Normalize, so there is no path that skips them.
//
// A REQUEST ABOVE A CEILING IS CLAMPED, NEVER REFUSED, and the clamp is reported
// back in the stream. Refusing would teach the visitor nothing; clamping silently
// would show them a simulation that is not the one they asked for and let them
// draw a conclusion from it. Naming the change is the only honest option.
const (
	// MinWorkers is the floor: a pool of zero has no service rate at all, so the
	// queue would only ever fill and every policy would look identical.
	MinWorkers = 1
	// MaxWorkers is the per-session pool ceiling. Each worker is a real goroutine
	// holding a message for the service time, so this is a real resource bound
	// and not a display limit.
	MaxWorkers = 8

	// MinArrivalRate is one message a second — slow enough to watch a single
	// message move through the queue.
	MinArrivalRate = 1
	// MaxArrivalRate is the producer ceiling, in messages per second. Above this
	// the frame rate stops being able to show what changed between frames, and
	// the arrival loop starts costing more than the work it schedules.
	MaxArrivalRate = 5000

	// MinServiceTime is the floor on how long a worker holds a message. Below a
	// millisecond the sleep is shorter than the scheduler's own noise.
	MinServiceTime = 1 * time.Millisecond
	// MaxServiceTime is the ceiling. Fifty milliseconds against eight workers is
	// 160 messages a second of capacity, which is comfortably crossable by the
	// arrival ceiling — the demo needs overload to be reachable.
	MaxServiceTime = 50 * time.Millisecond

	// MinQueueCapacity is ONE, not zero, and the difference is not cosmetic.
	// A capacity of zero under the Block policy is a rendezvous that never
	// completes here: a worker only ever takes from the queue, so nothing can
	// hand a message across and the producer stalls forever. That is a broken
	// simulation rather than an instructive one, so zero is clamped up.
	MinQueueCapacity = 1
	// MaxQueueCapacity bounds the buffer. Ten thousand messages at the maximum
	// service time and the maximum pool is over sixty seconds of backlog, which
	// is already more than the session lifetime allows anyone to drain.
	MaxQueueCapacity = 10000

	// MinLifetime is the shortest session worth opening a stream for.
	MinLifetime = 1 * time.Second
	// MaxLifetime is the hard stop. The server closes the stream at this point
	// and says so in a final frame — an SSE connection that outlives its own
	// simulation is a socket held open for nothing.
	MaxLifetime = 90 * time.Second

	// MaxGlobalWorkers bounds the goroutines this package will have alive across
	// EVERY session at once. It is the product of the admission limit and the
	// per-session pool ceiling (four sessions of eight), so a full house is
	// exactly at the bound and a fifth session is refused before it can reserve
	// anything. Enforced by the package budget, not by any handler.
	MaxGlobalWorkers = 32
)

// producerMinTick is the shortest interval the producer goroutine will sleep
// for. Above MaxArrivalRate/1000 messages a second the exact inter-arrival gap
// is shorter than this, so the producer wakes on this tick and emits the whole
// batch that came due — each message still stamped with its own arrival instant,
// spread across the tick, so latency stays honest.
//
// WITHOUT IT the ceiling would mean five thousand timer wakeups a second per
// session and twenty thousand across a full house, which is more scheduler
// traffic than the work being scheduled.
const producerMinTick = 1 * time.Millisecond

// latencyBoundsMillis are the histogram's fixed bucket upper bounds, in
// milliseconds. There is no external dependency behind them and no dynamic
// resizing: a fixed ladder is what makes a percentile cheap enough to compute on
// every frame, ten times a second, without holding every sample.
//
// The ladder reaches eighty seconds because the worst reachable steady-state
// latency is the full queue divided by the pool's service rate — ten thousand
// messages at fifty milliseconds across eight workers is a little over a minute
// — and a percentile that saturates at its top bucket reports a floor rather
// than a number.
// The quantiles the snapshot reports. Named rather than written at the call
// site so the three the page renders and the three the histogram is asked for
// cannot come apart.
const (
	quantileP50 = 0.50
	quantileP95 = 0.95
	quantileP99 = 0.99
)

var latencyBoundsMillis = []float64{
	1, 2, 3, 5, 8, 13, 20, 32, 50, 80,
	130, 200, 320, 500, 800, 1300, 2000, 3200, 5000, 8000,
	13000, 20000, 32000, 50000, 80000,
}
