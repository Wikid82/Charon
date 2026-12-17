//go:build !race

package caddy

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/testutil"
)

// requestFilterPerfRuns is the number of benchmark runs whose median is compared with the limit, so one slow run on a
// shared runner does not fail the gate.
const requestFilterPerfRuns = 5

// medianBenchmarkNsPerOp runs the benchmark several times and returns the median cost of one operation.
func medianBenchmarkNsPerOp(run func(b *testing.B)) time.Duration {
	samples := make([]time.Duration, 0, requestFilterPerfRuns)
	for range requestFilterPerfRuns {
		samples = append(samples, time.Duration(testing.Benchmark(run).NsPerOp()))
	}
	slices.Sort(samples)
	return samples[requestFilterPerfRuns/2]
}

// TestPerfRequestFilter enforces the request filter cost gate. The limits come from the environment as Go durations,
// so CI can tune them. The test is excluded from builds with the detector enabled, where regular expressions run
// far slower than in normal builds.
func TestPerfRequestFilter(t *testing.T) {
	limits := map[string]time.Duration{
		"asset": testutil.PerfThreshold("PERF_MAX_US_REQUEST_FILTER_ASSET", 60*time.Microsecond),
		"query": testutil.PerfThreshold("PERF_MAX_US_REQUEST_FILTER_QUERY", 400*time.Microsecond),
	}
	compiled := compiledRequestFilter()
	for _, bench := range requestFilterBenchSamples {
		values := resolveFilterPlaceholders(bench.sample)
		median := medianBenchmarkNsPerOp(func(b *testing.B) {
			for range b.N {
				requestFilterSink = matchesAllRequestFilterSets(compiled, values)
			}
		})
		t.Logf("request filter %s: median %v per request (limit %v)", bench.name, median, limits[bench.name])
		require.LessOrEqual(t, median, limits[bench.name], "request filter %s cost exceeds its limit", bench.name)
	}
}
