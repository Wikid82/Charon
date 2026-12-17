package caddy

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

func TestBuildACLHandler_GeoWhitelist(t *testing.T) {
	acl := &models.AccessList{Type: "geo_whitelist", CountryCodes: "US,CA", Enabled: true}
	h, err := buildACLHandler(acl, "")
	require.NoError(t, err)
	require.NotNil(t, h)

	// Ensure it contains static_response status_code 403
	b, _ := json.Marshal(h)
	require.Contains(t, string(b), "Access denied: Geographic restriction")
}

func TestBuildACLHandler_GeoWhitelistLocalNetworkSwitch(t *testing.T) {
	t.Run("default admits local network ranges through the deny route", func(t *testing.T) {
		h, err := buildACLHandler(&models.AccessList{Type: "geo_whitelist", CountryCodes: "US", Enabled: true}, "")
		require.NoError(t, err)
		b, err := json.Marshal(h)
		require.NoError(t, err)
		require.Contains(t, string(b), `{"client_ip":{"ranges":["10.0.0.0/8","172.16.0.0/12","192.168.0.0/16","127.0.0.0/8","169.254.0.0/16","fc00::/7","fe80::/10","::1/128"]}}`)
	})

	t.Run("excluded local network leaves the local ranges out of the deny route", func(t *testing.T) {
		h, err := buildACLHandler(&models.AccessList{Type: "geo_whitelist", CountryCodes: "US", ExcludeLocalNetwork: true, Enabled: true}, "")
		require.NoError(t, err)
		b, err := json.Marshal(h)
		require.NoError(t, err)
		require.NotContains(t, string(b), "127.0.0.0/8")
		require.Contains(t, string(b), "Access denied: Geographic restriction")
	})

	t.Run("block-list never gets the local ranges", func(t *testing.T) {
		h, err := buildACLHandler(&models.AccessList{Type: "geo_blacklist", CountryCodes: "US", ExcludeLocalNetwork: true, Enabled: true}, "")
		require.NoError(t, err)
		b, err := json.Marshal(h)
		require.NoError(t, err)
		require.NotContains(t, string(b), "127.0.0.0/8")
	})
}

func TestBuildACLHandler_LocalNetwork(t *testing.T) {
	acl := &models.AccessList{Type: "whitelist", LocalNetworkOnly: true, Enabled: true}
	h, err := buildACLHandler(acl, "")
	require.NoError(t, err)
	require.NotNil(t, h)
	b, _ := json.Marshal(h)
	require.Contains(t, string(b), "Access denied: Not a local network IP")
}

func TestBuildACLHandler_IPRules(t *testing.T) {
	rules := `[ {"cidr": "192.168.1.0/24", "description": "local"} ]`
	acl := &models.AccessList{Type: "blacklist", IPRules: rules, Enabled: true}
	h, err := buildACLHandler(acl, "")
	require.NoError(t, err)
	require.NotNil(t, h)
	b, _ := json.Marshal(h)
	require.Contains(t, string(b), "Access denied: IP blacklisted")
}

func TestBuildACLHandler_InvalidIPJSON(t *testing.T) {
	acl := &models.AccessList{Type: "blacklist", IPRules: `invalid-json`, Enabled: true}
	h, err := buildACLHandler(acl, "")
	require.Error(t, err)
	require.Nil(t, h)
}

func TestBuildACLHandler_NoIPRulesReturnsNil(t *testing.T) {
	acl := &models.AccessList{Type: "blacklist", IPRules: `[]`, Enabled: true}
	h, err := buildACLHandler(acl, "")
	require.NoError(t, err)
	require.Nil(t, h)
}

func TestBuildACLHandler_Whitelist(t *testing.T) {
	rules := `[ { "cidr": "192.168.1.0/24", "description": "local" } ]`
	acl := &models.AccessList{Type: "whitelist", IPRules: rules, Enabled: true}
	h, err := buildACLHandler(acl, "")
	require.NoError(t, err)
	require.NotNil(t, h)
	b, _ := json.Marshal(h)
	require.Contains(t, string(b), "Access denied: IP not in whitelist")
}
