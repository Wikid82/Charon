package services

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// recordingCaddyClient keeps every configuration the manager loads.
type recordingCaddyClient struct{ loaded []*caddy.Config }

func (c *recordingCaddyClient) Load(_ context.Context, conf *caddy.Config) error {
	c.loaded = append(c.loaded, conf)
	return nil
}

func (c *recordingCaddyClient) Ping(context.Context) error { return nil }

// integrationAnswers is the fixed name table of the integration test. Any other name has no answer.
var integrationAnswers = map[string][]netip.Addr{
	"charon":         {netip.MustParseAddr("127.0.0.1")},
	"ip6-localhost":  {netip.MustParseAddr("::1")},
	"remote.example": {netip.MustParseAddr("203.0.113.9")},
}

func integrationLookup(_ context.Context, host string) ([]netip.Addr, error) {
	if addrs, ok := integrationAnswers[host]; ok {
		return addrs, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// mixedCaseAdvancedConfig is a reverse_proxy whose field names use a long s, which folds to s. Its delete of the relay
// marker must not survive the load pass.
const mixedCaseAdvancedConfig = `{"handler":"reverse_proxy","upstreams":[{"dial":"app.example:80"}],` +
	`"headerſ":{"request":{"delete":["X-Charon-Relayed"],"set":{"X-Charon-Relayed":["forged"]}}}}`

// selfUpstreamHandlers returns the reverse_proxy handlers of a loaded configuration, found anywhere in its tree.
func selfUpstreamHandlers(node any) []map[string]any {
	var out []map[string]any
	switch v := node.(type) {
	case map[string]any:
		if v["handler"] == "reverse_proxy" {
			out = append(out, v)
		}
		for _, child := range v {
			out = append(out, selfUpstreamHandlers(child)...)
		}
	case []any:
		for _, child := range v {
			out = append(out, selfUpstreamHandlers(child)...)
		}
	}
	return out
}

// TestSelfUpstreamIntegration_GuardAndGenerationPinLoopback runs the stored hosts through the real listener target
// guard, configuration generation and load pass. A name on the API port that answers with Charon's own address is
// pinned to loopback and carries the proof. A remote name is left as it is. A mixed-case advanced configuration cannot
// remove the relay marker.
func TestSelfUpstreamIntegration_GuardAndGenerationPinLoopback(t *testing.T) {
	db := setupListenerPolicyDB(t)
	require.NoError(t, db.AutoMigrate(&models.SSLCertificate{}, &models.AccessList{}, &models.SecurityHeaderProfile{}, &models.DNSProvider{}, &models.SecurityConfig{}, &models.Setting{}))
	require.NoError(t, db.Create(&[]models.ProxyHost{
		{UUID: "charon-host", DomainNames: "charon.example.com", ForwardScheme: "http", ForwardHost: "charon", ForwardPort: 8080, Enabled: true},
		{UUID: "ip6-host", DomainNames: "ip6.example.com", ForwardScheme: "http", ForwardHost: "ip6-localhost", ForwardPort: 8080, Enabled: true},
		{UUID: "remote-host", DomainNames: "remote.example.com", ForwardScheme: "http", ForwardHost: "remote.example", ForwardPort: 8080, Enabled: true},
		{UUID: "mixed-host", DomainNames: "mixed.example.com", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 9000, Enabled: true, AdvancedConfig: mixedCaseAdvancedConfig},
	}).Error)

	secret, err := selfhop.NewSecret()
	require.NoError(t, err)
	client := &recordingCaddyClient{}
	manager := caddy.NewManager(client, db, t.TempDir(), "", false, config.SecurityConfig{})
	manager.SetForwardTargetGuard(NewListenerTargetGuard(db))
	manager.SetSelfHop(secret, "8080", selfhop.InstanceID("test-instance"))
	manager.SetSelfHopLookup(integrationLookup)
	require.NoError(t, manager.ApplyConfig(context.Background()))
	require.Len(t, client.loaded, 1)

	raw, err := json.Marshal(client.loaded[0])
	require.NoError(t, err)
	var doc any
	require.NoError(t, json.Unmarshal(raw, &doc))

	proofByDial := map[string]bool{}
	for _, h := range selfUpstreamHandlers(doc) {
		ups := h["upstreams"].([]any)
		dial := ups[0].(map[string]any)["dial"].(string)
		set := h["headers"].(map[string]any)["request"].(map[string]any)["set"].(map[string]any)
		_, proof := set[selfhop.HeaderSecret]
		proofByDial[dial] = proof

		assert.Equal(t, []any{"test-instance"}, set[selfhop.HeaderRelayed], "every proxy marks the request with this instance (%s)", dial)
		deletes, _ := h["headers"].(map[string]any)["request"].(map[string]any)["delete"].([]any)
		assert.NotContains(t, deletes, "X-Charon-Relayed", "no handler deletes the marker (%s)", dial)
	}

	assert.True(t, proofByDial["127.0.0.1:8080"], "charon:8080 is pinned to loopback with the proof")
	assert.True(t, proofByDial["[::1]:8080"], "ip6-localhost:8080 is pinned to the IPv6 loopback with the proof")
	assert.False(t, proofByDial["remote.example:8080"], "a remote name carries no proof and keeps its name")
	assert.Contains(t, proofByDial, "remote.example:8080")
	assert.Contains(t, proofByDial, "app.example:80", "the mixed-case advanced handler is in the loaded configuration")
	assert.False(t, proofByDial["app.example:80"])
}
