package caddy

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/security/forwardauth"
	"github.com/Wikid82/charon/backend/internal/security/selfhop"
)

const gatewayDomain = "app.example.com"

// gatewayHost is an enabled host with the sign-in gateway on, reached through a plain upstream.
func gatewayHost(locations ...models.Location) models.ProxyHost {
	return models.ProxyHost{
		UUID: "gw-host", DomainNames: gatewayDomain, Enabled: true, ForwardAuthEnabled: true,
		ForwardHost: "10.0.0.5", ForwardPort: 3000, Locations: locations,
	}
}

// gatewayOpts returns the options of a gateway-capable deployment: self-hop configured and readiness as given.
func gatewayOpts(t *testing.T, ready bool) []GenerateConfigOption {
	t.Helper()
	return []GenerateConfigOption{WithSelfHop(context.Background(), SelfHopSettings{Secret: testHopSecret(t), Port: "8080"}), WithForwardAuth(ready)}
}

// routesFor returns every route of the server whose match names domain, in generated order.
func routesFor(cfg *Config, domain string) []*Route {
	var out []*Route
	for _, r := range cfg.Apps.HTTP.Servers["charon_server"].Routes {
		for _, m := range r.Match {
			if slices.Contains(m.Host, domain) {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

// mainRouteFor returns the route of domain that has no path matcher.
func mainRouteFor(t *testing.T, cfg *Config) *Route {
	t.Helper()
	for _, r := range routesFor(cfg, gatewayDomain) {
		if len(r.Match) == 0 || len(r.Match[0].Path) == 0 {
			return r
		}
	}
	t.Fatalf("no main route for %s", gatewayDomain)
	return nil
}

// asMap normalises a handler to its JSON form, so tests read the same shape Caddy receives.
func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

// handlerNames lists the handler of each entry in order.
func handlerNames(t *testing.T, handle []Handler) []string {
	t.Helper()
	names := make([]string, 0, len(handle))
	for _, h := range handle {
		name, _ := asMap(t, h)["handler"].(string)
		names = append(names, name)
	}
	return names
}

// stageOrder lists the stage values of the vars handlers in order.
func stageOrder(t *testing.T, handle []Handler) []string {
	t.Helper()
	var stages []string
	for _, h := range handle {
		m := asMap(t, h)
		if m["handler"] != "vars" {
			continue
		}
		if s, ok := m[accessLogStageKey].(string); ok {
			stages = append(stages, s)
		}
	}
	return stages
}

// verifyIndex returns the position of the forward-auth sub-request in handle, or -1.
func verifyIndex(t *testing.T, handle []Handler) int {
	t.Helper()
	for i, h := range handle {
		m := asMap(t, h)
		if m["handler"] == "reverse_proxy" {
			if _, ok := m["rewrite"]; ok {
				return i
			}
		}
	}
	return -1
}

// verifyHandlerOf returns the forward-auth sub-request of handle in JSON form.
func verifyHandlerOf(t *testing.T, handle []Handler) map[string]any {
	t.Helper()
	i := verifyIndex(t, handle)
	require.GreaterOrEqual(t, i, 0, "no forward-auth sub-request in route")
	return asMap(t, handle[i])
}

func TestForwardAuth_MainRouteShape(t *testing.T) {
	opts := gatewayOpts(t, true)
	cfg := generateWithOpts(t, []models.ProxyHost{gatewayHost()}, opts...)
	route := mainRouteFor(t, cfg)

	assert.Equal(t, []string{"log_append", "vars", "headers", "reverse_proxy", "headers", "subroute", "vars", "reverse_proxy"},
		handlerNames(t, route.Handle), "forward-auth chain sits between the security pre-handlers and the upstream")
	assert.Equal(t, []string{stageForwardAuth, stageUpstream}, stageOrder(t, route.Handle))

	verify := verifyHandlerOf(t, route.Handle)
	assert.Equal(t, []any{map[string]any{"dial": "127.0.0.1:8080"}}, verify["upstreams"])
	assert.Equal(t, map[string]any{"method": "GET", "uri": forwardAuthVerifyPath}, verify["rewrite"])

	request, ok := verify["headers"].(map[string]any)["request"].(map[string]any)
	require.True(t, ok)
	set, ok := request["set"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{hopSecretOf(t, opts)}, set[selfhop.HeaderSecret])
	assert.Equal(t, []any{"{http.request.host}"}, set["X-Forwarded-Host"], "the verify host comes from the request, through the self-hop")
	assert.Equal(t, []any{"{http.request.method}"}, set["X-Forwarded-Method"])
	assert.Equal(t, []any{"{http.request.uri}"}, set["X-Forwarded-Uri"])
	assert.Equal(t, []any{"Authorization"}, request["delete"], "a client bearer token never reaches the check")

	responses, ok := verify["handle_response"].([]any)
	require.True(t, ok)
	require.Len(t, responses, 2, "a copy entry and a fallback entry")
	assert.Equal(t, map[string]any{"status_code": []any{float64(2)}}, responses[1].(map[string]any)["match"], "only a 2xx answer continues")
}

// hopSecretOf reads the hop secret back out of the options, so a test can compare the header value.
func hopSecretOf(t *testing.T, opts []GenerateConfigOption) string {
	t.Helper()
	resolved := resolveGenerateConfigOptions(opts)
	require.NotNil(t, resolved.selfHop)
	return resolved.selfHop.secret.Reveal()
}

func TestForwardAuth_IdentityHeadersRemovedBeforeAndCopiedAfterTheCheck(t *testing.T) {
	cfg := generateWithOpts(t, []models.ProxyHost{gatewayHost()}, gatewayOpts(t, true)...)
	handle := mainRouteFor(t, cfg).Handle

	before := asMap(t, handle[verifyIndex(t, handle)-1])
	assert.Equal(t, "headers", before["handler"])
	assert.Equal(t, map[string]any{"delete": []any{"X-Forwarded-User", "X-Forwarded-Groups", "X-Forwarded-Name"}}, before["request"],
		"client-supplied identity headers are removed before Charon is asked")

	verify := verifyHandlerOf(t, handle)
	responses := verify["handle_response"].([]any)
	assert.Equal(t, map[string]any{
		"status_code": []any{float64(2)},
		"headers":     map[string]any{"X-Forwarded-User": []any{}, "X-Forwarded-Groups": []any{}, "X-Forwarded-Name": []any{}},
	}, responses[0].(map[string]any)["match"], "copy only when Charon answers all three identity headers")
	assert.NotContains(t, responses[1].(map[string]any), "routes", "a 2xx without them continues with no identity header")
	copyOps := verify["handle_response"].([]any)[0].(map[string]any)["routes"].([]any)[0].(map[string]any)["handle"].([]any)[0].(map[string]any)
	assert.Equal(t, "headers", copyOps["handler"])
	assert.Equal(t, map[string]any{"set": map[string]any{
		"X-Forwarded-User":   []any{"{http.reverse_proxy.header.X-Forwarded-User}"},
		"X-Forwarded-Groups": []any{"{http.reverse_proxy.header.X-Forwarded-Groups}"},
		"X-Forwarded-Name":   []any{"{http.reverse_proxy.header.X-Forwarded-Name}"},
	}}, copyOps["request"], "identity headers come from Charon's answer only")
}

func TestForwardAuth_PlacedAfterAccessList(t *testing.T) {
	acl := models.AccessList{ID: 7, Name: "Office", Enabled: true, Type: "whitelist", IPRules: `[{"cidr":"10.1.1.0/24"}]`}
	host := gatewayHost()
	host.AccessListID = &acl.ID
	host.AccessList = &acl

	cfg := generateWithOpts(t, []models.ProxyHost{host}, gatewayOpts(t, true)...)
	handle := mainRouteFor(t, cfg).Handle

	assert.Equal(t, []string{stageAccessList, stageForwardAuth, stageUpstream}, stageOrder(t, handle))
	aclIndex := slices.IndexFunc(handle, func(h Handler) bool { return asMap(t, h)["handler"] == "subroute" })
	require.GreaterOrEqual(t, aclIndex, 0, "the access list handler is present")
	assert.Less(t, aclIndex, verifyIndex(t, handle), "the access list refuses before Charon is asked")
}

func TestForwardAuth_LocationRoutesGetTheCheck(t *testing.T) {
	host := gatewayHost(
		models.Location{Path: "/api", ForwardHost: "10.0.0.6", ForwardPort: 4000},
		models.Location{Path: "/static", ForwardHost: "10.0.0.7", ForwardPort: 5000},
	)
	cfg := generateWithOpts(t, []models.ProxyHost{host}, gatewayOpts(t, true)...)

	routes := routesFor(cfg, gatewayDomain)
	require.Len(t, routes, 3, "main route plus one route per location")
	main := mainRouteFor(t, cfg)
	for _, r := range routes {
		assert.GreaterOrEqual(t, verifyIndex(t, r.Handle), 0, "every route of the host runs the check")
	}
	assert.Equal(t, verifyHandlerOf(t, main.Handle), verifyHandlerOf(t, routes[0].Handle), "locations use the same check as the main route")
}

func TestForwardAuth_FailsClosedWhenNotBuilt(t *testing.T) {
	disabledHost := gatewayHost()
	disabledHost.ForwardAuthEnabled = false

	tests := []struct {
		name       string
		opts       func(t *testing.T) []GenerateConfigOption
		host       models.ProxyHost
		wantReason string
		wantCount  ModuleEnforcement
	}{
		{
			name:       "not ready",
			opts:       func(t *testing.T) []GenerateConfigOption { return gatewayOpts(t, false) },
			host:       gatewayHost(),
			wantReason: ReasonForwardAuthNotReady,
			wantCount:  ModuleEnforcement{Eligible: 1, Protected: 0, Reason: ReasonForwardAuthNotReady},
		},
		{
			name: "no self-hop configured (split deployment)",
			opts: func(_ *testing.T) []GenerateConfigOption { return []GenerateConfigOption{WithForwardAuth(true)} },
			host: gatewayHost(), wantReason: ReasonForwardAuthNoSelfHop,
			wantCount: ModuleEnforcement{Eligible: 1, Protected: 0, Reason: ReasonForwardAuthNoSelfHop},
		},
		{
			name: "self-hop without a secret",
			opts: func(_ *testing.T) []GenerateConfigOption {
				return []GenerateConfigOption{WithSelfHop(context.Background(), SelfHopSettings{Secret: nil, Port: "8080"}), WithForwardAuth(true)}
			},
			host: gatewayHost(), wantReason: ReasonForwardAuthNoSelfHop,
			wantCount: ModuleEnforcement{Eligible: 1, Protected: 0, Reason: ReasonForwardAuthNoSelfHop},
		},
		{
			name:      "host without the gateway is not counted",
			opts:      func(t *testing.T) []GenerateConfigOption { return gatewayOpts(t, false) },
			host:      disabledHost,
			wantCount: ModuleEnforcement{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var report EnforcementReport
			opts := append(tc.opts(t), WithEnforcementSink(func(r EnforcementReport) { report = r }))
			cfg := generateWithOpts(t, []models.ProxyHost{tc.host}, opts...)
			require.NoError(t, Validate(cfg))

			assert.Equal(t, tc.wantCount, report.ForwardAuth)
			if tc.host.ForwardAuthEnabled {
				route := mainRouteFor(t, cfg)
				assert.Equal(t, -1, verifyIndex(t, route.Handle), "no check reaches the upstream path")
				assert.Equal(t, []string{stageForwardAuth, stageUpstream}, stageOrder(t, route.Handle))
				assert.Contains(t, handlerNames(t, route.Handle), "static_response", "the refusal replaces the check")
			}
		})
	}
}

func TestForwardAuth_FailClosedOnLocationRoutes(t *testing.T) {
	host := gatewayHost(models.Location{Path: "/api", ForwardHost: "10.0.0.6", ForwardPort: 4000})
	var report EnforcementReport
	cfg := generateWithOpts(t, []models.ProxyHost{host}, append(gatewayOpts(t, false), WithEnforcementSink(func(r EnforcementReport) { report = r }))...)

	for _, r := range routesFor(cfg, gatewayDomain) {
		assert.Equal(t, -1, verifyIndex(t, r.Handle))
		assert.Equal(t, []string{stageForwardAuth, stageUpstream}, stageOrder(t, r.Handle))
	}
	assert.Equal(t, 1, report.ForwardAuth.Eligible, "the host counts once, however many routes it has")
}

func TestForwardAuth_PlainHostIsUnchanged(t *testing.T) {
	plain := gatewayHost()
	plain.ForwardAuthEnabled = false

	without := generateWithOpts(t, []models.ProxyHost{plain}, WithSelfHop(context.Background(), SelfHopSettings{Secret: testHopSecret(t), Port: "8080"}))
	with := generateWithOpts(t, []models.ProxyHost{plain}, gatewayOpts(t, true)...)

	assert.Equal(t, asMap(t, mainRouteFor(t, without)), asMap(t, mainRouteFor(t, with)),
		"a host without the gateway gets no check and no stage change")
	assert.NotContains(t, stageOrder(t, mainRouteFor(t, with).Handle), stageForwardAuth)
}

func TestForwardAuth_CookieRemovalRegexps(t *testing.T) {
	strip := regexp.MustCompile(forwardAuthCookieStripPattern)
	leading := regexp.MustCompile(forwardAuthCookieLeadingPattern)
	empty := regexp.MustCompile(forwardAuthEmptyCookiePattern)
	apply := func(v string) string { return leading.ReplaceAllString(strip.ReplaceAllString(v, ""), "") }

	tests := []struct {
		name, in, want string
	}{
		{"alone", "charon_fwd_auth=abc", ""},
		{"first", "charon_fwd_auth=abc; a=1", "a=1"},
		{"middle", "a=1; charon_fwd_auth=abc; b=2", "a=1; b=2"},
		{"last", "a=1; charon_fwd_auth=abc", "a=1"},
		{"no space after separator", "a=1;charon_fwd_auth=abc;b=2", "a=1;b=2"},
		{"similar name is kept", "xcharon_fwd_auth=1", "xcharon_fwd_auth=1"},
		{"similar name kept beside ours", "a=1; xcharon_fwd_auth=1; charon_fwd_auth=abc", "a=1; xcharon_fwd_auth=1"},
		{"no cookie of ours", "a=1; b=2", "a=1; b=2"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := apply(tc.in)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, got == "", empty.MatchString(got), "an empty result is the one the delete rule catches")
		})
	}
	assert.False(t, empty.MatchString("a=1"), "a cookie left behind keeps the header")
}

func TestForwardAuth_CookieRemovalHandlersAreGenerated(t *testing.T) {
	cfg := generateWithOpts(t, []models.ProxyHost{gatewayHost()}, gatewayOpts(t, true)...)
	handle := mainRouteFor(t, cfg).Handle
	i := verifyIndex(t, handle)
	require.GreaterOrEqual(t, i, 0)

	replace := asMap(t, handle[i+1])
	assert.Equal(t, "headers", replace["handler"])
	ops := replace["request"].(map[string]any)["replace"].(map[string]any)["Cookie"].([]any)
	require.Len(t, ops, 2)
	assert.Equal(t, forwardAuthCookieStripPattern, ops[0].(map[string]any)["search_regexp"])
	assert.Equal(t, forwardAuthCookieLeadingPattern, ops[1].(map[string]any)["search_regexp"])

	subroute := asMap(t, handle[i+2])
	assert.Equal(t, "subroute", subroute["handler"])
	route := subroute["routes"].([]any)[0].(map[string]any)
	assert.Equal(t, map[string]any{"header_regexp": map[string]any{"Cookie": map[string]any{"pattern": forwardAuthEmptyCookiePattern}}},
		route["match"].([]any)[0])
	assert.Equal(t, map[string]any{"handler": "headers", "request": map[string]any{"delete": []any{"Cookie"}}},
		route["handle"].([]any)[0])
}

func TestForwardAuth_VerifyDialUsesSelfHopAddress(t *testing.T) {
	hop := &selfHopConfig{port: "9090"}
	assert.Equal(t, "127.0.0.1:9090", hop.dialAddress())

	cfg := generateWithOpts(t, []models.ProxyHost{gatewayHost()}, WithSelfHop(context.Background(), SelfHopSettings{Secret: testHopSecret(t), Port: "9090"}), WithForwardAuth(true))
	verify := verifyHandlerOf(t, mainRouteFor(t, cfg).Handle)
	assert.Equal(t, []any{map[string]any{"dial": hop.dialAddress()}}, verify["upstreams"])
}

func TestForwardAuth_GeneratedConfigPassesValidation(t *testing.T) {
	for _, ready := range []bool{true, false} {
		cfg := generateWithOpts(t, []models.ProxyHost{
			gatewayHost(models.Location{Path: "/api", ForwardHost: "10.0.0.6", ForwardPort: 4000}),
		}, gatewayOpts(t, ready)...)
		require.NoError(t, Validate(cfg), "ready=%v", ready)
	}
}

func TestForwardAuth_UnavailableHandlerIsTerminalRefusal(t *testing.T) {
	h := asMap(t, forwardAuthUnavailableHandler())
	assert.Equal(t, "static_response", h["handler"])
	assert.Equal(t, float64(503), h["status_code"])
}

// The manager reads readiness at every apply: without a source a gateway host fails closed, and a source that turns
// ready changes the next generated config.
func TestManager_ApplyConfig_ForwardAuthReadinessSource(t *testing.T) {
	m, client, db, _ := newHopManager(t)
	m.SetSelfHop(testHopSecret(t), "8080", testHopInstance)
	require.NoError(t, db.Create(&models.ProxyHost{UUID: "gw-host", DomainNames: gatewayDomain, ForwardHost: "10.0.0.5",
		ForwardPort: 3000, Enabled: true, ForwardAuthEnabled: true}).Error)

	require.NoError(t, m.ApplyConfig(context.Background()))
	require.Len(t, client.loaded, 1)
	assert.Equal(t, -1, verifyIndex(t, mainRouteFor(t, client.loaded[0]).Handle), "no source means not ready")

	ready := false
	m.SetForwardAuthReady(func() bool { return ready })
	ready = true
	require.NoError(t, m.ApplyConfig(context.Background()))
	require.Len(t, client.loaded, 2)
	assert.GreaterOrEqual(t, verifyIndex(t, mainRouteFor(t, client.loaded[1]).Handle), 0, "ready source adds the check")
}

func TestManager_ForwardAuthIsReady_NilSourceIsNotReady(t *testing.T) {
	m := &Manager{}
	assert.False(t, m.forwardAuthIsReady())
}

// Exploit probes are refused by BlockExploits before the gateway check, so a probe that carries a valid gateway cookie
// never reaches Charon's verify. The check still precedes the advanced handlers and the upstream.
func TestForwardAuth_RunsAfterExploitBlock(t *testing.T) {
	host := gatewayHost()
	host.BlockExploits = true
	cfg := generateWithOpts(t, []models.ProxyHost{host}, gatewayOpts(t, true)...)
	handle := mainRouteFor(t, cfg).Handle

	exploitJSON, err := json.Marshal(BlockExploitsHandler())
	require.NoError(t, err)
	exploit := slices.IndexFunc(handle, func(h Handler) bool {
		raw, marshalErr := json.Marshal(h)
		return marshalErr == nil && bytes.Equal(raw, exploitJSON)
	})
	require.GreaterOrEqual(t, exploit, 0, "the exploit block is in the route")
	verify := verifyIndex(t, handle)
	require.GreaterOrEqual(t, verify, 0)
	assert.Less(t, exploit, verify, "exploit probes are refused before Charon is asked")
	assert.Equal(t, []string{stageForwardAuth, stageUpstream}, stageOrder(t, handle))
}

// gatewayCookieStrip is the search pattern of the gateway cookie removal, as it appears in the generated JSON.
const gatewayCookieStrip = forwardauth.CookieName + `=[^;]*`

// mainRouteOf returns the route of domain that has no path matcher, as mainRouteFor does for the gateway host.
func mainRouteOf(t *testing.T, cfg *Config, domain string) *Route {
	t.Helper()
	for _, r := range routesFor(cfg, domain) {
		if len(r.Match) == 0 || len(r.Match[0].Path) == 0 {
			return r
		}
	}
	t.Fatalf("no main route for %s", domain)
	return nil
}

// countGatewayCookieStrips counts the gateway cookie removals in a handler chain.
func countGatewayCookieStrips(t *testing.T, handle []Handler) int {
	t.Helper()
	raw, err := json.Marshal(handle)
	require.NoError(t, err)
	return bytes.Count(raw, []byte(gatewayCookieStrip))
}

// siblingHost is a plain host under the cookie domain: it has no gateway check, but browsers send it the gateway cookie.
func siblingHost(locations ...models.Location) models.ProxyHost {
	return models.ProxyHost{
		UUID: "sibling-host", DomainNames: "sibling.example.com", Enabled: true,
		ForwardHost: "10.0.0.8", ForwardPort: 8000, Locations: locations,
	}
}

func TestForwardAuth_CookieDomainStripsOnSiblingHosts(t *testing.T) {
	host := siblingHost(models.Location{Path: "/api", ForwardHost: "10.0.0.9", ForwardPort: 9000})
	cfg := generateWithOpts(t, []models.ProxyHost{host}, WithForwardAuthCookieDomain("example.com"))

	routes := routesFor(cfg, "sibling.example.com")
	require.Len(t, routes, 2, "main route plus one route for the location")
	for _, r := range routes {
		assert.Equal(t, 1, countGatewayCookieStrips(t, r.Handle), "every route of a host under the cookie domain strips the cookie")
		assert.Equal(t, -1, verifyIndex(t, r.Handle), "a plain host gets no gateway check")
	}
}

func TestForwardAuth_CookieDomainLeavesOutsideHostsByteIdentical(t *testing.T) {
	outside := siblingHost()
	outside.UUID = "outside-host"
	outside.DomainNames = "other.org"

	without := generateWithOpts(t, []models.ProxyHost{outside})
	with := generateWithOpts(t, []models.ProxyHost{outside}, WithForwardAuthCookieDomain("example.com"))

	assert.Equal(t, asMap(t, mainRouteOf(t, without, "other.org")), asMap(t, mainRouteOf(t, with, "other.org")),
		"a host outside the cookie domain keeps the same configuration")
	assert.Equal(t, 0, countGatewayCookieStrips(t, mainRouteOf(t, with, "other.org").Handle))
}

func TestForwardAuth_CookieDomainUnsetAddsNothing(t *testing.T) {
	host := siblingHost()
	cfg := generateWithOpts(t, []models.ProxyHost{host}, WithForwardAuthCookieDomain(""))
	assert.Equal(t, 0, countGatewayCookieStrips(t, mainRouteOf(t, cfg, "sibling.example.com").Handle))
}

func TestForwardAuth_GatewayHostUnderCookieDomainStripsOnce(t *testing.T) {
	cfg := generateWithOpts(t, []models.ProxyHost{gatewayHost()}, append(gatewayOpts(t, true), WithForwardAuthCookieDomain("example.com"))...)
	assert.Equal(t, 1, countGatewayCookieStrips(t, mainRouteFor(t, cfg).Handle), "the gateway check already strips the cookie")
}

func TestForwardAuth_GatewayHostFailClosedUnderCookieDomainStillStrips(t *testing.T) {
	cfg := generateWithOpts(t, []models.ProxyHost{gatewayHost()}, append(gatewayOpts(t, false), WithForwardAuthCookieDomain("example.com"))...)
	assert.Equal(t, 1, countGatewayCookieStrips(t, mainRouteFor(t, cfg).Handle), "a host without the check strips the cookie in its refusal chain")
}

func TestForwardAuth_CookieScopedHost(t *testing.T) {
	scoped := &generateConfigOptions{forwardAuthCookieDomain: "example.com"}
	assert.True(t, scoped.cookieScopedHost([]string{"other.org", "app.example.com"}), "any name under the domain scopes the host")
	assert.False(t, scoped.cookieScopedHost([]string{"other.org", "notexample.com"}))
	assert.False(t, (&generateConfigOptions{}).cookieScopedHost([]string{"app.example.com"}), "no domain scopes nothing")
}

func TestManager_ForwardAuthCookieDomainValue(t *testing.T) {
	assert.Empty(t, (&Manager{}).forwardAuthCookieDomainValue(), "without a source there is no domain")

	m := &Manager{}
	m.SetForwardAuthCookieDomain(func() string { return "example.com" })
	assert.Equal(t, "example.com", m.forwardAuthCookieDomainValue())
}

// A terminal route replaces the rest of its handler chain with an empty handler (modules/caddyhttp/routes.go in Caddy
// v2.11), so the upstream never runs. No handler the gateway adds may contain one: the cookie removal subroute in
// particular must fall through to the upstream.
func TestForwardAuth_NoTerminalRouteInGeneratedChains(t *testing.T) {
	hosts := []models.ProxyHost{
		gatewayHost(models.Location{Path: "/api", ForwardHost: "10.0.0.6", ForwardPort: 4000}),
		siblingHost(models.Location{Path: "/api", ForwardHost: "10.0.0.9", ForwardPort: 9000}),
	}
	cfg := generateWithOpts(t, hosts, append(gatewayOpts(t, true), WithForwardAuthCookieDomain("example.com"))...)

	for _, domain := range []string{gatewayDomain, "sibling.example.com"} {
		routes := routesFor(cfg, domain)
		require.NotEmpty(t, routes, "routes for %s", domain)
		for _, r := range routes {
			raw, err := json.Marshal(r.Handle)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), `"terminal":true`,
				"a terminal route inside the handler chain of %s ends the request before the upstream", domain)
		}
	}
	for name, handlers := range map[string][]Handler{
		"cookieRemoval":         cookieRemoval(),
		"identityHeaderRemoval": {identityHeaderRemoval()},
		"verifyHandler":         {(&generateConfigOptions{selfHop: &selfHopConfig{port: "8080", secret: testHopSecret(t)}}).verifyHandler()},
	} {
		raw, err := json.Marshal(handlers)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), `"terminal":true`, name)
	}
}

// The verify handle_response follows Caddy's own forward_auth directive (modules/caddyhttp/reverseproxy/forwardauth):
// a 2xx entry whose matcher requires each identity header to be present, and a 2xx fall-through entry with no routes.
// reverse_proxy runs a 2xx entry with no routes as a no-op, so the chain continues. Routes that run after an entry
// match fall through to the rest of the chain, because none is terminal.
func TestForwardAuth_HandleResponseMatchesUpstreamShape(t *testing.T) {
	entries := verifyHandlerOf(t, mainRouteFor(t, generateWithOpts(t, []models.ProxyHost{gatewayHost()}, gatewayOpts(t, true)...)).Handle)["handle_response"].([]any)
	require.Len(t, entries, 2)

	copyEntry := asMap(t, entries[0])
	match := asMap(t, copyEntry["match"])
	assert.Equal(t, []any{float64(2)}, match["status_code"])
	headers := asMap(t, match["headers"])
	for _, name := range forwardAuthIdentityHeaders {
		assert.Equal(t, []any{}, headers[name], "%s must be present (empty list means exists)", name)
	}
	require.NotEmpty(t, copyEntry["routes"], "the copy entry runs its header routes")

	fallback := asMap(t, entries[1])
	assert.Equal(t, map[string]any{"status_code": []any{float64(2)}}, fallback["match"])
	assert.NotContains(t, fallback, "routes", "a 2xx answer without the identity headers continues with no routes")
}
