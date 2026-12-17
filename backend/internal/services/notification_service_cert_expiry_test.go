package services

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestSendExternal_CertExpiryEventReachesProvider checks that the "cert_expiry" event type sent by the
// certificate expiry checker is dispatched to a provider with Certificates turned on, and not to one
// with Certificates turned off. It inspects the outbound request, so it covers the provider send path
// and not only the preference switch.
func TestSendExternal_CertExpiryEventReachesProvider(t *testing.T) {
	const expiredTitle = "Certificate Expired"

	tests := []struct {
		name      string
		notifyCrt bool
		wantSent  bool
	}{
		{name: "provider with certificates on receives expiry", notifyCrt: true, wantSent: true},
		{name: "provider with certificates off is skipped", notifyCrt: false, wantSent: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := setupNotificationTestDB(t)
			wrapper, rt := newCapturingWrapper()
			svc := NewNotificationService(db, nil, WithNotifyTransportWrapper(wrapper))

			provider := models.NotificationProvider{
				Name:        "cert-expiry-test",
				Type:        "discord",
				URL:         "https://discord.com/api/webhooks/2/cert-expiry-token",
				Enabled:     true,
				Template:    "minimal",
				NotifyCerts: tt.notifyCrt,
			}
			require.NoError(t, db.Create(&provider).Error)
			require.NoError(t, db.Model(&provider).Update("notify_certs", tt.notifyCrt).Error)

			svc.SendExternal(context.Background(), "cert_expiry", expiredTitle, "Certificate has expired.",
				map[string]any{"status": "expired"})

			if !tt.wantSent {
				time.Sleep(100 * time.Millisecond)
				_, body := rt.last()
				assert.Nil(t, body, "provider with Certificates off must not receive cert_expiry")
				return
			}

			require.Eventually(t, func() bool {
				_, body := rt.last()
				return body != nil
			}, time.Second, 10*time.Millisecond, "cert_expiry should reach a provider with Certificates on")

			_, body := rt.last()
			assert.True(t, bytes.Contains(body, []byte(expiredTitle)),
				"outbound body should carry the expiry title, got %s", string(body))
		})
	}
}
