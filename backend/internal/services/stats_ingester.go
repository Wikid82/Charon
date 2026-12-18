// Package services provides business logic services for the application.
package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"gorm.io/gorm"
)

const (
	channelBufferSize = 1000
	batchSize         = 100
	flushInterval     = 500 * time.Millisecond
	// statsBroadcastInterval throttles WebSocket snapshot pushes independently of
	// flushes, bounding the aggregate query load on a busy proxy.
	statsBroadcastInterval = 5 * time.Second
	// statsBroadcastTopHosts is the number of hosts included in each pushed snapshot.
	statsBroadcastTopHosts = 10
	// statsBroadcastPeriod is the window used for the top-hosts and status snapshot.
	statsBroadcastPeriod = "24h"
)

// StatsIngester receives parsed log entries from LogWatcher via a fan-out channel,
// batches them, and bulk-inserts them into the RequestLog table.
// Client IPs are SHA-256 hashed (first 16 bytes) for GDPR-safe pseudonymisation.
type StatsIngester struct {
	db           *gorm.DB
	ingestCh     chan models.SecurityLogEntry
	droppedCount atomic.Int64  //nolint:govet // atomic.Int64 is properly aligned
	hub          BroadcastHub  // optional; nil when WebSocket push not required
	statsSvc     *StatsService // optional; nil disables snapshot broadcasts
	// broadcastInterval is the snapshot push cadence; tests override it in-package.
	broadcastInterval time.Duration
	// dirty is owned by the Run goroutine: set on flush, cleared after a successful broadcast.
	dirty bool
}

// NewStatsIngester creates a StatsIngester backed by the provided GORM DB.
func NewStatsIngester(db *gorm.DB) *StatsIngester {
	return &StatsIngester{
		db:                db,
		ingestCh:          make(chan models.SecurityLogEntry, channelBufferSize),
		broadcastInterval: statsBroadcastInterval,
	}
}

// Send attempts a non-blocking send of an entry to the ingester channel.
// If the channel buffer is full the entry is dropped and droppedCount is incremented.
func (s *StatsIngester) Send(entry models.SecurityLogEntry) {
	select {
	case s.ingestCh <- entry:
	default:
		s.droppedCount.Add(1)
		logger.Log().Warn("StatsIngester channel full — log entry dropped")
	}
}

// DroppedCount returns the total number of entries dropped due to a full channel.
func (s *StatsIngester) DroppedCount() int64 {
	return s.droppedCount.Load()
}

// RegisterHub wires a BroadcastHub into the ingester for real-time WebSocket push.
// Call this before Run so the hub receives updates as batches are flushed.
func (s *StatsIngester) RegisterHub(h BroadcastHub) {
	s.hub = h
}

// RegisterStatsService wires the StatsService used to build snapshot broadcasts.
// Call this before Run so snapshots are built from the same aggregate queries as the REST API.
func (s *StatsIngester) RegisterStatsService(svc *StatsService) {
	s.statsSvc = svc
}

// Run processes incoming entries, batching writes to SQLite.
// After each flush that writes rows, a stats_update snapshot is pushed to the hub
// on a throttled ticker (broadcastInterval). It exits when ctx is cancelled.
func (s *StatsIngester) Run(ctx context.Context) {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	broadcastTicker := time.NewTicker(s.broadcastInterval)
	defer broadcastTicker.Stop()

	batch := make([]models.RequestLog, 0, batchSize)

	flush := func() {
		if len(batch) == 0 {
			return
		}
		s.dirty = true
		if err := s.db.CreateInBatches(batch, batchSize).Error; err != nil {
			logger.Log().WithError(err).Error("StatsIngester: failed to flush batch to DB")
		}
		batch = batch[:0]
	}

	for {
		select {
		case <-ctx.Done():
			// Drain any remaining queued entries before exiting.
			for {
				select {
				case entry := <-s.ingestCh:
					batch = append(batch, toRequestLog(entry))
					if len(batch) >= batchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}

		case entry := <-s.ingestCh:
			batch = append(batch, toRequestLog(entry))
			if len(batch) >= batchSize {
				flush()
			}

		case <-ticker.C:
			flush()

		case <-broadcastTicker.C:
			if s.dirty && s.hub != nil && s.statsSvc != nil {
				if err := s.broadcastSnapshot(ctx); err != nil {
					// Keep dirty set so the next tick retries a transient query failure.
					logger.Log().WithError(err).Warn("StatsIngester: skipping stats broadcast")
				} else {
					s.dirty = false
				}
			}
		}
	}
}

// broadcastSnapshot builds a stats_update message from StatsService aggregates and
// pushes it to the hub. It returns an error if any aggregate query fails.
func (s *StatsIngester) broadcastSnapshot(ctx context.Context) error {
	summary, err := s.statsSvc.GetSummary(ctx)
	if err != nil {
		return fmt.Errorf("broadcast summary: %w", err)
	}
	topHosts, err := s.statsSvc.GetTopHosts(ctx, statsBroadcastPeriod, statsBroadcastTopHosts)
	if err != nil {
		return fmt.Errorf("broadcast top hosts: %w", err)
	}
	statusDist, err := s.statsSvc.GetStatusDistribution(ctx, statsBroadcastPeriod)
	if err != nil {
		return fmt.Errorf("broadcast status distribution: %w", err)
	}

	s.hub.Broadcast(StatsPushMessage{
		Type: "stats_update",
		Data: StatsPushData{
			RequestsLast24h: summary.RequestsLast24h,
			RequestsLast7d:  summary.RequestsLast7d,
			RequestsLast30d: summary.RequestsLast30d,
			TopHosts:        topHosts,
			StatusDist:      statusDist,
		},
	})
	return nil
}

// Stop drains any remaining entries from the channel and flushes them to the DB.
// It is intended to be called after Run has returned (ctx cancelled).
func (s *StatsIngester) Stop() {
	batch := make([]models.RequestLog, 0, batchSize)

	for {
		select {
		case entry := <-s.ingestCh:
			batch = append(batch, toRequestLog(entry))
			if len(batch) >= batchSize {
				if err := s.db.CreateInBatches(batch, batchSize).Error; err != nil {
					logger.Log().WithError(err).Error("StatsIngester.Stop: failed to flush batch")
				}
				batch = batch[:0]
			}
		default:
			if len(batch) > 0 {
				if err := s.db.CreateInBatches(batch, batchSize).Error; err != nil {
					logger.Log().WithError(err).Error("StatsIngester.Stop: failed to flush final batch")
				}
			}
			return
		}
	}
}

// toRequestLog converts a SecurityLogEntry to a RequestLog for persistence.
func toRequestLog(e models.SecurityLogEntry) models.RequestLog {
	ts, err := time.Parse(time.RFC3339, e.Timestamp)
	if err != nil {
		ts = time.Now()
	}
	return models.RequestLog{
		HostID:       e.Host,
		Timestamp:    ts,
		Method:       e.Method,
		StatusCode:   e.Status,
		BytesSent:    e.Size,
		DurationMs:   int64(e.Duration * 1000),
		ClientIPHash: hashClientIP(e.ClientIP),
	}
}

// hashClientIP returns the first 16 bytes of the SHA-256 hash of rawIP as a hex string.
// This provides GDPR-safe pseudonymisation — the raw IP is never stored.
func hashClientIP(rawIP string) string {
	sum := sha256.Sum256([]byte(rawIP))
	return hex.EncodeToString(sum[:16])
}
