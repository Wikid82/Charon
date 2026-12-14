package caddy

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Wikid82/charon/backend/internal/models"
)

// stageSequence projects a handler list onto one entry per handler: "mark:<stage>" for a stage mark,
// otherwise the handler name. Handlers that carry no stage are listed by name, so an unmarked vars entry reads "vars".
func stageSequence(handle []Handler) []string {
	out := make([]string, 0, len(handle))
	for _, h := range handle {
		if h["handler"] == "vars" {
			if stage, ok := h[accessLogStageKey].(string); ok {
				out = append(out, "mark:"+stage)
				continue
			}
		}
		name, _ := h["handler"].(string)
		out = append(out, name)
	}
	return out
}

// hostRouteFor returns the first route matching domain with no path matcher, which is the main route.
func hostRouteFor(t *testing.T, routes []*Route, domain string) *Route {
	t.Helper()
	for _, r := range routes {
		if len(r.Match) > 0 && len(r.Match[0].Path) == 0 && len(r.Match[0].Host) == 1 && r.Match[0].Host[0] == domain {
			return r
		}
	}
	require.FailNow(t, "no main route for host", domain)
	return nil
}

func TestGeneratedMainRouteMarksEachSecurityStage(t *testing.T) {
	acl := models.AccessList{ID: 7, Name: "Deny all", Enabled: true, Type: "whitelist", IPRules: ""}
	host := models.ProxyHost{
		UUID: "stages", DomainNames: "stages.example.com", ForwardHost: "10.0.0.30", ForwardPort: 8080, Enabled: true,
		AccessListID: &acl.ID, AccessList: &acl,
		BlockExploits:  true,
		AdvancedConfig: `[{"handler":"waf"},{"handler":"headers","response":{"set":{"X-Stage":["custom"]}}}]`,
	}
	decisions := []models.SecurityDecision{{Action: "block", IP: "203.0.113.7"}}
	clearCrowdSecKeyEnv(t)
	keyPath := filepath.Join(t.TempDir(), "bouncer_key")
	require.NoError(t, os.WriteFile(keyPath, []byte("stage-marks-bouncer-key-000000001\n"), 0o600))
	secCfg := &models.SecurityConfig{CrowdSecMode: "local", RateLimitRequests: 10, RateLimitWindowSec: 60}

	cfg, err := GenerateConfig([]models.ProxyHost{host}, "/tmp/caddy-data", "admin@example.com", "", "", false,
		true, false, true, true, "", nil, nil, decisions, secCfg, nil, WithBouncerKeyPath(keyPath))
	require.NoError(t, err)
	routes := cfg.Apps.HTTP.Servers["charon_server"].Routes
	main := hostRouteFor(t, routes, "stages.example.com")

	// The unmarked vars entry is the placeholder handler; it stays without a stage.
	assert.Equal(t, []string{
		"log_append",
		"mark:address_block", "subroute",
		"mark:crowdsec", "crowdsec",
		"mark:rate_limit", "rate_limit",
		"mark:access_list", "subroute",
		"vars",
		"mark:waf", "waf",
		"mark:custom", "headers",
		"mark:upstream", "reverse_proxy",
	}, stageSequence(main.Handle))
}

func TestGeneratedRecoveryRouteMarksUpstreamWithoutSecurityStages(t *testing.T) {
	secret := testHopSecret(t)
	host := models.ProxyHost{
		UUID: "recovery-stages", DomainNames: "recovery-stages.example.com", ForwardHost: "127.0.0.1", ForwardPort: 8080, Enabled: true,
		AdvancedConfig: `{"handler":"headers","response":{"set":{"X-Stage":["custom"]}}}`,
	}
	cfg, err := GenerateConfig([]models.ProxyHost{host}, "/tmp/caddy-data", "admin@example.com", "", "", false,
		false, false, false, false, "", nil, nil, nil, nil, nil, WithSelfHop(context.Background(), SelfHopSettings{Secret: secret, Port: "8080"}))
	require.NoError(t, err)
	routes := cfg.Apps.HTTP.Servers["charon_server"].Routes

	var recovery *Route
	for _, r := range routes {
		if len(r.Match) > 0 && len(r.Match[0].Path) > 0 && r.Match[0].Host[0] == "recovery-stages.example.com" && slices.Equal(r.Match[0].Path, resetRecoveryPaths) {
			recovery = r
		}
	}
	require.NotNil(t, recovery, "self upstream host has a recovery route")

	assert.Equal(t, []string{
		"log_append",
		"mark:custom", "headers",
		"mark:upstream", "reverse_proxy",
	}, stageSequence(recovery.Handle))
}

func TestGeneratedConfigPlacesStageMarksOnlyInHostRoutes(t *testing.T) {
	host := models.ProxyHost{
		UUID: "marks-only", DomainNames: "marks-only.example.com", ForwardHost: "10.0.0.31", ForwardPort: 8080, Enabled: true,
	}
	cfg, err := GenerateConfig([]models.ProxyHost{host}, "/tmp/caddy-data", "admin@example.com", "", "", false,
		false, false, false, false, "", nil, nil, nil, nil, nil)
	require.NoError(t, err)

	for _, r := range cfg.Apps.HTTP.Servers["charon_server"].Routes {
		hasMark := false
		for _, h := range r.Handle {
			if _, ok := h[accessLogStageKey]; ok {
				hasMark = true
			}
		}
		if !hasMark {
			continue
		}
		require.NotEmpty(t, r.Match, "a stage mark sits only in a proxy host route")
		require.NotEmpty(t, r.Match[0].Host, "a stage mark sits only in a proxy host route")
		assert.Equal(t, "log_append", r.Handle[0]["handler"], "a route with stage marks starts with the access log field")
	}
}
