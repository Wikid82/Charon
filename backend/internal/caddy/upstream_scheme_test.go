package caddy

import (
	"context"
	"encoding/json"
	"testing"

	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/selfhop"

	"github.com/styxworks/charon/backend/internal/logger"
)

// httpsTLSTransport is the transport an HTTPS forward scheme produces: TLS on, all defaults.
func httpsTLSTransport() map[string]any {
	return map[string]any{"protocol": "http", "tls": map[string]any{}}
}

// proxyByDial returns the reverse_proxy handlers of cfg that dial the given address.
func proxyByDial(t *testing.T, cfg *Config, dial string) []proxyUse {
	t.Helper()
	var out []proxyUse
	for _, p := range collectProxies(t, cfg) {
		if p.dial == dial {
			out = append(out, p)
		}
	}
	return out
}

// upstreamSchemeHost is a proxy host with the given scheme that dials app.lan on port 8443.
func upstreamSchemeHost(scheme string) models.ProxyHost {
	return models.ProxyHost{
		UUID: "scheme-host", DomainNames: "scheme.example.com",
		ForwardHost: "app.lan", ForwardPort: 8443, ForwardScheme: scheme, Enabled: true,
	}
}

func TestUpstreamScheme_HTTPSchemeHasNoTransport(t *testing.T) {
	cfg := generateWithOpts(t, []models.ProxyHost{upstreamSchemeHost("http")})

	uses := proxyByDial(t, cfg, "app.lan:8443")
	require.Len(t, uses, 1)
	assert.Nil(t, uses[0].transport, "an http host keeps the handler it had before the TLS option existed")
}

func TestUpstreamScheme_HTTPSSchemeGetsTLSTransport(t *testing.T) {
	cfg := generateWithOpts(t, []models.ProxyHost{upstreamSchemeHost("https")})

	uses := proxyByDial(t, cfg, "app.lan:8443")
	require.Len(t, uses, 1)
	assert.Equal(t, httpsTLSTransport(), uses[0].transport)

	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"transport":{"protocol":"http","tls":{}}`)
	assert.NotContains(t, string(raw), "server_name", "no certificate name override is configured")
	assert.NotContains(t, string(raw), "insecure_skip_verify", "certificates are verified by default")
}

func TestUpstreamScheme_LegacySpellingsGetTLSTransport(t *testing.T) {
	for _, scheme := range []string{"HTTPS", " https "} {
		t.Run(scheme, func(t *testing.T) {
			cfg := generateWithOpts(t, []models.ProxyHost{upstreamSchemeHost(scheme)})
			uses := proxyByDial(t, cfg, "app.lan:8443")
			require.Len(t, uses, 1)
			assert.Equal(t, httpsTLSTransport(), uses[0].transport)
		})
	}
}

func TestUpstreamScheme_UnknownSchemeHasNoTransport(t *testing.T) {
	for _, scheme := range []string{"ftp", ""} {
		t.Run(scheme, func(t *testing.T) {
			cfg := generateWithOpts(t, []models.ProxyHost{upstreamSchemeHost(scheme)})
			uses := proxyByDial(t, cfg, "app.lan:8443")
			require.Len(t, uses, 1)
			assert.Nil(t, uses[0].transport)
		})
	}
}

func TestUpstreamScheme_LocationAndHostSchemesAreIndependent(t *testing.T) {
	host := models.ProxyHost{
		UUID: "mixed-host", DomainNames: "mixed.example.com",
		ForwardHost: "app.lan", ForwardPort: 8080, ForwardScheme: "http", Enabled: true,
		Locations: []models.Location{
			{Path: "/secure", ForwardHost: "api.lan", ForwardPort: 9443, ForwardScheme: "https"},
		},
	}
	cfg := generateWithOpts(t, []models.ProxyHost{host})

	location := proxyByDial(t, cfg, "api.lan:9443")
	require.Len(t, location, 1)
	assert.Equal(t, httpsTLSTransport(), location[0].transport)

	main := proxyByDial(t, cfg, "app.lan:8080")
	require.Len(t, main, 1)
	assert.Nil(t, main[0].transport)

	reverse := upstreamSchemeHost("https")
	reverse.Locations = []models.Location{{Path: "/plain", ForwardHost: "api.lan", ForwardPort: 9000, ForwardScheme: "http"}}
	cfg = generateWithOpts(t, []models.ProxyHost{reverse})
	assert.Equal(t, httpsTLSTransport(), proxyByDial(t, cfg, "app.lan:8443")[0].transport)
	assert.Nil(t, proxyByDial(t, cfg, "api.lan:9000")[0].transport)
}

func TestUpstreamScheme_IPv6HTTPSUsesBracketedDialWithTLS(t *testing.T) {
	host := upstreamSchemeHost("https")
	host.ForwardHost = "fd12::5"

	cfg := generateWithOpts(t, []models.ProxyHost{host})

	uses := proxyByDial(t, cfg, "[fd12::5]:8443")
	require.Len(t, uses, 1)
	assert.Equal(t, httpsTLSTransport(), uses[0].transport)
}

func TestUpstreamScheme_SelfUpstreamKeepsPlainTransportAndWarnsOnce(t *testing.T) {
	hook := logtest.NewLocal(logger.Log().Logger)
	t.Cleanup(hook.Reset)
	secret := testHopSecret(t)
	self := models.ProxyHost{
		UUID: "self-https", DomainNames: "charon.example.com",
		ForwardHost: "127.0.0.1", ForwardPort: 8080, ForwardScheme: "https", Enabled: true,
	}

	cfg := generateWithOpts(t, []models.ProxyHost{self}, WithSelfHop(context.Background(), SelfHopSettings{Secret: secret, Port: "8080"}))

	// Main route and reset recovery route both dial the API: neither gets TLS, both keep hop headers.
	uses := proxyByDial(t, cfg, "127.0.0.1:8080")
	require.Len(t, uses, 2)
	for _, p := range uses {
		assert.Nil(t, p.transport)
		assert.Equal(t, []string{secret.Reveal()}, p.set[selfhop.HeaderSecret])
	}

	warnings := 0
	for _, entry := range hook.AllEntries() {
		if entry.Message == selfUpstreamHTTPSWarning {
			warnings++
		}
	}
	assert.Equal(t, 1, warnings, "one warning per host per generation")
}

func TestUpstreamScheme_ResolverKeepsTLSTransport(t *testing.T) {
	cfg := generateWithOpts(t, []models.ProxyHost{upstreamSchemeHost("https")})
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	doc := decodeNumbers(t, raw)

	require.NoError(t, ApplyUpstreamResolver(doc, testResolver, nil))

	transport := reverseProxyTransport(t, doc, "app.lan:8443")
	assert.Equal(t, map[string]any{}, transport["tls"], "the TLS object survives the resolver")
	assert.Contains(t, transport, "resolver")
}

func TestUpstreamScheme_AdvancedHandlerTransportIsUntouched(t *testing.T) {
	host := upstreamSchemeHost("http")
	host.AdvancedConfig = `{"handler":"reverse_proxy","upstreams":[{"dial":"other.lan:7000"}],"transport":{"protocol":"http","versions":["1.1"]}}`

	cfg := generateWithOpts(t, []models.ProxyHost{host})

	uses := proxyByDial(t, cfg, "other.lan:7000")
	require.Len(t, uses, 1)
	assert.Equal(t, map[string]any{"protocol": "http", "versions": []any{"1.1"}}, uses[0].transport)
}

// reverseProxyTransport returns the transport of the reverse_proxy handler that dials dial in a decoded document.
func reverseProxyTransport(t *testing.T, doc any, dial string) map[string]any {
	t.Helper()
	var found map[string]any
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if x["handler"] == "reverse_proxy" {
				if ups, ok := x["upstreams"].([]any); ok && len(ups) > 0 {
					if up, ok := ups[0].(map[string]any); ok && up["dial"] == dial {
						found, _ = x["transport"].(map[string]any)
					}
				}
			}
			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(doc)
	require.NotNil(t, found, "no reverse_proxy transport for dial %s", dial)
	return found
}
