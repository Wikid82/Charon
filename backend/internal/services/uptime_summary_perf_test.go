//go:build !race

package services

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestPerf_UptimeSummaryBudget is the S5 gate: with the index built, a batch
// summary over a large-ish heartbeat table must complete well under a
// CI-stable 2s ceiling. Seed note: 500 monitors x 120 beats over 24h = 60k
// rows. That is a deliberately lean fraction of the real steady-state profile
// — at the 30s interval floor a 24h window is 500 x 2880 ≈ 1.44M rows — kept
// small so the test stays fast in CI. The <2s ceiling is therefore only a
// coarse regression guard: it trips instantly if the 3-query strategy
// regresses to a per-monitor loop, but it will NOT catch index-not-used or
// O(n²) slippage at production scale. The <300ms p95 at the full profile is
// tracked from the QA timing run, not gated here (runner variance).
func TestPerf_UptimeSummaryBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("perf budget seed is too heavy for -short")
	}

	db := setupUptimeTestDB(t)

	const (
		monitorCount   = 500
		beatsPerMon    = 120
		spacingMinutes = 12 // 120 * 12min = 24h
	)

	monitors := make([]models.UptimeMonitor, 0, monitorCount)
	now := time.Now()
	for i := 0; i < monitorCount; i++ {
		id := fmt.Sprintf("perf-mon-%03d", i)
		monitors = append(monitors, models.UptimeMonitor{
			ID:        id,
			Name:      fmt.Sprintf("Perf Monitor %03d", i),
			Type:      "http",
			URL:       "https://" + id + ".example.com",
			Enabled:   true,
			Interval:  30,
			Status:    "up",
			Latency:   50,
			LastCheck: now.Add(-30 * time.Second),
		})
	}
	require.NoError(t, db.CreateInBatches(&monitors, 200).Error)

	beats := make([]models.UptimeHeartbeat, 0, monitorCount*beatsPerMon)
	base := now.Add(-24 * time.Hour)
	for i := 0; i < monitorCount; i++ {
		mid := monitors[i].ID
		for j := 0; j < beatsPerMon; j++ {
			status := "up"
			if j%10 == 0 {
				status = "down"
			}
			beats = append(beats, models.UptimeHeartbeat{
				MonitorID: mid,
				Status:    status,
				Latency:   int64(40 + j%20),
				CreatedAt: base.Add(time.Duration(j*spacingMinutes) * time.Minute),
			})
		}
	}
	require.NoError(t, db.CreateInBatches(&beats, 2000).Error)

	smIndex(t, db)

	svc := NewUptimeSummaryService(db)
	start := time.Now()
	res, err := svc.GetSummary(context.Background(), 30)
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.Len(t, res, monitorCount)

	t.Logf("GetSummary(%d monitors, %d total beats, beats=30) took %s",
		monitorCount, len(beats), elapsed)
	require.Less(t, elapsed, 2*time.Second, "S5 perf budget: batch summary must complete under 2s")
}
