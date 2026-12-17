// Package services provides business logic services for the application.
package services

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/metrics"
	"github.com/styxworks/charon/backend/internal/models"
)

// LogWatcher provides real-time tailing of Caddy access logs.
// It is a singleton service that can have multiple WebSocket clients subscribe
// to receive security-relevant log entries in real-time.
type LogWatcher struct {
	mu          sync.RWMutex
	subscribers map[chan models.SecurityLogEntry]struct{}
	logPath     string
	ctx         context.Context
	cancel      context.CancelFunc
	started     bool
	ingester    *StatsIngester // optional fan-out to StatsIngester; nil when not registered
	notifier    securityLogNotifier
}

// securityLogNotifier is told about each blocked proxied-host entry. *SecurityEventNotifier satisfies it.
type securityLogNotifier interface {
	NotifyLogEntry(entry models.SecurityLogEntry)
}

// NewLogWatcher creates a new LogWatcher instance for the given log file path.
func NewLogWatcher(logPath string) *LogWatcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &LogWatcher{
		subscribers: make(map[chan models.SecurityLogEntry]struct{}),
		logPath:     logPath,
		ctx:         ctx,
		cancel:      cancel,
	}
}

// Start begins tailing the log file. This method is idempotent.
func (w *LogWatcher) Start(ctx context.Context) error {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return nil
	}
	w.started = true
	w.mu.Unlock()

	go w.tailFile()
	logger.Log().WithField("path", w.logPath).Info("LogWatcher started")
	return nil
}

// Stop halts the log watcher and closes all subscriber channels.
func (w *LogWatcher) Stop() {
	w.cancel()
	w.mu.Lock()
	defer w.mu.Unlock()

	for ch := range w.subscribers {
		close(ch)
		delete(w.subscribers, ch)
	}
	w.started = false
	logger.Log().Info("LogWatcher stopped")
}

// RegisterIngester wires a StatsIngester into the fan-out path.
// Every parsed log entry will be forwarded to the ingester via Send (non-blocking).
// This must be called before Start for the ingester to receive all entries.
func (w *LogWatcher) RegisterIngester(ing *StatsIngester) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ingester = ing
	logger.Log().Debug("StatsIngester registered with LogWatcher")
}

// RegisterSecurityNotifier wires a notifier for blocked proxied-host entries.
// This must be called before Start for the notifier to receive all entries.
func (w *LogWatcher) RegisterSecurityNotifier(n securityLogNotifier) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.notifier = n
}

// Subscribe adds a new subscriber and returns a channel for receiving log entries.
// The caller is responsible for calling Unsubscribe when done.
func (w *LogWatcher) Subscribe() <-chan models.SecurityLogEntry {
	w.mu.Lock()
	defer w.mu.Unlock()

	ch := make(chan models.SecurityLogEntry, 100)
	w.subscribers[ch] = struct{}{}
	logger.Log().WithField("subscriber_count", len(w.subscribers)).Debug("New subscriber added to LogWatcher")
	return ch
}

// Unsubscribe removes a subscriber channel.
func (w *LogWatcher) Unsubscribe(ch <-chan models.SecurityLogEntry) {
	w.mu.Lock()
	defer w.mu.Unlock()

	// Type assert to get the writable channel for map lookup
	// The channel passed in is receive-only, but we stored the bidirectional channel
	for subCh := range w.subscribers {
		// Compare the underlying channel - convert bidirectional to receive-only for comparison
		recvOnlyCh := (<-chan models.SecurityLogEntry)(subCh) //nolint:gocritic // Type conversion required for channel comparison
		if recvOnlyCh == ch {
			close(subCh)
			delete(w.subscribers, subCh)
			logger.Log().WithField("subscriber_count", len(w.subscribers)).Debug("Subscriber removed from LogWatcher")
			return
		}
	}
}

// broadcast counts a blocked entry, notifies the security notifier about a blocked proxied-host entry, then sends
// the entry to all subscribers and, if registered, to the StatsIngester.
// Non-blocking: if a subscriber's channel is full, the entry is dropped for that subscriber.
func (w *LogWatcher) broadcast(entry models.SecurityLogEntry) {
	// Counted once per entry, before the fan-out, so a full subscriber channel does not drop the count.
	if entry.Blocked {
		metrics.RecordBlockedEntry(entry.Source)
	}

	w.mu.RLock()
	notifier := w.notifier
	w.mu.RUnlock()

	// Called outside the lock: a notification may read the database.
	if notifier != nil && entry.Blocked && entry.Stage != "" {
		notifier.NotifyLogEntry(entry)
	}

	w.mu.RLock()
	defer w.mu.RUnlock()

	for ch := range w.subscribers {
		select {
		case ch <- entry:
			// Successfully sent
		default:
			// Channel is full, skip (prevents blocking other subscribers)
		}
	}

	// Fan-out to StatsIngester (non-blocking via Send).
	if w.ingester != nil {
		w.ingester.Send(entry)
	}
}

// tailFile continuously reads new entries from the log file.
// It handles file rotation and missing files gracefully.
func (w *LogWatcher) tailFile() {
	for {
		select {
		case <-w.ctx.Done():
			return
		default:
		}

		// Wait for file to exist
		if _, err := os.Stat(w.logPath); os.IsNotExist(err) {
			logger.Log().WithField("path", w.logPath).Debug("Log file not found, waiting...")
			time.Sleep(time.Second)
			continue
		}

		// Open the file
		file, err := os.Open(w.logPath)
		if err != nil {
			logger.Log().WithError(err).WithField("path", w.logPath).Error("Failed to open log file for tailing")
			time.Sleep(time.Second)
			continue
		}

		// Seek to end of file (we only want new entries)
		if _, err := file.Seek(0, io.SeekEnd); err != nil {
			logger.Log().WithError(err).Warn("Failed to seek to end of log file")
		}

		w.readLoop(file)
		if err := file.Close(); err != nil {
			logger.Log().WithError(err).Warn("Failed to close log file")
		}

		// Brief pause before reopening (handles log rotation)
		time.Sleep(time.Second)
	}
}

// readLoop reads lines from the file until EOF or error.
func (w *LogWatcher) readLoop(file *os.File) {
	reader := bufio.NewReader(file)
	for {
		select {
		case <-w.ctx.Done():
			return
		default:
		}

		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				// No new data, wait and retry
				time.Sleep(100 * time.Millisecond)
				continue
			}
			// File may have been rotated or truncated
			logger.Log().WithError(err).Debug("Error reading log file, will reopen")
			return
		}

		// Skip empty lines
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		entry := w.ParseLogEntry(line)
		if entry != nil {
			w.broadcast(*entry)
		}
	}
}

// ParseLogEntry converts a Caddy JSON log line into a SecurityLogEntry.
// Returns nil if the line cannot be parsed.
func (w *LogWatcher) ParseLogEntry(line string) *models.SecurityLogEntry {
	var caddyLog models.CaddyAccessLog
	if err := json.Unmarshal([]byte(line), &caddyLog); err != nil {
		logger.Log().WithError(err).WithField("line", line[:minInt(100, len(line))]).Debug("Failed to parse log line as JSON")
		return nil
	}

	// Convert Caddy timestamp (Unix float) to RFC3339
	timestamp := time.Unix(int64(caddyLog.Ts), int64((caddyLog.Ts-float64(int64(caddyLog.Ts)))*1e9))

	// Extract User-Agent from headers
	userAgent := ""
	if ua, ok := caddyLog.Request.Headers["User-Agent"]; ok && len(ua) > 0 {
		userAgent = ua[0]
	}

	entry := &models.SecurityLogEntry{
		Timestamp: timestamp.Format(time.RFC3339),
		Level:     caddyLog.Level,
		Logger:    caddyLog.Logger,
		ClientIP:  visitorAddress(caddyLog.Request.ClientIP, caddyLog.Request.RemoteIP),
		RemoteIP:  caddyLog.Request.RemoteIP,
		Method:    caddyLog.Request.Method,
		URI:       stripQueryToken(caddyLog.Request.URI),
		Status:    caddyLog.Status,
		Duration:  caddyLog.Duration,
		Size:      int64(caddyLog.Size),
		UserAgent: userAgent,
		Host:      caddyLog.Request.Host,
		Source:    "normal",
		Blocked:   false,
		Details:   make(map[string]any),
	}

	// Detect security events based on status codes and response headers
	w.detectSecurityEvent(entry, &caddyLog)

	return entry
}

// blockKindForStage maps a charon_stage mark written by a blocking handler of the generated config to the block
// source and reason recorded on the entry. Any other value, including an empty one, is not a block.
func blockKindForStage(stage string) (source, reason string, ok bool) {
	switch stage {
	case "address_block", "access_list":
		return "acl", "Access list denied", true
	case "crowdsec":
		return "crowdsec", "CrowdSec decision", true
	case "waf":
		return "waf", "WAF rule triggered", true
	case "rate_limit":
		return "ratelimit", "Rate limit exceeded", true
	case "request_filter":
		return filterSourceName, "Request matched a blocked pattern", true
	default:
		return "", "", false
	}
}

// detectSecurityEvent classifies the entry by the charon_stage mark, then marks Monitor matches on the requests that
// were not refused. A request is blocked when a blocking handler of Charon's own config answered it with 403 or 429;
// the status code alone never makes it a block, so an upstream's own refusal is ordinary traffic.
func (w *LogWatcher) detectSecurityEvent(entry *models.SecurityLogEntry, caddyLog *models.CaddyAccessLog) {
	entry.Stage = caddyLog.CharonStage
	classifySecurityEvent(entry, caddyLog)
	markWouldBlock(entry, caddyLog)
}

// classifySecurityEvent sets the block, source and level of an entry from its stage and status.
func classifySecurityEvent(entry *models.SecurityLogEntry, caddyLog *models.CaddyAccessLog) {
	if source, reason, ok := blockKindForStage(caddyLog.CharonStage); ok && (caddyLog.Status == 403 || caddyLog.Status == 429) {
		entry.Blocked = true
		entry.Source = source
		entry.Level = "warn"
		entry.BlockReason = reason
		if caddyLog.CharonStage == "request_filter" {
			blockFilterDetails(entry, caddyLog)
		}
		return
	}

	// Check for authentication failures
	if caddyLog.Status == 401 {
		entry.Level = "warn"
		entry.Source = "auth"
		entry.Details["auth_failure"] = true
		return
	}

	// Check for server errors
	if caddyLog.Status >= 500 {
		entry.Level = "error"
		return
	}

	// Normal traffic - set appropriate level based on status
	entry.Source = "normal"
	entry.Blocked = false
	if caddyLog.Status >= 400 {
		entry.Level = "warn"
	} else {
		entry.Level = "info"
	}
}

// minInt returns the minimum of two integers.
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// stripQueryToken removes the "token" query parameter from a request URI so that credentials passed in the query
// are never broadcast to log stream subscribers. A query that cannot be parsed is dropped entirely.
func stripQueryToken(uri string) string {
	path, rawQuery, hasQuery := strings.Cut(uri, "?")
	if !hasQuery {
		return uri
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return path
	}
	if !query.Has("token") {
		return uri
	}
	query.Del("token")
	if len(query) == 0 {
		return path
	}
	return path + "?" + query.Encode()
}

// visitorAddress returns the client address Caddy decided on (client_ip). Older or partial log lines carry only the
// connection address (remote_ip), which is then the best available value.
func visitorAddress(clientIP, remoteIP string) string {
	if clientIP != "" {
		return clientIP
	}
	return remoteIP
}
