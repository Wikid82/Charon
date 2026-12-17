package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

func TestNormalizeForwardScheme(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "empty defaults to http", raw: "", want: "http"},
		{name: "http", raw: "http", want: "http"},
		{name: "https", raw: "https", want: "https"},
		{name: "upper case is lowered", raw: "HTTPS", want: "https"},
		{name: "surrounding space is trimmed", raw: " https ", want: "https"},
		{name: "unknown scheme is refused", raw: "ftp", wantErr: true},
		{name: "scheme with suffix is refused", raw: "https://", wantErr: true},
		{name: "blank is treated as empty", raw: "   ", want: "http"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeForwardScheme(tc.raw)
			if tc.wantErr {
				require.ErrorIs(t, err, ErrInvalidForwardScheme)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestProxyHostServiceRefusesUnknownForwardSchemeOnCreate(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host := &models.ProxyHost{
		UUID:          "scheme-refused",
		DomainNames:   "scheme-refused.example.com",
		ForwardHost:   "10.0.0.8",
		ForwardPort:   8080,
		ForwardScheme: "ftp",
	}

	err := service.CreateAs(host, true)

	require.ErrorIs(t, err, ErrInvalidForwardScheme)
	var n int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&n).Error)
	assert.Zero(t, n)
}

func TestProxyHostServiceStoresNormalizedForwardScheme(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host := &models.ProxyHost{
		UUID:          "scheme-normalized",
		DomainNames:   "scheme-normalized.example.com",
		ForwardHost:   "10.0.0.9",
		ForwardPort:   8443,
		ForwardScheme: " HTTPS ",
	}

	require.NoError(t, service.CreateAs(host, true))

	var stored models.ProxyHost
	require.NoError(t, db.Where("uuid = ?", "scheme-normalized").First(&stored).Error)
	assert.Equal(t, "https", stored.ForwardScheme)
}

func TestProxyHostServiceDefaultsEmptyForwardSchemeToHTTP(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host := &models.ProxyHost{
		UUID:        "scheme-empty",
		DomainNames: "scheme-empty.example.com",
		ForwardHost: "10.0.0.10",
		ForwardPort: 8080,
	}

	require.NoError(t, service.CreateAs(host, true))
	assert.Equal(t, "http", host.ForwardScheme)
}

func TestProxyHostServiceRefusesUnknownLocationSchemeOnCreate(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host := &models.ProxyHost{
		UUID:        "location-scheme-refused",
		DomainNames: "location-scheme-refused.example.com",
		ForwardHost: "10.0.0.11",
		ForwardPort: 8080,
		Locations: []models.Location{{
			UUID:          "loc-scheme-refused",
			Path:          "/api",
			ForwardHost:   "10.0.0.12",
			ForwardPort:   9000,
			ForwardScheme: "gopher",
		}},
	}

	err := service.CreateAs(host, true)

	require.ErrorIs(t, err, ErrInvalidForwardScheme)
	var n int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&n).Error)
	assert.Zero(t, n)
}

func TestValidateLocationTargetsNormalizesScheme(t *testing.T) {
	t.Parallel()
	locations := []models.Location{
		{ForwardHost: "10.0.0.13", ForwardPort: 9000, ForwardScheme: "HTTPS"},
		{ForwardHost: "10.0.0.14", ForwardPort: 9001, ForwardScheme: ""},
	}

	require.NoError(t, validateLocationTargets(locations, nil))
	assert.Equal(t, "https", locations[0].ForwardScheme)
	assert.Equal(t, "http", locations[1].ForwardScheme)
}
