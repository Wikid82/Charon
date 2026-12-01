package caddy

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// importSchemeFixture builds an adapted Caddy JSON with one route whose handler
// is passed verbatim. listen sets the server listen address; a :443 listener
// is what the adapter produces for an automatic-HTTPS site.
func importSchemeFixture(t *testing.T, listen, handlerJSON string) []byte {
	t.Helper()
	return []byte(`{
		"apps": {"http": {"servers": {"srv0": {
			"listen": ["` + listen + `"],
			"routes": [{
				"match": [{"host": ["app.example.com"]}],
				"handle": [` + handlerJSON + `]
			}]
		}}}}
	}`)
}

func TestImporter_ExtractHosts_HTTPSSchemeFromUpstreamTransport(t *testing.T) {
	// reverse_proxy https://app:8443 adapts to a transport with tls set.
	handler := `{"handler":"reverse_proxy","transport":{"protocol":"http","tls":{}},"upstreams":[{"dial":"app:8443"}]}`
	res, err := NewImporter("").ExtractHosts(importSchemeFixture(t, ":80", handler))
	require.NoError(t, err)
	require.Len(t, res.Hosts, 1)
	require.Equal(t, "https", res.Hosts[0].ForwardScheme)
	require.False(t, res.Hosts[0].SSLForced, "site is served over HTTP")
	require.Empty(t, res.Hosts[0].Warnings)
}

func TestImporter_ExtractHosts_HTTPSSchemeFromUpstreamTransportOnTLSSite(t *testing.T) {
	handler := `{"handler":"reverse_proxy","transport":{"protocol":"http","tls":{}},"upstreams":[{"dial":"app:8443"}]}`
	res, err := NewImporter("").ExtractHosts(importSchemeFixture(t, ":443", handler))
	require.NoError(t, err)
	require.Len(t, res.Hosts, 1)
	require.Equal(t, "https", res.Hosts[0].ForwardScheme)
	require.True(t, res.Hosts[0].SSLForced)
}

func TestImporter_ExtractHosts_HTTPSchemeFromPlainUpstreamOnTLSSite(t *testing.T) {
	// The site is served over HTTPS (automatic HTTPS on :443), but the upstream
	// address has no transport, so the forward scheme is http.
	handler := `{"handler":"reverse_proxy","upstreams":[{"dial":"app:8080"}]}`
	res, err := NewImporter("").ExtractHosts(importSchemeFixture(t, ":443", handler))
	require.NoError(t, err)
	require.Len(t, res.Hosts, 1)
	require.Equal(t, "http", res.Hosts[0].ForwardScheme)
	require.True(t, res.Hosts[0].SSLForced)
}

func TestImporter_ExtractHosts_HTTPSchemeFromPlainUpstreamOnHTTPSite(t *testing.T) {
	handler := `{"handler":"reverse_proxy","upstreams":[{"dial":"app:8080"}]}`
	res, err := NewImporter("").ExtractHosts(importSchemeFixture(t, ":80", handler))
	require.NoError(t, err)
	require.Len(t, res.Hosts, 1)
	require.Equal(t, "http", res.Hosts[0].ForwardScheme)
	require.False(t, res.Hosts[0].SSLForced)
}

func TestImporter_ExtractHosts_UpstreamTLSOptionsWarn(t *testing.T) {
	// Any key under transport.tls is not modelled; the host still uses HTTPS
	// with the default certificate check and gets a warning.
	handler := `{"handler":"reverse_proxy","transport":{"protocol":"http","tls":{"insecure_skip_verify":true}},"upstreams":[{"dial":"app:8443"}]}`
	res, err := NewImporter("").ExtractHosts(importSchemeFixture(t, ":80", handler))
	require.NoError(t, err)
	require.Len(t, res.Hosts, 1)
	require.Equal(t, "https", res.Hosts[0].ForwardScheme)
	require.Contains(t, res.Hosts[0].Warnings, "Upstream TLS options are not supported; the certificate is checked with the default settings")
}

func TestImporter_ExtractHosts_HTTPSSchemeFromNestedSubrouteTransport(t *testing.T) {
	handler := `{"handler":"subroute","routes":[{"handle":[
		{"handler":"reverse_proxy","transport":{"protocol":"http","tls":{}},"upstreams":[{"dial":"app:8443"}]}
	]}]}`
	res, err := NewImporter("").ExtractHosts(importSchemeFixture(t, ":80", handler))
	require.NoError(t, err)
	require.Len(t, res.Hosts, 1)
	require.Equal(t, "https", res.Hosts[0].ForwardScheme)
}

func TestUpstreamScheme_TableDriven(t *testing.T) {
	tests := []struct {
		name          string
		transport     map[string]any
		wantScheme    string
		wantUnsupport bool
	}{
		{name: "no transport", transport: nil, wantScheme: "http"},
		{name: "transport without tls", transport: map[string]any{"protocol": "http"}, wantScheme: "http"},
		{name: "empty tls object", transport: map[string]any{"tls": map[string]any{}}, wantScheme: "https"},
		{name: "tls with options", transport: map[string]any{"tls": map[string]any{"server_name": "x"}}, wantScheme: "https", wantUnsupport: true},
		{name: "tls not an object", transport: map[string]any{"tls": "yes"}, wantScheme: "http"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			scheme, unsupported := upstreamScheme(tc.transport)
			require.Equal(t, tc.wantScheme, scheme)
			require.Equal(t, tc.wantUnsupport, unsupported)
		})
	}
}
