//go:build pinglet_live

package services

// Live smoke test against the real Pinglet service. It is a merge gate, not CI. Run it by hand with a
// real key:
//
//	PINGLET_LIVE_KEY=... PINGLET_LIVE_NAMESPACE=... PINGLET_LIVE_TOPIC=... \
//	  go test -tags pinglet_live ./internal/services/ -run TestPingletLive -v
//
// The key is read from the environment only and is never printed. A missing variable fails the test
// rather than skipping it, so a gate run cannot pass by accident.

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	notify "github.com/styxworks/hermes"

	"github.com/styxworks/charon/backend/internal/models"
)

func livePingletEnv(t *testing.T, name string) string {
	t.Helper()
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		t.Fatalf("%s must be set for the Pinglet live smoke test", name)
	}
	return value
}

// TestPingletLive saves a Pinglet provider row through the service and sends through it. Each template
// is checked with TestProvider on the saved row. The detailed case also sends extra data through the
// same sender that dispatch builds.
func TestPingletLive(t *testing.T) {
	key := livePingletEnv(t, "PINGLET_LIVE_KEY")
	namespace := livePingletEnv(t, "PINGLET_LIVE_NAMESPACE")
	topic := livePingletEnv(t, "PINGLET_LIVE_TOPIC")

	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil, WithSecretCipher(storedSecretCipher(t)))

	cases := []struct {
		name     string
		template string
		config   string
		settings models.PingletSettings
	}{
		{name: "minimal", template: "minimal", settings: models.PingletSettings{Priority: "normal", Level: "info"}},
		{name: "detailed", template: "detailed", settings: models.PingletSettings{Priority: "silent", Level: "info"}},
		{
			name:     "custom",
			template: "custom",
			config:   `{"message": {{toJSON .Message}}, "title": {{toJSON .Title}}, "priority": "urgent", "level": "success"}`,
			settings: models.PingletSettings{Level: "success"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := tc.settings
			settings.Namespace = namespace
			settings.Topic = topic
			provider := models.NotificationProvider{
				Name:     "Pinglet live " + tc.name,
				Type:     "pinglet",
				Token:    key,
				Enabled:  true,
				Template: tc.template,
				Config:   tc.config,
				Pinglet:  &settings,
			}
			require.NoError(t, svc.CreateProvider(&provider), "save the provider")

			var saved models.NotificationProvider
			require.NoError(t, db.First(&saved, "id = ?", provider.ID).Error)
			require.NoError(t, svc.TestProvider(saved), "test send through the saved row")
		})
	}

	t.Run("detailed with data", func(t *testing.T) {
		settings := models.PingletSettings{Namespace: namespace, Topic: topic, Priority: "normal", Level: "info"}
		provider := models.NotificationProvider{
			Name: "Pinglet live data", Type: "pinglet", Token: key, Enabled: true, Template: "detailed", Pinglet: &settings,
		}
		require.NoError(t, svc.CreateProvider(&provider), "save the provider")

		var saved models.NotificationProvider
		require.NoError(t, db.First(&saved, "id = ?", provider.ID).Error)
		opened, err := svc.providerWithCredential(saved)
		require.NoError(t, err)
		sender, err := buildNotifySender(opened, svc.notifyWrapper)
		require.NoError(t, err)

		extras := map[string]any{"Title": "Live", "Message": "Detailed data", "EventType": "test", "HostName": "live-host", "Services": []string{"web", "api"}}
		msg := notify.Message{Title: "Live", Body: "Detailed data", EventType: "test", Data: notifyMessageDataFor("pinglet", extras)}
		require.NoError(t, sender.Send(context.Background(), msg), "detailed send with data")
	})
}
