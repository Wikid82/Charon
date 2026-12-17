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

// generateStagedConfig generates the config for the hosts with the WAF, CrowdSec, rate limiting and a decision block on.
func generateStagedConfig(t *testing.T, hosts ...models.ProxyHost) *Config {
	t.Helper()
	clearCrowdSecKeyEnv(t)
	keyPath := filepath.Join(t.TempDir(), "bouncer_key")
	require.NoError(t, os.WriteFile(keyPath, []byte("request-filter-bouncer-key-0000001\n"), 0o600))
	decisions := []models.SecurityDecision{{Action: "block", IP: "203.0.113.7"}}
	secCfg := &models.SecurityConfig{CrowdSecMode: "local", RateLimitRequests: 10, RateLimitWindowSec: 60}
	cfg, err := GenerateConfig(hosts, t.TempDir(), "admin@example.com", "", "", false,
		true, false, true, true, "", nil, nil, decisions, secCfg, nil, WithBouncerKeyPath(keyPath))
	require.NoError(t, err)
	return cfg
}

// withFilterTestACL attaches a whitelist that admits no address, so the access list stage is present.
func withFilterTestACL(host models.ProxyHost) models.ProxyHost {
	acl := &models.AccessList{ID: 7, Name: "Deny all", Enabled: true, Type: "whitelist", IPRules: ""}
	host.AccessListID = &acl.ID
	host.AccessList = acl
	return host
}

// routesForDomain returns every generated route that matches the domain, in generated order.
func routesForDomain(cfg *Config, domain string) []*Route {
	var out []*Route
	for _, r := range cfg.Apps.HTTP.Servers["charon_server"].Routes {
		if len(r.Match) > 0 && slices.Contains(r.Match[0].Host, domain) {
			out = append(out, r)
		}
	}
	return out
}

// filterSubrouteIndex returns the index of the request filter subroute in a handler list, or -1 when there is none.
// The filter is the only subroute whose matchers are vars_regexp sets.
func filterSubrouteIndex(t *testing.T, handle []Handler) int {
	t.Helper()
	for i, h := range handle {
		if h["handler"] == "subroute" && strings.Contains(string(handlerJSON(t, h)), `"vars_regexp"`) {
			return i
		}
	}
	return -1
}

func TestRequestFilterPlacedAfterAccessListInBlockMode(t *testing.T) {
	host := withFilterTestACL(models.ProxyHost{
		UUID: "filter-order", DomainNames: "filter-order.example.com", ForwardHost: "10.0.0.40", ForwardPort: 8080, Enabled: true,
		BlockExploits: true,
	})
	cfg := generateStagedConfig(t, host)
	main := hostRouteFor(t, cfg.Apps.HTTP.Servers["charon_server"].Routes, "filter-order.example.com")

	assert.Equal(t, []string{
		"log_append",
		"mark:address_block", "subroute",
		"mark:crowdsec", "crowdsec",
		"mark:rate_limit", "rate_limit",
		"mark:access_list", "subroute",
		"mark:request_filter", "subroute",
		"mark:upstream", "reverse_proxy",
	}, stageSequence(main.Handle))
}

func TestRequestFilterAbsentWhenOff(t *testing.T) {
	host := models.ProxyHost{
		UUID: "filter-off", DomainNames: "filter-off.example.com", ForwardHost: "10.0.0.41", ForwardPort: 8080, Enabled: true,
		BlockExploits: false, BlockExploitsMonitor: true,
	}
	cfg := generateStagedConfig(t, host)
	routes := routesForDomain(cfg, "filter-off.example.com")
	require.NotEmpty(t, routes)
	for _, r := range routes {
		assert.NotContains(t, stageSequence(r.Handle), "mark:"+stageRequestFilter)
		assert.Equal(t, -1, filterSubrouteIndex(t, r.Handle))
	}
}

func TestRequestFilterMonitorAddsNoStageMarkAndNeverAnswers(t *testing.T) {
	host := withFilterTestACL(models.ProxyHost{
		UUID: "filter-monitor", DomainNames: "filter-monitor.example.com", ForwardHost: "10.0.0.42", ForwardPort: 8080, Enabled: true,
		BlockExploits: true, BlockExploitsMonitor: true,
	})
	cfg := generateStagedConfig(t, host)
	main := hostRouteFor(t, cfg.Apps.HTTP.Servers["charon_server"].Routes, "filter-monitor.example.com")

	assert.Equal(t, []string{
		"log_append",
		"mark:address_block", "subroute",
		"mark:crowdsec", "crowdsec",
		"mark:rate_limit", "rate_limit",
		"mark:access_list", "subroute",
		"subroute",
		"mark:upstream", "reverse_proxy",
	}, stageSequence(main.Handle), "the monitor subroute follows the access list and adds no mark")

	idx := filterSubrouteIndex(t, main.Handle)
	require.Equal(t, 9, idx)
	raw := string(handlerJSON(t, main.Handle[idx]))
	assert.NotContains(t, raw, "static_response", "monitor never answers a request")
	assert.Contains(t, raw, `"group":"`+filterMonitorGroup+`"`)
}

// TestRequestFilterMonitorKeepsOtherStagesIdentical compares a host with every other stage on: the access list, a WAF
// from the host's advanced configuration and a password prompt. Only the monitor subroute differs.
func TestRequestFilterMonitorKeepsOtherStagesIdentical(t *testing.T) {
	base := withFilterTestACL(models.ProxyHost{
		UUID: "filter-compare", DomainNames: "filter-compare.example.com", ForwardHost: "10.0.0.43", ForwardPort: 8080, Enabled: true,
		AdvancedConfig:   `[{"handler":"waf"}]`,
		BasicAuthEnabled: true, BasicAuthUsername: "alice", BasicAuthPasswordHash: basicAuthTestHash(t),
	})
	off := hostRouteFor(t, generateStagedConfig(t, base).Apps.HTTP.Servers["charon_server"].Routes, "filter-compare.example.com")

	monitor := base
	monitor.BlockExploits = true
	monitor.BlockExploitsMonitor = true
	on := hostRouteFor(t, generateStagedConfig(t, monitor).Apps.HTTP.Servers["charon_server"].Routes, "filter-compare.example.com")

	// The monitor subroute is the entry directly after the access list subroute. Removing it leaves the Off sequence.
	sequence := stageSequence(on.Handle)
	at := slices.Index(sequence, "mark:access_list") + 2
	require.Equal(t, "subroute", sequence[at])
	assert.Equal(t, stageSequence(off.Handle), slices.Delete(slices.Clone(sequence), at, at+1))
}

// TestRequestFilterPrecedesPasswordPromptInBlockMode pins the order of a Block host that also has a password prompt.
// The filter refuses before the prompt is shown, and the upstream is the last stage.
func TestRequestFilterPrecedesPasswordPromptInBlockMode(t *testing.T) {
	host := withFilterTestACL(models.ProxyHost{
		UUID: "filter-basic", DomainNames: "filter-basic.example.com", ForwardHost: "10.0.0.47", ForwardPort: 8080, Enabled: true,
		BlockExploits: true, BasicAuthEnabled: true, BasicAuthUsername: "alice", BasicAuthPasswordHash: basicAuthTestHash(t),
	})
	cfg := generateStagedConfig(t, host)
	main := hostRouteFor(t, cfg.Apps.HTTP.Servers["charon_server"].Routes, "filter-basic.example.com")

	sequence := stageSequence(main.Handle)
	at := slices.Index(sequence, "mark:request_filter")
	require.GreaterOrEqual(t, at, 0)
	assert.Equal(t, []string{"mark:request_filter", "subroute", "mark:basic_auth", "authentication", "headers", "mark:upstream", "reverse_proxy"},
		sequence[at:])
}

func TestRequestFilterCarriedByLocationsAndPathPrefix(t *testing.T) {
	withLocation := models.ProxyHost{
		UUID: "filter-loc", DomainNames: "filter-loc.example.com", ForwardHost: "10.0.0.44", ForwardPort: 8080, Enabled: true,
		BlockExploits: true, Locations: []models.Location{{Path: "/loc", ForwardHost: "10.0.0.45", ForwardPort: 9000}},
	}
	prefixed := models.ProxyHost{
		UUID: "filter-prefix", DomainNames: "filter-prefix.example.com", PathPrefix: "/deploy",
		ForwardHost: "10.0.0.46", ForwardPort: 8080, Enabled: true, BlockExploits: true,
	}
	cfg := generateStagedConfig(t, withLocation, prefixed)

	routes := routesForDomain(cfg, "filter-loc.example.com")
	require.Len(t, routes, 2, "the location route and the main route")
	for _, r := range routes {
		assert.Contains(t, stageSequence(r.Handle), "mark:"+stageRequestFilter, "every route of a Block host carries the filter")
	}

	prefixRoutes := routesForDomain(cfg, "filter-prefix.example.com")
	require.NotEmpty(t, prefixRoutes)
	for _, r := range prefixRoutes {
		assert.Contains(t, stageSequence(r.Handle), "mark:"+stageRequestFilter, "a path-prefixed host carries the filter")
	}
}

func TestRequestFilterRecoveryRouteIsUnfilteredInEveryMode(t *testing.T) {
	secret := testHopSecret(t)
	for _, tc := range []struct {
		name    string
		block   bool
		monitor bool
	}{
		{name: "block", block: true},
		{name: "monitor", block: true, monitor: true},
		{name: "off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := models.ProxyHost{
				UUID: "recovery-filter", DomainNames: "recovery-filter.example.com", ForwardHost: "127.0.0.1", ForwardPort: 8080, Enabled: true,
				BlockExploits: tc.block, BlockExploitsMonitor: tc.monitor,
			}
			cfg, err := GenerateConfig([]models.ProxyHost{host}, t.TempDir(), "admin@example.com", "", "", false,
				false, false, false, false, "", nil, nil, nil, nil, nil,
				WithSelfHop(context.Background(), SelfHopSettings{Secret: secret, Port: "8080"}))
			require.NoError(t, err)

			var recovery *Route
			for _, r := range cfg.Apps.HTTP.Servers["charon_server"].Routes {
				if len(r.Match) > 0 && len(r.Match[0].Path) > 0 && slices.Contains(r.Match[0].Host, "recovery-filter.example.com") {
					recovery = r
				}
			}
			require.NotNil(t, recovery, "self upstream host has a recovery route")
			assert.NotContains(t, stageSequence(recovery.Handle), "mark:"+stageRequestFilter)
			assert.Equal(t, -1, filterSubrouteIndex(t, recovery.Handle))
		})
	}
}

// TestRequestFilterGroupAppearsOnlyInMonitorRoutes walks the marshalled config, which is what Caddy receives. Every
// group key must be the filter group, and it must sit on a route with vars_regexp matchers.
func TestRequestFilterGroupAppearsOnlyInMonitorRoutes(t *testing.T) {
	cfg := generateStagedConfig(t,
		models.ProxyHost{UUID: "grp-monitor", DomainNames: "grp-monitor.example.com", ForwardHost: "10.0.0.50", ForwardPort: 8080, Enabled: true,
			BlockExploits: true, BlockExploitsMonitor: true, Locations: []models.Location{{Path: "/x", ForwardHost: "10.0.0.51", ForwardPort: 9000}}},
		models.ProxyHost{UUID: "grp-block", DomainNames: "grp-block.example.com", ForwardHost: "10.0.0.52", ForwardPort: 8080, Enabled: true, BlockExploits: true},
		models.ProxyHost{UUID: "grp-off", DomainNames: "grp-off.example.com", ForwardHost: "10.0.0.53", ForwardPort: 8080, Enabled: true},
	)

	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	var doc any
	require.NoError(t, json.Unmarshal(raw, &doc))

	groupRoutes := 0
	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			if group, ok := node["group"]; ok {
				assert.Equal(t, filterMonitorGroup, group, "only the request filter uses a route group")
				matchers, ok := node["match"].([]any)
				require.True(t, ok, "a grouped route carries its match list")
				require.NotEmpty(t, matchers)
				for _, m := range matchers {
					matcher, ok := m.(map[string]any)
					require.True(t, ok)
					assert.Contains(t, matcher, "vars_regexp", "a grouped route matches with vars_regexp sets")
				}
				groupRoutes++
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		}
	}
	walk(doc)
	// One monitor subroute with one route per category, on the main route and on the location route.
	assert.Equal(t, 2*len(requestFilterRules), groupRoutes)
}

func TestRequestFilterFollowsDecisionStage(t *testing.T) {
	host := models.ProxyHost{
		UUID: "decision-first", DomainNames: "decision-first.example.com", ForwardHost: "10.0.0.54", ForwardPort: 8080, Enabled: true,
		BlockExploits: true,
	}
	cfg := generateStagedConfig(t, host)
	main := hostRouteFor(t, cfg.Apps.HTTP.Servers["charon_server"].Routes, "decision-first.example.com")
	sequence := stageSequence(main.Handle)
	assert.Less(t, slices.Index(sequence, "mark:address_block"), slices.Index(sequence, "mark:"+stageRequestFilter))
}

// TestRequestFilterRoutingModelRefusesOnlyInBlockMode runs a probe through the generated config with the route model.
// A Block host refuses the matching probe, while a Monitor host and an Off host proxy it. Every host proxies a clean request.
func TestRequestFilterRoutingModelRefusesOnlyInBlockMode(t *testing.T) {
	hosts := []models.ProxyHost{
		{UUID: "model-block", DomainNames: "model-block.example.com", ForwardHost: "10.0.0.60", ForwardPort: 8080, Enabled: true, BlockExploits: true},
		{UUID: "model-monitor", DomainNames: "model-monitor.example.com", ForwardHost: "10.0.0.61", ForwardPort: 8080, Enabled: true,
			BlockExploits: true, BlockExploitsMonitor: true},
		{UUID: "model-off", DomainNames: "model-off.example.com", ForwardHost: "10.0.0.62", ForwardPort: 8080, Enabled: true},
	}
	cfg, err := GenerateConfig(hosts, t.TempDir(), "admin@example.com", "", "", false,
		false, false, false, false, "", nil, nil, nil, nil, nil)
	require.NoError(t, err)
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)

	probe := filterProbe(filterSample{target: "/?id=1+union+select+1", ua: "Mozilla/5.0"})
	clean := filterProbe(filterSample{target: "/static/app.js", ua: "Mozilla/5.0"})

	assert.True(t, caddymatchtest.HostRefuses(t, raw, "model-block.example.com", probe), "Block refuses the probe")
	assert.False(t, caddymatchtest.HostRefuses(t, raw, "model-monitor.example.com", probe), "Monitor lets the probe through")
	assert.False(t, caddymatchtest.HostRefuses(t, raw, "model-off.example.com", probe), "Off lets the probe through")

	for _, domain := range []string{"model-block.example.com", "model-monitor.example.com", "model-off.example.com"} {
		assert.False(t, caddymatchtest.HostRefuses(t, raw, domain, clean), "a clean request is proxied on %s", domain)
	}
}
