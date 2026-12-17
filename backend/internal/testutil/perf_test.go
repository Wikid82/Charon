package testutil

import (
	"testing"
	"time"
)

func TestPerfThreshold(t *testing.T) {
	const env = "TESTUTIL_PERF_THRESHOLD_UNIT"

	t.Setenv(env, "")
	if got := PerfThreshold(env, 3*time.Millisecond); got != 3*time.Millisecond {
		t.Fatalf("unset env: got %v, want the default", got)
	}

	t.Setenv(env, "250us")
	if got := PerfThreshold(env, 3*time.Millisecond); got != 250*time.Microsecond {
		t.Fatalf("valid env: got %v, want 250us", got)
	}

	t.Setenv(env, "not-a-duration")
	if got := PerfThreshold(env, 3*time.Millisecond); got != 3*time.Millisecond {
		t.Fatalf("invalid env: got %v, want the default", got)
	}
}
