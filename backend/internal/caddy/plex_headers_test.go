package caddy

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// plexRequestSet returns the request.set map of the reverse_proxy handler built for a plex host.
func plexRequestSet(t *testing.T, enableStandardHeaders bool) map[string][]string {
	t.Helper()
	h := ReverseProxyHandler("plex.lan:32400", "plex", enableStandardHeaders)
	hdrs, ok := h["headers"].(map[string]any)
	if !ok {
		return map[string][]string{}
	}
	return hdrs["request"].(map[string]any)["set"].(map[string][]string)
}

// TestReverseProxyHandler_PlexNeverSetsXPlexHeaders guards against re-introducing placeholder-based
// X-Plex-* headers. Caddy forwards client-sent headers natively; a placeholder that resolves to
// empty emits a second, empty copy that Plex rejects as a missing token.
func TestReverseProxyHandler_PlexNeverSetsXPlexHeaders(t *testing.T) {
	for _, enable := range []bool{true, false} {
		set := plexRequestSet(t, enable)
		for key := range set {
			assert.False(t, strings.HasPrefix(key, "X-Plex-"),
				"plex preset must not set %s (enableStandardHeaders=%v)", key, enable)
		}
	}
}

func TestReverseProxyHandler_PlexStandardHeadersOnly(t *testing.T) {
	set := plexRequestSet(t, true)
	require.Len(t, set, 4)
	assert.Contains(t, set, "X-Real-IP")
	assert.Contains(t, set, "X-Forwarded-Proto")
	assert.Contains(t, set, "X-Forwarded-Host")
	assert.Contains(t, set, "X-Forwarded-Port")
}

func TestReverseProxyHandler_PlexLegacyFallbackHeaders(t *testing.T) {
	set := plexRequestSet(t, false)
	require.Len(t, set, 2)
	assert.Equal(t, []string{"{http.vars.client_ip}"}, set["X-Real-IP"])
	assert.Equal(t, []string{"{http.request.host}"}, set["X-Forwarded-Host"])
}
