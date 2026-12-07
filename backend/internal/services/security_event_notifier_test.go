package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSecuritySender records every SendExternal call the notifier makes.
type fakeSecuritySender struct {
	mu    sync.Mutex
	calls []securitySend
}

type securitySend struct {
	eventType string
	title     string
	message   string
}

func (f *fakeSecuritySender) SendExternal(_ context.Context, eventType, title, message string, _ map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, securitySend{eventType: eventType, title: title, message: message})
}

func (f *fakeSecuritySender) sent() []securitySend {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]securitySend(nil), f.calls...)
}

// fakeSecurityClock is a manually advanced clock for the notifier.
type fakeSecurityClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeSecurityClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeSecurityClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fakeSecuritySubscriptions returns a settable subscription set and counts reads.
type fakeSecuritySubscriptions struct {
	mu    sync.Mutex
	value SecurityEventSubscriptions
	err   error
	reads int
}

func (f *fakeSecuritySubscriptions) read() (SecurityEventSubscriptions, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.value, f.err
}

func (f *fakeSecuritySubscriptions) set(v SecurityEventSubscriptions) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.value = v
}

func (f *fakeSecuritySubscriptions) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeSecuritySubscriptions) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

type notifierHarness struct {
	notifier *SecurityEventNotifier
	sender   *fakeSecuritySender
	subs     *fakeSecuritySubscriptions
	clock    *fakeSecurityClock
}

func newNotifierHarness(t *testing.T, subs SecurityEventSubscriptions) *notifierHarness {
	t.Helper()
	h := &notifierHarness{
		sender: &fakeSecuritySender{},
		subs:   &fakeSecuritySubscriptions{value: subs},
		clock:  &fakeSecurityClock{now: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)},
	}
	h.notifier = NewSecurityEventNotifier(h.sender, h.subs.read,
		WithSecurityEventClock(h.clock.Now),
		WithSecurityEventIntervals(time.Minute, 5*time.Minute),
		WithSecurityEventSubscriptionTTL(5*time.Second),
	)
	return h
}

func charonACLNotice() SecurityNotice {
	return SecurityNotice{
		Kind:     NotificationEventSecurityACL,
		Origin:   SecurityNoticeCharon,
		ClientIP: "192.0.2.10",
		ListName: "Office",
	}
}

func proxiedNotice(kind, host string) SecurityNotice {
	return SecurityNotice{
		Kind:     kind,
		Origin:   SecurityNoticeProxiedHost,
		ClientIP: "192.0.2.20",
		Host:     host,
	}
}

func proxiedWAFNotice() SecurityNotice {
	return proxiedNotice(NotificationEventSecurityWAF, "app.example.com")
}

const groupedSuffix = " %d more of this kind since the last notification."

func TestSecurityEventNotifier_OneNotificationPerKindPerInterval(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{ACL: true})

	h.notifier.Notify(context.Background(), charonACLNotice())
	h.clock.Advance(10 * time.Second)
	h.notifier.Notify(context.Background(), charonACLNotice())
	h.clock.Advance(51 * time.Second)
	h.notifier.Notify(context.Background(), charonACLNotice())

	sent := h.sender.sent()
	require.Len(t, sent, 2)
	assert.Equal(t, NotificationEventSecurityACL, sent[0].eventType)
	assert.Equal(t, "Access list refused a request", sent[0].title)
	assert.Equal(t, `Access list "Office" refused a request from 192.0.2.10 to Charon.`, sent[0].message)
	assert.Equal(t,
		`Access list "Office" refused a request from 192.0.2.10 to Charon.`+fmt.Sprintf(groupedSuffix, 1),
		sent[1].message)
}

func TestSecurityEventNotifier_ManyEventsInOneInstantSendOnce(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{WAF: true})

	for range 1000 {
		h.notifier.Notify(context.Background(), proxiedWAFNotice())
	}
	require.Len(t, h.sender.sent(), 1)

	h.clock.Advance(5*time.Minute + time.Second)
	h.notifier.Notify(context.Background(), proxiedWAFNotice())
	sent := h.sender.sent()
	require.Len(t, sent, 2)
	assert.True(t, strings.HasSuffix(sent[1].message, fmt.Sprintf(groupedSuffix, 999)), sent[1].message)
}

func TestSecurityEventNotifier_ProxiedHostIntervalIsFiveMinutes(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{WAF: true})

	h.notifier.Notify(context.Background(), proxiedWAFNotice())
	h.clock.Advance(2 * time.Minute)
	h.notifier.Notify(context.Background(), proxiedWAFNotice())
	h.clock.Advance(3*time.Minute + time.Second)
	h.notifier.Notify(context.Background(), proxiedWAFNotice())

	sent := h.sender.sent()
	require.Len(t, sent, 2)
	assert.Equal(t,
		"The web application firewall blocked a request from 192.0.2.20 to app.example.com."+fmt.Sprintf(groupedSuffix, 1),
		sent[1].message)
}

func TestSecurityEventNotifier_OriginsAreGroupedSeparately(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{ACL: true})

	h.notifier.Notify(context.Background(), charonACLNotice())
	h.notifier.Notify(context.Background(), proxiedNotice(NotificationEventSecurityACL, "app.example.com"))

	assert.Len(t, h.sender.sent(), 2)
}

func TestSecurityEventNotifier_DropsNoticesItCannotSend(t *testing.T) {
	subs := SecurityEventSubscriptions{WAF: true, ACL: true}
	ctx := context.Background()

	t.Run("nil notifier", func(t *testing.T) {
		var n *SecurityEventNotifier
		assert.NotPanics(t, func() { n.Notify(ctx, proxiedWAFNotice()) })
	})

	t.Run("nil sender", func(t *testing.T) {
		n := NewSecurityEventNotifier(nil, func() (SecurityEventSubscriptions, error) { return subs, nil })
		assert.NotPanics(t, func() { n.Notify(ctx, proxiedWAFNotice()) })
	})

	t.Run("nil subscriptions", func(t *testing.T) {
		sender := &fakeSecuritySender{}
		n := NewSecurityEventNotifier(sender, nil)
		assert.NotPanics(t, func() { n.Notify(ctx, proxiedWAFNotice()) })
		assert.Empty(t, sender.sent())
	})

	t.Run("unknown kind", func(t *testing.T) {
		h := newNotifierHarness(t, subs)
		h.notifier.Notify(ctx, SecurityNotice{Kind: "security_unknown", Origin: SecurityNoticeProxiedHost, Host: "a.example.com"})
		assert.Empty(t, h.sender.sent())
	})

	t.Run("zero origin", func(t *testing.T) {
		h := newNotifierHarness(t, subs)
		h.notifier.Notify(ctx, SecurityNotice{Kind: NotificationEventSecurityWAF, Host: "a.example.com"})
		assert.Empty(t, h.sender.sent())
	})

	t.Run("Charon origin with a proxied-only kind", func(t *testing.T) {
		h := newNotifierHarness(t, subs)
		h.notifier.Notify(ctx, SecurityNotice{Kind: NotificationEventSecurityWAF, Origin: SecurityNoticeCharon})
		assert.Empty(t, h.sender.sent())
	})
}

func TestSecurityEventNotifier_UnsubscribedKindLeavesTheBucketUntouched(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{ACL: true})
	ctx := context.Background()

	for range 50 {
		h.notifier.Notify(ctx, proxiedWAFNotice())
	}
	assert.Empty(t, h.sender.sent())
	assert.Empty(t, h.notifier.buckets, "an unsubscribed kind must not create a grouping bucket")

	h.clock.Advance(6 * time.Second)
	h.subs.set(SecurityEventSubscriptions{WAF: true})
	h.notifier.Notify(ctx, proxiedWAFNotice())

	sent := h.sender.sent()
	require.Len(t, sent, 1)
	assert.Equal(t,
		"The web application firewall blocked a request from 192.0.2.20 to app.example.com.",
		sent[0].message, "no grouped count from events that arrived while nobody received the kind")
}

func TestSecurityEventNotifier_ReadsSubscriptionsOncePerTTL(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{})
	ctx := context.Background()

	for range 100 {
		h.notifier.Notify(ctx, proxiedWAFNotice())
	}
	assert.Equal(t, 1, h.subs.readCount())

	h.clock.Advance(5 * time.Second)
	h.notifier.Notify(ctx, proxiedWAFNotice())
	assert.Equal(t, 2, h.subs.readCount())
}

func TestSecurityEventNotifier_UntickedKindDropsItsGroupedCount(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{ACL: true})
	ctx := context.Background()

	h.notifier.Notify(ctx, charonACLNotice()) // 0 s: sent
	h.clock.Advance(10 * time.Second)
	h.notifier.Notify(ctx, charonACLNotice()) // 10 s: grouped
	h.clock.Advance(10 * time.Second)         // 20 s: box unticked
	h.subs.set(SecurityEventSubscriptions{})
	h.clock.Advance(10 * time.Second) // 30 s: refresh drops the bucket, nothing sent
	h.notifier.Notify(ctx, charonACLNotice())
	h.clock.Advance(40 * time.Second) // 70 s: box ticked again
	h.subs.set(SecurityEventSubscriptions{ACL: true})
	h.clock.Advance(time.Second) // 71 s
	h.notifier.Notify(ctx, charonACLNotice())

	sent := h.sender.sent()
	require.Len(t, sent, 2)
	assert.Equal(t, `Access list "Office" refused a request from 192.0.2.10 to Charon.`, sent[1].message)
}

func TestSecurityEventNotifier_SubscriptionReadErrorKeepsPreviousValue(t *testing.T) {
	h := newNotifierHarness(t, SecurityEventSubscriptions{WAF: true})
	ctx := context.Background()

	h.notifier.Notify(ctx, proxiedWAFNotice())
	require.Len(t, h.sender.sent(), 1)

	h.subs.setErr(errors.New("database unavailable"))
	h.clock.Advance(5*time.Minute + time.Second)
	h.notifier.Notify(ctx, proxiedWAFNotice())
	assert.Len(t, h.sender.sent(), 2, "the previous subscription set still applies")

	empty := newNotifierHarness(t, SecurityEventSubscriptions{})
	empty.subs.setErr(errors.New("database unavailable"))
	assert.NotPanics(t, func() { empty.notifier.Notify(ctx, proxiedWAFNotice()) })
	assert.Empty(t, empty.sender.sent(), "with no previous value, nothing is sent")
}

func TestSecurityEventNotifier_NoticeTextFollowsFieldRules(t *testing.T) {
	longHost := strings.Repeat("a", 300)
	cases := []struct {
		name   string
		notice SecurityNotice
		want   string
	}{
		{
			name:   "IPv6 host with port",
			notice: proxiedNotice(NotificationEventSecurityWAF, "[2001:db8::1]:8443"),
			want:   "The web application firewall blocked a request from 192.0.2.20 to [2001:db8::1].",
		},
		{
			name:   "IPv6 host in brackets without port",
			notice: proxiedNotice(NotificationEventSecurityWAF, "[2001:db8::1]"),
			want:   "The web application firewall blocked a request from 192.0.2.20 to [2001:db8::1].",
		},
		{
			name:   "host with port is shown without the port",
			notice: proxiedNotice(NotificationEventSecurityWAF, "example.com:8443"),
			want:   "The web application firewall blocked a request from 192.0.2.20 to example.com.",
		},
		{
			name:   "host is lower-cased",
			notice: proxiedNotice(NotificationEventSecurityWAF, "EXAMPLE.com"),
			want:   "The web application firewall blocked a request from 192.0.2.20 to example.com.",
		},
		{
			name:   "characters outside the host set are dropped",
			notice: proxiedNotice(NotificationEventSecurityWAF, "ex@mple<.com>"),
			want:   "The web application firewall blocked a request from 192.0.2.20 to exmple.com.",
		},
		{
			name:   "host is capped",
			notice: proxiedNotice(NotificationEventSecurityWAF, longHost),
			want:   "The web application firewall blocked a request from 192.0.2.20 to " + strings.Repeat("a", 253) + ".",
		},
		{
			name:   "empty host",
			notice: proxiedNotice(NotificationEventSecurityWAF, ""),
			want:   "The web application firewall blocked a request from 192.0.2.20 to a proxied host.",
		},
		{
			name: "unparseable client address",
			notice: SecurityNotice{
				Kind: NotificationEventSecurityWAF, Origin: SecurityNoticeProxiedHost,
				ClientIP: "not-an-ip", Host: "a.example.com",
			},
			want: "The web application firewall blocked a request from an unknown address to a.example.com.",
		},
		{
			name: "IPv6 client address in canonical form",
			notice: SecurityNotice{
				Kind: NotificationEventSecurityWAF, Origin: SecurityNoticeProxiedHost,
				ClientIP: "2001:0db8:0000::0001", Host: "a.example.com",
			},
			want: "The web application firewall blocked a request from 2001:db8::1 to a.example.com.",
		},
		{
			name: "named access list keeps allowed characters only",
			notice: SecurityNotice{
				Kind: NotificationEventSecurityACL, Origin: SecurityNoticeCharon,
				ClientIP: "192.0.2.10", ListName: "Office (VPN) 1.0 <x>",
			},
			want: `Access list "Office (VPN) 1.0 x" refused a request from 192.0.2.10 to Charon.`,
		},
		{
			name:   "IPv4 host with port",
			notice: proxiedNotice(NotificationEventSecurityWAF, "198.51.100.7:8443"),
			want:   "The web application firewall blocked a request from 192.0.2.20 to 198.51.100.7.",
		},
		{
			name: "access list name is capped",
			notice: SecurityNotice{
				Kind: NotificationEventSecurityACL, Origin: SecurityNoticeCharon,
				ClientIP: "192.0.2.10", ListName: strings.Repeat("b", 100),
			},
			want: `Access list "` + strings.Repeat("b", securityListNameMaxLen) + `" refused a request from 192.0.2.10 to Charon.`,
		},
		{
			name: "empty access list name",
			notice: SecurityNotice{
				Kind: NotificationEventSecurityACL, Origin: SecurityNoticeCharon, ClientIP: "192.0.2.10",
			},
			want: "Access list refused a request from 192.0.2.10 to Charon.",
		},
		{
			name: "address block",
			notice: SecurityNotice{
				Kind: NotificationEventSecurityACL, Origin: SecurityNoticeProxiedHost,
				ClientIP: "192.0.2.30", Host: "a.example.com", Address: true,
			},
			want: "An address block refused a request from 192.0.2.30 to a.example.com.",
		},
		{
			name:   "rate limit",
			notice: proxiedNotice(NotificationEventSecurityRateLimit, "a.example.com"),
			want:   "The rate limit refused a request from 192.0.2.20 to a.example.com.",
		},
		{
			name:   "CrowdSec",
			notice: proxiedNotice(NotificationEventSecurityCrowdSec, "a.example.com"),
			want:   "CrowdSec blocked a request from 192.0.2.20 to a.example.com.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newNotifierHarness(t, SecurityEventSubscriptions{WAF: true, ACL: true, RateLimit: true, CrowdSec: true})
			h.notifier.Notify(context.Background(), tc.notice)
			sent := h.sender.sent()
			require.Len(t, sent, 1)
			assert.Equal(t, tc.want, sent[0].message)
		})
	}
}
