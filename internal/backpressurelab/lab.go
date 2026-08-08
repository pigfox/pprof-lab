// Package backpressurelab is the simulation behind /demos/backpressure-lab: a
// bounded producer/consumer queue you can push past its own capacity and watch
// decide what to do about it.
//
// WHAT THE DEMO IS ARGUING. Every queue between two components has a capacity,
// and the interesting question is never "how big" but "what happens when it is
// full". There are only three answers. Make the producer wait, which is
// backpressure and moves the cost onto whoever is producing. Refuse the arrival,
// which keeps a stale backlog. Or discard the oldest waiting item, which keeps
// the backlog fresh and abandons work already accepted. The three are visibly
// different under the same load, and that difference is the demo.
//
// THIS PACKAGE IS PURE GO. It has no HTTP surface, no template and no browser
// dependency: the transport lives in internal/app, and the page lives in a
// template. So the simulation is testable on the host, at full speed, with no
// server and no network.
//
// WORKERS SLEEP, THEY DO NOT SPIN. A worker holding a message for its service
// time is parked on a timer, not looping on a clock read. That is a safety
// property rather than a style preference: the ceilings here permit thirty-two
// live workers across a full house of sessions, and thirty-two spinning
// goroutines would peg every core on the box for as long as anyone kept the page
// open. Nothing in this package busy-waits.
//
// TIME IS INJECTED, and that is what makes the tests deterministic AND fast. A
// live session runs on NewRealClock and paces itself against the wall so a
// visitor sees the queue fill in real time; the same code under VirtualClock
// runs a ninety-second session in microseconds and produces the same numbers,
// because virtual time only moves when every participating goroutine is waiting.
// No test in this package sleeps.
//
// THE CEILINGS ARE ENFORCED HERE, NOT AT THE EDGE. See constants.go: Normalize
// is the only door into a Config, and the global worker budget is committed by
// this package before a single goroutine starts. A limit the transport owns is a
// limit the second transport does not have.
package backpressurelab

import (
	"context"
	"strconv"
	"sync"
	"time"
)

// StopReason says why a session ended. It reaches the visitor in the stream's
// final frame — a stream that just stops looks like a network failure, and a
// visitor who cannot tell the two apart will assume the demo broke.
type StopReason string

const (
	// StopLifetime is the server closing the session at its own ceiling.
	StopLifetime StopReason = "lifetime"
	// StopCanceled is the client going away, or the process shutting down.
	StopCanceled StopReason = "canceled"
)

// Message is what the reason means, in a sentence the page can render as-is.
func (r StopReason) Message() string {
	if r == StopLifetime {
		return "The server closed this session at its " + MaxLifetime.String() +
			" ceiling. Start another one to keep going."
	}
	return "The session ended because the connection did."
}

// message is one unit of work. It carries only the instant it arrived, because
// latency is the only thing measured about it.
type message struct {
	enqueued time.Time
}

// Snapshot is the simulation's state at one instant. It is a value, copied out
// under the lock, so a caller can serialize it without holding anything.
type Snapshot struct {
	Elapsed time.Duration

	// Offered is every message the producer emitted. Under the blocking policy
	// it grows more slowly than the requested arrival rate, and THAT GAP IS THE
	// BACKPRESSURE — the queue reaching back and slowing its own source. The two
	// drop policies never stall, so for them this tracks the requested rate.
	Offered uint64
	// Completed is messages a worker finished.
	Completed uint64
	// Shed is messages lost to the overflow policy: the refused arrival under
	// drop-newest, the evicted head under drop-oldest. Under the blocking policy
	// it is structurally zero — blocking is the policy that loses nothing.
	Shed uint64
	// Abandoned is messages the shutdown caught in flight or mid-stall. It exists
	// so the accounting closes: Offered always equals Completed + Shed +
	// QueueDepth + InFlight + Abandoned.
	Abandoned uint64

	QueueDepth    int
	InFlight      int
	QueueCapacity int
	Workers       int

	// Stalls and Stalled are the producer's experience of backpressure: how many
	// times it had to wait for a slot, and for how long in total. Both are
	// structurally zero for the two drop policies, which is exactly the contrast
	// the page is built around.
	Stalls  uint64
	Stalled time.Duration

	// OfferedRate and CompletionRate are measured over the session so far, in
	// messages per second — not the requested figures.
	OfferedRate    float64
	CompletionRate float64

	// The latency percentiles, enqueue to completion. They come from a fixed
	// bucket ladder, so each is the upper bound of the bucket the quantile falls
	// in and never understates. Zero means nothing has completed yet.
	P50 time.Duration
	P95 time.Duration
	P99 time.Duration
	Max time.Duration
}

// Lab is one session's simulation.
type Lab struct {
	cfg     Config
	clamps  []Clamp
	clock   Clock
	release func()

	mu   sync.Mutex
	cond *sync.Cond

	queue    []message
	inFlight int
	// waiting is how many goroutines are parked on cond. The waker uses it to
	// hand the clock its blocked-count correction BEFORE it signals; see park.
	waiting int

	offered   uint64
	completed uint64
	shed      uint64
	abandoned uint64
	stalls    uint64
	stalled   time.Duration

	hist    *histogram
	started time.Time
	stopped bool

	closeOnce sync.Once
}

// New normalizes the requested config, commits the session's share of the global
// worker budget, and returns a Lab ready to Run.
//
// The caller MUST Close the Lab, whether or not it ever runs — the worker budget
// is committed here, so a Lab that is created and dropped would leak capacity
// that no later session could reclaim.
func New(req Config, clock Clock) (*Lab, error) {
	cfg, clamps := Normalize(req)

	granted, release, err := globalWorkerBudget.reserve(cfg.Workers)
	if err != nil {
		return nil, err
	}
	if granted < cfg.Workers {
		clamps = append(clamps, Clamp{
			Field:     "workers",
			Requested: strconv.Itoa(cfg.Workers),
			Applied:   strconv.Itoa(granted),
			Reason: "another session holds part of the " + strconv.Itoa(MaxGlobalWorkers) +
				"-worker budget this server runs in total",
		})
		cfg.Workers = granted
	}

	l := &Lab{
		cfg:     cfg,
		clamps:  clamps,
		clock:   clock,
		release: release,
		hist:    newHistogram(),
		started: clock.Now(),
	}
	l.cond = sync.NewCond(&l.mu)
	return l, nil
}

// Config is the simulation that will actually run — the requested one after
// every ceiling has been applied.
func (l *Lab) Config() Config { return l.cfg }

// Clamps is every ceiling that changed the request, in the order they were
// applied. Empty means the visitor got exactly what they asked for.
func (l *Lab) Clamps() []Clamp { return l.clamps }

// Close returns this session's workers to the global budget. It is idempotent.
func (l *Lab) Close() {
	l.closeOnce.Do(func() {
		if l.release != nil {
			l.release()
		}
	})
}

// Run drives the simulation until ctx is done or the lifetime ceiling is
// reached, and returns only after EVERY goroutine it started has exited. That
// join is what makes the leak test in this package meaningful: a caller that has
// seen Run return knows there is nothing left running.
func (l *Lab) Run(ctx context.Context) StopReason {
	l.mu.Lock()
	l.started = l.clock.Now()
	l.mu.Unlock()

	var (
		wg     sync.WaitGroup
		once   sync.Once
		reason StopReason
	)
	stop := make(chan struct{})
	finish := func(r StopReason) {
		once.Do(func() {
			reason = r
			close(stop)
			l.clock.Interrupt()
			l.halt()
		})
	}

	// Join every participant HERE, in this order, before any goroutine starts.
	// VirtualClock breaks deadline ties on join order, so doing it from the one
	// goroutine that spawns them is what keeps a tie from depending on the
	// scheduler.
	life := l.clock.Join("lifetime")
	prod := l.clock.Join("producer")
	pool := make([]Participant, l.cfg.Workers)
	for i := range pool {
		pool[i] = l.clock.Join("worker-" + strconv.Itoa(i))
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer life.Leave()
		if life.Sleep(l.cfg.Lifetime) {
			finish(StopLifetime)
		}
	}()

	// The cancellation watcher is NOT a clock participant: it never sleeps on
	// simulated time, so counting it would leave the virtual clock permanently
	// one waiter short of quiescent and time would never advance.
	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-ctx.Done():
			finish(StopCanceled)
		case <-stop:
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer prod.Leave()
		l.produce(prod)
	}()

	for i := range pool {
		p := pool[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer p.Leave()
			l.work(p)
		}()
	}

	wg.Wait()
	return reason
}

// Snapshot copies the current state out under the lock.
func (l *Lab) Snapshot() Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()

	elapsed := l.clock.Now().Sub(l.started)
	secs := elapsed.Seconds()

	s := Snapshot{
		Elapsed:       elapsed,
		Offered:       l.offered,
		Completed:     l.completed,
		Shed:          l.shed,
		Abandoned:     l.abandoned,
		QueueDepth:    len(l.queue),
		InFlight:      l.inFlight,
		QueueCapacity: l.cfg.QueueCapacity,
		Workers:       l.cfg.Workers,
		Stalls:        l.stalls,
		Stalled:       l.stalled,
		P50:           l.hist.quantile(quantileP50),
		P95:           l.hist.quantile(quantileP95),
		P99:           l.hist.quantile(quantileP99),
		Max:           l.hist.max,
	}
	if secs > 0 {
		s.OfferedRate = float64(l.offered) / secs
		s.CompletionRate = float64(l.completed) / secs
	}
	return s
}

// --- the goroutines ---------------------------------------------------------

// produce emits messages at the configured rate.
//
// IT BATCHES ABOVE ONE MESSAGE A MILLISECOND, and each message in a batch still
// carries its own arrival instant spread back across the tick, so latency is
// measured from when the message was due rather than from when the tick fired.
// Without the batch the arrival ceiling would mean five thousand timer wakeups a
// second per session — more scheduler traffic than the work being scheduled.
func (l *Lab) produce(p Participant) {
	// No zero guard on the interval, deliberately: MaxArrivalRate is five
	// thousand a second, which is two hundred microseconds apart, and Normalize
	// is the only door in. A defensive branch here would be a statement no test
	// could reach honestly.
	interval := time.Duration(float64(time.Second) / float64(l.cfg.ArrivalRate))
	tick := interval
	if tick < producerMinTick {
		tick = producerMinTick
	}

	var credit float64
	for {
		if !p.Sleep(tick) {
			return
		}
		credit += float64(tick) / float64(interval)
		due := int(credit)
		credit -= float64(due)

		now := l.clock.Now()
		for k := range due {
			at := now.Add(-time.Duration(float64(due-1-k) * float64(interval)))
			if !l.offer(at) {
				return
			}
		}
	}
}

// work is one worker: take a message, hold it for the service time, complete it.
// The hold is a SLEEP — see the package doc for why that is a safety property
// and not a style choice.
func (l *Lab) work(p Participant) {
	for {
		m, ok := l.take()
		if !ok {
			return
		}
		if !p.Sleep(l.cfg.ServiceTime) {
			l.abandonInFlight()
			return
		}
		l.complete(m)
	}
}

// --- the queue --------------------------------------------------------------

// offer presents one message to the queue and applies the overflow policy. It
// reports false when the session has ended and the producer should unwind.
func (l *Lab) offer(at time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.stopped {
		return false
	}
	l.offered++

	if len(l.queue) < l.cfg.QueueCapacity {
		l.queue = append(l.queue, message{enqueued: at})
		l.wake()
		return true
	}

	switch l.cfg.Policy {
	case PolicyDropNewest:
		// The arrival never enters the queue. The backlog is untouched, and so
		// keeps whatever staleness it already had.
		l.shed++
		return true

	case PolicyDropOldest:
		// The head — the message that has waited longest — is abandoned to make
		// room. Depth is unchanged, which is why this shows up in the shed count
		// and nowhere else on the queue chart.
		l.queue = l.queue[1:]
		l.shed++
		l.queue = append(l.queue, message{enqueued: at})
		l.wake()
		return true

	default:
		// PolicyBlock. The producer waits. NOTHING IS SHED HERE and nothing can
		// be: that is what distinguishes this policy, and the cost it charges
		// instead is the stall recorded below.
		start := l.clock.Now()
		for len(l.queue) >= l.cfg.QueueCapacity && !l.stopped {
			l.park()
		}
		if l.stopped {
			// The message was offered and will never be serviced. Counting it
			// keeps the accounting identity closed at the final frame.
			l.abandoned++
			return false
		}
		l.queue = append(l.queue, message{enqueued: at})
		l.stalls++
		l.stalled += l.clock.Now().Sub(start)
		l.wake()
		return true
	}
}

// take removes the head of the queue, blocking while the queue is empty. It
// reports false only when the session has ended.
func (l *Lab) take() (message, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	for len(l.queue) == 0 && !l.stopped {
		l.park()
	}
	if l.stopped {
		return message{}, false
	}

	m := l.queue[0]
	l.queue = l.queue[1:]
	l.inFlight++
	// A producer stalled on a full queue can now proceed.
	l.wake()
	return m, true
}

// complete records a finished message and its end-to-end latency.
func (l *Lab) complete(m message) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inFlight--
	l.completed++
	l.hist.observe(l.clock.Now().Sub(m.enqueued))
}

// abandonInFlight accounts for a message a worker was still holding when the
// session ended.
func (l *Lab) abandonInFlight() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inFlight--
	l.abandoned++
}

// halt ends the session and releases everyone parked on the queue.
func (l *Lab) halt() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return
	}
	l.stopped = true
	l.wake()
}

// park waits on the queue condition. The caller must hold l.mu.
//
// THE BLOCKED COUNT IS NOT DECREMENTED HERE, and that asymmetry is what keeps
// virtual time honest. If a waiter decremented it after waking, there would be a
// window — between the signal and the waiter re-taking the lock — in which every
// participant still looks blocked to the clock, and the clock would advance
// through an instant at which a goroutine was in fact runnable. So the WAKER
// corrects the count before it signals, while it still holds the lock, and the
// window does not exist. See wake.
func (l *Lab) park() {
	l.waiting++
	l.clock.Blocked(1)
	l.cond.Wait()
}

// wake releases everyone parked on the queue. The caller must hold l.mu.
func (l *Lab) wake() {
	if l.waiting == 0 {
		return
	}
	l.clock.Blocked(-l.waiting)
	l.waiting = 0
	l.cond.Broadcast()
}
