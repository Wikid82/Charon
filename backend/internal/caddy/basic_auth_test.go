package caddy

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/Wikid82/charon/backend/internal/models"
)

func TestRequestHeaderRemovalBuildsHeadersDeleteHandler(t *testing.T) {
	raw, err := json.Marshal(requestHeaderRemoval("Authorization", "X-Extra"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"handler":"headers","request":{"delete":["Authorization","X-Extra"]}}`, string(raw))
}

func TestRequestHeaderRemovalCopiesItsNames(t *testing.T) {
	names := []string{"X-One"}
	handler := requestHeaderRemoval(names...)
	names[0] = "X-Changed"

	raw, err := json.Marshal(handler)
	require.NoError(t, err)
	assert.JSONEq(t, `{"handler":"headers","request":{"delete":["X-One"]}}`, string(raw))
}

func TestIdentityHeaderRemovalUsesSharedHelper(t *testing.T) {
	want, err := json.Marshal(requestHeaderRemoval(forwardAuthIdentityHeaders...))
	require.NoError(t, err)
	got, err := json.Marshal(identityHeaderRemoval())
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got))
}

// basicAuthTestHash returns a bcrypt hash at the minimum cost so the generator tests stay fast.
func basicAuthTestHash(t *testing.T) string {
	t.Helper()
	hash, err := models.HashPasswordCost("correct horse", bcrypt.MinCost)
	require.NoError(t, err)
	return hash
}

// basicAuthHost returns an enabled host whose password gate is on and has usable stored credentials.
func basicAuthHost(t *testing.T, uuid string) models.ProxyHost {
	t.Helper()
	return models.ProxyHost{
		UUID: uuid, DomainNames: uuid + ".example.com", Enabled: true, ForwardHost: "10.0.0.5", ForwardPort: 3000,
		BasicAuthEnabled: true, BasicAuthUsername: "alice", BasicAuthPasswordHash: basicAuthTestHash(t),
	}
}

// handlerIndexOf returns the position of the first handler with the given handler name, or -1.
func handlerIndexOf(t *testing.T, handle []Handler, name string) int {
	t.Helper()
	return slices.IndexFunc(handle, func(h Handler) bool { return asMap(t, h)["handler"] == name })
}

func TestBasicAuthHandlers_OffBuildsNothing(t *testing.T) {
	host := basicAuthHost(t, "off")
	host.BasicAuthEnabled = false

	handlers, built := basicAuthHandlers(&host)

	assert.Nil(t, handlers)
	assert.False(t, built)
}

func TestBasicAuthHandlers_UsableHostBuildsGate(t *testing.T) {
	host := basicAuthHost(t, "gate")

	handlers, built := basicAuthHandlers(&host)

	require.True(t, built)
	require.Len(t, handlers, 3)
	assert.Equal(t, stageMark(stageBasicAuth), handlers[0])

	raw, err := json.Marshal(handlers[1:])
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"handler":"authentication","providers":{"http_basic":{
			"accounts":[{"username":"alice","password":"`+host.BasicAuthPasswordHash+`"}],
			"hash":{"algorithm":"bcrypt"},"realm":"Restricted","hash_cache":{}}}},
		{"handler":"headers","request":{"delete":["Authorization"]}}
	]`, string(raw))
}

func TestBasicAuthHandlers_UnusableCredentialsFailClosed(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(h *models.ProxyHost)
	}{
		{name: "empty username", mutate: func(h *models.ProxyHost) { h.BasicAuthUsername = "" }},
		{name: "username with a placeholder brace", mutate: func(h *models.ProxyHost) { h.BasicAuthUsername = "{env.USER}" }},
		{name: "empty hash", mutate: func(h *models.ProxyHost) { h.BasicAuthPasswordHash = "" }},
		{name: "plaintext in the hash field", mutate: func(h *models.ProxyHost) { h.BasicAuthPasswordHash = "correct horse" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			host := basicAuthHost(t, "broken")
			tc.mutate(&host)

			handlers, built := basicAuthHandlers(&host)

			assert.False(t, built)
			require.Len(t, handlers, 2)
			assert.Equal(t, stageMark(stageBasicAuth), handlers[0])
			assert.Equal(t, basicAuthUnavailableHandler(), handlers[1])
		})
	}
}

func TestBasicAuthUnavailableHandlerIsTerminal503(t *testing.T) {
	assert.Equal(t, Handler{
		"handler":     "static_response",
		"status_code": http.StatusServiceUnavailable,
		"body":        "This site is temporarily unavailable.",
	}, basicAuthUnavailableHandler())
}

func TestBasicAuth_MainRouteGateRunsAfterHeadersBeforeUpstream(t *testing.T) {
	host := basicAuthHost(t, "gate")
	host.HSTSEnabled = true // a response-header handler precedes the gate in the prefix

	cfg := generateWithOpts(t, []models.ProxyHost{host})
	handle := routesFor(cfg, host.DomainNames)[0].Handle

	assert.Equal(t, []string{stageBasicAuth, stageUpstream}, stageOrder(t, handle))
	headers := slices.IndexFunc(handle, func(h Handler) bool {
		m := asMap(t, h)
		_, hasResponse := m["response"]
		return m["handler"] == "headers" && hasResponse
	})
	auth := handlerIndexOf(t, handle, "authentication")
	require.GreaterOrEqual(t, auth, 0, "the gate is present")
	assert.Less(t, headers, auth, "response headers still go out on a 401")
	assert.Equal(t, "headers", asMap(t, handle[auth+1])["handler"], "the Authorization header is stripped right after the check")
	assert.Equal(t, map[string]any{"delete": []any{"Authorization"}}, asMap(t, handle[auth+1])["request"])
}

func TestBasicAuth_PlacedAfterAccessList(t *testing.T) {
	acl := models.AccessList{ID: 7, Name: "Office", Enabled: true, Type: "whitelist", IPRules: `[{"cidr":"10.1.1.0/24"}]`}
	host := basicAuthHost(t, "acl")
	host.AccessListID = &acl.ID
	host.AccessList = &acl

	cfg := generateWithOpts(t, []models.ProxyHost{host})
	handle := routesFor(cfg, host.DomainNames)[0].Handle

	assert.Equal(t, []string{stageAccessList, stageBasicAuth, stageUpstream}, stageOrder(t, handle))
}

func TestBasicAuth_LocationRoutesGetTheGate(t *testing.T) {
	host := basicAuthHost(t, "locs")
	host.Locations = []models.Location{{Path: "/api", ForwardHost: "10.0.0.6", ForwardPort: 4000}}

	cfg := generateWithOpts(t, []models.ProxyHost{host})
	routes := routesFor(cfg, host.DomainNames)

	require.Len(t, routes, 2, "main route plus one route for the location")
	for _, r := range routes {
		assert.Equal(t, []string{stageBasicAuth, stageUpstream}, stageOrder(t, r.Handle), "every route of the host runs the gate")
	}
}

func TestBasicAuth_RecoveryRouteOmitsTheGate(t *testing.T) {
	selfCase := selfUpstreamCase(t)
	host := selfCase.host
	host.BasicAuthEnabled = true
	host.BasicAuthUsername = "alice"
	host.BasicAuthPasswordHash = basicAuthTestHash(t)

	routes := pipelineRoutesFor(t, []models.ProxyHost{host}, selfCase.opts...)
	recovery := checkFreePathRoutes(routes, selfCase.domain)

	require.Len(t, recovery, 1, "a self upstream host gets exactly one recovery route")
	assert.Equal(t, -1, handlerIndexOf(t, recovery[0].Handle, "authentication"), "the emergency reset path is never gated")
	assert.NotContains(t, stageOrder(t, recovery[0].Handle), stageBasicAuth)
}

func TestBasicAuth_UnusableHostFailsClosedAndSparesOtherHosts(t *testing.T) {
	broken := basicAuthHost(t, "broken")
	broken.BasicAuthPasswordHash = ""
	plain := models.ProxyHost{UUID: "plain", DomainNames: "plain.example.com", Enabled: true, ForwardHost: "10.0.0.8", ForwardPort: 3000}

	var report EnforcementReport
	cfg := generateWithOpts(t, []models.ProxyHost{broken, plain}, WithEnforcementSink(func(r EnforcementReport) { report = r }))
	require.NoError(t, Validate(cfg))

	brokenHandle := routesFor(cfg, broken.DomainNames)[0].Handle
	assert.Equal(t, []string{stageBasicAuth, stageUpstream}, stageOrder(t, brokenHandle))
	assert.Equal(t, -1, handlerIndexOf(t, brokenHandle, "authentication"), "no account is emitted for unusable credentials")
	assert.GreaterOrEqual(t, handlerIndexOf(t, brokenHandle, "static_response"), 0, "the host answers 503")

	plainHandle := routesFor(cfg, plain.DomainNames)[0].Handle
	assert.NotContains(t, stageOrder(t, plainHandle), stageBasicAuth, "another host keeps its ordinary chain")

	assert.Equal(t, ModuleEnforcement{Eligible: 1, Protected: 0, Reason: ReasonBasicAuthUnusable}, report.BasicAuth)
}

func TestBasicAuth_BothGatesEmitBothChecks(t *testing.T) {
	host := gatewayHost()
	host.BasicAuthEnabled = true
	host.BasicAuthUsername = "alice"
	host.BasicAuthPasswordHash = basicAuthTestHash(t)

	var report EnforcementReport
	opts := append(gatewayOpts(t, true), WithEnforcementSink(func(r EnforcementReport) { report = r }))
	cfg := generateWithOpts(t, []models.ProxyHost{host}, opts...)
	handle := mainRouteFor(t, cfg).Handle

	// The password gate sits in the security pre-handlers; the sign-in check follows them. A visitor passes both.
	assert.Equal(t, []string{stageBasicAuth, stageForwardAuth, stageUpstream}, stageOrder(t, handle))
	auth := handlerIndexOf(t, handle, "authentication")
	require.GreaterOrEqual(t, auth, 0, "the password gate is present")
	assert.Less(t, auth, verifyIndex(t, handle), "the password is checked before Charon is asked")
	assert.Equal(t, 1, report.BasicAuth.Protected)
	assert.Equal(t, 1, report.ForwardAuth.Protected)
}

func TestBasicAuth_DisabledHostIsUnchanged(t *testing.T) {
	host := basicAuthHost(t, "off")
	host.BasicAuthEnabled = false

	var report EnforcementReport
	cfg := generateWithOpts(t, []models.ProxyHost{host}, WithEnforcementSink(func(r EnforcementReport) { report = r }))
	handle := routesFor(cfg, host.DomainNames)[0].Handle

	assert.NotContains(t, stageOrder(t, handle), stageBasicAuth)
	assert.Equal(t, -1, handlerIndexOf(t, handle, "authentication"))
	assert.Equal(t, ModuleEnforcement{}, report.BasicAuth, "a host without the gate is not counted")
}

func TestBasicAuthReport_CountsEligibleProtectedAndUnusableHosts(t *testing.T) {
	usable := basicAuthHost(t, "usable")
	broken := basicAuthHost(t, "broken")
	broken.BasicAuthUsername = ""
	off := basicAuthHost(t, "off")
	off.BasicAuthEnabled = false

	var report EnforcementReport
	generateWithOpts(t, []models.ProxyHost{usable, broken, off}, WithEnforcementSink(func(r EnforcementReport) { report = r }))

	assert.Equal(t, ModuleEnforcement{Eligible: 2, Protected: 1, Reason: ReasonBasicAuthUnusable}, report.BasicAuth)
	assert.False(t, report.BasicAuth.Enforced())
}
