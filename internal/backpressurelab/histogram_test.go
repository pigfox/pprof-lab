package backpressurelab

import (
	"testing"
	"time"
)

func TestHistogramQuantiles(t *testing.T) {
	h := newHistogram()

	// A percentile over no samples is the ABSENCE of a measurement, not a small
	// one. The page renders zero as a dash for exactly this reason.
	if got := h.quantile(0.5); got != 0 {
		t.Errorf("quantile over an empty histogram = %v, want 0", got)
	}

	// Ninety-nine samples at 1ms and one far above the ladder's top rung.
	for range 99 {
		h.observe(time.Millisecond)
	}
	h.observe(200 * time.Second)

	if got := h.quantile(0.5); got != time.Millisecond {
		t.Errorf("p50 = %v, want 1ms", got)
	}
	// THE OVERFLOW BUCKET HAS NO UPPER BOUND to report, so the observed maximum
	// is returned instead — the same promise the other buckets keep, since the
	// true value cannot exceed it.
	if got := h.quantile(1); got != 200*time.Second {
		t.Errorf("p100 = %v, want the observed maximum 200s", got)
	}
	if h.max != 200*time.Second {
		t.Errorf("max = %v, want 200s", h.max)
	}
}

// A REPORTED PERCENTILE NEVER UNDERSTATES. It is the upper bound of the bucket
// the quantile falls in, so a 4ms sample is reported as the 5ms rung — and a
// guard that expected exactness would be asserting something this histogram does
// not claim.
func TestHistogramReportsTheBucketUpperBound(t *testing.T) {
	h := newHistogram()
	h.observe(4 * time.Millisecond)
	if got := h.quantile(0.5); got != 5*time.Millisecond {
		t.Errorf("quantile = %v, want the 5ms rung above a 4ms sample", got)
	}
	// The bound itself lands IN its own bucket rather than the next one up.
	h2 := newHistogram()
	h2.observe(5 * time.Millisecond)
	if got := h2.quantile(0.5); got != 5*time.Millisecond {
		t.Errorf("quantile = %v, want 5ms — a sample exactly on a bound belongs to that bucket", got)
	}
}

// OUT-OF-RANGE ARGUMENTS ARE CLAMPED rather than panicking or returning a
// nonsense duration. Nothing in this package passes one today; quantile is
// exported to the transport through Snapshot, and a percentile function is the
// kind of thing a later caller reaches for with an unnormalized number.
func TestHistogramClampsItsArguments(t *testing.T) {
	h := newHistogram()
	h.observe(2 * time.Millisecond)
	h.observe(50 * time.Millisecond)

	if got := h.quantile(-1); got != 2*time.Millisecond {
		t.Errorf("quantile(-1) = %v, want the smallest bucket", got)
	}
	if got := h.quantile(4); got != 50*time.Millisecond {
		t.Errorf("quantile(4) = %v, want the largest observed bucket", got)
	}
	if got := h.quantile(0); got != 2*time.Millisecond {
		t.Errorf("quantile(0) = %v, want the smallest bucket — rank zero is not a sample", got)
	}
}

// A NEGATIVE LATENCY IS RECORDED AS ZERO. The simulation cannot produce one
// today — a message's arrival instant is always in the past by the time a worker
// finishes with it — but a histogram that indexed on a negative number would
// walk off the bottom of its own ladder, and that is the failure worth
// foreclosing rather than reasoning about.
func TestHistogramFloorsANegativeObservation(t *testing.T) {
	h := newHistogram()
	h.observe(-time.Second)
	if h.total != 1 {
		t.Fatalf("total = %d, want the sample to have been counted", h.total)
	}
	if h.max != 0 {
		t.Errorf("max = %v, want 0", h.max)
	}
	if got := h.quantile(0.5); got != time.Millisecond {
		t.Errorf("quantile = %v, want the first bucket", got)
	}
}
