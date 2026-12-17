package caddy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/caddy/caddymatchtest"
	"github.com/styxworks/charon/backend/internal/models"
)

// routingMatrixGolden holds what the generator reached before the path-prefix routing change: for each fixture, the
// upstream reached for every host x path cell. It is captured on the unchanged generator with
// CHARON_UPDATE_GOLDEN=1 and must not be regenerated to absorb a routing change.
const routingMatrixGolden = "testdata/baseline/routing_matrix.json"

// routingMatrixHosts are the request hosts of the matrix: every fixture domain, a sibling under each wildcard, and a
// name that is only ever served by a wildcard or a legacy entry.
var routingMatrixHosts = []string{"app.example.com", "other.example.com", "example.com", "nest.example.com", "self.example.com"}

// routingMatrixPaths are the request paths of the matrix: the root, each Location path and sub-path, each recovery
// path, and a path no fixture routes.
var routingMatrixPaths = []string{
	"/", "/api", "/api/v1/x", "/apiary", "/x", "/x/y", "/a", "/a/b", "/a/b/x",
	"/api/", "/emergency", "/emergency/x", "/emergency/security-reset", "/api/v1/emergency/security-reset", "/unknown",
}

// routingFixture is one generator input the matrix covers. Hosts are listed in database order, oldest first.
type routingFixture struct {
	name  string
	hosts []models.ProxyHost
	opts  []GenerateConfigOption
}

// routingMatrixFixtures returns the fixtures of the equivalence matrix. Each names the Section 3.4.3 situation it models.
func routingMatrixFixtures(t *testing.T) []routingFixture {
	t.Helper()
	selfOpt := []GenerateConfigOption{WithSelfHop(context.Background(), SelfHopSettings{Secret: testHopSecret(t), Port: "8080"})}
	app := models.ProxyHost{UUID: "app", DomainNames: "app.example.com", ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true}
	return []routingFixture{
		// Rows 1 and 2: a newer wildcard host over an older host with a Location.
		{name: "wildcard_newer_location", hosts: []models.ProxyHost{singleLocationHost(), {
			UUID: "wild", DomainNames: "*.example.com", ForwardHost: "10.0.0.7", ForwardPort: 80, Enabled: true,
		}}},
		// Row 2b: a newer wildcard Location and an older host Location at the same path, over the host-only main routes.
		{name: "wildcard_newer_same_location", hosts: []models.ProxyHost{{
			UUID: "app-x", DomainNames: "app.example.com", ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true,
			Locations: []models.Location{{UUID: "app-x-loc", Path: "/x", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 9000}},
		}, {
			UUID: "wild-x", DomainNames: "*.example.com", ForwardHost: "10.0.0.7", ForwardPort: 80, Enabled: true,
			Locations: []models.Location{{UUID: "wild-x-loc", Path: "/x", ForwardScheme: "http", ForwardHost: "10.0.0.8", ForwardPort: 8001}},
		}}},
		// Row 3: an older wildcard Location over a newer host.
		{name: "wildcard_older_location", hosts: []models.ProxyHost{{
			UUID: "wild", DomainNames: "*.example.com", ForwardHost: "10.0.0.7", ForwardPort: 80, Enabled: true,
			Locations: []models.Location{{UUID: "wild-x", Path: "/x", ForwardScheme: "http", ForwardHost: "10.0.0.8", ForwardPort: 8001}},
		}, app}},
		// Row 4: an older wildcard whose upstream is Charon, over a newer non-Charon host.
		{name: "wildcard_self_upstream", hosts: []models.ProxyHost{{
			UUID: "wild-self", DomainNames: "*.example.com", ForwardHost: "127.0.0.1", ForwardPort: 8080, Enabled: true,
		}, app}, opts: selfOpt},
		// Row 5: a legacy entry that keeps its trailing dot.
		{name: "trailing_dot_entry", hosts: []models.ProxyHost{{
			UUID: "legacy", DomainNames: "example.com.", ForwardHost: "10.0.0.9", ForwardPort: 7000, Enabled: true,
		}}},
		// Row 6: nested Locations stored as /a then /a/b.
		{name: "nested_locations", hosts: []models.ProxyHost{{
			UUID: "nest", DomainNames: "nest.example.com", ForwardHost: "10.0.0.3", ForwardPort: 3333, Enabled: true,
			Locations: []models.Location{
				{UUID: "nest-a", Path: "/a", ForwardScheme: "http", ForwardHost: "10.0.0.1", ForwardPort: 1111},
				{UUID: "nest-ab", Path: "/a/b", ForwardScheme: "http", ForwardHost: "10.0.0.2", ForwardPort: 2222},
			},
		}}},
		// An empty-path Location is a catch-all for its host, and it still shadows the main route.
		{name: "empty_path_location", hosts: []models.ProxyHost{{
			UUID: "empty", DomainNames: "app.example.com", ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true,
			Locations: []models.Location{{UUID: "empty-loc", Path: "", ForwardScheme: "http", ForwardHost: "10.0.0.12", ForwardPort: 1212}},
		}}},
		// Row-free: a Location stored after an empty-path catch-all never answers on HEAD, and must not answer now.
		{name: "empty_path_first", hosts: []models.ProxyHost{{
			UUID: "empty-first", DomainNames: "app.example.com", ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true,
			Locations: []models.Location{
				{UUID: "empty-first-loc", Path: "", ForwardScheme: "http", ForwardHost: "10.0.0.12", ForwardPort: 1212},
				{UUID: "empty-first-api", Path: "/api", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 9000},
			},
		}}},
		// A trailing slash is part of the stored path: "/api/" and "/api" are two routes with different matchers.
		{name: "trailing_slash_locations", hosts: []models.ProxyHost{{
			UUID: "slash", DomainNames: "app.example.com", ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true,
			Locations: []models.Location{
				{UUID: "slash-a", Path: "/api/", ForwardScheme: "http", ForwardHost: "10.0.0.1", ForwardPort: 1111},
				{UUID: "slash-b", Path: "/api", ForwardScheme: "http", ForwardHost: "10.0.0.2", ForwardPort: 2222},
			},
		}}},
		// Row 7: a self-upstream host with a Location above each reset path.
		{name: "self_upstream_locations", hosts: []models.ProxyHost{{
			UUID: "self", DomainNames: "self.example.com", ForwardHost: "127.0.0.1", ForwardPort: 8080, Enabled: true,
			Locations: []models.Location{
				{UUID: "self-api", Path: "/api", ForwardScheme: "http", ForwardHost: "10.0.0.8", ForwardPort: 8000},
				{UUID: "self-emergency", Path: "/emergency", ForwardScheme: "http", ForwardHost: "10.0.0.9", ForwardPort: 9000},
			},
		}}, opts: selfOpt},
	}
}

// routingMatrixRun generates the fixture's configuration and returns the upstream reached for every host x path cell,
// keyed by "host path".
func routingMatrixRun(t *testing.T, fx routingFixture) map[string]string {
	t.Helper()
	cfg, err := GenerateConfig(fx.hosts, "/tmp/caddy-data", "admin@example.com", "", "", false, false, false, false, true, "", nil, nil, nil, nil, nil, fx.opts...)
	require.NoError(t, err)
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	out := make(map[string]string, len(routingMatrixHosts)*len(routingMatrixPaths))
	for _, host := range routingMatrixHosts {
		for _, path := range routingMatrixPaths {
			out[host+" "+path] = caddymatchtest.SelectRoute(t, raw, host, path)
		}
	}
	return out
}

// routingMatrixChange is one cell the Section 3.4.3 table changes in this commit, with the row that documents it.
type routingMatrixChange struct {
	row      string
	upstream string
}

// routingMatrixChanges lists every cell whose upstream the path-prefix change moves, keyed by fixture and "host path".
// Rows 2 and 2b are Commit 4b: a cell moves only where the exact app host answers the path. Commit 4 alone left them
// unchanged, so they are asserted here alongside the Commit 4 rows.
func routingMatrixChanges() map[string]map[string]routingMatrixChange {
	changes := map[string]map[string]routingMatrixChange{
		"wildcard_newer_location": {
			"app.example.com /api":                             {row: "1", upstream: "10.0.0.6:9000"},
			"app.example.com /api/v1/x":                        {row: "1", upstream: "10.0.0.6:9000"},
			"app.example.com /api/v1/emergency/security-reset": {row: "1", upstream: "10.0.0.6:9000"},
			"app.example.com /api/":                            {row: "1", upstream: "10.0.0.6:9000"},
		},
		"wildcard_newer_same_location": {
			// Row 2b: at the same path, app's Location answers instead of the newer wildcard's Location.
			"app.example.com /x":   {row: "2b", upstream: "10.0.0.6:9000"},
			"app.example.com /x/y": {row: "2b", upstream: "10.0.0.6:9000"},
		},
		"wildcard_older_location": {
			"app.example.com /x":   {row: "3", upstream: "10.0.0.8:8001"},
			"app.example.com /x/y": {row: "3", upstream: "10.0.0.8:8001"},
		},
		"wildcard_self_upstream": {
			"app.example.com /emergency/security-reset":        {row: "4", upstream: "127.0.0.1:8080"},
			"app.example.com /api/v1/emergency/security-reset": {row: "4", upstream: "127.0.0.1:8080"},
		},
		"trailing_dot_entry": {},
		"nested_locations": {
			"nest.example.com /a/b":   {row: "6", upstream: "10.0.0.2:2222"},
			"nest.example.com /a/b/x": {row: "6", upstream: "10.0.0.2:2222"},
		},
		"self_upstream_locations": {
			"self.example.com /api/v1/emergency/security-reset": {row: "7", upstream: "127.0.0.1:8080"},
			"self.example.com /emergency/security-reset":        {row: "7", upstream: "127.0.0.1:8080"},
		},
	}
	// Row 2: the exact app host's main route answers each path that its own Location does not, where the wildcard's main
	// route answered before. The paths are the matrix paths outside each fixture's app Location prefixes.
	appLocations := map[string][]string{"wildcard_newer_location": {"/api"}, "wildcard_newer_same_location": {"/x"}}
	for fixture, prefixes := range appLocations {
		for _, path := range routingMatrixPaths {
			underLocation := slices.ContainsFunc(prefixes, func(prefix string) bool {
				return path == prefix || strings.HasPrefix(path, prefix+"/")
			})
			if !underLocation {
				changes[fixture]["app.example.com "+path] = routingMatrixChange{row: "2", upstream: "10.0.0.5:8080"}
			}
		}
	}
	// Row 5: the legacy trailing-dot entry is served on every path, so every cell of its host changes.
	for _, path := range routingMatrixPaths {
		changes["trailing_dot_entry"]["example.com "+path] = routingMatrixChange{row: "5", upstream: "10.0.0.9:7000"}
	}
	return changes
}

// TestRoutingMatrixGolden captures the matrix on the unchanged generator when CHARON_UPDATE_GOLDEN=1 is set.
func TestRoutingMatrixGolden(t *testing.T) {
	if os.Getenv(baselineUpdateEnv) != "1" {
		t.Skip("golden capture only; run with " + baselineUpdateEnv + "=1 to rewrite the matrix")
	}
	all := make(map[string]map[string]string)
	for _, fx := range routingMatrixFixtures(t) {
		all[fx.name] = routingMatrixRun(t, fx)
	}
	out, err := json.MarshalIndent(all, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(routingMatrixGolden), 0o750))
	require.NoError(t, os.WriteFile(routingMatrixGolden, out, 0o600))
}

// TestRoutingMatrixEquivalence checks every host x path cell of every fixture against the golden. A cell may differ only
// when the Section 3.4.3 table changes it, and then it must reach the documented upstream.
func TestRoutingMatrixEquivalence(t *testing.T) {
	raw, err := os.ReadFile(filepath.Clean(routingMatrixGolden))
	require.NoError(t, err, "golden missing; capture it with %s=1", baselineUpdateEnv)
	var golden map[string]map[string]string
	require.NoError(t, json.Unmarshal(raw, &golden))
	changes := routingMatrixChanges()

	for _, fx := range routingMatrixFixtures(t) {
		got := routingMatrixRun(t, fx)
		require.Len(t, golden[fx.name], len(got), "fixture %s: golden cell count", fx.name)
		for cell, before := range golden[fx.name] {
			want := before
			if change, ok := changes[fx.name][cell]; ok {
				want = change.upstream
				assert.NotEqual(t, before, want, "row %s must change %s %s", change.row, fx.name, cell)
			}
			assert.Equal(t, want, got[cell], "fixture %s, cell %q", fx.name, cell)
		}
	}
}
