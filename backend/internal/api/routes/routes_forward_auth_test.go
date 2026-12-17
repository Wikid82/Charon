package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// A sign-in gateway host depends on Charon for every request, so while the database is in maintenance its check
// (the verify endpoint) answers 503 and the host fails closed. A host without the gateway is generated without the
// check, so Caddy keeps proxying it from the configuration already loaded.
func TestForwardAuth_VerifyAnswersUnavailableDuringMaintenance(t *testing.T) {
	rig := newMaintenanceRig(t, activeTestGate(t))

	w := rig.get(t, http.MethodGet, "/api/v1/auth/verify", "X-Forwarded-Host", "app.example.test")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestForwardAuth_PlainHostHasNoCheckInGeneratedConfig(t *testing.T) {
	secret, err := selfhop.NewSecret()
	require.NoError(t, err)
	plain := models.ProxyHost{UUID: "plain", DomainNames: "plain.example.test", ForwardHost: "10.0.0.8", ForwardPort: 8080, Enabled: true}
	gateway := models.ProxyHost{UUID: "gateway", DomainNames: "app.example.test", ForwardHost: "10.0.0.9", ForwardPort: 3000,
		Enabled: true, ForwardAuthEnabled: true}

	cfg, err := caddy.GenerateConfig([]models.ProxyHost{plain, gateway}, t.TempDir(), "", "", "", false, false, false, false, false,
		"", nil, nil, nil, nil, nil, caddy.WithSelfHop(context.Background(), caddy.SelfHopSettings{Secret: secret, Port: "8080"}), caddy.WithForwardAuth(true))
	require.NoError(t, err)
	require.NoError(t, caddy.Validate(cfg))

	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	var doc struct {
		Apps struct {
			HTTP struct {
				Servers map[string]struct {
					Routes []struct {
						Match  []map[string][]string `json:"match"`
						Handle []map[string]any      `json:"handle"`
					} `json:"routes"`
				} `json:"servers"`
			} `json:"http"`
		} `json:"apps"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))

	checks := map[string]int{}
	for _, route := range doc.Apps.HTTP.Servers["charon_server"].Routes {
		for _, m := range route.Match {
			for _, host := range m["host"] {
				for _, h := range route.Handle {
					if _, ok := h["rewrite"]; ok {
						checks[host]++
					}
				}
			}
		}
	}
	assert.Equal(t, 0, checks["plain.example.test"], "the plain host keeps its route without the check")
	assert.Equal(t, 1, checks["app.example.test"], "the gateway host gets the check")
}
