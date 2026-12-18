package services

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// gatedRoundTripper is a fake transport. Each request signals started, then waits until the test
// opens the gate or the request context ends. It records the request URL and the request context's
// error at the moment the wait ends. A request whose context ended gets that error back.
type gatedRoundTripper struct {
	started chan struct{}
	gate    chan struct{}

	mu      sync.Mutex
	urls    []string
	ctxErrs []error
}

func newGatedRoundTripper() *gatedRoundTripper {
	return &gatedRoundTripper{started: make(chan struct{}, 16), gate: make(chan struct{})}
}

func (g *gatedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	g.mu.Lock()
	g.urls = append(g.urls, req.URL.String())
	g.mu.Unlock()
	g.started <- struct{}{}

	select {
	case <-g.gate:
	case <-req.Context().Done():
	}
	err := req.Context().Err()

	g.mu.Lock()
	g.ctxErrs = append(g.ctxErrs, err)
	g.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody, Header: make(http.Header)}, nil
}

// results returns the request context error recorded for each finished request, in order.
func (g *gatedRoundTripper) results() []error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]error(nil), g.ctxErrs...)
}

// delivered counts the requests that reached the gate with a live request context.
func (g *gatedRoundTripper) delivered() int {
	n := 0
	for _, err := range g.results() {
		if err == nil {
			n++
		}
	}
	return n
}

// requestedURLs returns the URL of each request that reached the transport.
func (g *gatedRoundTripper) requestedURLs() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.urls...)
}

// waitStarted blocks until n requests have reached the transport.
func (g *gatedRoundTripper) waitStarted(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		select {
		case <-g.started:
		case <-time.After(5 * time.Second):
			t.Fatalf("request %d of %d never reached the transport", i+1, n)
		}
	}
}

// roundTripFunc adapts a function to http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// gatedMailService is a MailServiceInterface whose SendEmail waits like gatedRoundTripper does.
type gatedMailService struct {
	started chan struct{}
	gate    chan struct{}

	mu      sync.Mutex
	ctxErrs []error
}

func newGatedMailService() *gatedMailService {
	return &gatedMailService{started: make(chan struct{}, 16), gate: make(chan struct{})}
}

func (m *gatedMailService) IsConfigured() bool { return true }

func (m *gatedMailService) SendEmail(ctx context.Context, _ []string, _, _ string) error {
	m.started <- struct{}{}
	select {
	case <-m.gate:
	case <-ctx.Done():
	}
	err := ctx.Err()

	m.mu.Lock()
	m.ctxErrs = append(m.ctxErrs, err)
	m.mu.Unlock()
	return err
}

func (m *gatedMailService) RenderNotificationEmail(string, EmailTemplateData) (string, error) {
	return "<p>rendered</p>", nil
}

func (m *gatedMailService) delivered() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, err := range m.ctxErrs {
		if err == nil {
			n++
		}
	}
	return n
}

// setSendTimeoutsForTest shortens the per-send and Web Push fan-out limits and restores them when the
// test ends. Do not combine with t.Parallel.
func setSendTimeoutsForTest(t *testing.T, send, fanOut time.Duration) {
	t.Helper()
	prevSend, prevFanOut := notificationSendTimeout.Load(), webPushFanOutTimeout.Load()
	notificationSendTimeout.Store(send)
	webPushFanOutTimeout.Store(fanOut)
	t.Cleanup(func() {
		notificationSendTimeout.Store(prevSend)
		webPushFanOutTimeout.Store(prevFanOut)
	})
}

func gatedDiscordProvider() models.NotificationProvider {
	return models.NotificationProvider{
		ID:               "discord-gated",
		Name:             "Ops Discord",
		Type:             "discord",
		URL:              "https://discord.com/api/webhooks/123456789/gated-token",
		Template:         "minimal",
		Enabled:          true,
		NotifyProxyHosts: true,
	}
}

// --- SendExternal: sends outlive the caller's context ---

func TestSendExternal_WebhookSendFinishesAfterCallerContextEnds(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := gatedDiscordProvider()
	require.NoError(t, db.Create(&provider).Error)

	rt := newGatedRoundTripper()
	svc := NewNotificationService(db, nil, WithNotifyTransportWrapper(newWebPushTestWrapper(rt)))

	ctx, cancel := context.WithCancel(context.Background())
	svc.SendExternal(ctx, "proxy_host", "Title", "Message", nil)
	rt.waitStarted(t, 1)
	cancel()
	close(rt.gate)

	require.Eventually(t, func() bool { return rt.delivered() == 1 }, 5*time.Second, 10*time.Millisecond,
		"send should reach the destination after the caller's context ended")
}

func TestSendExternal_EmailSendFinishesAfterCallerContextEnds(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := models.NotificationProvider{
		ID:               "email-gated",
		Name:             "Ops Email",
		Type:             "email",
		URL:              "ops@example.com",
		Enabled:          true,
		NotifyProxyHosts: true,
	}
	require.NoError(t, db.Create(&provider).Error)
	// Email dispatch is behind a feature flag that defaults to off.
	require.NoError(t, db.AutoMigrate(&models.Setting{}))
	require.NoError(t, db.Create(&models.Setting{Key: FlagEmailServiceEnabled, Value: "true"}).Error)

	mail := newGatedMailService()
	svc := NewNotificationService(db, mail)

	ctx, cancel := context.WithCancel(context.Background())
	svc.SendExternal(ctx, "proxy_host", "Title", "Message", nil)
	<-mail.started
	cancel()
	close(mail.gate)

	require.Eventually(t, func() bool { return mail.delivered() == 1 }, 5*time.Second, 10*time.Millisecond,
		"email should be sent after the caller's context ended")
}

func TestSendExternal_WebPushSendsFinishAfterCallerContextEnds(t *testing.T) {
	db := setupWebPushAdapterTestDB(t)
	provider := validWebPushProvider(t)
	provider.NotifyProxyHosts = true
	require.NoError(t, db.Create(&provider).Error)

	p256dhA, authA := validSubscriberKeys(t)
	p256dhB, authB := validSubscriberKeys(t)
	subA := models.WebPushSubscription{ProviderID: provider.ID, UserID: "u1", Endpoint: "https://push.example.net/a", P256dh: p256dhA, LegacyAuth: authA}
	subB := models.WebPushSubscription{ProviderID: provider.ID, UserID: "u2", Endpoint: "https://push.example.net/b", P256dh: p256dhB, LegacyAuth: authB}
	require.NoError(t, db.Create(&subA).Error)
	require.NoError(t, db.Create(&subB).Error)

	rt := newGatedRoundTripper()
	svc := NewNotificationService(db, nil, WithNotifyTransportWrapper(newWebPushTestWrapper(rt)))

	ctx, cancel := context.WithCancel(context.Background())
	svc.SendExternal(ctx, "proxy_host", "Title", "Message", nil)
	rt.waitStarted(t, 1)
	cancel()
	close(rt.gate)

	require.Eventually(t, func() bool { return rt.delivered() == 2 }, 5*time.Second, 10*time.Millisecond,
		"both subscriptions should be reached after the caller's context ended")
}

func TestSendExternal_SendKeepsCallerValues(t *testing.T) {
	type ctxKey struct{}
	db := setupNotificationTestDB(t)
	provider := gatedDiscordProvider()
	require.NoError(t, db.Create(&provider).Error)

	values := make(chan any, 1)
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		values <- req.Context().Value(ctxKey{})
		return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody, Header: make(http.Header)}, nil
	})
	svc := NewNotificationService(db, nil, WithNotifyTransportWrapper(newWebPushTestWrapper(rt)))

	ctx := context.WithValue(context.Background(), ctxKey{}, "request-scoped")
	svc.SendExternal(ctx, "proxy_host", "Title", "Message", nil)

	select {
	case got := <-values:
		assert.Equal(t, "request-scoped", got)
	case <-time.After(5 * time.Second):
		t.Fatal("send never reached the transport")
	}
}

// --- SendExternal: per-send time limit and service lifetime ---

func TestSendExternal_SendStopsAtTimeLimit(t *testing.T) {
	setSendTimeoutsForTest(t, 50*time.Millisecond, webPushFanOutTimeout.Load())
	db := setupNotificationTestDB(t)
	provider := gatedDiscordProvider()
	require.NoError(t, db.Create(&provider).Error)

	rt := newGatedRoundTripper() // gate never opens: only the time limit ends the send
	svc := NewNotificationService(db, nil, WithNotifyTransportWrapper(newWebPushTestWrapper(rt)))

	svc.SendExternal(context.Background(), "proxy_host", "Title", "Message", nil)

	require.Eventually(t, func() bool { return len(rt.results()) == 1 }, 5*time.Second, 5*time.Millisecond)
	assert.ErrorIs(t, rt.results()[0], context.DeadlineExceeded)
}

func TestSendExternal_SendStopsWhenServiceLifetimeEnds(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := gatedDiscordProvider()
	require.NoError(t, db.Create(&provider).Error)

	lifetime, endLifetime := context.WithCancel(context.Background())
	defer endLifetime()
	rt := newGatedRoundTripper()
	svc := NewNotificationService(db, nil, WithNotifyTransportWrapper(newWebPushTestWrapper(rt)), WithLifetime(lifetime))

	svc.SendExternal(context.Background(), "proxy_host", "Title", "Message", nil)
	rt.waitStarted(t, 1)
	endLifetime()

	require.Eventually(t, func() bool { return len(rt.results()) == 1 }, 5*time.Second, 5*time.Millisecond)
	assert.ErrorIs(t, rt.results()[0], context.Canceled)
}

func TestSendExternal_SendStopsWhenServiceLifetimeAlreadyEnded(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := gatedDiscordProvider()
	require.NoError(t, db.Create(&provider).Error)

	lifetime, endLifetime := context.WithCancel(context.Background())
	endLifetime()
	rt := newGatedRoundTripper()
	svc := NewNotificationService(db, nil, WithNotifyTransportWrapper(newWebPushTestWrapper(rt)), WithLifetime(lifetime))

	svc.SendExternal(context.Background(), "proxy_host", "Title", "Message", nil)

	require.Eventually(t, func() bool { return len(rt.results()) == 1 }, 5*time.Second, 5*time.Millisecond)
	assert.ErrorIs(t, rt.results()[0], context.Canceled)
}

// TestDetachedSendBase_KeepsValuesAndEndsWithRelease covers the base context on its own: it keeps the
// caller's values, ignores the caller's cancellation, and ends when release runs.
func TestDetachedSendBase_KeepsValuesAndEndsWithRelease(t *testing.T) {
	type ctxKey struct{}
	lifetime, endLifetime := context.WithCancel(context.Background())
	defer endLifetime()
	svc := NewNotificationService(nil, nil, WithLifetime(lifetime))

	caller, cancelCaller := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "v"))
	base, release := svc.detachedSendBase(caller)
	cancelCaller()

	assert.NoError(t, base.Err(), "caller cancellation must not end the base")
	assert.Equal(t, "v", base.Value(ctxKey{}))

	release()
	assert.ErrorIs(t, base.Err(), context.Canceled, "release ends the base")
	endLifetime() // registration already dropped; ending the lifetime afterwards must be harmless
}

// --- dispatchWebPushViaNotify: total fan-out limit ---

func TestDispatchWebPushViaNotify_FanOutStopsAtTotalLimit(t *testing.T) {
	setSendTimeoutsForTest(t, notificationSendTimeout.Load(), 100*time.Millisecond)
	db := setupWebPushAdapterTestDB(t)
	provider := validWebPushProvider(t)
	require.NoError(t, db.Create(&provider).Error)

	var subs []models.WebPushSubscription
	for _, name := range []string{"a", "b", "c"} {
		p256dh, auth := validSubscriberKeys(t)
		sub := models.WebPushSubscription{ProviderID: provider.ID, UserID: "u-" + name, Endpoint: "https://push.example.net/" + name, P256dh: p256dh, LegacyAuth: auth}
		require.NoError(t, db.Create(&sub).Error)
		subs = append(subs, sub)
	}

	rt := newGatedRoundTripper() // the first send never finishes; only the fan-out limit ends it
	svc := NewNotificationService(db, nil, WithNotifyTransportWrapper(newWebPushTestWrapper(rt)))

	svc.dispatchWebPushViaNotify(context.Background(), provider, "test", "Title", "Message", nil)

	assert.Equal(t, []string{subs[0].Endpoint}, rt.requestedURLs(), "later subscriptions are not reached")
	require.Len(t, rt.results(), 1)
	assert.ErrorIs(t, rt.results()[0], context.DeadlineExceeded)

	var first, second, third models.WebPushSubscription
	require.NoError(t, db.First(&first, "id = ?", subs[0].ID).Error)
	require.NoError(t, db.First(&second, "id = ?", subs[1].ID).Error)
	require.NoError(t, db.First(&third, "id = ?", subs[2].ID).Error)
	assert.Equal(t, 1, first.FailureCount, "the send that ran out of time counts as a failure")
	assert.Equal(t, 0, second.FailureCount, "a subscription skipped at the total limit is not a failure")
	assert.Equal(t, 0, third.FailureCount, "a subscription skipped at the total limit is not a failure")
}

// --- recordWebPushSendResult: cancelled sends do not count as failures ---

func TestRecordWebPushSendResult_CancelledSendIsNotCountedAsFailure(t *testing.T) {
	db := setupWebPushAdapterTestDB(t)
	provider := models.NotificationProvider{ID: "p-cancel", Type: "webpush"}
	require.NoError(t, db.Create(&provider).Error)
	// One failure below the prune threshold: a counted failure would prune the row.
	sub := models.WebPushSubscription{
		ProviderID:   provider.ID,
		UserID:       "u1",
		Endpoint:     "https://push.example.net/cancel",
		P256dh:       "x",
		LegacyAuth:   "y",
		FailureCount: webpushMaxConsecutiveFailures - 1,
	}
	require.NoError(t, db.Create(&sub).Error)

	svc := NewNotificationService(db, nil)
	svc.recordWebPushSendResult(sub, fmt.Errorf("failed to send web push: %w", context.Canceled))

	var reloaded models.WebPushSubscription
	require.NoError(t, db.First(&reloaded, "id = ?", sub.ID).Error, "subscription must not be pruned")
	assert.Equal(t, webpushMaxConsecutiveFailures-1, reloaded.FailureCount)
	assert.Nil(t, reloaded.LastFailureAt)
}

func TestRecordWebPushSendResult_DeadlineStillCountsAsFailure(t *testing.T) {
	db := setupWebPushAdapterTestDB(t)
	provider := models.NotificationProvider{ID: "p-deadline", Type: "webpush"}
	require.NoError(t, db.Create(&provider).Error)
	sub := models.WebPushSubscription{
		ProviderID:   provider.ID,
		UserID:       "u1",
		Endpoint:     "https://push.example.net/deadline",
		P256dh:       "x",
		LegacyAuth:   "y",
		FailureCount: 2,
	}
	require.NoError(t, db.Create(&sub).Error)

	svc := NewNotificationService(db, nil)
	svc.recordWebPushSendResult(sub, fmt.Errorf("failed to send web push: %w", context.DeadlineExceeded))

	var reloaded models.WebPushSubscription
	require.NoError(t, db.First(&reloaded, "id = ?", sub.ID).Error)
	assert.Equal(t, 3, reloaded.FailureCount)
	assert.NotNil(t, reloaded.LastFailureAt)
}
