package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

func TestNormalizeAccessList_CountryCodes(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "surrounding spaces", input: " se , ", want: "SE"},
		{name: "trailing comma", input: "se,us,", want: "SE,US"},
		{name: "lower case", input: "ca", want: "CA"},
		{name: "blank entries only", input: " , ", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acl := &models.AccessList{Type: "geo_whitelist", CountryCodes: tc.input}

			NormalizeAccessList(acl)

			assert.Equal(t, tc.want, acl.CountryCodes)
		})
	}
}

func TestNormalizeAccessList_ExcludeLocalNetwork(t *testing.T) {
	geo := &models.AccessList{Type: "geo_whitelist", ExcludeLocalNetwork: true}
	NormalizeAccessList(geo)
	assert.True(t, geo.ExcludeLocalNetwork)

	ip := &models.AccessList{Type: "whitelist", ExcludeLocalNetwork: true}
	NormalizeAccessList(ip)
	assert.False(t, ip.ExcludeLocalNetwork)
}

func TestAccessListService_ProposedUpdate_ReturnsNormalizedCountryCodes(t *testing.T) {
	service := NewAccessListService(setupTestDB(t))
	acl := &models.AccessList{Name: "Geo", Type: "geo_whitelist", CountryCodes: "US", Enabled: true}
	require.NoError(t, service.Create(acl))

	proposed, err := service.ProposedUpdate(acl.ID, &models.AccessList{
		Name:         "Geo",
		Type:         "geo_whitelist",
		CountryCodes: " ca , us,",
		Enabled:      true,
	})
	require.NoError(t, err)
	assert.Equal(t, "CA,US", proposed.CountryCodes)

	stored, err := service.GetByID(acl.ID)
	require.NoError(t, err)
	assert.Equal(t, "US", stored.CountryCodes, "ProposedUpdate must not save the change")
}
