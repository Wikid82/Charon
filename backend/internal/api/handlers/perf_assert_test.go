package handlers

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil"
)

// quick helper to form float ms from duration
func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000.0 }

// setupPerfDB - uses a file-backed sqlite to avoid concurrency panics in parallel tests
func setupPerfDB(t *testing.T) *gorm.DB {
	t.Helper()
	path := testutil.LegacyMemoryDSN(t, "_journal_mode=WAL")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Setting{}, &models.SecurityDecision{}, &models.SecurityRuleSet{}, &models.SecurityConfig{}))
	return db
}

// perfThresholdMs returns the P95 limit in ms: the env override (a Go duration,
// used verbatim) if set and valid, else defaultMs scaled by raceOverheadFactor so
// the race detector's instrumentation overhead does not cause false failures.
func perfThresholdMs(envName string, defaultMs float64) float64 {
	def := time.Duration(defaultMs * raceOverheadFactor * float64(time.Millisecond))
	return ms(testutil.PerfThreshold(envName, def))
}

// perfMeasuredRounds is how many measured rounds each latency test takes. The assertion uses the best of them.
const perfMeasuredRounds = 5

// bestRoundP95 returns the lowest P95 across the measured rounds. Other processes sharing the CPU can inflate
// individual rounds, so one loaded round must not decide the result. A real regression slows every round, so the
// best round still exceeds the limit and the test fails.
func bestRoundP95(rounds [][]float64) float64 {
	best := math.Inf(1)
	for _, samples := range rounds {
		_, _, p95, _, _ := computePercentiles(samples)
		best = math.Min(best, p95)
	}
	return best
}

// flattenRounds concatenates every round's samples, for average and max reporting.
func flattenRounds(rounds [][]float64) []float64 {
	var all []float64
	for _, samples := range rounds {
		all = append(all, samples...)
	}
	return all
}

// gatherSequentialRounds takes perfMeasuredRounds rounds of gatherStats for one request.
func gatherSequentialRounds(t *testing.T, req *http.Request, router http.Handler, counts int) [][]float64 {
	t.Helper()
	rounds := make([][]float64, 0, perfMeasuredRounds)
	for r := 0; r < perfMeasuredRounds; r++ {
		rounds = append(rounds, gatherStats(t, req, router, counts))
	}
	return rounds
}

// gatherStats runs the request counts times and returns durations ms
func gatherStats(t *testing.T, req *http.Request, router http.Handler, counts int) []float64 {
	t.Helper()
	res := make([]float64, 0, counts)
	for i := 0; i < counts; i++ {
		w := httptest.NewRecorder()
		s := time.Now()
		router.ServeHTTP(w, req)
		d := time.Since(s)
		res = append(res, ms(d))
		if w.Code >= 500 {
			t.Fatalf("unexpected status: %d", w.Code)
		}
	}
	return res
}

// computePercentiles returns avg, p50, p95, p99, max
//
//nolint:unparam // p50 kept for completeness alongside p95/p99
func computePercentiles(samples []float64) (avg, p50, p95, p99, maxVal float64) {
	sort.Float64s(samples)
	var sum float64
	for _, s := range samples {
		sum += s
	}
	avg = sum / float64(len(samples))
	p := func(pct float64) float64 {
		idx := int(float64(len(samples)) * pct)
		if idx < 0 {
			idx = 0
		}
		if idx >= len(samples) {
			idx = len(samples) - 1
		}
		return samples[idx]
	}
	p50 = p(0.50)
	p95 = p(0.95)
	p99 = p(0.99)
	maxVal = samples[len(samples)-1]
	return
}

// perfLogStats removed — tests log stats inline where helpful.

func TestPerf_GetStatus_AssertThreshold(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	db := setupPerfDB(t)

	// seed settings to emulate production path
	_ = db.Create(&models.Setting{Key: "feature.cerberus.enabled", Value: "true", Category: "feature"})
	_ = db.Create(&models.Setting{Key: "security.waf.enabled", Value: "true", Category: "security"})
	cfg := config.SecurityConfig{CerberusEnabled: true}
	h := NewSecurityHandler(cfg, db, nil)
	// NewSecurityHandler starts a background audit-processing goroutine (via
	// NewSecurityService) that shares this shared-cache *gorm.DB. Same concern
	// as b9a46963: stop it via t.Cleanup before the connection can be reused
	// or closed by another test sharing the process.
	t.Cleanup(h.Close)

	router := gin.New()
	router.GET("/api/v1/security/status", h.GetStatus)

	counts := 500
	req := httptest.NewRequest("GET", "/api/v1/security/status", http.NoBody)
	rounds := gatherSequentialRounds(t, req, router, counts)
	avg, _, _, _, maxVal := computePercentiles(flattenRounds(rounds))
	p95 := bestRoundP95(rounds)
	thresholdP95 := perfThresholdMs("PERF_MAX_MS_GETSTATUS_P95", 2.0)
	// fail if the best round's p95 exceeds threshold
	t.Logf("GetStatus avg=%.3fms best-round p95=%.3fms max=%.3fms", avg, p95, maxVal)
	if p95 > thresholdP95 {
		t.Fatalf("GetStatus P95 (%.3fms) exceeds threshold %.3fms", p95, thresholdP95)
	}
}

func TestPerf_GetStatus_Parallel_AssertThreshold(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	db := setupPerfDB(t)
	cfg := config.SecurityConfig{CerberusEnabled: true}
	h := NewSecurityHandler(cfg, db, nil)
	t.Cleanup(h.Close)

	router := gin.New()
	router.GET("/api/v1/security/status", h.GetStatus)

	const (
		workers   = 4
		perWorker = 200
	)
	// Warm-up round: primes the connection pool and SQLite statement caches so first-request setup cost is not
	// sampled. Its samples are discarded.
	gatherParallelStats(router, workers, perWorker)

	rounds := make([][]float64, 0, perfMeasuredRounds)
	for r := 0; r < perfMeasuredRounds; r++ {
		rounds = append(rounds, gatherParallelStats(router, workers, perWorker))
	}
	avg, _, _, _, maxVal := computePercentiles(flattenRounds(rounds))
	bestP95 := bestRoundP95(rounds)

	thresholdP95 := perfThresholdMs("PERF_MAX_MS_GETSTATUS_P95_PARALLEL", 5.0)
	t.Logf("GetStatus Parallel avg=%.3fms best-round p95=%.3fms max=%.3fms", avg, bestP95, maxVal)
	if bestP95 > thresholdP95 {
		t.Fatalf("GetStatus Parallel best-round P95 (%.3fms) exceeds threshold %.3fms", bestP95, thresholdP95)
	}
}

// gatherParallelStats fires perWorker status requests from each of workers concurrent goroutines and returns every
// sample in ms. Goroutines do not call t.Fatalf, so status codes are not asserted here; the latency is the signal.
func gatherParallelStats(router http.Handler, workers, perWorker int) []float64 {
	samples := make(chan float64, workers*perWorker)
	for k := 0; k < workers; k++ {
		go func() {
			for i := 0; i < perWorker; i++ {
				req := httptest.NewRequest("GET", "/api/v1/security/status", http.NoBody)
				w := httptest.NewRecorder()
				s := time.Now()
				router.ServeHTTP(w, req)
				samples <- ms(time.Since(s))
			}
		}()
	}
	collected := make([]float64, 0, workers*perWorker)
	for i := 0; i < workers*perWorker; i++ {
		collected = append(collected, <-samples)
	}
	return collected
}

func TestPerf_ListDecisions_AssertThreshold(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	db := setupPerfDB(t)
	// seed decisions
	for i := 0; i < 1000; i++ {
		db.Create(&models.SecurityDecision{UUID: fmt.Sprintf("d-%d", i), Source: "test", Action: "block", IP: "192.168.1.1"})
	}
	cfg := config.SecurityConfig{}
	h := NewSecurityHandler(cfg, db, nil)
	t.Cleanup(h.Close)

	router := gin.New()
	router.GET("/api/v1/security/decisions", h.ListDecisions)

	counts := 200
	req := httptest.NewRequest("GET", "/api/v1/security/decisions?limit=50", http.NoBody)
	rounds := gatherSequentialRounds(t, req, router, counts)
	avg, _, _, _, maxVal := computePercentiles(flattenRounds(rounds))
	p95 := bestRoundP95(rounds)
	thresholdP95 := perfThresholdMs("PERF_MAX_MS_LISTDECISIONS_P95", 30.0)
	t.Logf("ListDecisions avg=%.3fms best-round p95=%.3fms max=%.3fms", avg, p95, maxVal)
	if p95 > thresholdP95 {
		t.Fatalf("ListDecisions best-round P95 (%.3fms) exceeds threshold %.3fms", p95, thresholdP95)
	}
}
