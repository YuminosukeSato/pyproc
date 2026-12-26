package bench

import (
	"slices"
	"testing"
	"time"
)

func TestCalculatePercentile(t *testing.T) {
	// p95 has an integral rank and p99 a fractional rank for 20 samples.
	// Both a floor-based index and an unsorted lookup give wrong results.
	samples := []time.Duration{14, 18, 17, 11, 13, 12, 1, 19, 8, 9, 7, 2, 16, 5, 20, 6, 10, 15, 4, 3}
	for _, tc := range []struct {
		p    float64
		want time.Duration
	}{
		{0, 1},
		{50, 10},
		{95, 19},
		{99, 20},
		{100, 20},
	} {
		got := calculatePercentile(slices.Clone(samples), tc.p)
		if got != tc.want {
			t.Errorf("p%g = %v, want %v", tc.p, got, tc.want)
		}
	}
	if got := calculatePercentile(nil, 50); got != 0 {
		t.Errorf("empty sample p50 = %v, want 0", got)
	}
	if got := calculatePercentile([]time.Duration{7}, 99); got != 7 {
		t.Errorf("single sample p99 = %v, want 7", got)
	}
}
