package backpressurelab

import (
	"strconv"
	"time"
)

// Policy is what the producer does when the queue is full. The three values are
// the whole argument of this demo: two of them throw work away to keep the
// producer moving, and one refuses to and makes the producer wait instead.
type Policy string

const (
	// PolicyBlock is TRUE BACKPRESSURE: the producer stalls until a worker frees
	// a slot. Nothing is lost and nothing is counted as shed — the cost lands on
	// whoever is producing, which is exactly the point, and is why this policy
	// reports a stall time no other policy can produce.
	PolicyBlock Policy = "block"

	// PolicyDropNewest refuses the arriving message and keeps the backlog. The
	// producer never waits; the queue stays as stale as it already was.
	PolicyDropNewest Policy = "drop-newest"

	// PolicyDropOldest discards the message that has waited longest to make room
	// for the arrival. The producer never waits, and the backlog stays fresh at
	// the cost of abandoning work that was already queued.
	PolicyDropOldest Policy = "drop-oldest"
)

// Valid reports whether p is one of the three policies.
func (p Policy) Valid() bool {
	switch p {
	case PolicyBlock, PolicyDropNewest, PolicyDropOldest:
		return true
	}
	return false
}

// Policies is every policy in the order the page offers them.
func Policies() []Policy { return []Policy{PolicyBlock, PolicyDropNewest, PolicyDropOldest} }

// Config is one session's requested simulation. Values arrive from a query
// string, so nothing here is trusted: Normalize is the only way to build a
// Config the Lab will accept.
type Config struct {
	// Workers is the pool size — the number of goroutines that each take one
	// message and hold it for ServiceTime.
	Workers int

	// ArrivalRate is the producer's rate, in messages per second.
	ArrivalRate int

	// ServiceTime is how long a worker holds a message. Workers SLEEP for it
	// rather than spinning, which is why a full house of thirty-two of them costs
	// almost no CPU.
	ServiceTime time.Duration

	// QueueCapacity is how many messages may wait between the producer and the
	// pool. It is the knob that decides how much overload the system absorbs
	// before the policy has anything to do.
	QueueCapacity int

	// Policy is the overflow rule.
	Policy Policy

	// Lifetime is how long the session runs before the server closes it.
	Lifetime time.Duration
}

// Clamp is one ceiling having been applied. It is carried into the stream rather
// than logged, because a visitor who asked for something they did not get needs
// to be told: a simulation quietly running different numbers from the ones on
// screen is worse than a refusal.
type Clamp struct {
	// Field is the control's name as the page spells it.
	Field string
	// Requested is what arrived, formatted the way the field is displayed.
	Requested string
	// Applied is what the simulation will actually use.
	Applied string
	// Reason is one sentence a reader can act on.
	Reason string
}

// Normalize clamps a requested Config into the range this package will run, and
// reports every change it made.
//
// It is a PURE FUNCTION and it is the only door into the simulation: Lab.New
// calls it on whatever it is given, so a caller cannot construct a Config by
// hand and skip the ceilings. That is the placement the package doc argues for —
// a limit enforced at the HTTP edge is a limit the second entry point forgets.
func Normalize(req Config) (Config, []Clamp) {
	out := req
	var clamps []Clamp

	note := func(field, requested, applied, reason string) {
		clamps = append(clamps, Clamp{Field: field, Requested: requested, Applied: applied, Reason: reason})
	}

	if out.Workers < MinWorkers {
		note("workers", strconv.Itoa(req.Workers), strconv.Itoa(MinWorkers),
			"a pool of fewer than one worker has no service rate, so every policy would look the same")
		out.Workers = MinWorkers
	}
	if out.Workers > MaxWorkers {
		note("workers", strconv.Itoa(req.Workers), strconv.Itoa(MaxWorkers),
			"each worker is a real goroutine held for the service time, so the pool is capped per session")
		out.Workers = MaxWorkers
	}

	if out.ArrivalRate < MinArrivalRate {
		note("arrival rate", strconv.Itoa(req.ArrivalRate)+"/s", strconv.Itoa(MinArrivalRate)+"/s",
			"a producer emitting nothing leaves the queue empty and there is nothing to watch")
		out.ArrivalRate = MinArrivalRate
	}
	if out.ArrivalRate > MaxArrivalRate {
		note("arrival rate", strconv.Itoa(req.ArrivalRate)+"/s", strconv.Itoa(MaxArrivalRate)+"/s",
			"above this the arrival loop costs more than the work it schedules")
		out.ArrivalRate = MaxArrivalRate
	}

	if out.ServiceTime < MinServiceTime {
		note("service time", req.ServiceTime.String(), MinServiceTime.String(),
			"below a millisecond the sleep is shorter than the scheduler's own noise")
		out.ServiceTime = MinServiceTime
	}
	if out.ServiceTime > MaxServiceTime {
		note("service time", req.ServiceTime.String(), MaxServiceTime.String(),
			"a longer hold would put the pool's capacity out of reach of the arrival ceiling")
		out.ServiceTime = MaxServiceTime
	}

	if out.QueueCapacity < MinQueueCapacity {
		note("queue capacity", strconv.Itoa(req.QueueCapacity), strconv.Itoa(MinQueueCapacity),
			"a queue with no room cannot hand a message across, so blocking would stall forever")
		out.QueueCapacity = MinQueueCapacity
	}
	if out.QueueCapacity > MaxQueueCapacity {
		note("queue capacity", strconv.Itoa(req.QueueCapacity), strconv.Itoa(MaxQueueCapacity),
			"a deeper buffer holds more backlog than a session is long enough to drain")
		out.QueueCapacity = MaxQueueCapacity
	}

	if !out.Policy.Valid() {
		note("policy", string(req.Policy), string(PolicyBlock),
			"the overflow policy must be one of the three offered")
		out.Policy = PolicyBlock
	}

	if out.Lifetime < MinLifetime {
		note("lifetime", req.Lifetime.String(), MinLifetime.String(),
			"a shorter session ends before the queue has done anything")
		out.Lifetime = MinLifetime
	}
	if out.Lifetime > MaxLifetime {
		note("lifetime", req.Lifetime.String(), MaxLifetime.String(),
			"the server closes the stream at this point and says so in a final frame")
		out.Lifetime = MaxLifetime
	}

	return out, clamps
}

// Capacity is the pool's theoretical service rate in messages per second — the
// number the arrival rate has to cross before a queue can grow without bound.
// The page shows it beside the arrival rate so the overload point is a stated
// number rather than something a visitor has to infer from a chart.
func (c Config) Capacity() float64 {
	if c.ServiceTime <= 0 {
		return 0
	}
	return float64(c.Workers) * float64(time.Second) / float64(c.ServiceTime)
}
