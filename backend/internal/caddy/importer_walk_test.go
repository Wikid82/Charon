package caddy

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// authPromptJSON is a mappable password prompt for a site, using the throwaway golden hash.
const authPromptJSON = `{"handler":"authentication","providers":{"http_basic":{"accounts":[{"username":"alice","password":"` +
	goldenBasicAuthHash + `"}],"hash":{"algorithm":"bcrypt"}}}}`

// extractSite imports one host whose route handle list is handles (a JSON array) and returns the parsed host.
func extractSite(t *testing.T, handles string) ParsedHost {
	t.Helper()
	cfg := `{"apps":{"http":{"servers":{"srv0":{"listen":[":80"],"routes":[{"match":[{"host":["site.example.test"]}],"handle":` +
		handles + `}]}}}}}`
	res, err := NewImporter("").ExtractHosts([]byte(cfg))
	require.NoError(t, err)
	require.Len(t, res.Hosts, 1)
	return res.Hosts[0]
}

// proxyJSON is a reverse_proxy handler to one dial, with optional extra fields (a JSON object body, may be empty).
func proxyJSON(dial, extra string) string {
	if extra != "" {
		extra = "," + extra
	}
	return fmt.Sprintf(`{"handler":"reverse_proxy","upstreams":[{"dial":%q}]%s}`, dial, extra)
}

// scopedRouteJSON is one subroute route limited to a path, holding handle.
func scopedRouteJSON(handle string) string {
	return `{"match":[{"path":["/api/*"]}],"handle":[` + handle + `]}`
}

// catchAllRouteJSON is one subroute route without a matcher, holding handle.
func catchAllRouteJSON(handle string) string {
	return `{"handle":[` + handle + `]}`
}

// subrouteJSON wraps routes (already JSON route objects) in a subroute handler.
func subrouteJSON(routes ...string) string {
	return `{"handler":"subroute","routes":[` + strings.Join(routes, ",") + `]}`
}

func TestExtractHosts_ReadsEveryRouteOfSubroute(t *testing.T) {
	// #2261: the API route comes first and the catch-all second. The catch-all is the app; the API is a scoped upstream.
	host := extractSite(t, `[`+subrouteJSON(
		scopedRouteJSON(proxyJSON("api:3000", "")),
		catchAllRouteJSON(proxyJSON("app:80", "")),
	)+`]`)

	assert.Equal(t, "app", host.ForwardHost)
	assert.Equal(t, 80, host.ForwardPort)
	assert.Equal(t, []string{upstreamWarnScoped}, host.Warnings)
	assert.False(t, host.PromptNotImported)
}

func TestExtractHosts_ScopedUpstreamWithSameDialHasNoWarning(t *testing.T) {
	host := extractSite(t, `[`+subrouteJSON(
		scopedRouteJSON(proxyJSON("app:80", "")),
		catchAllRouteJSON(proxyJSON("app:80", "")),
	)+`]`)

	assert.Equal(t, "app", host.ForwardHost)
	assert.Empty(t, host.Warnings)
}

func TestExtractHosts_OnlyScopedUpstreamIsNotImportable(t *testing.T) {
	host := extractSite(t, `[`+subrouteJSON(scopedRouteJSON(proxyJSON("api:3000", "")))+`]`)

	assert.Empty(t, host.ForwardHost, "a host whose upstreams are all scoped has no target")
	assert.Equal(t, 0, host.ForwardPort)
	assert.Equal(t, []string{upstreamWarnOnlyScoped}, host.Warnings)
}

func TestPickUpstream_FirstUnscopedProxyWins(t *testing.T) {
	handles := `[` + proxyJSON("first:80", "") + `,` + proxyJSON("second:80", "") + `]`
	var parsed []*CaddyHandler
	require.NoError(t, json.Unmarshal([]byte(handles), &parsed))

	upstream, warnings := pickUpstream(scanSite(parsed))
	require.NotNil(t, upstream)
	assert.Equal(t, "first:80", upstreamDial(upstream))
	assert.Empty(t, warnings)
}

func TestPickUpstream_NoProxyReturnsNil(t *testing.T) {
	upstream, warnings := pickUpstream(scanSite([]*CaddyHandler{{Handler: "headers"}}))
	assert.Nil(t, upstream)
	assert.Empty(t, warnings)
}

func TestExtractHosts_NestedSubroutesAreRead(t *testing.T) {
	inner := subrouteJSON(catchAllRouteJSON(proxyJSON("deep:8080", "")))
	host := extractSite(t, `[`+subrouteJSON(
		scopedRouteJSON(proxyJSON("api:3000", "")),
		catchAllRouteJSON(inner),
	)+`]`)

	assert.Equal(t, "deep", host.ForwardHost)
	assert.Equal(t, 8080, host.ForwardPort)
	assert.Equal(t, []string{upstreamWarnScoped}, host.Warnings)
}

func TestExtractHosts_ScopeIsInheritedByNestedRoutes(t *testing.T) {
	// The whole inner subroute sits under a path match, so its proxy is scoped and cannot be picked.
	inner := subrouteJSON(catchAllRouteJSON(proxyJSON("inner:80", "")))
	host := extractSite(t, `[`+subrouteJSON(
		scopedRouteJSON(inner),
		catchAllRouteJSON(proxyJSON("app:80", "")),
	)+`]`)

	assert.Equal(t, "app", host.ForwardHost)
	assert.Equal(t, []string{upstreamWarnScoped}, host.Warnings)
}

func TestExtractHosts_ForwardAuthSiteUsesTheAppNotTheAuthServer(t *testing.T) {
	cfg := loadForwardAuthFixture(t)
	res, err := (&Importer{}).ExtractHosts(cfg)
	require.NoError(t, err)
	require.Len(t, res.Hosts, 1)
	host := res.Hosts[0]

	assert.Equal(t, "fa-import.example.test", host.DomainNames)
	assert.Equal(t, "app-server", host.ForwardHost, "the forward_auth auth server is not the upstream")
	assert.Equal(t, 8080, host.ForwardPort)
	assert.Equal(t, "http", host.ForwardScheme)
	assert.False(t, host.BasicAuthEnabled)
	assert.False(t, host.PromptNotImported, "no password prompt was found")
	assert.Equal(t, []string{basicAuthWarnOpaque}, host.Warnings)
}

func loadForwardAuthFixture(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/import_forward_auth_adapted.json")
	require.NoError(t, err)
	return raw
}

func TestExtractHosts_HandleResponseProxyIsNotPicked(t *testing.T) {
	// An unscoped proxy with handle_response is an auth hop placed before the app proxy.
	auth := `{"handler":"reverse_proxy","upstreams":[{"dial":"auth:9091"}],"handle_response":[{"routes":[]}]}`
	host := extractSite(t, `[`+auth+`,`+proxyJSON("app:8080", "")+`]`)

	assert.Equal(t, "app", host.ForwardHost)
	assert.Equal(t, 8080, host.ForwardPort)
	assert.Equal(t, []string{basicAuthWarnOpaque}, host.Warnings)
}

func TestExtractHosts_HandleResponseOnlyProxyHasNoTarget(t *testing.T) {
	auth := `{"handler":"reverse_proxy","upstreams":[{"dial":"auth:9091"}],"handle_response":[{"routes":[]}]}`
	host := extractSite(t, `[`+auth+`]`)

	assert.Empty(t, host.ForwardHost)
	assert.Equal(t, []string{basicAuthWarnOpaque}, host.Warnings)
}

func TestExtractHosts_InvokeMakesSiteOpaque(t *testing.T) {
	host := extractSite(t, `[{"handler":"invoke","name":"shared"},`+proxyJSON("app:80", "")+`]`)

	assert.Equal(t, "app", host.ForwardHost)
	assert.False(t, host.PromptNotImported)
	assert.Equal(t, []string{basicAuthWarnOpaque}, host.Warnings)
}

func TestExtractHosts_OpaquePromptElsewhereIsStillMapped(t *testing.T) {
	host := extractSite(t, `[{"handler":"invoke","name":"shared"},`+authPromptJSON+`,`+proxyJSON("app:80", "")+`]`)

	assert.True(t, host.BasicAuthEnabled)
	assert.Equal(t, goldenBasicAuthHash, host.BasicAuthPasswordHash)
	assert.False(t, host.PromptNotImported)
	assert.Equal(t, []string{basicAuthWarnOpaque}, host.Warnings)
}

func TestExtractHosts_NonSubrouteRouteListIsOpaque(t *testing.T) {
	host := extractSite(t, `[{"handler":"vars","routes":[]},`+proxyJSON("app:80", "")+`]`)

	assert.Equal(t, "app", host.ForwardHost)
	assert.Equal(t, []string{basicAuthWarnOpaque}, host.Warnings)
}

func TestExtractHosts_PathScopedPromptIsNotImportedAndSwitchesHostOff(t *testing.T) {
	host := extractSite(t, `[`+subrouteJSON(
		scopedRouteJSON(authPromptJSON+`,`+proxyJSON("app:80", "")),
	)+`]`)

	assert.False(t, host.BasicAuthEnabled)
	assert.True(t, host.PromptNotImported)
	assert.Contains(t, host.Warnings, basicAuthWarnPathScoped)
	assert.Contains(t, host.Warnings, hostWarnPromptNotImported)
}

func TestExtractHosts_MappedPromptIsNotMarkedNotImported(t *testing.T) {
	host := extractSite(t, `[`+authPromptJSON+`,`+proxyJSON("app:80", "")+`]`)

	assert.True(t, host.BasicAuthEnabled)
	assert.False(t, host.PromptNotImported)
	assert.NotContains(t, host.Warnings, hostWarnPromptNotImported)
}

func TestExtractHosts_SeveralPromptsAreNotImportedAndSwitchOff(t *testing.T) {
	host := extractSite(t, `[`+authPromptJSON+`,`+authPromptJSON+`,`+proxyJSON("app:80", "")+`]`)

	assert.False(t, host.BasicAuthEnabled)
	assert.True(t, host.PromptNotImported)
}

func TestExtractHosts_UnreadableRouteDoesNotSetPromptNotImported(t *testing.T) {
	host := extractSite(t, `[`+subrouteJSON(`"not-a-route"`)+`,`+proxyJSON("app:80", "")+`]`)

	assert.False(t, host.PromptNotImported, "an unreadable route is not a found prompt")
	assert.Equal(t, []string{basicAuthWarnUnreadable}, host.Warnings)
}

func TestExtractHosts_WebsocketFromPickedHandlerOnly(t *testing.T) {
	ws := `"headers":{"Upgrade":["websocket"]}`
	host := extractSite(t, `[`+subrouteJSON(
		scopedRouteJSON(proxyJSON("api:3000", ws)),
		catchAllRouteJSON(proxyJSON("app:80", "")),
	)+`]`)

	assert.Equal(t, "app", host.ForwardHost)
	assert.False(t, host.WebsocketSupport)

	host = extractSite(t, `[`+subrouteJSON(catchAllRouteJSON(proxyJSON("app:80", ws)))+`]`)
	assert.True(t, host.WebsocketSupport)
}

func TestExtractHosts_UnsupportedHandlersWarnOnceAcrossRoutes(t *testing.T) {
	host := extractSite(t, `[`+subrouteJSON(
		catchAllRouteJSON(`{"handler":"file_server"},{"handler":"rewrite"}`),
		catchAllRouteJSON(`{"handler":"file_server"},`+proxyJSON("app:80", "")),
	)+`]`)

	assert.Equal(t, "app", host.ForwardHost)
	// Warnings follow document order; the file_server in the second route is not repeated.
	assert.Equal(t, []string{warnFileServer, warnRewrite}, host.Warnings)
}

func TestExtractHosts_NonArrayRoutesOfSubrouteAreUnreadable(t *testing.T) {
	host := extractSite(t, `[{"handler":"subroute","routes":"nope"},`+proxyJSON("app:80", "")+`]`)

	assert.Equal(t, []string{basicAuthWarnUnreadable}, host.Warnings)
}

func TestExtractHosts_DepthCapMakesSiteOpaque(t *testing.T) {
	deepest := catchAllRouteJSON(proxyJSON("deep:80", ""))
	handle := subrouteJSON(deepest)
	for i := 0; i < maxSiteDepth; i++ {
		handle = subrouteJSON(catchAllRouteJSON(handle))
	}
	host := extractSite(t, `[`+handle+`]`)

	assert.Empty(t, host.ForwardHost, "the proxy sits past the depth cap and is not read")
	assert.Equal(t, []string{basicAuthWarnOpaque}, host.Warnings)
}

func TestScanSite_ReadsSubrouteNilHandlersAndRoutes(t *testing.T) {
	scan := scanSite([]*CaddyHandler{nil, {Handler: "subroute"}})
	assert.Empty(t, scan.handlers)
	assert.False(t, scan.unreadable)
	assert.False(t, scan.opaque)
}

// flattenSite returns the handlers of a site in document order, without their scope.
func flattenSite(handles []*CaddyHandler) []*CaddyHandler {
	var out []*CaddyHandler
	for _, sh := range scanSite(handles).handlers {
		out = append(out, sh.handler)
	}
	return out
}

func TestExtractHosts_WildcardHostMatcherIsScannedLikeAnyOther(t *testing.T) {
	cfg := `{"apps":{"http":{"servers":{"srv0":{"listen":[":80"],"routes":[{"match":[{"host":["*.wild.example.test"]}],"handle":[` +
		subrouteJSON(scopedRouteJSON(proxyJSON("api:3000", "")), catchAllRouteJSON(proxyJSON("app:80", ""))) + `]}]}}}}}`
	res, err := NewImporter("").ExtractHosts([]byte(cfg))
	require.NoError(t, err)
	require.Len(t, res.Hosts, 1)

	assert.Equal(t, "*.wild.example.test", res.Hosts[0].DomainNames)
	assert.Equal(t, "app", res.Hosts[0].ForwardHost)
	assert.Equal(t, []string{upstreamWarnScoped}, res.Hosts[0].Warnings)
}
