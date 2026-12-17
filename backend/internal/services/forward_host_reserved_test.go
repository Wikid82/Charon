package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// reservedForwardHostCases are forward host values that contain the reserved
// marker text in several spellings and positions. All are refused.
var reservedForwardHostCases = []struct {
	name string
	raw  string
}{
	{name: "exact upper case", raw: selfhop.SnapshotPlaceholder},
	{name: "lower case", raw: "charon_self_hop_secret_redacted"},
	{name: "mixed case", raw: "Charon_Self_Hop_Secret_Redacted"},
	{name: "prefix with port", raw: selfhop.SnapshotPlaceholder + ":8080"},
	{name: "suffix", raw: "app-" + selfhop.SnapshotPlaceholder},
	{name: "inside a host name", raw: "x" + selfhop.SnapshotPlaceholder + "y"},
	{name: "with scheme", raw: "http://" + selfhop.SnapshotPlaceholder},
}

func TestCheckForwardHostReserved(t *testing.T) {
	t.Parallel()

	for _, tc := range reservedForwardHostCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, errForwardHostReserved, checkForwardHostReserved(tc.raw))
		})
	}

	for _, raw := range []string{"", "example.com", "10.0.0.5:8080", "my_app-1", "charon"} {
		assert.NoError(t, checkForwardHostReserved(raw), raw)
	}
}

func TestValidateProxyHost_RefusesReservedForwardHost(t *testing.T) {
	t.Parallel()

	service := NewProxyHostService(setupProxyHostTestDB(t))
	for _, tc := range reservedForwardHostCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := &models.ProxyHost{DomainNames: "example.com", ForwardHost: tc.raw, ForwardPort: 8080}
			require.ErrorIs(t, service.validateProxyHost(host), errForwardHostReserved)
		})
	}
}

func TestValidateLocationTargets_RefusesReservedForwardHost(t *testing.T) {
	t.Parallel()

	for _, tc := range reservedForwardHostCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			locations := []models.Location{{Path: "/api", ForwardHost: tc.raw, ForwardPort: 8080}}
			require.ErrorIs(t, validateLocationTargets(locations, nil), errLocationForwardHostReserved)
		})
	}
}

func TestValidateLocationTargets_RefusesReservedEvenWhenStoredUnchanged(t *testing.T) {
	t.Parallel()

	// A stored location keeps its naming exemption, but reserved text is refused on every location of a save.
	stored := &hostBaseline{locations: map[string]models.Location{
		"loc-1": {UUID: "loc-1", Path: "/api", ForwardScheme: "http", ForwardHost: selfhop.SnapshotPlaceholder, ForwardPort: 8080},
	}}
	locations := []models.Location{{UUID: "loc-1", Path: "/api", ForwardHost: selfhop.SnapshotPlaceholder, ForwardPort: 8080}}
	require.ErrorIs(t, validateLocationTargets(locations, stored), errLocationForwardHostReserved)
}

func TestCheckAdvancedConfigReserved(t *testing.T) {
	t.Parallel()

	require.ErrorIs(t, checkAdvancedConfigReserved(`{"dial":"`+selfhop.SnapshotPlaceholder+`"}`), errAdvancedConfigReserved)
	require.ErrorIs(t, checkAdvancedConfigReserved(`{"note":"charon_self_hop_secret_redacted"}`), errAdvancedConfigReserved)
	assert.NoError(t, checkAdvancedConfigReserved(`{"handler":"headers"}`))
	assert.NoError(t, checkAdvancedConfigReserved(""))
}

func TestCreate_RefusesReservedAdvancedConfig(t *testing.T) {
	t.Parallel()

	service := NewProxyHostService(setupProxyHostTestDB(t))
	host := &models.ProxyHost{
		DomainNames:    "reserved-adv.example.com",
		ForwardHost:    "10.0.0.5",
		ForwardPort:    8080,
		AdvancedConfig: `{"handler":"headers","note":"` + selfhop.SnapshotPlaceholder + `"}`,
	}
	require.ErrorIs(t, service.Create(host), errAdvancedConfigReserved)
	assert.Zero(t, host.ID)
}
