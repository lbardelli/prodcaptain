package main

import (
	"testing"
	"time"
)

// The research note reports nearest-rank percentiles: each is a sample that
// was taken, never an interpolation.
func TestPercentileNearestRank(t *testing.T) {
	var sorted []time.Duration
	for i := 1; i <= 20; i++ {
		sorted = append(sorted, time.Duration(i)*time.Millisecond)
	}
	for _, c := range []struct {
		p    int
		want time.Duration
	}{{50, 10 * time.Millisecond}, {95, 19 * time.Millisecond}, {100, 20 * time.Millisecond}, {1, 1 * time.Millisecond}} {
		if got := percentile(sorted, c.p); got != c.want {
			t.Errorf("p%d of 1..20 ms = %v, want %v", c.p, got, c.want)
		}
	}
	if got := percentile([]time.Duration{7 * time.Millisecond}, 95); got != 7*time.Millisecond {
		t.Errorf("p95 of one sample = %v, want 7ms", got)
	}
}
