package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// A host whose stored domain_names is already invalid (a legacy row) must still
// be editable: the edit is refused with the validation message until the
// domain is corrected, which is the recovery path from the UI.
func TestProxyHostService_UpdateRefusesLegacyDomainUntilCorrected(t *testing.T) {
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	legacy := models.ProxyHost{
		UUID:        "legacy-update",
		DomainNames: "https://legacy-update.example.com/deploy",
		ForwardHost: "localhost",
		ForwardPort: 8080,
	}
	require.NoError(t, db.Create(&legacy).Error)

	host := legacy
	err := service.Update(&host)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid domain name")

	host.DomainNames = "legacy-update.example.com"
	require.NoError(t, service.Update(&host))

	var stored models.ProxyHost
	require.NoError(t, db.First(&stored, legacy.ID).Error)
	assert.Equal(t, "legacy-update.example.com", stored.DomainNames)
}
