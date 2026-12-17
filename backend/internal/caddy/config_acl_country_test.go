package caddy

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

func TestBuildACLHandler_CountryCodesEmittedUpperCase(t *testing.T) {
	cases := []struct {
		name    string
		aclType string
		codes   string
		want    string
	}{
		{name: "lower-case allow list", aclType: "geo_whitelist", codes: "us,ca", want: `in [\"US\", \"CA\"]`},
		{name: "mixed-case allow list", aclType: "geo_whitelist", codes: " Us , cA ", want: `in [\"US\", \"CA\"]`},
		{name: "lower-case block list", aclType: "geo_blacklist", codes: "ru,cn", want: `in [\"RU\", \"CN\"]`},
		{name: "mixed-case block list", aclType: "geo_blacklist", codes: "Ru, Cn", want: `in [\"RU\", \"CN\"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler, err := buildACLHandler(&models.AccessList{Type: tc.aclType, CountryCodes: tc.codes}, "")
			require.NoError(t, err)

			raw, err := json.Marshal(handler)
			require.NoError(t, err)
			require.Contains(t, string(raw), "{geoip2.country_code} "+tc.want)
		})
	}
}

// A country allow-list applies its local network switch to every route of the host that uses it: the main route and
// each location route carry the same deny matcher.
func TestGenerateConfig_CountryAllowListLocalNetworkSwitchCoversLocations(t *testing.T) {
	const localRanges = `"127.0.0.0/8"`
	build := func(exclude bool) string {
		hostACL := models.AccessList{ID: 21, Name: "countries", Type: "geo_whitelist", CountryCodes: "US", ExcludeLocalNetwork: exclude, Enabled: true}
		host := models.ProxyHost{
			UUID:         "geo-location-host",
			DomainNames:  "geo-location.example.com",
			Enabled:      true,
			ForwardHost:  "app",
			ForwardPort:  8080,
			AccessListID: &hostACL.ID,
			AccessList:   &hostACL,
			Locations:    []models.Location{{Path: "/loc", ForwardHost: "app", ForwardPort: 9000}},
		}
		cfg, err := GenerateConfig([]models.ProxyHost{host}, t.TempDir(), "", "", "", false, false, false, false, true, "", nil, nil, nil, nil, nil, WithGeoIPDatabase(testGeoIPDBPath, true))
		require.NoError(t, err)
		b, err := json.Marshal(cfg)
		require.NoError(t, err)
		return string(b)
	}

	withLocal := build(false)
	withoutLocal := build(true)
	require.GreaterOrEqual(t, strings.Count(withLocal, localRanges), 2, "main and location routes admit local network ranges")
	require.Zero(t, strings.Count(withoutLocal, localRanges), "excluded list adds no local ranges")
}
