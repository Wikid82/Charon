package caddy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Wikid82/charon/backend/internal/caddy/caddymatchtest"
	"github.com/Wikid82/charon/backend/internal/models"
)

// baselineUpdateEnv, when set to "1", rewrites the golden file from the current generator. Use it only to capture a
// new baseline on purpose; a routing change must never be absorbed by regenerating fixtures.
const baselineUpdateEnv = "CHARON_UPDATE_GOLDEN"

// baselineConfigJSON generates the configuration for hosts exactly as the server does and returns the JSON Caddy
// receives (indented, so a golden diff is readable).
func baselineConfigJSON(t *testing.T, hosts []models.ProxyHost) []byte {
	t.Helper()
	cfg, err := GenerateConfig(hosts, "/tmp/caddy-data", "admin@example.com", "", "", false, false, false, false, true, "", nil, nil, nil, nil, nil)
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
		require.NoError(t, os.MkdirAll(filepath.Dir(golden), 0o755))
		require.NoError(t, os.WriteFile(golden, got, 0o600))
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err, "golden file missing; capture it with %s=1", baselineUpdateEnv)
	assert.Equal(t, string(want), string(got))
}

// TestBaselineRoutingEquivalence records which upstream a request reaches for a host and a newer wildcard sibling. The
// values are what the unchanged generator does today, so every later commit must reproduce them except the Section
// 3.4.3 rows it names. The wildcard is the newest row, so it currently shadows app.example.com's routes: that is
// #2226, and Commit 4b (exact host before wildcard) flips the app.example.com rows to their own upstreams.
func TestBaselineRoutingEquivalence(t *testing.T) {
	hosts := []models.ProxyHost{
		singleLocationHost(),
		{UUID: "wild", DomainNames: "*.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 80, Enabled: true},
	}
	cfg := baselineConfigJSON(t, hosts)

	tests := []struct {
		host, path, want string
	}{
		{"app.example.com", "/", "10.0.0.7:80"},
		{"app.example.com", "/api", "10.0.0.7:80"},
		{"app.example.com", "/api/v1/x", "10.0.0.7:80"},
		{"app.example.com", "/apiary", "10.0.0.7:80"},
		{"app.example.com", "/unknown", "10.0.0.7:80"},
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
