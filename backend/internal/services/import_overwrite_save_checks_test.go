package services

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestOverwriteImportedSpentBudgetKeepsStoredLocation covers an overwrite after the name budget is spent: the names
// are accepted unchecked and the stored location that names a host is kept.
func TestOverwriteImportedSpentBudgetKeepsStoredLocation(t *testing.T) {
	overwriteNameLookups(t, map[string][]string{"loc.import.example": {"10.0.0.40"}})
	svc, id := seedOverwriteHost(t, models.ProxyHost{
		UUID: "spent-budget", DomainNames: "spent.example.com", ForwardHost: "old.internal", ForwardPort: 80, Enabled: true,
		Locations: []models.Location{{UUID: "loc-spent", Path: "/api", ForwardScheme: "http", ForwardHost: "loc.import.example", ForwardPort: 9000}},
	})
	budget := NewImportNameBudget()
	budget.cancel()
	defer budget.Close()

	require.NoError(t, svc.OverwriteImported(budget, id, ImportedHostUpdate{ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 8080}))

	var stored models.ProxyHost
	require.NoError(t, svc.DB().Preload("Locations").First(&stored, id).Error)
	assert.Equal(t, "10.0.0.7", stored.ForwardHost)
	require.Len(t, stored.Locations, 1)
	assert.Equal(t, "loc-spent", stored.Locations[0].UUID)
}

// TestOverwriteImportedMissingHostAnswersNotFound covers an overwrite of a host that is gone: the answer is the
// not-found sentinel, not a storage error.
func TestOverwriteImportedMissingHostAnswersNotFound(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)
	budget := NewImportNameBudget()
	defer budget.Close()

	err := svc.OverwriteImported(budget, 999, ImportedHostUpdate{ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 80})
	require.ErrorIs(t, err, ErrProxyHostNotFound)
	assert.NotErrorIs(t, err, ErrHostStorage)
}

// TestOverwriteImportedStorageFailureIsStorageError refuses the host row write of an overwrite: the error is a
// storage error and the stored row is unchanged.
func TestOverwriteImportedStorageFailureIsStorageError(t *testing.T) {
	overwriteNameLookups(t, map[string][]string{})
	svc, id := seedOverwriteHost(t, models.ProxyHost{
		UUID: "overwrite-fail", DomainNames: "overwrite-fail.example.com", ForwardHost: "old.internal", ForwardPort: 80, Enabled: true,
	})
	refuseOn(t, svc.DB(), "UPDATE", "proxy_hosts")
	budget := NewImportNameBudget()
	defer budget.Close()

	err := svc.OverwriteImported(budget, id, ImportedHostUpdate{ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 8080})
	require.ErrorIs(t, err, ErrHostStorage)

	var stored models.ProxyHost
	require.NoError(t, svc.DB().First(&stored, id).Error)
	assert.Equal(t, "old.internal", stored.ForwardHost)
}

// TestBasicAuthPasswordIsHashedOnceAcrossRetries covers a save retried because the forward names moved: the pending
// password is hashed once, and the stored hash verifies the password.
func TestBasicAuthPasswordIsHashedOnceAcrossRetries(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "pw-retry", "pw-retry.example.com", "10.0.0.50")
	const password = "long enough password"
	pending := NewPendingBasicAuthPassword(password)
	username := "retry-user"

	run := defaultPatchRun(true)
	attempts := 0
	run.beforeLock = func() {
		attempts++
		if attempts == 1 {
			forwardHost := fmt.Sprintf("10.0.0.%d", 60+attempts)
			require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", hostID).Update("forward_host", forwardHost).Error)
		}
	}
	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error {
		return ApplyBasicAuthPending(h, BasicAuthInput{Username: &username, Password: password}, pending)
	}}

	_, _, err := service.updateByID(hostID, patch, run)
	require.NoError(t, err)
	assert.Equal(t, 2, attempts, "the forward name change forces exactly one retry")

	var stored models.ProxyHost
	require.NoError(t, db.First(&stored, hostID).Error)
	hash, err := pending.Hash()
	require.NoError(t, err)
	assert.Equal(t, hash, stored.BasicAuthPasswordHash)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(stored.BasicAuthPasswordHash), []byte(password)))
}
