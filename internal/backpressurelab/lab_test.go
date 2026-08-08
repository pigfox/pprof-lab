package backpressurelab

import (
	"context"
	"runtime"
	"testing"
	"time"
)

// epoch is a fixed start instant. It is a literal rather than time.Now() so a
// failing assertion is reproducible from the source alone.
var epoch = time.Date(2026, time.August, 7, 12, 0, 0, 0, time.UTC)

// runVirtual builds a Lab on a virtual clock, runs it to completion, and returns
// the final snapshot. NOTHING IN THIS PACKAGE'S TESTS SLEEPS: a forty-five second
// session finishes here in microseconds because virtual time only moves when
// every participating goroutine is waiting.
func runVirtual(t *testing.T, req Config) (Snapshot, Config, []Clamp, StopReason) {
	t.Helper()

	clock := NewVirtualClock(epoch)
	lab, err := New(req, clock)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(lab.Close)

	reason := lab.Run(context.Background())
	return lab.Snapshot(), lab.Config(), lab.Clamps(), reason
}

// baseConfig is a deliberately OVERLOADED session: one worker at 10ms is 100
// messages a second of capacity against 300 arriving, so every policy has
// something to do. Table tests vary only the policy from it.
func baseConfig(p Policy) Config {
	return Config{
		Workers:       1,
		ArrivalRate:   300,
		ServiceTime:   10 * time.Millisecond,
		QueueCapacity: 10,
		Policy:        p,
		Lifetime:      5 * time.Second,
	}
}

// THE ACCOUNTING IDENTITY. Every message the producer offered is in exactly one
// of five states, and a policy that lost track of one would show a plausible
// dashboard built on a number that does not add up. Asserted for every policy
// rather than for one, because each policy moves messages between those states
// differently.
func assertAccounting(t *testing.T, s Snapshot) {
	t.Helper()
	got := s.Completed + s.Shed + uint64(s.QueueDepth) + uint64(s.InFlight) + s.Abandoned
	if got != s.Offered {
		t.Errorf("accounting does not close: offered=%d but completed=%d + shed=%d + queued=%d + inflight=%d + abandoned=%d = %d",
			s.Offered, s.Completed, s.Shed, s.QueueDepth, s.InFlight, s.Abandoned, got)
	}
}

func TestPolicies(t *testing.T) {
	for _, tc := range []struct {
		name   string
		policy Policy
		// check is what makes this policy that policy rather than another.
		check func(t *testing.T, s Snapshot)
	}{
		{
			name:   "block sheds nothing and stalls the producer",
			policy: PolicyBlock,
			check: func(t *testing.T, s Snapshot) {
				t.Helper()
				if s.Shed != 0 {
					t.Errorf("Shed = %d, want 0 — blocking is the policy that loses nothing", s.Shed)
				}
				if s.Stalls == 0 {
					t.Error("Stalls = 0 — an overloaded blocking queue must have made the producer wait")
				}
				if s.Stalled <= 0 {
					t.Errorf("Stalled = %v, want a positive total", s.Stalled)
				}
			},
		},
		{
			name:   "drop-newest sheds and never stalls",
			policy: PolicyDropNewest,
			check: func(t *testing.T, s Snapshot) {
				t.Helper()
				if s.Shed == 0 {
					t.Error("Shed = 0 — an overloaded drop-newest queue must refuse arrivals")
				}
				if s.Stalls != 0 || s.Stalled != 0 {
					t.Errorf("Stalls=%d Stalled=%v, want zero — a dropping policy never makes the producer wait", s.Stalls, s.Stalled)
				}
			},
		},
		{
			name:   "drop-oldest sheds and never stalls",
			policy: PolicyDropOldest,
			check: func(t *testing.T, s Snapshot) {
				t.Helper()
				if s.Shed == 0 {
					t.Error("Shed = 0 — an overloaded drop-oldest queue must evict its head")
				}
				if s.Stalls != 0 || s.Stalled != 0 {
					t.Errorf("Stalls=%d Stalled=%v, want zero — a dropping policy never makes the producer wait", s.Stalls, s.Stalled)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, cfg, clamps, reason := runVirtual(t, baseConfig(tc.policy))

			if len(clamps) != 0 {
				t.Errorf("clamps = %v, want none — the base config is inside every ceiling", clamps)
			}
			if cfg.Policy != tc.policy {
				t.Errorf("Config().Policy = %q, want %q", cfg.Policy, tc.policy)
			}
			if reason != StopLifetime {
				t.Errorf("reason = %q, want %q — the session ran to its own lifetime", reason, StopLifetime)
			}
			if s.Offered == 0 {
				t.Fatal("nothing was offered — the simulation did not run")
			}
			if s.Completed == 0 {
				t.Fatal("nothing completed — the pool never serviced a message")
			}
			assertAccounting(t, s)
			tc.check(t, s)
		})
	}
}

// THE CENTRAL CONTRAST, and the one assertion the whole page is built around.
// Under Block the producer is throttled by the pool it feeds, so it offers far
// fewer messages than the arrival rate asked for; under DropNewest it offers
// every one of them and throws the excess away. Same load, same lifetime, same
// queue: the difference is entirely the policy.
func TestBlockStallsTheProducerAndDropNewestDoesNot(t *testing.T) {
	blocked, cfg, _, _ := runVirtual(t, baseConfig(PolicyBlock))
	dropped, _, _, _ := runVirtual(t, baseConfig(PolicyDropNewest))

	if blocked.Stalled <= 0 {
		t.Errorf("block: Stalled = %v, want positive", blocked.Stalled)
	}
	if dropped.Stalled != 0 {
		t.Errorf("drop-newest: Stalled = %v, want 0", dropped.Stalled)
	}

	// The requested schedule, as a count: what the producer WOULD have emitted
	// had nothing ever pushed back.
	requested := uint64(float64(cfg.ArrivalRate) * cfg.Lifetime.Seconds())

	if dropped.Offered < requested-uint64(cfg.ArrivalRate) {
		t.Errorf("drop-newest offered %d of a requested %d — a dropping producer is not supposed to be throttled",
			dropped.Offered, requested)
	}
	if blocked.Offered >= dropped.Offered {
		t.Errorf("block offered %d and drop-newest offered %d — backpressure must slow the producer down",
			blocked.Offered, dropped.Offered)
	}

	// And the point of paying that cost: blocking loses nothing.
	if blocked.Shed != 0 {
		t.Errorf("block: Shed = %d, want 0", blocked.Shed)
	}
	if dropped.Shed == 0 {
		t.Error("drop-newest: Shed = 0, want the excess to have been thrown away")
	}
}

// LATENCY RISES WHEN ARRIVALS CROSS CAPACITY, which is the other half of what
// the page is for: below capacity a queue is a formality, and above it the wait
// is the whole experience. Measured under drop-oldest so the producer is never
// throttled and the arrival rate really is the one requested.
func TestTailLatencyRisesAsArrivalsCrossCapacity(t *testing.T) {
	// Two workers at 10ms is 200 messages a second of capacity.
	base := Config{
		Workers:       2,
		ServiceTime:   10 * time.Millisecond,
		QueueCapacity: 500,
		Policy:        PolicyDropOldest,
		Lifetime:      5 * time.Second,
	}
	if got := base.Capacity(); got != 200 {
		t.Fatalf("Capacity() = %v, want 200 — the premise of this test", got)
	}

	under := base
	under.ArrivalRate = 100
	over := base
	over.ArrivalRate = 400

	su, _, _, _ := runVirtual(t, under)
	so, _, _, _ := runVirtual(t, over)

	if su.Completed == 0 || so.Completed == 0 {
		t.Fatalf("nothing completed: under=%d over=%d", su.Completed, so.Completed)
	}
	if su.P99 > 3*base.ServiceTime {
		t.Errorf("under capacity: P99 = %v, want no more than a few service times (%v) — an underloaded queue does not queue",
			su.P99, 3*base.ServiceTime)
	}
	if so.P99 <= su.P99 {
		t.Errorf("P99 under capacity = %v and over capacity = %v — crossing capacity must raise the tail",
			su.P99, so.P99)
	}
	if so.P50 > so.P95 || so.P95 > so.P99 {
		t.Errorf("percentiles are not ordered: P50=%v P95=%v P99=%v", so.P50, so.P95, so.P99)
	}
	// DELIBERATELY NOT `Max >= P99`. A reported percentile is the UPPER BOUND of
	// the bucket the quantile falls in, so it can sit above the largest sample
	// ever observed — a run whose true p99 is 1.2575s reports 1.3s, which is the
	// ladder's next rung and not a defect. Asserting the other way round would be
	// asserting an exactness the histogram does not claim.
	if so.Max <= 0 {
		t.Errorf("Max = %v, want a positive observed maximum", so.Max)
	}
}

// EVERY CEILING, ONE CASE EACH, in both directions where there are two. A clamp
// that stopped firing would let a visitor spawn work the ceilings exist to
// bound, and a clamp that fired without being REPORTED would run a simulation
// other than the one on screen.
func TestClampsPerCeiling(t *testing.T) {
	for _, tc := range []struct {
		name  string
		req   Config
		field string
		want  func(c Config) bool
	}{
		{"workers below floor", Config{Workers: 0}, "workers", func(c Config) bool { return c.Workers == MinWorkers }},
		{"workers above ceiling", Config{Workers: MaxWorkers + 1}, "workers", func(c Config) bool { return c.Workers == MaxWorkers }},
		{"arrival rate below floor", Config{ArrivalRate: 0}, "arrival rate", func(c Config) bool { return c.ArrivalRate == MinArrivalRate }},
		{"arrival rate above ceiling", Config{ArrivalRate: MaxArrivalRate + 1}, "arrival rate", func(c Config) bool { return c.ArrivalRate == MaxArrivalRate }},
		{"service time below floor", Config{ServiceTime: time.Microsecond}, "service time", func(c Config) bool { return c.ServiceTime == MinServiceTime }},
		{"service time above ceiling", Config{ServiceTime: time.Second}, "service time", func(c Config) bool { return c.ServiceTime == MaxServiceTime }},
		{"queue capacity below floor", Config{QueueCapacity: 0}, "queue capacity", func(c Config) bool { return c.QueueCapacity == MinQueueCapacity }},
		{"queue capacity above ceiling", Config{QueueCapacity: MaxQueueCapacity + 1}, "queue capacity", func(c Config) bool { return c.QueueCapacity == MaxQueueCapacity }},
		{"lifetime below floor", Config{Lifetime: time.Millisecond}, "lifetime", func(c Config) bool { return c.Lifetime == MinLifetime }},
		{"lifetime above ceiling", Config{Lifetime: MaxLifetime + time.Second}, "lifetime", func(c Config) bool { return c.Lifetime == MaxLifetime }},
		{"unknown policy", Config{Policy: "discard-everything"}, "policy", func(c Config) bool { return c.Policy == PolicyBlock }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, clamps := Normalize(tc.req)
			if !tc.want(got) {
				t.Errorf("Normalize(%+v) did not clamp to the expected value: got %+v", tc.req, got)
			}
			var named *Clamp
			for i := range clamps {
				if clamps[i].Field == tc.field {
					named = &clamps[i]
					break
				}
			}
			if named == nil {
				t.Fatalf("no clamp reported for %q; got %+v", tc.field, clamps)
			}
			if named.Applied == "" || named.Reason == "" {
				t.Errorf("clamp %+v must name what was applied and why — a silent clamp runs a different simulation from the one on screen", *named)
			}
		})
	}
}

// A CONFIG INSIDE EVERY CEILING REPORTS NOTHING. Without this the clamp guard
// above would pass just as well against a Normalize that clamped everything.
func TestNormalizeLeavesALegalConfigAlone(t *testing.T) {
	req := baseConfig(PolicyBlock)
	got, clamps := Normalize(req)
	if len(clamps) != 0 {
		t.Errorf("clamps = %+v, want none", clamps)
	}
	if got != req {
		t.Errorf("Normalize changed a legal config: %+v -> %+v", req, got)
	}
}

// CONTEXT CANCELLATION TEARS DOWN EVERY GOROUTINE. Run joins the whole pool
// before it returns, so a leak here is a goroutine that outlived the session
// that owns it — which on a page anyone can open is an unbounded one.
func TestContextCancelLeavesNoGoroutines(t *testing.T) {
	before := stableGoroutines()

	for range 3 {
		clock := NewVirtualClock(epoch)
		cfg := baseConfig(PolicyBlock)
		cfg.Workers = MaxWorkers
		cfg.Lifetime = MaxLifetime

		lab, err := New(cfg, clock)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())

		// THE WATCHER IS JOINED, and that is not tidiness — it is what stops this
		// test from reporting ITSELF as the leak. It first shipped unjoined, and
		// under -shuffle with the race detector attached it duly failed with
		// "2 before, 3 after": the straggler was this goroutine, still between its
		// cancel() and its return when the count was taken. A leak guard whose own
		// scaffolding can be the leak proves nothing in either direction.
		//
		// The spin is BOUNDED so the join below cannot deadlock if the simulation
		// never reaches the threshold; cancel() then still runs and the run still
		// unwinds, which is the state the assertion is about anyway.
		watcher := make(chan struct{})
		go func() {
			defer close(watcher)
			// Let the simulation reach a steady state — every worker holding a
			// message, the producer stalled — before pulling the context out from
			// under it, so the teardown is exercised from the interesting state
			// rather than from an idle one.
			for i := 0; i < 1_000_000 && lab.Snapshot().Completed < 50; i++ {
				runtime.Gosched()
			}
			cancel()
		}()

		reason := lab.Run(ctx)
		<-watcher
		lab.Close()
		cancel()

		if reason != StopCanceled {
			t.Errorf("reason = %q, want %q", reason, StopCanceled)
		}
		assertAccounting(t, lab.Snapshot())
	}

	if after := settledGoroutines(before); after > before {
		t.Errorf("goroutines: %d before, %d after — the simulation left work running past its own session", before, after)
	}
}

// stableGoroutines reads runtime.NumGoroutine once the count has stopped moving,
// so a test runner's own background goroutines settling do not read as a leak.
func stableGoroutines() int {
	last := runtime.NumGoroutine()
	stable := 0
	for i := 0; i < 1000 && stable < 20; i++ {
		runtime.Gosched()
		n := runtime.NumGoroutine()
		if n == last {
			stable++
			continue
		}
		last, stable = n, 0
	}
	return last
}

// settledGoroutines yields until the count is back at or below want, and returns
// what it last read.
//
// RETURN-TO-BASELINE, NOT A SINGLE SAMPLE, and the distinction is the whole
// point: a leaked goroutine never goes away, so a bounded wait separates one
// from a goroutine that simply had not been scheduled to exit yet. It gives up
// and reports the real number rather than looping forever, so a genuine leak
// still fails — with the count that proves it.
//
// It yields rather than sleeps. Nothing in this package's tests sleeps, and that
// claim is worth keeping true.
func settledGoroutines(want int) int {
	n := runtime.NumGoroutine()
	for i := 0; i < 200_000 && n > want; i++ {
		runtime.Gosched()
		n = runtime.NumGoroutine()
	}
	return n
}

// THE LIFETIME CEILING IS THE SERVER'S, and it closes the session with a reason
// a reader can act on rather than by dropping the connection.
func TestLifetimeEndsTheSessionWithAStatedReason(t *testing.T) {
	_, _, _, reason := runVirtual(t, baseConfig(PolicyDropNewest))
	if reason != StopLifetime {
		t.Fatalf("reason = %q, want %q", reason, StopLifetime)
	}
	if got := reason.Message(); got == "" {
		t.Error("StopLifetime has no message — a stream that just stops reads as a network failure")
	}
	if StopCanceled.Message() == "" {
		t.Error("StopCanceled has no message")
	}
	if StopCanceled.Message() == StopLifetime.Message() {
		t.Error("the two stop reasons read identically, so the frame cannot tell them apart")
	}
}

// AN UNDERLOADED SESSION IS THE OTHER HALF OF THE DEMO: nothing sheds, the
// producer never stalls, and the queue stays near empty. Without this the policy
// table would pass against a simulation that overflowed unconditionally.
func TestUnderloadedSessionShedsNothingUnderAnyPolicy(t *testing.T) {
	for _, p := range Policies() {
		t.Run(string(p), func(t *testing.T) {
			cfg := Config{
				Workers:       4,
				ArrivalRate:   50,
				ServiceTime:   10 * time.Millisecond,
				QueueCapacity: 100,
				Policy:        p,
				Lifetime:      3 * time.Second,
			}
			s, _, _, _ := runVirtual(t, cfg)
			assertAccounting(t, s)
			if s.Shed != 0 {
				t.Errorf("Shed = %d, want 0 — 50/s against 400/s of capacity never fills a 100-deep queue", s.Shed)
			}
			if s.Stalls != 0 {
				t.Errorf("Stalls = %d, want 0", s.Stalls)
			}
			if s.CompletionRate < float64(cfg.ArrivalRate)*0.8 {
				t.Errorf("CompletionRate = %.1f/s against %d/s offered — an underloaded pool must keep up",
					s.CompletionRate, cfg.ArrivalRate)
			}
			if s.OfferedRate < float64(cfg.ArrivalRate)*0.8 {
				t.Errorf("OfferedRate = %.1f/s, want about %d/s", s.OfferedRate, cfg.ArrivalRate)
			}
		})
	}
}

// THE BATCHING PATH. Above one message a millisecond the producer stops sleeping
// per message and emits the batch that came due, each message still stamped with
// its own arrival instant. This drives that branch and asserts the rate it
// actually achieved is the rate that was asked for.
func TestHighArrivalRateBatchesWithoutLosingTheRate(t *testing.T) {
	cfg := Config{
		Workers:       MaxWorkers,
		ArrivalRate:   MaxArrivalRate,
		ServiceTime:   MinServiceTime,
		QueueCapacity: MaxQueueCapacity,
		Policy:        PolicyDropNewest,
		Lifetime:      2 * time.Second,
	}
	s, _, clamps, _ := runVirtual(t, cfg)
	if len(clamps) != 0 {
		t.Errorf("clamps = %+v, want none — every value is exactly at its ceiling", clamps)
	}
	assertAccounting(t, s)

	want := float64(cfg.ArrivalRate)
	if s.OfferedRate < want*0.9 || s.OfferedRate > want*1.1 {
		t.Errorf("OfferedRate = %.1f/s, want within 10%% of %.0f/s", s.OfferedRate, want)
	}
}

// A SESSION WITH NOTHING COMPLETED REPORTS NO PERCENTILE, rather than reporting
// zero as if it were a measurement. The queue here is one deep and the single
// worker's service time outlasts the whole session.
func TestPercentilesAreAbsentBeforeAnythingCompletes(t *testing.T) {
	cfg := Config{
		Workers:       1,
		ArrivalRate:   MinArrivalRate,
		ServiceTime:   MaxServiceTime,
		QueueCapacity: 1,
		Policy:        PolicyDropNewest,
		Lifetime:      MinLifetime,
	}
	clock := NewVirtualClock(epoch)
	lab, err := New(cfg, clock)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer lab.Close()

	s := lab.Snapshot()
	if s.P50 != 0 || s.P95 != 0 || s.P99 != 0 {
		t.Errorf("percentiles before the run = %v/%v/%v, want zero", s.P50, s.P95, s.P99)
	}
	if s.Elapsed != 0 {
		t.Errorf("Elapsed = %v before Run, want 0", s.Elapsed)
	}
	if s.OfferedRate != 0 || s.CompletionRate != 0 {
		t.Errorf("rates before the run = %.2f/%.2f, want zero", s.OfferedRate, s.CompletionRate)
	}
}

// Capacity is what the page shows beside the arrival rate so the overload point
// is a stated number rather than one a visitor has to infer.
func TestCapacity(t *testing.T) {
	if got := (Config{Workers: 8, ServiceTime: 50 * time.Millisecond}).Capacity(); got != 160 {
		t.Errorf("Capacity() = %v, want 160", got)
	}
	if got := (Config{Workers: 4, ServiceTime: 0}).Capacity(); got != 0 {
		t.Errorf("Capacity() with no service time = %v, want 0 — there is no rate to state", got)
	}
}

// A MESSAGE THE SHUTDOWN CAUGHT MID-STALL IS ACCOUNTED FOR, not forgotten. Under
// the blocking policy the producer can be waiting for a slot at the instant the
// session ends; that message will never be serviced and was never shed, so
// without an abandoned count the final frame would show an offered total that
// did not add up — a dashboard whose own arithmetic is wrong is worse than one
// that says nothing.
func TestCancelMidStallAccountsForTheHeldMessage(t *testing.T) {
	cfg := Config{
		Workers:       1,
		ArrivalRate:   2000,
		ServiceTime:   MaxServiceTime,
		QueueCapacity: 1,
		Policy:        PolicyBlock,
		Lifetime:      MaxLifetime,
	}
	lab, err := New(cfg, NewVirtualClock(epoch))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer lab.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// Wait until the producer is demonstrably stalled — one worker at 50ms
		// against 2000 arrivals a second fills a one-deep queue at once — so the
		// cancellation lands on the state this test is about.
		for lab.Snapshot().Stalls < 5 {
			runtime.Gosched()
		}
		cancel()
	}()

	if reason := lab.Run(ctx); reason != StopCanceled {
		t.Fatalf("reason = %q, want %q", reason, StopCanceled)
	}
	s := lab.Snapshot()
	assertAccounting(t, s)
	if s.Abandoned == 0 {
		t.Error("Abandoned = 0 — the message the producer was holding when the session ended went unaccounted for")
	}
	if s.Shed != 0 {
		t.Errorf("Shed = %d under the blocking policy, want 0", s.Shed)
	}
	cancel()
}

// HALTING TWICE IS A NO-OP. Run's finisher is guarded by a sync.Once, but halt
// is also what a second stop path would call, and a second halt that broadcast
// again would hand the clock a blocked-count correction for waiters that had
// already been released.
func TestHaltIsIdempotent(t *testing.T) {
	lab, err := New(baseConfig(PolicyBlock), NewVirtualClock(epoch))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer lab.Close()

	lab.halt()
	lab.halt()

	if _, ok := lab.take(); ok {
		t.Error("take returned a message from a halted session")
	}
	if lab.offer(epoch) {
		t.Error("offer accepted a message into a halted session")
	}
}

func TestPolicyValidAndPolicies(t *testing.T) {
	for _, p := range Policies() {
		if !p.Valid() {
			t.Errorf("Policies() offers %q, which Valid() rejects", p)
		}
	}
	if Policy("").Valid() || Policy("drop").Valid() {
		t.Error("Valid() accepted a policy that is not one of the three")
	}
	if len(Policies()) != 3 {
		t.Errorf("Policies() has %d entries, want the three the demo is about", len(Policies()))
	}
}
