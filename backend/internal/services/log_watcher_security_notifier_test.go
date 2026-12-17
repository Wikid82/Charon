package services

import (
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// recordingLogNotifier stands in for the security event notifier on the log watcher path.
type recordingLogNotifier struct {
	mu      sync.Mutex
	entries []models.SecurityLogEntry
}

func (r *recordingLogNotifier) NotifyLogEntry(entry models.SecurityLogEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, entry)
}

func (r *recordingLogNotifier) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

func proxiedBlockEntry(stage string) models.SecurityLogEntry {
	return models.SecurityLogEntry{
		ClientIP: "192.0.2.20",
		Host:     "app.example.com",
		Status:   http.StatusForbidden,
		Blocked:  true,
		Source:   "waf",
		Stage:    stage,
	}
}

// TestLogWatcherBroadcast_NotifiesBlockedProxiedRequests describes the hook: a blocked entry marked by a blocking
// stage reaches the notifier once, and the entry still reaches the subscribers.
func TestLogWatcherBroadcast_NotifiesBlockedProxiedRequests(t *testing.T) {
	watcher := NewLogWatcher(t.TempDir() + "/access.log")
	t.Cleanup(watcher.Stop)
	ch := watcher.Subscribe()
	t.Cleanup(func() { watcher.Unsubscribe(ch) })

	notifier := &recordingLogNotifier{}
	watcher.RegisterSecurityNotifier(notifier)

	watcher.broadcast(proxiedBlockEntry("waf"))

	require.Equal(t, 1, notifier.count())
	assert.Equal(t, "waf", notifier.entries[0].Stage)
	assert.Len(t, ch, 1, "the entry still reaches subscribers")
}

// TestLogWatcherBroadcast_UpstreamAnswersAreNotNotified describes that an upstream's own refusal, or any entry without
// a blocking stage, never reaches the notifier.
func TestLogWatcherBroadcast_UpstreamAnswersAreNotNotified(t *testing.T) {
	watcher := NewLogWatcher(t.TempDir() + "/access.log")
	t.Cleanup(watcher.Stop)

	notifier := &recordingLogNotifier{}
	watcher.RegisterSecurityNotifier(notifier)

	watcher.broadcast(models.SecurityLogEntry{Host: "app.example.com", Status: 429, Stage: "upstream"})
	watcher.broadcast(models.SecurityLogEntry{Host: "app.example.com", Status: 403, Stage: "upstream"})
	watcher.broadcast(models.SecurityLogEntry{Host: "app.example.com", Status: 403, Stage: "custom"})
	watcher.broadcast(models.SecurityLogEntry{Host: "app.example.com", Status: 403})

	assert.Equal(t, 0, notifier.count())
}

// TestLogWatcherBroadcast_CharonInterfaceBehindItselfNotifiesOnce describes the Charon-origin dedup: a management
// refusal reached through a proxy host that points at Charon is answered behind the reverse proxy, so its log entry
// carries the upstream stage and sends nothing. The management notice is the only notification for that refusal.
func TestLogWatcherBroadcast_CharonInterfaceBehindItselfNotifiesOnce(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{ACL: true})
	watcher := NewLogWatcher(t.TempDir() + "/access.log")
	t.Cleanup(watcher.Stop)
	watcher.RegisterSecurityNotifier(h.notifier)

	watcher.broadcast(models.SecurityLogEntry{
		ClientIP: "192.0.2.10",
		Host:     "charon.example.com",
		Status:   403,
		Blocked:  false,
		Stage:    "upstream",
	})
	h.notifier.Notify(t.Context(), charonACLNotice())

	sent := h.sender.sent()
	require.Len(t, sent, 1)
	assert.Equal(t, NotificationEventSecurityACL, sent[0].eventType)
	assert.Equal(t, `Access list "Office" refused a request from 192.0.2.10 to Charon.`, sent[0].message)
}

// TestLogWatcherRegisterSecurityNotifier_NilNotifierIsIgnored describes that a nil notifier, including a typed nil
// pointer, leaves blocked entries unnotified without panicking.
func TestLogWatcherRegisterSecurityNotifier_NilNotifierIsIgnored(t *testing.T) {
	watcher := NewLogWatcher(t.TempDir() + "/access.log")
	t.Cleanup(watcher.Stop)

	watcher.RegisterSecurityNotifier(nil)
	assert.NotPanics(t, func() { watcher.broadcast(proxiedBlockEntry("waf")) })

	var typedNil *SecurityEventNotifier
	watcher.RegisterSecurityNotifier(typedNil)
	assert.NotPanics(t, func() { watcher.broadcast(proxiedBlockEntry("waf")) })
}

// TestSecurityEventNotifier_NotifyLogEntryMapsStagesToKinds describes the stage to kind mapping for proxied hosts.
func TestSecurityEventNotifier_NotifyLogEntryMapsStagesToKinds(t *testing.T) {
	tests := []struct {
		name      string
		stage     string
		wantKind  string
		wantTitle string
		wantMsg   string
	}{
		{
			name:      "waf",
			stage:     "waf",
			wantKind:  NotificationEventSecurityWAF,
			wantTitle: "Web application firewall blocked a request",
			wantMsg:   "The web application firewall blocked a request from 192.0.2.20 to app.example.com.",
		},
		{
			name:      "crowdsec",
			stage:     "crowdsec",
			wantKind:  NotificationEventSecurityCrowdSec,
			wantTitle: "CrowdSec blocked a request",
			wantMsg:   "CrowdSec blocked a request from 192.0.2.20 to app.example.com.",
		},
		{
			name:      "rate limit",
			stage:     "rate_limit",
			wantKind:  NotificationEventSecurityRateLimit,
			wantTitle: "Rate limit reached",
			wantMsg:   "The rate limit refused a request from 192.0.2.20 to app.example.com.",
		},
		{
			name:      "access list",
			stage:     "access_list",
			wantKind:  NotificationEventSecurityACL,
			wantTitle: "Access list refused a request",
			wantMsg:   "An access list refused a request from 192.0.2.20 to app.example.com.",
		},
		{
			name:      "address block",
			stage:     "address_block",
			wantKind:  NotificationEventSecurityACL,
			wantTitle: "Address block refused a request",
			wantMsg:   "An address block refused a request from 192.0.2.20 to app.example.com.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newNotifierHarness(t, SecurityEventSubscriptions{WAF: true, ACL: true, RateLimit: true, CrowdSec: true})

			h.notifier.NotifyLogEntry(proxiedBlockEntry(tt.stage))

			sent := h.sender.sent()
			require.Len(t, sent, 1)
			assert.Equal(t, tt.wantKind, sent[0].eventType)
			assert.Equal(t, tt.wantTitle, sent[0].title)
			assert.Equal(t, tt.wantMsg, sent[0].message)
		})
	}
}

// TestSecurityEventNotifier_NotifyLogEntryUsesCheckedFieldsOnly describes that the path, query and free-text fields of
// a log entry never reach the notification, and that the host is filtered by the host rules.
func TestSecurityEventNotifier_NotifyLogEntryUsesCheckedFieldsOnly(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{WAF: true})

	h.notifier.NotifyLogEntry(models.SecurityLogEntry{
		ClientIP:  "192.0.2.20",
		Host:      "APP.example.com:8443",
		URI:       "/private/path?session=abc123",
		UserAgent: "probe <@everyone>",
		Method:    "POST",
		Status:    403,
		Blocked:   true,
		Stage:     "waf",
	})

	sent := h.sender.sent()
	require.Len(t, sent, 1)
	assert.Equal(t, "The web application firewall blocked a request from 192.0.2.20 to app.example.com.", sent[0].message)
	assert.NotContains(t, sent[0].message, "private")
	assert.NotContains(t, sent[0].message, "session")
	assert.NotContains(t, sent[0].message, "everyone")
}

// TestSecurityEventNotifier_NotifyLogEntryUnmarkedStageSendsNothing describes that only the five blocking stages are
// notified; the upstream, custom and unmarked stages never are.
func TestSecurityEventNotifier_NotifyLogEntryUnmarkedStageSendsNothing(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{WAF: true, ACL: true, RateLimit: true, CrowdSec: true})

	for _, stage := range []string{"", "upstream", "custom", "unknown"} {
		h.notifier.NotifyLogEntry(proxiedBlockEntry(stage))
	}

	assert.Empty(t, h.sender.sent())
}

// TestSecurityEventNotifier_NotifyLogEntryUnblockedEntrySendsNothing describes that an entry not counted as blocked is
// never notified, whatever its stage.
func TestSecurityEventNotifier_NotifyLogEntryUnblockedEntrySendsNothing(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{WAF: true, ACL: true, RateLimit: true, CrowdSec: true})

	entry := proxiedBlockEntry("waf")
	entry.Blocked = false
	h.notifier.NotifyLogEntry(entry)

	assert.Empty(t, h.sender.sent())
}

// TestSecurityEventNotifier_NotifyLogEntryNilReceiverIsSafe describes that a nil notifier ignores log entries.
func TestSecurityEventNotifier_NotifyLogEntryNilReceiverIsSafe(t *testing.T) {
	var n *SecurityEventNotifier
	assert.NotPanics(t, func() { n.NotifyLogEntry(proxiedBlockEntry("waf")) })
}

// TestLogWatcherBroadcast_ConcurrentBlocksAreGrouped describes concurrent blocked entries from the log path: one
// notification per kind and interval, with the log path and the notifier sharing state safely.
func TestLogWatcherBroadcast_ConcurrentBlocksAreGrouped(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{WAF: true})
	watcher := NewLogWatcher(t.TempDir() + "/access.log")
	t.Cleanup(watcher.Stop)
	watcher.RegisterSecurityNotifier(h.notifier)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				watcher.broadcast(proxiedBlockEntry("waf"))
			}
		}()
	}
	wg.Wait()

	assert.Len(t, h.sender.sent(), 1)
}
