package services

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	notify "github.com/styxworks/hermes"

	"github.com/styxworks/charon/backend/internal/models"
)

// roundTripJSON returns v as generic JSON, so previews and sent bodies compare as parsed documents.
func roundTripJSON(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var parsed any
	require.NoError(t, json.Unmarshal(raw, &parsed))
	return parsed
}

// TestRenderTemplate_PingletPreviewMatchesTheRealSenderPayload is the drift guard. Each case renders the
// preview and sends the same message through the real Hermes sender, then compares the parsed JSON.
func TestRenderTemplate_PingletPreviewMatchesTheRealSenderPayload(t *testing.T) {
	extras := map[string]any{
		"HostName":     "web-1",
		"HostIP":       "10.0.0.5",
		"ServiceCount": 2,
		"Services":     []string{"web", "api"},
	}
	tests := []struct {
		name     string
		settings *models.PingletSettings
		cfg      pingletServiceConfig
		template string
		config   string
		payload  map[string]any
		extras   map[string]any
	}{
		{
			name:     "minimal with title",
			settings: &models.PingletSettings{Namespace: "acme", Topic: "alerts"},
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts"},
			template: "minimal",
			payload:  map[string]any{"Title": "Deploy", "Message": "hello", "EventType": "preview"},
		},
		{
			name:     "minimal without title and with defaults",
			settings: &models.PingletSettings{Namespace: "acme", Topic: "alerts", Priority: "URGENT", Level: "Warning"},
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts", Priority: "urgent", Level: "warning"},
			template: "minimal",
			payload:  map[string]any{"Title": "", "Message": "hello", "EventType": "preview"},
		},
		{
			name:     "detailed with extras",
			settings: &models.PingletSettings{Namespace: "acme", Topic: "alerts"},
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts"},
			template: "detailed",
			payload:  map[string]any{"Title": "Host down", "Message": "down", "EventType": "preview"},
			extras:   extras,
		},
		{
			name:     "detailed without extras",
			settings: &models.PingletSettings{Namespace: "acme", Topic: "alerts"},
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts"},
			template: "detailed",
			payload:  map[string]any{"Title": "Host down", "Message": "down", "EventType": "preview"},
		},
		{
			name:     "custom with a template priority that wins over the default",
			settings: &models.PingletSettings{Namespace: "acme", Topic: "alerts", Priority: "urgent"},
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts", Priority: "urgent"},
			template: "custom",
			config:   `{"message": {{toJSON .Message}}, "priority": "silent", "title": {{toJSON .Title}}}`,
			payload:  map[string]any{"Title": "Custom", "Message": "hello", "EventType": "preview"},
		},
		{
			name:     "custom without priority takes the default",
			settings: &models.PingletSettings{Namespace: "acme", Topic: "alerts", Priority: "Normal"},
			cfg:      pingletServiceConfig{Namespace: "acme", Topic: "alerts", Priority: "normal"},
			template: "custom",
			config:   `{"body": {{toJSON .Message}}}`,
			payload:  map[string]any{"Title": "Custom", "Message": "hello", "EventType": "preview"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewNotificationService(setupNotificationTestDB(t), nil)
			preview := models.NotificationProvider{
				Type: "pinglet", Template: tt.template, Config: tt.config, Pinglet: tt.settings,
			}
			payload := map[string]any{}
			for k, v := range tt.payload {
				payload[k] = v
			}
			for k, v := range tt.extras {
				payload[k] = v
			}
			payload["Time"] = time.Now().Format(time.RFC3339)

			_, parsed, err := svc.RenderTemplate(preview, payload)
			require.NoError(t, err)

			msg := notify.Message{
				Title:     tt.payload["Title"].(string),
				Body:      tt.payload["Message"].(string),
				EventType: "preview",
				Data:      notifyMessageDataFor("pinglet", payload),
			}
			capture := sendPingletToCapture(t, tt.cfg, tt.template, tt.config, msg)

			assert.Equal(t, 1, capture.count())
			assert.Equal(t, roundTripJSON(t, capture.parsedBody(t)), roundTripJSON(t, parsed))
		})
	}
}

func TestRenderTemplate_PingletIgnoresTheStoredServiceConfig(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := models.NotificationProvider{
		Type:          "pinglet",
		Template:      "minimal",
		ServiceConfig: `{"namespace":"other","topic":"x","priority":"silent","level":"error"}`,
		Pinglet:       &models.PingletSettings{Namespace: "acme", Topic: "alerts", Priority: "urgent"},
	}

	_, parsed, err := svc.RenderTemplate(provider, map[string]any{"Title": "t", "Message": "m", "EventType": "preview"})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"message": "m", "title": "t", "priority": "urgent"}, parsed)
}

func TestRenderTemplate_PingletWithoutSettingsAddsNoDefaults(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := models.NotificationProvider{Type: "pinglet", Template: "minimal"}

	_, parsed, err := svc.RenderTemplate(provider, map[string]any{"Title": "t", "Message": "m", "EventType": "preview"})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"message": "m", "title": "t"}, parsed)
}

func TestRenderTemplate_PingletLowerCasesConfiguredDefaults(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := models.NotificationProvider{
		Type:     "pinglet",
		Template: "minimal",
		Pinglet:  &models.PingletSettings{Priority: "URGENT", Level: "Warning"},
	}

	_, parsed, err := svc.RenderTemplate(provider, map[string]any{"Message": "m", "EventType": "preview"})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"message": "m", "priority": "urgent", "level": "warning"}, parsed)
}

func TestRenderTemplate_PingletRejectsPayloadsPingletWouldRefuse(t *testing.T) {
	tests := []struct {
		name     string
		template string
		config   string
		settings *models.PingletSettings
	}{
		{
			name:     "custom template priority is case-sensitive",
			template: "custom",
			config:   `{"message": {{toJSON .Message}}, "priority": "Urgent"}`,
		},
		{
			name:     "custom template without a message",
			template: "custom",
			config:   `{"title": {{toJSON .Title}}}`,
		},
		{
			name:     "configured priority outside the allowed set",
			template: "minimal",
			settings: &models.PingletSettings{Priority: "LOUD"},
		},
		{
			name:     "configured level outside the allowed set",
			template: "minimal",
			settings: &models.PingletSettings{Level: "bogus"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewNotificationService(setupNotificationTestDB(t), nil)
			provider := models.NotificationProvider{Type: "pinglet", Template: tt.template, Config: tt.config, Pinglet: tt.settings}

			_, parsed, err := svc.RenderTemplate(provider, map[string]any{"Title": "t", "Message": "m", "EventType": "preview"})
			require.Error(t, err)
			assert.Nil(t, parsed)
			assert.NotContains(t, err.Error(), "LOUD")
		})
	}
}

func TestRenderTemplate_PingletCustomTemplatePayloadMustBeAnObject(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := models.NotificationProvider{Type: "pinglet", Template: "custom", Config: `["not","an","object"]`}

	_, _, err := svc.RenderTemplate(provider, map[string]any{"Message": "m", "EventType": "preview"})
	require.Error(t, err)
}

func TestRenderTemplate_PingletRejectsEmptyMessage(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := models.NotificationProvider{Type: "pinglet", Template: "minimal"}

	_, _, err := svc.RenderTemplate(provider, map[string]any{"Title": "t", "Message": "", "EventType": "preview"})
	require.Error(t, err)
}
