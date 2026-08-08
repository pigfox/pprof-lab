package backpressurelab

import (
	"testing"
	"time"
)

// THE REAL CLOCK IS THE ONE PRODUCTION RUNS ON, so it is exercised here rather
// than left to the live server. The durations below are the shortest a timer can
// meaningfully carry; nothing in this file waits long enough to slow the gate.
func TestRealClockSleepsAndInterrupts(t *testing.T) {
	c := NewRealClock()
	p := c.Join("test")
	defer p.Leave()

	before := c.Now()
	if !p.Sleep(time.Millisecond) {
		t.Fatal("Sleep reported an interruption on a clock that was never interrupted")
	}
	if !c.Now().After(before) {
		t.Error("the real clock did not advance across a sleep")
	}

	// Blocked is a no-op on wall time: it exists for the virtual clock, and
	// calling it must not change anything here.
	c.Blocked(1)
	c.Blocked(-1)

	// A non-positive sleep still reports whether the run is alive, so a caller
	// cannot use one to skip past a shutdown.
	if !p.Sleep(0) {
		t.Error("Sleep(0) reported an interruption before Interrupt was called")
	}

	c.Interrupt()
	// Idempotent: a session that unwinds twice must not panic on a closed channel.
	c.Interrupt()

	if p.Sleep(time.Hour) {
		t.Error("Sleep returned true after Interrupt — an interrupted run must unwind, not wait an hour")
	}
	if p.Sleep(0) {
		t.Error("Sleep(0) returned true after Interrupt")
	}

	// Leave is idempotent for the same reason: it is called from a defer beside
	// an explicit call in places.
	p.Leave()
}

// THE VIRTUAL CLOCK'S OWN EDGES, driven directly rather than through a Lab. Each
// case is a state the simulation can reach but only rarely, and a clock that got
// one of them wrong would hang a session rather than fail it.
func TestVirtualClockEdges(t *testing.T) {
	t.Run("a non-positive sleep returns immediately", func(t *testing.T) {
		c := NewVirtualClock(epoch)
		p := c.Join("solo")
		if !p.Sleep(0) {
			t.Error("Sleep(0) reported an interruption")
		}
		if !c.Now().Equal(epoch) {
			t.Errorf("Now() = %v after a zero sleep, want the start instant %v", c.Now(), epoch)
		}
		p.Leave()
	})

	t.Run("a sleep after Interrupt returns false without waiting", func(t *testing.T) {
		c := NewVirtualClock(epoch)
		p := c.Join("solo")
		c.Interrupt()
		c.Interrupt()
		if p.Sleep(time.Hour) {
			t.Error("Sleep returned true on an interrupted clock")
		}
		p.Leave()
	})

	t.Run("Leave is idempotent", func(t *testing.T) {
		c := NewVirtualClock(epoch)
		p := c.Join("solo")
		p.Leave()
		p.Leave()
		// A second Leave that decremented again would make the live count
		// negative, and the clock would then advance while a participant was
		// still running.
		if got := c.liveForTest(); got != 0 {
			t.Errorf("live = %d after two Leaves on one participant, want 0", got)
		}
	})

	t.Run("everyone blocked with nobody sleeping does not advance time", func(t *testing.T) {
		c := NewVirtualClock(epoch)
		p := c.Join("solo")
		defer p.Leave()

		// This is the simulation's deadlock state: every participant is waiting
		// on something other than time. There is no deadline to jump to, and
		// inventing one would run the clock away from a stopped simulation.
		c.Blocked(1)
		if !c.Now().Equal(epoch) {
			t.Errorf("Now() = %v, want the start instant %v — nothing was sleeping, so there was nothing to advance to",
				c.Now(), epoch)
		}
		c.Blocked(-1)
	})

	t.Run("a single sleeper advances to its own deadline", func(t *testing.T) {
		c := NewVirtualClock(epoch)
		p := c.Join("solo")
		defer p.Leave()
		if !p.Sleep(7 * time.Second) {
			t.Fatal("Sleep reported an interruption")
		}
		if want := epoch.Add(7 * time.Second); !c.Now().Equal(want) {
			t.Errorf("Now() = %v, want %v", c.Now(), want)
		}
	})

	t.Run("the earliest deadline is released first", func(t *testing.T) {
		c := NewVirtualClock(epoch)
		slow := c.Join("slow")
		fast := c.Join("fast")

		order := make(chan string, 2)
		go func() { slow.Sleep(30 * time.Second); order <- "slow"; slow.Leave() }()
		go func() { fast.Sleep(5 * time.Second); order <- "fast"; fast.Leave() }()

		if got := <-order; got != "fast" {
			t.Errorf("first wake was %q, want the earliest deadline", got)
		}
		if got := <-order; got != "slow" {
			t.Errorf("second wake was %q", got)
		}
	})
}

// liveForTest exposes the participant count so the idempotence of Leave can be
// asserted on the number it protects rather than on the absence of a hang.
func (c *VirtualClock) liveForTest() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.live
}
