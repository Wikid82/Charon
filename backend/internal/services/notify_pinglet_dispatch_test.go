package services

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	notify "github.com/styxworks/hermes"
	"github.com/styxworks/hermes/transport"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
)

// pingletCapture records the single request a Pinglet test server receives.
type pingletCapture struct {
	mu     sync.Mutex
	hits   int
	method string
	path   string
	auth   string
	ctype  string
	body   []byte
}

func (c *pingletCapture) record(r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hits++
	c.method = r.Method
	c.path = r.URL.Path
	c.auth = r.Header.Get("Authorization")
	c.ctype = r.Header.Get("Content-Type")
	c.body, _ = io.ReadAll(r.Body)
}

func (c *pingletCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits
}

// parsedBody decodes the captured body as JSON so comparisons ignore key order and spacing.
func (c *pingletCapture) parsedBody(t *testing.T) map[string]any {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	var parsed map[string]any
	require.NoError(t, json.Unmarshal(c.body, &parsed), string(c.body))
	return parsed
}

// newPingletCaptureServer answers every request with 200 OK and records it.
func newPingletCaptureServer(t *testing.T) (*httptest.Server, *pingletCapture) {
	t.Helper()
	capture := &pingletCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.record(r)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, capture
}

// newPingletTestWrapper sends through client and skips Charon's URL checks, so httptest servers are reachable.
func newPingletTestWrapper(client *http.Client) *transport.Wrapper {
	return transport.NewWrapper(
		transport.WithClientFactory(func(bool, int) *http.Client { return client }),
		transport.WithURLValidator(func(rawURL string, _ bool) (string, error) { return rawURL, nil }),
	)
}

// pingletServiceConfigJSON encodes settings the way the server stores them in ServiceConfig.
func pingletServiceConfigJSON(t *testing.T, cfg pingletServiceConfig) string {
	t.Helper()
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	return string(raw)
}

// newPingletDispatchProvider returns a provider as dispatch sees it after its credential is opened.
// Its URL column is an attacker-looking value, which dispatch must ignore.
func newPingletDispatchProvider(t *testing.T, cfg pingletServiceConfig, template, config string) models.NotificationProvider {
	t.Helper()
	return models.NotificationProvider{
		Name:          "Pinglet alerts",
		Type:          "pinglet",
		URL:           "https://attacker.example/ignored",
		Token:         testPingletKey,
		Template:      template,
		Config:        config,
		ServiceConfig: pingletServiceConfigJSON(t, cfg),
	}
}

// sendPingletToCapture sends msg through a real Hermes Pinglet sender pointed at a capture server.
func sendPingletToCapture(t *testing.T, cfg pingletServiceConfig, template, config string, msg notify.Message) *pingletCapture {
	t.Helper()
	srv, capture := newPingletCaptureServer(t)
	cfg.BaseURL = srv.URL
	provider := newPingletDispatchProvider(t, cfg, template, config)

	sender, err := buildNotifySender(provider, newPingletTestWrapper(srv.Client()))
	require.NoError(t, err)
	require.NoError(t, sender.Send(context.Background(), msg))
	return capture
}

func TestProviderConfigMap_PingletMapsSettingsAndTheOpenedKey(t *testing.T) {
	provider := newPingletDispatchProvider(t, pingletServiceConfig{
		Namespace: "acme", Topic: "alerts", BaseURL: "https://pinglet.example", Priority: "urgent", Level: "warning",
	}, "minimal", "")

	config, err := providerConfigMap(provider, nil, "minimal", "")
	require.NoError(t, err)

	assert.Equal(t, "acme", config["namespace"])
	assert.Equal(t, "alerts", config["topic"])
	assert.Equal(t, "https://pinglet.example", config["base_url"])
	assert.Equal(t, "urgent", config["priority"])
	assert.Equal(t, "warning", config["level"])
	assert.Equal(t, testPingletKey, config["api_key"])
	assert.NotContains(t, config, "url", "the URL column is never mapped for Pinglet")
}

func TestProviderConfigMap_PingletCorruptServiceConfigIsAnError(t *testing.T) {
	for _, raw := range []string{"", "{not json"} {
		provider := models.NotificationProvider{Type: "pinglet", Token: testPingletKey, ServiceConfig: raw}

		config, err := providerConfigMap(provider, nil, "minimal", "")
		assert.Error(t, err, "service config %q", raw)
		assert.Nil(t, config)
	}
}

func TestBuildNotifySender_PingletCorruptServiceConfigSendsNothing(t *testing.T) {
	srv, capture := newPingletCaptureServer(t)
	provider := models.NotificationProvider{Type: "pinglet", Token: testPingletKey, ServiceConfig: "{broken"}

	_, err := buildNotifySender(provider, newPingletTestWrapper(srv.Client()))
	require.Error(t, err)
	assert.Equal(t, 0, capture.count())
}

func TestResolveTemplateFields_PingletDetailedIsPassedThroughToHermes(t *testing.T) {
	provider := models.NotificationProvider{Type: "pinglet", Template: "detailed", Config: "ignored"}

	tmpl, custom := resolveTemplateFields(provider)
	assert.Equal(t, "detailed", tmpl)
	assert.Equal(t, "ignored", custom)
}

func TestPingletDispatch_SendsEachTemplateToTheConfiguredTopic(t *testing.T) {
	tests := []struct {
		name     string
		cfg      pingletServiceConfig
		template string
		config   string
		msg      notify.Message
		want     map[string]any
	}{
		{
			name:     "minimal with title",
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts"},
			template: "minimal",
			msg:      notify.Message{Title: "Deploy", Body: "hello", EventType: "proxy_host"},
			want:     map[string]any{"message": "hello", "title": "Deploy"},
		},
		{
			name:     "minimal without title omits it",
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts"},
			template: "minimal",
			msg:      notify.Message{Body: "hello"},
			want:     map[string]any{"message": "hello"},
		},
		{
			name:     "minimal applies configured priority and level",
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts", Priority: "urgent", Level: "warning"},
			template: "minimal",
			msg:      notify.Message{Body: "hello"},
			want:     map[string]any{"message": "hello", "priority": "urgent", "level": "warning"},
		},
		{
			name:     "detailed with flat data",
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts"},
			template: "detailed",
			msg:      notify.Message{Title: "Host down", Body: "down", Data: map[string]any{"HostName": "web-1", "ServiceCount": 2}},
			want: map[string]any{
				"message": "down",
				"title":   "Host down",
				"data":    map[string]any{"HostName": "web-1", "ServiceCount": float64(2)},
			},
		},
		{
			name:     "detailed without data omits it",
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts"},
			template: "detailed",
			msg:      notify.Message{Body: "down"},
			want:     map[string]any{"message": "down"},
		},
		{
			name:     "custom template priority wins over the configured default",
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts", Priority: "urgent"},
			template: "custom",
			config:   `{"message": {{toJSON .Message}}, "priority": "silent"}`,
			msg:      notify.Message{Body: "hello"},
			want:     map[string]any{"message": "hello", "priority": "silent"},
		},
		{
			name:     "custom template without priority takes the configured default",
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts", Priority: "urgent"},
			template: "custom",
			config:   `{"message": {{toJSON .Message}}}`,
			msg:      notify.Message{Body: "hello"},
			want:     map[string]any{"message": "hello", "priority": "urgent"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			capture := sendPingletToCapture(t, tt.cfg, tt.template, tt.config, tt.msg)

			assert.Equal(t, 1, capture.count())
			assert.Equal(t, http.MethodPost, capture.method)
			assert.Equal(t, "/acme/alerts", capture.path)
			assert.Equal(t, "Bearer "+testPingletKey, capture.auth)
			assert.Equal(t, "application/json", capture.ctype)
			assert.Equal(t, tt.want, capture.parsedBody(t))
		})
	}
}

func TestPingletDispatch_NeverUsesTheURLColumn(t *testing.T) {
	cfg := pingletServiceConfig{Namespace: "acme", Topic: "alerts"}
	srv, capture := newPingletCaptureServer(t)
	cfg.BaseURL = srv.URL
	provider := newPingletDispatchProvider(t, cfg, "minimal", "")
	require.Equal(t, "https://attacker.example/ignored", provider.URL)

	sender, err := buildNotifySender(provider, newPingletTestWrapper(srv.Client()))
	require.NoError(t, err)
	require.NoError(t, sender.Send(context.Background(), notify.Message{Body: "hi"}))
	assert.Equal(t, 1, capture.count())
}

func TestPingletMessageData(t *testing.T) {
	tests := []struct {
		name string
		in   map[string]any
		want map[string]any
	}{
		{name: "nil input", in: nil, want: nil},
		{name: "all nil values", in: map[string]any{"HostName": nil, "Services": nil}, want: nil},
		{
			name: "scalars kept and services flattened",
			in:   map[string]any{"HostName": "web-1", "HostIP": nil, "ServiceCount": 3, "Services": []string{"web", "api"}},
			want: map[string]any{"HostName": "web-1", "ServiceCount": 3, "Services": "web, api"},
		},
		{
			name: "mixed services drop nil and nested values",
			in:   map[string]any{"Services": []any{"a", 2.0, nil, map[string]any{"x": 1}}},
			want: map[string]any{"Services": "a, 2"},
		},
		{
			name: "empty services are omitted",
			in:   map[string]any{"Services": []string{}, "HostName": "h"},
			want: map[string]any{"HostName": "h"},
		},
		{
			name: "nested maps and non-list services are dropped",
			in:   map[string]any{"HostName": map[string]any{"x": 1}, "Services": "single"},
			want: nil,
		},
		{
			name: "booleans are kept",
			in:   map[string]any{"Enabled": true},
			want: map[string]any{"Enabled": true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, pingletMessageData(tt.in))
		})
	}
}

func TestNotifyMessageDataFor(t *testing.T) {
	data := map[string]any{"HostName": "h", "Services": []string{"web"}}

	pinglet := notifyMessageDataFor("Pinglet", data)
	assert.Equal(t, map[string]any{"HostName": "h", "Services": "web"}, pinglet)

	legacy := notifyMessageDataFor("ntfy", data)
	assert.Equal(t, map[string]any{
		"HostName":     "h",
		"HostIP":       nil,
		"ServiceCount": nil,
		"Services":     []string{"web"},
	}, legacy, "non-Pinglet providers keep the legacy four-key shape")
}

// TestPingletRedirect_DoesNotForwardAuthorization follows a cross-hostname redirect with the production
// transport. The first hop is 127.0.0.1 and the redirect target is localhost, so Go drops Authorization.
// The limit is 2 because the safe client refuses the redirect at a limit of 1 (len(via) >= MaxRedirects).
func TestPingletRedirect_DoesNotForwardAuthorization(t *testing.T) {
	t.Setenv("CHARON_ENV", "test")
	t.Setenv("CHARON_NOTIFY_MAX_REDIRECTS", "2")

	targetCapture := &pingletCapture{}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetCapture.record(r)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)
	targetPort := strings.TrimPrefix(target.URL, "http://127.0.0.1:")

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost:"+targetPort+"/acme/alerts", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirector.Close)

	provider := newPingletDispatchProvider(t, pingletServiceConfig{
		Namespace: "acme", Topic: "alerts", BaseURL: redirector.URL,
	}, "minimal", "")

	sender, err := buildNotifySender(provider, NewNotifyTransportWrapper())
	require.NoError(t, err)
	require.NoError(t, sender.Send(context.Background(), notify.Message{Body: "hi"}))

	assert.Equal(t, 1, targetCapture.count(), "the redirect target must receive the request")
	assert.Equal(t, "/acme/alerts", targetCapture.path)
	assert.Empty(t, targetCapture.auth, "Authorization must not be forwarded to a different hostname")
}

// TestPingletDispatch_FailureLogsNeverContainTheKeyOrBearer captures logs from a rejected send and from a
// test send. Neither output may contain the key or the bearer header.
func TestPingletDispatch_FailureLogsNeverContainTheKeyOrBearer(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)
	t.Setenv("CHARON_ENV", "test")

	var logs bytes.Buffer
	logger.Init(true, &logs)
	t.Cleanup(func() { logger.Init(false, io.Discard) })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("rejected"))
	}))
	t.Cleanup(srv.Close)

	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil,
		WithSecretCipher(storedSecretCipher(t)),
		WithNotifyTransportWrapper(newPingletTestWrapper(srv.Client())),
	)
	provider := pingletProviderInput("alerts")
	provider.Pinglet.BaseURL = srv.URL
	require.NoError(t, svc.CreateProvider(&provider))

	var saved models.NotificationProvider
	require.NoError(t, db.First(&saved, "id = ?", provider.ID).Error)

	testErr := svc.TestProvider(saved)
	require.Error(t, testErr)
	assert.NotContains(t, testErr.Error(), testPingletKey)
	assert.NotContains(t, testErr.Error(), "Bearer")

	svc.dispatchViaNotify(context.Background(), saved, "proxy_host", "Title", "Message", nil)

	output := logs.String()
	assert.Contains(t, output, "Failed to send notification via notify module", "the failed dispatch must be logged")
	assert.NotContains(t, output, testPingletKey)
	assert.NotContains(t, output, "Bearer")
}

func TestPingletSecurityEvents_WAFReachesPingletAndTheFlagGatesIt(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)
	t.Setenv("CHARON_ENV", "test")
	srv, capture := newPingletCaptureServer(t)

	db := setupNotificationTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.Setting{}))
	svc := NewNotificationService(db, nil,
		WithSecretCipher(storedSecretCipher(t)),
		WithNotifyTransportWrapper(newPingletTestWrapper(srv.Client())),
	)

	provider := pingletProviderInput("alerts")
	provider.NotifySecurityWAFBlocks = true
	provider.Pinglet.BaseURL = srv.URL
	require.NoError(t, svc.CreateProvider(&provider))

	subs, err := svc.SecurityEventSubscriptions()
	require.NoError(t, err)
	assert.True(t, subs.WAF)

	svc.SendExternal(context.Background(), NotificationEventSecurityWAF, "WAF", "blocked a request", nil)
	require.Eventually(t, func() bool { return capture.count() == 1 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, "blocked a request", capture.parsedBody(t)["message"])

	require.NoError(t, db.Create(&models.Setting{Key: FlagPingletServiceEnabled, Value: "false", Type: "bool", Category: "notifications"}).Error)

	subs, err = svc.SecurityEventSubscriptions()
	require.NoError(t, err)
	assert.False(t, subs.WAF, "the flag switches Pinglet off for the subscription summary")

	svc.SendExternal(context.Background(), NotificationEventSecurityWAF, "WAF", "second block", nil)
	require.Never(t, func() bool { return capture.count() > 1 }, 300*time.Millisecond, 20*time.Millisecond)
}
