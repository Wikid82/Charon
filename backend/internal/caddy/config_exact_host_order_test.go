package caddy

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/caddy/caddymatchtest"
	"github.com/styxworks/charon/backend/internal/models"
)

// TestExactHostMainRouteBeatsNewerWildcard reproduces #2226: a newer *.example.com host-only route must not shadow the
// main route of an older app.example.com host. The wildcard still serves its other subdomains.
func TestExactHostMainRouteBeatsNewerWildcard(t *testing.T) {
	_, raw := pathPrefixGenerate(t, []models.ProxyHost{
		{UUID: "app", DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true},
		{UUID: "wild", DomainNames: "*.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 80, Enabled: true},
	})

	assert.Equal(t, "10.0.0.5:8080", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/"))
	assert.Equal(t, "10.0.0.7:80", caddymatchtest.SelectRoute(t, raw, "other.example.com", "/"))
}

// TestExactHostLocationBeatsNewerWildcardLocation checks the path-route bucket: when both hosts have a Location at the
// same path depth, the exact host's Location sorts ahead of the newer wildcard's Location.
func TestExactHostLocationBeatsNewerWildcardLocation(t *testing.T) {
	_, raw := pathPrefixGenerate(t, []models.ProxyHost{
		{
			UUID: "app", DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true,
			Locations: []models.Location{{UUID: "app-x", Path: "/x", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 9000}},
		},
		{
			UUID: "wild", DomainNames: "*.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 80, Enabled: true,
			Locations: []models.Location{{UUID: "wild-x", Path: "/x", ForwardScheme: "http", ForwardHost: "10.0.0.8", ForwardPort: 8001}},
		},
	})

	assert.Equal(t, "10.0.0.6:9000", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/x"))
	assert.Equal(t, "10.0.0.8:8001", caddymatchtest.SelectRoute(t, raw, "other.example.com", "/x"))
}

// TestLongerWildcardLocationStillBeatsExactShorterLocation checks that the key length still decides before the host
// tie-break: a longer wildcard Location wins over a shorter exact Location.
func TestLongerWildcardLocationStillBeatsExactShorterLocation(t *testing.T) {
	_, raw := pathPrefixGenerate(t, []models.ProxyHost{
		{
			UUID: "app", DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true,
			Locations: []models.Location{{UUID: "app-x", Path: "/x", ForwardScheme: "http", ForwardHost: "10.0.0.6", ForwardPort: 9000}},
		},
		{
			UUID: "wild", DomainNames: "*.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 80, Enabled: true,
			Locations: []models.Location{{UUID: "wild-xy", Path: "/x/y", ForwardScheme: "http", ForwardHost: "10.0.0.8", ForwardPort: 8001}},
		},
	})

	assert.Equal(t, "10.0.0.8:8001", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/x/y"))
	assert.Equal(t, "10.0.0.6:9000", caddymatchtest.SelectRoute(t, raw, "app.example.com", "/x"))
}

// TestRouteWildcardMatcher pins which host matchers count as wildcard for the tie-break: every host must start with *.
func TestRouteWildcardMatcher(t *testing.T) {
	assert.True(t, isWildcardMatcher([]string{"*.example.com"}))
	assert.True(t, isWildcardMatcher([]string{"*.example.com", "*.example.org"}))
	assert.False(t, isWildcardMatcher([]string{"app.example.com"}))
	assert.False(t, isWildcardMatcher([]string{"app.example.com", "*.example.com"}))
	assert.False(t, isWildcardMatcher(nil))
}

// TestCompareKeyedRoutesExactBeforeWildcard checks the comparator directly: at equal key length an exact route sorts
// first whatever its emission position, key length still decides first, and newest-first decides within a kind.
func TestCompareKeyedRoutesExactBeforeWildcard(t *testing.T) {
	exactOlder := keyedRoute{key: "/x", seq: 3}
	wildcardNewer := keyedRoute{key: "/x", wildcard: true, seq: 0}
	assert.Less(t, compareKeyedRoutes(exactOlder, wildcardNewer), 0, "exact host sorts before wildcard")
	assert.Greater(t, compareKeyedRoutes(wildcardNewer, exactOlder), 0)

	longerWildcard := keyedRoute{key: "/x/y", wildcard: true, seq: 1}
	assert.Less(t, compareKeyedRoutes(longerWildcard, exactOlder), 0, "key length still decides first")

	recoveryExact := keyedRoute{recovery: true, seq: 3}
	recoveryWildcard := keyedRoute{recovery: true, wildcard: true, seq: 0}
	assert.Less(t, compareKeyedRoutes(recoveryWildcard, recoveryExact), 0, "recovery pairs stay newest first")

	first := keyedRoute{key: "/x", seq: 0}
	second := keyedRoute{key: "/x", seq: 1}
	assert.Less(t, compareKeyedRoutes(first, second), 0, "same kind falls back to newest first")
}

// recoveryRouteIndex returns the index of the reset-endpoint route that matches host, or -1.
func recoveryRouteIndex(routes []*Route, host string) int {
	for i, r := range routes {
		for _, m := range r.Match {
			if slices.Contains(m.Host, host) && slices.Contains(m.Path, "/emergency/security-reset") {
				return i
			}
		}
	}
	return -1
}

// TestRecoveryRoutesKeepNewestFirstAcrossExactAndWildcard checks that two reset-endpoint routes, one on an exact host and
// one on a wildcard host, both pointing at Charon, still order by newest first and not by exact-before-wildcard.
func TestRecoveryRoutesKeepNewestFirstAcrossExactAndWildcard(t *testing.T) {
	opts := []GenerateConfigOption{WithSelfHop(context.Background(), SelfHopSettings{Secret: testHopSecret(t), Port: "8080"})}

	t.Run("wildcard newer", func(t *testing.T) {
		cfg, _ := pathPrefixGenerate(t, []models.ProxyHost{
			selfHostConfig("app", "app.example.com"),
			selfHostConfig("wild", "*.example.com"),
		}, opts...)
		routes := pathPrefixRoutes(cfg)
		exact := recoveryRouteIndex(routes, "app.example.com")
		wild := recoveryRouteIndex(routes, "*.example.com")
		require.NotEqual(t, -1, exact)
		require.NotEqual(t, -1, wild)
		assert.Less(t, wild, exact, "the newer wildcard recovery route keeps its place ahead of the exact one")
	})

	t.Run("exact newer", func(t *testing.T) {
		cfg, _ := pathPrefixGenerate(t, []models.ProxyHost{
			selfHostConfig("wild", "*.example.com"),
			selfHostConfig("app", "app.example.com"),
		}, opts...)
		routes := pathPrefixRoutes(cfg)
		exact := recoveryRouteIndex(routes, "app.example.com")
		wild := recoveryRouteIndex(routes, "*.example.com")
		require.NotEqual(t, -1, exact)
		require.NotEqual(t, -1, wild)
		assert.Less(t, exact, wild, "the newer exact recovery route comes first")
	})
}
