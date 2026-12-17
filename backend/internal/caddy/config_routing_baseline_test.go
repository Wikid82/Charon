package caddy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/caddy/caddymatchtest"
	"github.com/styxworks/charon/backend/internal/models"
)

// baselineAdminListen is a fixed admin listener for the goldens. The default is the absolute path of the checkout, which would
// make the golden differ on every machine.
const baselineAdminListen = "unix///app/data/run/caddy-admin.sock|0600"

// baselineAdminOpt pins the admin listener in the golden configurations.
var baselineAdminOpt = []GenerateConfigOption{WithAdminListen(baselineAdminListen)}

// baselineUpdateEnv, when set to "1", rewrites the golden file from the current generator. Use it only to capture a
// new baseline on purpose; a routing change must never be absorbed by regenerating fixtures.
const baselineUpdateEnv = "CHARON_UPDATE_GOLDEN"

// baselineConfigJSON generates the configuration for hosts exactly as the server does and returns the JSON Caddy
// receives (indented, so a golden diff is readable).
func baselineConfigJSON(t *testing.T, hosts []models.ProxyHost) []byte {
	t.Helper()
	cfg, err := GenerateConfig(hosts, "/tmp/caddy-data", "admin@example.com", "", "", false, false, false, false, true, "", nil, nil, nil, nil, nil, baselineAdminOpt...)
	require.NoError(t, err)
	out, err := json.MarshalIndent(cfg, "", "  ")
	require.NoError(t, err)
	return out
}

// singleLocationHost is a host with one custom location, the simplest fixture that byte-matches across the path change.
func singleLocationHost() models.ProxyHost {
	return models.ProxyHost{
		UUID: "golden-app", DomainNames: "app.example.com", ForwardScheme: "http",
		ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true,
		Locations: []models.Location{{UUID: "golden-api", Path: "/api", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 9000}},
	}
}

// TestBaselineSingleLocationGolden pins the generated configuration of one host with one location. A later commit that
// changes routing must update this file only with a documented Section 3.4.3 reason.
func TestBaselineSingleLocationGolden(t *testing.T) {
	got := baselineConfigJSON(t, []models.ProxyHost{singleLocationHost()})
	require.Equal(t, got, baselineConfigJSON(t, []models.ProxyHost{singleLocationHost()}), "generation must be deterministic")

	golden := filepath.Join("testdata", "baseline", "single_location.json")
	if os.Getenv(baselineUpdateEnv) == "1" {
		require.NoError(t, os.MkdirAll(filepath.Dir(golden), 0o750))
		require.NoError(t, os.WriteFile(golden, got, 0o600))
	}
	want, err := os.ReadFile(filepath.Clean(golden))
	require.NoError(t, err, "golden file missing; capture it with %s=1", baselineUpdateEnv)
	assert.Equal(t, string(want), string(got))
}

// TestBaselineRoutingEquivalence records which upstream a request reaches for a host and a newer wildcard sibling. The
// values are what the unchanged generator does today, so every later commit must reproduce them except the Section
// 3.4.3 rows it names. The wildcard is the newest row, so it currently shadows app.example.com's routes: that is
// #2226, and Commit 4b (exact host before wildcard) flips the app.example.com rows to their own upstreams. Commit 4
// (row 1) moves the Location paths of app.example.com to app's own Location upstream.
func TestBaselineRoutingEquivalence(t *testing.T) {
	hosts := []models.ProxyHost{
		singleLocationHost(),
		{UUID: "wild", DomainNames: "*.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 80, Enabled: true},
	}
	cfg := baselineConfigJSON(t, hosts)

	tests := []struct {
		host, path, want string
	}{
		{"app.example.com", "/", "10.0.0.5:8080"},         // Section 3.4.3 row 2 (GitHub #2226)
		{"app.example.com", "/api", "10.0.0.6:9000"},      // Section 3.4.3 row 1 (GitHub #2222)
		{"app.example.com", "/api/v1/x", "10.0.0.6:9000"}, // Section 3.4.3 row 1 (GitHub #2222)
		{"app.example.com", "/apiary", "10.0.0.5:8080"},   // Section 3.4.3 row 2 (GitHub #2226)
		{"app.example.com", "/unknown", "10.0.0.5:8080"},  // Section 3.4.3 row 2 (GitHub #2226)
		{"other.example.com", "/", "10.0.0.7:80"},
		{"other.example.com", "/api", "10.0.0.7:80"},
	}
	for _, tt := range tests {
		t.Run(tt.host+tt.path, func(t *testing.T) {
			assert.Equal(t, tt.want, caddymatchtest.SelectRoute(t, cfg, tt.host, tt.path))
		})
	}
}

// TestBaselineRoutingEquivalenceNewestHostFirst is the same pair with the specific host listed last, so it is the newest
// and nothing shadows it. Its Location and main routes reach their own upstreams today.
func TestBaselineRoutingEquivalenceNewestHostFirst(t *testing.T) {
	hosts := []models.ProxyHost{
		{UUID: "wild", DomainNames: "*.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 80, Enabled: true},
		singleLocationHost(),
	}
	cfg := baselineConfigJSON(t, hosts)

	tests := []struct {
		host, path, want string
	}{
		{"app.example.com", "/", "10.0.0.5:8080"},
		{"app.example.com", "/api", "10.0.0.6:9000"},
		{"app.example.com", "/api/v1/x", "10.0.0.6:9000"},
		{"app.example.com", "/apiary", "10.0.0.5:8080"},
		{"app.example.com", "/unknown", "10.0.0.5:8080"},
		{"other.example.com", "/", "10.0.0.7:80"},
		{"other.example.com", "/api", "10.0.0.7:80"},
	}
	for _, tt := range tests {
		t.Run(tt.host+tt.path, func(t *testing.T) {
			assert.Equal(t, tt.want, caddymatchtest.SelectRoute(t, cfg, tt.host, tt.path))
		})
	}
}

// multiHostNoPathGolden pins a multi-host configuration with no path routes: a redirect, a wildcard, a plain host with
// two names and an IP host. The TLS subjects and route order of this shape must not change.
const multiHostNoPathGolden = "multi_host_no_paths.json"

// multiHostNoPathJSON generates the configuration of the no-path fixture with one redirection host.
func multiHostNoPathJSON(t *testing.T) []byte {
	t.Helper()
	hosts := []models.ProxyHost{
		{UUID: "plain", DomainNames: "app.example.com,app-alias.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true},
		{UUID: "wild", DomainNames: "*.example.org", ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 80, Enabled: true},
		{UUID: "ip", DomainNames: "192.168.1.10", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 9000, Enabled: true},
		{UUID: "newest", DomainNames: "api.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.8", ForwardPort: 8081, Enabled: true},
	}
	redirects := []models.RedirectionHost{
		{UUID: "moved", DomainNames: "old.example.com", TargetURL: "https://new.example.com", StatusCode: 301, Enabled: true},
	}
	cfg, err := GenerateConfig(hosts, "/tmp/caddy-data", "admin@example.com", "", "", false, false, false, false, true, "", nil, nil, nil, nil, nil,
		append(baselineAdminOpt, WithRedirectionHosts(redirects))...)
	require.NoError(t, err)
	out, err := json.MarshalIndent(cfg, "", "  ")
	require.NoError(t, err)
	return out
}

// TestBaselineMultiHostNoPathGolden pins the no-path multi-host shape byte for byte (Section 3.4.3: byte identity is
// required for multi-host fixtures that carry no path routes).
func TestBaselineMultiHostNoPathGolden(t *testing.T) {
	got := multiHostNoPathJSON(t)
	golden := filepath.Join("testdata", "baseline", multiHostNoPathGolden)
	if os.Getenv(baselineUpdateEnv) == "1" {
		require.NoError(t, os.MkdirAll(filepath.Dir(golden), 0o750))
		require.NoError(t, os.WriteFile(golden, got, 0o600))
	}
	want, err := os.ReadFile(filepath.Clean(golden))
	require.NoError(t, err, "golden file missing; capture it with %s=1", baselineUpdateEnv)
	assert.Equal(t, string(want), string(got))
}
