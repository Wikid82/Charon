package services

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// recordingHub is a BroadcastHub test double that records every broadcast message.
type recordingHub struct {
	mu   sync.Mutex
	msgs []StatsPushMessage
}

func (h *recordingHub) Broadcast(msg StatsPushMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.msgs = append(h.msgs, msg)
}

func (h *recordingHub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.msgs)
}

func (h *recordingHub) last() StatsPushMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.msgs[len(h.msgs)-1]
}

// TestStatsIngester_RegisterStatsService verifies that RegisterStatsService is nil-safe
// and mirrors RegisterHub.
func TestStatsIngester_RegisterStatsService(t *testing.T) {
	t.Parallel()

	db := setupBroadcastTestDB(t)
	ing := NewStatsIngester(db)

	assert.Nil(t, ing.statsSvc, "statsSvc should be nil before RegisterStatsService")

	ing.RegisterStatsService(nil)
	assert.Nil(t, ing.statsSvc, "statsSvc should remain nil after registering a nil service")

	svc := NewStatsService(db)
	ing.RegisterStatsService(svc)
	assert.Same(t, svc, ing.statsSvc, "statsSvc should be the registered service")
}

// TestStatsIngester_BroadcastsSnapshotAfterFlush verifies that a flush followed by a
// broadcast tick pushes a stats_update snapshot reflecting the persisted rows.
func TestStatsIngester_BroadcastsSnapshotAfterFlush(t *testing.T) {
	t.Parallel()

	db := setupBroadcastTestDB(t)
	ing := NewStatsIngester(db)
	ing.broadcastInterval = 10 * time.Millisecond

	hub := &recordingHub{}
	ing.RegisterHub(hub)
	ing.RegisterStatsService(NewStatsService(db))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ing.Run(ctx)

	for i := 0; i < 5; i++ {
		ing.ingestCh <- makeEntry("host-bcast", "10.1.0.1", "GET", 200)
	}

	require.Eventually(t, func() bool {
		return hub.count() >= 1
	}, 3*time.Second, 10*time.Millisecond, "expected a stats_update broadcast after flush")

	msg := hub.last()
	assert.Equal(t, "stats_update", msg.Type)
	assert.Equal(t, int64(5), msg.Data.RequestsLast24h)
	assert.Equal(t, int64(5), msg.Data.RequestsLast7d)
	assert.Equal(t, int64(5), msg.Data.RequestsLast30d)
	assert.Contains(t, msg.Data.StatusDist, StatusStat{Code: 200, Count: 5})
}

// TestStatsIngester_NoBroadcastWhenNotDirty verifies that an idle proxy (no flushed
// rows since the last tick) does not run queries or push anything.
func TestStatsIngester_NoBroadcastWhenNotDirty(t *testing.T) {
	t.Parallel()

	db := setupBroadcastTestDB(t)
	ing := NewStatsIngester(db)
	ing.broadcastInterval = 10 * time.Millisecond

	hub := &recordingHub{}
	ing.RegisterHub(hub)
	ing.RegisterStatsService(NewStatsService(db))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ing.Run(ctx)

	// Several broadcast ticks elapse with no entries ingested.
	time.Sleep(60 * time.Millisecond)

	assert.Equal(t, 0, hub.count(), "no broadcast expected when nothing was flushed")
}

// TestStatsIngester_BroadcastOnlyOncePerDirtyFlush verifies that after a single flush
// the dirty flag is cleared so subsequent idle ticks do not re-broadcast.
func TestStatsIngester_BroadcastOnlyOncePerDirtyFlush(t *testing.T) {
	t.Parallel()

	db := setupBroadcastTestDB(t)
	ing := NewStatsIngester(db)
	ing.broadcastInterval = 10 * time.Millisecond

	hub := &recordingHub{}
	ing.RegisterHub(hub)
	ing.RegisterStatsService(NewStatsService(db))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ing.Run(ctx)

	ing.ingestCh <- makeEntry("host-once", "10.1.0.2", "GET", 200)

	require.Eventually(t, func() bool {
		return hub.count() >= 1
	}, 3*time.Second, 10*time.Millisecond, "expected a broadcast after flush")

	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, 1, hub.count(), "idle ticks after a dirty broadcast must not re-broadcast")
}

// TestStatsIngester_BroadcastTickNilDepsDoesNotPanic verifies that a dirty tick is a
// safe no-op when either the hub or the stats service is not registered.
func TestStatsIngester_BroadcastTickNilDepsDoesNotPanic(t *testing.T) {
	t.Parallel()

	t.Run("nil hub", func(t *testing.T) {
		t.Parallel()
		db := setupBroadcastTestDB(t)
		ing := NewStatsIngester(db)
		ing.broadcastInterval = 10 * time.Millisecond
		ing.RegisterStatsService(NewStatsService(db))

		ctx, cancel := context.WithCancel(context.Background())
		ing.ingestCh <- makeEntry("host-nilhub", "10.1.0.3", "GET", 200)
		go ing.Run(ctx)

		require.Eventually(t, func() bool {
			var count int64
			db.Model(&models.RequestLog{}).Count(&count)
			return count >= 1
		}, 3*time.Second, 10*time.Millisecond, "expected row persisted with nil hub")
		time.Sleep(30 * time.Millisecond)
		cancel()
	})

	t.Run("nil stats service", func(t *testing.T) {
		t.Parallel()
		db := setupBroadcastTestDB(t)
		ing := NewStatsIngester(db)
		ing.broadcastInterval = 10 * time.Millisecond

		hub := &recordingHub{}
		ing.RegisterHub(hub)

		ctx, cancel := context.WithCancel(context.Background())
		ing.ingestCh <- makeEntry("host-nilsvc", "10.1.0.4", "GET", 200)
		go ing.Run(ctx)

		require.Eventually(t, func() bool {
			var count int64
			db.Model(&models.RequestLog{}).Count(&count)
			return count >= 1
		}, 3*time.Second, 10*time.Millisecond, "expected row persisted with nil stats service")
		time.Sleep(30 * time.Millisecond)
		cancel()
		assert.Equal(t, 0, hub.count(), "no broadcast expected without a stats service")
	})
}

// TestStatsIngester_BroadcastSkipsOnQueryError verifies that a failing aggregate query
// skips the broadcast cycle without panicking or blocking the ingester loop.
func TestStatsIngester_BroadcastSkipsOnQueryError(t *testing.T) {
	t.Parallel()

	db := setupBroadcastTestDB(t)
	ing := NewStatsIngester(db)
	ing.broadcastInterval = 10 * time.Millisecond

	// Stats service backed by a database with no request_logs table, so every query fails.
	brokenDB := testutil.OpenFileDBAt(t, t.TempDir()+"/broken.db", testutil.WithGormConfig(&gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	}))

	hub := &recordingHub{}
	ing.RegisterHub(hub)
	ing.RegisterStatsService(NewStatsService(brokenDB))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ing.Run(ctx)

	ing.ingestCh <- makeEntry("host-err", "10.1.0.5", "GET", 200)

	require.Eventually(t, func() bool {
		var count int64
		db.Model(&models.RequestLog{}).Count(&count)
		return count >= 1
	}, 3*time.Second, 10*time.Millisecond, "flush must still persist rows when the stats query fails")
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, 0, hub.count(), "no broadcast expected when the aggregate query fails")
}

// setupBroadcastTestDB extends setupStatsTestDB with the ProxyHost table, which
// GetTopHosts reads when resolving display names for the snapshot.
func setupBroadcastTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupStatsTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.ProxyHost{}), "migrate ProxyHost")
	return db
}
