package caddy

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// A stored domain_names entry that validation now refuses (for example a row
// saved before the check existed) must not reach the generated config. The
// apply would otherwise stall on ACME. The stored row itself is left alone.
func TestGenerateConfig_SkipsLegacyInvalidDomainEntries(t *testing.T) {
	hosts := []models.ProxyHost{
		{
			UUID:        "legacy-mixed",
			DomainNames: "https://legacy-bad.example.com/deploy,good-mixed.example.com",
			ForwardHost: "app1",
			ForwardPort: 8080,
			Enabled:     true,
		},
		{
			UUID:        "legacy-only",
			DomainNames: "https://legacy-only.example.com/deploy",
			ForwardHost: "app2",
			ForwardPort: 8081,
			Enabled:     true,
		},
		{
			UUID:        "clean",
			DomainNames: "clean.example.com",
			ForwardHost: "app3",
			ForwardPort: 8082,
			Enabled:     true,
		},
	}

	config, err := GenerateConfig(hosts, "/tmp/caddy-data", "admin@example.com", "", "", false, false, false, false, true, "", nil, nil, nil, nil, nil)
	require.NoError(t, err, "a legacy bad row must not fail the whole generation")

	raw, err := json.Marshal(config)
	require.NoError(t, err)
	generated := string(raw)
	assert.NotContains(t, generated, "legacy-bad.example.com")
	assert.NotContains(t, generated, "legacy-only.example.com")
	assert.NotContains(t, generated, "https://")
	assert.Contains(t, generated, "good-mixed.example.com", "valid entries of a mixed host are still served")
	assert.Contains(t, generated, "clean.example.com")

	// The host whose only entry is bad gets no route at all. Two routes remain.
	require.Len(t, config.Apps.HTTP.Servers["charon_server"].Routes, 2)
}

func TestBuildRedirectRoutes_SkipsLegacyInvalidDomainEntries(t *testing.T) {
	redirects := []models.RedirectionHost{
		{
			UUID:        "legacy-redirect",
			DomainNames: "https://legacy-redirect.example.com/path",
			TargetURL:   "https://new.example.com",
			StatusCode:  301,
			Enabled:     true,
		},
	}
	processed := map[string]bool{}

	routes, ipSubjects := BuildRedirectRoutes(redirects, processed)
	assert.Empty(t, routes, "a redirect whose only entry is invalid gets no route")
	assert.Empty(t, ipSubjects)
	assert.Empty(t, processed, "a skipped entry must not claim the domain")
}

func TestClaimRoutes_InvalidEntryDoesNotClaimDomain(t *testing.T) {
	processed := map[string]bool{}

	domains, isIPOnly := claimRoutes("https://bad.example.com/x,ok.example.com", "", processed, "proxy_host", "ph-1")
	assert.Equal(t, []string{"ok.example.com"}, domains)
	assert.False(t, isIPOnly)
	assert.False(t, processed["https://bad.example.com/x"])
	assert.False(t, strings.Contains(strings.Join(domains, ","), "https://"))
}

// A legacy entry with a trailing dot used to be dropped, because it was validated before the dot was stripped. It is now
// served under its plain name (Section 3.4.3 row 5).
func TestGenerateConfig_ServesLegacyTrailingDotEntry(t *testing.T) {
	hosts := []models.ProxyHost{
		{UUID: "legacy-dot", DomainNames: "Example.com.", ForwardHost: "app1", ForwardPort: 8080, Enabled: true},
	}
	config, err := GenerateConfig(hosts, "/tmp/caddy-data", "admin@example.com", "", "", false, false, false, false, true, "", nil, nil, nil, nil, nil)
	require.NoError(t, err)

	routes := config.Apps.HTTP.Servers["charon_server"].Routes
	require.Len(t, routes, 1)
	assert.Equal(t, []string{"example.com"}, routes[0].Match[0].Host)
	assert.Equal(t, []string{"example.com"}, config.Apps.TLS.Automation.Policies[0].Subjects)
}
