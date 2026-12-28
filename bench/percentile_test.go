package bench

import (
	"slices"
	"testing"
	"time"
)

func TestCalculatePercentile(t *testing.T) {
	// p95 has an integral rank and p99 a fractional rank for 20 samples.
	// Both a floor-based index and an unsorted lookup give wrong results.
	unsortedLatencies := []time.Duration{14, 18, 17, 11, 13, 12, 1, 19, 8, 9, 7, 2, 16, 5, 20, 6, 10, 15, 4, 3}
	for _, percentileCase := range []struct {
		percentile      float64
		expectedLatency time.Duration
	}{
		{0, 1},
		{50, 10},
		{95, 19},
		{99, 20},
		{100, 20},
	} {
		latency := calculatePercentile(slices.Clone(unsortedLatencies), percentileCase.percentile)
		if latency != percentileCase.expectedLatency {
			t.Errorf("p%g = %v, want %v", percentileCase.percentile, latency, percentileCase.expectedLatency)
		}
	}
	if latency := calculatePercentile(nil, 50); latency != 0 {
		t.Errorf("empty sample p50 = %v, want 0", latency)
	}
	if latency := calculatePercentile([]time.Duration{7}, 99); latency != 7 {
		t.Errorf("single sample p99 = %v, want 7", latency)
	}
}
