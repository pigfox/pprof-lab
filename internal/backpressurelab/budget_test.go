package backpressurelab

import (
	"errors"
	"testing"
)

// THE GLOBAL CEILING IS THE ONE A SINGLE SESSION CANNOT SEE. Every other ceiling
// bounds what one visitor asked for; this one bounds what every visitor asked
// for together, which is the number that decides whether the box stays up.
//
// These cases commit and release the SAME process-wide counter the live server
// uses, so each one gives every worker back before it returns. A test that
// leaked a reservation would not fail — it would quietly shrink the budget for
// every test that ran after it, which under -shuffle would surface as an
// unrelated failure somewhere else.
func TestWorkerBudgetGrantsThenRefuses(t *testing.T) {
	if got := GlobalWorkersInUse(); got != 0 {
		t.Fatalf("GlobalWorkersInUse() = %d at the start of this test, want 0 — something did not release", got)
	}

	granted, release, err := globalWorkerBudget.reserve(MaxGlobalWorkers)
	if err != nil {
		t.Fatalf("reserve(%d): %v", MaxGlobalWorkers, err)
	}
	defer release()
	if granted != MaxGlobalWorkers {
		t.Fatalf("reserve(%d) granted %d, want the whole budget", MaxGlobalWorkers, granted)
	}
	if got := GlobalWorkersInUse(); got != MaxGlobalWorkers {
		t.Errorf("GlobalWorkersInUse() = %d, want %d", got, MaxGlobalWorkers)
	}

	// A FULL HOUSE REFUSES rather than clamping to zero. Zero workers is not a
	// smaller simulation, it is no simulation.
	if _, _, err := globalWorkerBudget.reserve(1); !errors.Is(err, ErrNoWorkerCapacity) {
		t.Errorf("reserve on a full budget returned %v, want ErrNoWorkerCapacity", err)
	}

	release()
	// Releasing twice must not hand the budget back twice, or a pair of sessions
	// closing normally would inflate it past its own ceiling.
	release()
	if got := GlobalWorkersInUse(); got != 0 {
		t.Errorf("GlobalWorkersInUse() = %d after release, want 0", got)
	}
}

// A PARTIAL GRANT IS A CLAMP, not a refusal: the session runs smaller and is
// told so, which is the same contract every per-session ceiling keeps.
func TestWorkerBudgetPartialGrantIsReportedAsAClamp(t *testing.T) {
	hold, releaseHold, err := globalWorkerBudget.reserve(MaxGlobalWorkers - 2)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	defer releaseHold()
	if hold != MaxGlobalWorkers-2 {
		t.Fatalf("reserve granted %d, want %d", hold, MaxGlobalWorkers-2)
	}

	lab, err := New(Config{
		Workers:       MaxWorkers,
		ArrivalRate:   100,
		ServiceTime:   MinServiceTime,
		QueueCapacity: 10,
		Policy:        PolicyBlock,
		Lifetime:      MinLifetime,
	}, NewVirtualClock(epoch))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer lab.Close()

	if got := lab.Config().Workers; got != 2 {
		t.Errorf("Config().Workers = %d, want 2 — only two were left in the global budget", got)
	}

	var found bool
	for _, c := range lab.Clamps() {
		if c.Field == "workers" && c.Applied == "2" {
			found = true
			if c.Reason == "" {
				t.Error("the global-budget clamp has no reason, so the visitor cannot tell it from a defect")
			}
		}
	}
	if !found {
		t.Errorf("no workers clamp reported; got %+v", lab.Clamps())
	}
}

// NEW REFUSES when the budget has nothing left, and the refusal is an error the
// transport can turn into a frame rather than a connection that hangs.
func TestNewRefusesWhenTheBudgetIsFull(t *testing.T) {
	_, release, err := globalWorkerBudget.reserve(MaxGlobalWorkers)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	defer release()

	lab, err := New(Config{Workers: 1, ArrivalRate: 1, ServiceTime: MinServiceTime,
		QueueCapacity: 1, Policy: PolicyBlock, Lifetime: MinLifetime}, NewVirtualClock(epoch))
	if !errors.Is(err, ErrNoWorkerCapacity) {
		t.Errorf("New on a full budget returned %v, want ErrNoWorkerCapacity", err)
	}
	if lab != nil {
		t.Error("New returned a Lab alongside an error; a caller that ignored the error would run an unreserved session")
		lab.Close()
	}
}

// A NEGATIVE REQUEST IS NOT A CREDIT. Nothing in this package produces one, but
// reserve is the function that decides how much of a shared budget is handed
// out, so it is written not to trust its own caller either.
func TestWorkerBudgetRejectsANegativeRequest(t *testing.T) {
	if _, _, err := globalWorkerBudget.reserve(-4); !errors.Is(err, ErrNoWorkerCapacity) {
		t.Errorf("reserve(-4) returned %v, want ErrNoWorkerCapacity", err)
	}
	if got := GlobalWorkersInUse(); got != 0 {
		t.Errorf("GlobalWorkersInUse() = %d after a negative request, want 0", got)
	}
}
