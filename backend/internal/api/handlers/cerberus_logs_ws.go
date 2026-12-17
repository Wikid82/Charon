// Package handlers provides HTTP request handlers for the API.
package handlers

import (
	"context"
	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/security"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/services"
)

// CerberusLogsHandler handles WebSocket connections for streaming security logs.
type CerberusLogsHandler struct {
	watcher        *services.LogWatcher
	tracker        *services.WebSocketTracker
	publicOrigins  PublicOriginSource           // may be nil: no public origin is trusted
	trustedProxies security.TrustedProxyMatcher // API-layer trusted proxies for forwarded host headers
	quota          *services.StreamQuota        // may be nil: no stream limit
}

// WithStreamQuota caps the live streams this handler admits per user and in total.
func (h *CerberusLogsHandler) WithStreamQuota(q *services.StreamQuota) *CerberusLogsHandler {
	h.quota = q
	return h
}

// WithOriginPolicy wires the configured public origin and the trusted-proxy list into the WebSocket origin check.
func (h *CerberusLogsHandler) WithOriginPolicy(s PublicOriginSource, trusted security.TrustedProxyMatcher) *CerberusLogsHandler {
	h.publicOrigins = s
	h.trustedProxies = trusted
	return h
}

// NewCerberusLogsHandler creates a new handler for Cerberus security log streaming.
func NewCerberusLogsHandler(watcher *services.LogWatcher, tracker *services.WebSocketTracker) *CerberusLogsHandler {
	return &CerberusLogsHandler{
		watcher: watcher,
		tracker: tracker,
	}
}

// LiveLogs handles WebSocket connections for Cerberus security log streaming.
// It upgrades the HTTP connection to WebSocket, subscribes to the LogWatcher,
// and streams SecurityLogEntry as JSON to connected clients.
//
// Query parameters for filtering:
//   - source: filter by source (waf, crowdsec, ratelimit, acl, auth, filter, normal)
//   - blocked_only: only show blocked requests (true/false)
//   - level: filter by log level (info, warn, error)
//   - ip: filter by client IP (partial match)
//   - host: filter by host (partial match)
func (h *CerberusLogsHandler) LiveLogs(c *gin.Context) {
	logger.Log().Info("Cerberus logs WebSocket connection attempt")

	// Upgrade HTTP connection to WebSocket
	conn, release, err := upgradeWebSocket(c, h.publicOrigins, h.trustedProxies, h.quota)
	if err != nil {
		logger.Log().WithError(err).Error("Failed to upgrade Cerberus logs WebSocket")
		return
	}
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer func() {
		if err := conn.Close(websocket.StatusNormalClosure, ""); err != nil {
			logger.Log().WithError(err).Debug("Failed to close Cerberus logs WebSocket connection")
		}
	}()
	configureLogSocket(conn)

	// Generate unique subscriber ID for logging
	subscriberID := uuid.New().String()
	logger.Log().WithField("subscriber_id", subscriberID).Info("Cerberus logs WebSocket connected")

	// Register connection with tracker if available
	if h.tracker != nil {
		filters := trackedFilters(c.Request.URL.Query(), cerberusTrackedFilterKeys)
		connInfo := &services.ConnectionInfo{
			ID:             subscriberID,
			Type:           "cerberus",
			ConnectedAt:    time.Now(),
			LastActivityAt: time.Now(),
			RemoteAddr:     clientaddr.AuditAddr(c),
			UserAgent:      c.Request.UserAgent(),
			Filters:        filters,
		}
		h.tracker.Register(connInfo)
		defer h.tracker.Unregister(subscriberID)
	}

	// Parse query filters
	sourceFilter := strings.ToLower(c.Query("source")) // waf, crowdsec, ratelimit, acl, auth, filter, normal
	levelFilter := strings.ToLower(c.Query("level"))   // info, warn, error
	ipFilter := c.Query("ip")                          // Partial match on client IP
	hostFilter := strings.ToLower(c.Query("host"))     // Partial match on host
	blockedOnly := c.Query("blocked_only") == "true"   // Only show blocked requests

	// Subscribe to log watcher
	logChan := h.watcher.Subscribe()
	defer h.watcher.Unsubscribe(logChan)

	// Closes when the client disconnects or stops answering pings
	done := watchLogSocket(ctx, conn)

	for {
		select {
		case entry, ok := <-logChan:
			if !ok {
				// Channel closed, log watcher stopped
				return
			}

			// Apply source filter
			if sourceFilter != "" && !strings.EqualFold(entry.Source, sourceFilter) {
				continue
			}

			// Apply level filter
			if levelFilter != "" && !strings.EqualFold(entry.Level, levelFilter) {
				continue
			}

			// Apply IP filter (partial match)
			if ipFilter != "" && !strings.Contains(entry.ClientIP, ipFilter) {
				continue
			}

			// Apply host filter (partial match, case-insensitive)
			if hostFilter != "" && !strings.Contains(strings.ToLower(entry.Host), hostFilter) {
				continue
			}

			// Apply blocked_only filter
			if blockedOnly && !entry.Blocked {
				continue
			}

			// Send to WebSocket client
			if err := writeLogSocketJSON(conn, entry); err != nil {
				logger.Log().WithError(err).WithField("subscriber_id", subscriberID).Debug("Failed to write Cerberus log to WebSocket")
				return
			}

			// Update activity timestamp
			if h.tracker != nil {
				h.tracker.UpdateActivity(subscriberID)
			}

		case <-done:
			// Client disconnected
			logger.Log().WithField("subscriber_id", subscriberID).Info("Cerberus logs WebSocket client disconnected")
			return
		}
	}
}
