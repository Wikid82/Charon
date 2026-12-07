package services

import (
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func setupProxyHostTestDB(t *testing.T) *gorm.DB {
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.ProxyHost{}, &models.Location{}, &models.ProxyHostIcon{}))
	return db
}

func TestProxyHostService_SameTableDomainConflict(t *testing.T) {
	db := setupProxyHostTestDB(t)

	// Create existing host
	existing := &models.ProxyHost{
		DomainNames: "example.com",
		ForwardHost: "127.0.0.1",
		ForwardPort: 8080,
	}
	require.NoError(t, db.Create(existing).Error)

	tests := []struct {
		name        string
		domainNames string
		excludeID   uint
		wantErr     bool
	}{
		{
			name:        "New unique domain",
			domainNames: "new.example.com",
			excludeID:   0,
			wantErr:     false,
		},
		{
			name:        "Duplicate domain",
			domainNames: "example.com",
			excludeID:   0,
			wantErr:     true,
		},
		{
			name:        "Same domain but excluded ID (update self)",
			domainNames: "example.com",
			excludeID:   existing.ID,
			wantErr:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkSameTableDomainConflict(db, tt.domainNames, &models.ProxyHost{}, tt.excludeID)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestProxyHostService_CRUD(t *testing.T) {
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	// Create
	host := &models.ProxyHost{
		UUID:        "uuid-1",
		DomainNames: "test.example.com",
		ForwardHost: "127.0.0.1",
		ForwardPort: 8080,
	}
	err := service.Create(host)
	assert.NoError(t, err)
	assert.NotZero(t, host.ID)

	// Create Duplicate
	dup := &models.ProxyHost{
		UUID:        "uuid-2",
		DomainNames: "test.example.com",
		ForwardHost: "127.0.0.1",
		ForwardPort: 8081,
	}
	err = service.Create(dup)
	assert.Error(t, err)

	// GetByID
	fetched, err := service.GetByID(host.ID)
	assert.NoError(t, err)
	assert.Equal(t, host.DomainNames, fetched.DomainNames)

	// GetByUUID
	fetchedUUID, err := service.GetByUUID(host.UUID)
	assert.NoError(t, err)
	assert.Equal(t, host.ID, fetchedUUID.ID)

	// Update
	host.ForwardPort = 9090
	err = service.Update(host)
	assert.NoError(t, err)

	fetched, err = service.GetByID(host.ID)
	assert.NoError(t, err)
	assert.Equal(t, 9090, fetched.ForwardPort)

	// Update Duplicate
	host2 := &models.ProxyHost{
		UUID:        "uuid-3",
		DomainNames: "other.example.com",
		ForwardHost: "127.0.0.1",
		ForwardPort: 8080,
	}
	_ = service.Create(host2)

	host.DomainNames = "other.example.com" // Conflict with host2
	err = service.Update(host)
	assert.Error(t, err)

	// List
	hosts, err := service.List()
	assert.NoError(t, err)
	assert.Len(t, hosts, 2)

	// Delete
	err = service.Delete(host.ID)
	assert.NoError(t, err)

	_, err = service.GetByID(host.ID)
	assert.Error(t, err)
}

func TestProxyHostService_TestConnection(t *testing.T) {
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	// 1. Invalid Input
	err := service.TestConnection("", 80)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid host or port")

	err = service.TestConnection("example.com", 0)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid host or port")

	// 2. Connection Failure (Unreachable)
	err = service.TestConnection("localhost", 54321)
	assert.Error(t, err)

	// 3. Connection Success
	// Start a local listener
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	addr := l.Addr().(*net.TCPAddr)

	err = service.TestConnection(addr.IP.String(), addr.Port)
	assert.NoError(t, err)
}

// TestProxyHostService_AdvancedConfig tests advanced config JSON normalization
func TestProxyHostService_AdvancedConfig(t *testing.T) {
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	tests := []struct {
		name           string
		advancedConfig string
		wantErr        bool
	}{
		{
			name:           "Empty advanced config",
			advancedConfig: "",
			wantErr:        false,
		},
		{
			name:           "Valid JSON object",
			advancedConfig: `{"key": "value"}`,
			wantErr:        false,
		},
		{
			name:           "Valid JSON array",
			advancedConfig: `[{"directive": "test"}]`,
			wantErr:        false,
		},
		{
			name:           "Invalid JSON",
			advancedConfig: `{invalid json}`,
			wantErr:        true,
		},
		{
			name:           "Valid nested config",
			advancedConfig: `{"nested": {"key": "value"}}`,
			wantErr:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := &models.ProxyHost{
				UUID:           fmt.Sprintf("uuid-%s", tt.name),
				DomainNames:    fmt.Sprintf("test-%s.example.com", tt.name),
				ForwardHost:    "127.0.0.1",
				ForwardPort:    8080,
				AdvancedConfig: tt.advancedConfig,
			}

			err := service.Create(host)
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), "invalid advanced_config")
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestProxyHostService_UpdateAdvancedConfig tests updating with advanced config
func TestProxyHostService_UpdateAdvancedConfig(t *testing.T) {
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	// Create host without advanced config
	host := &models.ProxyHost{
		UUID:        "uuid-update",
		DomainNames: "update.example.com",
		ForwardHost: "127.0.0.1",
		ForwardPort: 8080,
	}
	require.NoError(t, service.Create(host))

	// Update with valid advanced config
	host.AdvancedConfig = `{"custom": "directive"}`
	err := service.Update(host)
	assert.NoError(t, err)

	fetched, err := service.GetByID(host.ID)
	require.NoError(t, err)
	assert.Contains(t, fetched.AdvancedConfig, "custom")

	// Update with invalid advanced config
	host.AdvancedConfig = `{invalid}`
	err = service.Update(host)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid advanced_config")
}

// TestProxyHostService_EmptyDomain tests validation with empty domain
func TestProxyHostService_EmptyDomain(t *testing.T) {
	db := setupProxyHostTestDB(t)

	// Validate empty domain (should work as no conflict)
	err := checkSameTableDomainConflict(db, "", &models.ProxyHost{}, 0)
	assert.NoError(t, err)
}

func TestProxyHostService_DBAccessorAndLookupErrors(t *testing.T) {
	t.Parallel()

	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	assert.Equal(t, db, service.DB())

	_, err := service.GetByID(999999)
	assert.Error(t, err)

	_, err = service.GetByUUID("missing-uuid")
	assert.Error(t, err)
}

func TestProxyHostService_validateProxyHost_ValidationErrors(t *testing.T) {
	t.Parallel()

	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	err := service.validateProxyHost(&models.ProxyHost{DomainNames: "", ForwardHost: "127.0.0.1"})
	assert.ErrorContains(t, err, "domain names is required")

	err = service.validateProxyHost(&models.ProxyHost{DomainNames: "example.com", ForwardHost: ""})
	assert.ErrorContains(t, err, "forward host is required")

	err = service.validateProxyHost(&models.ProxyHost{DomainNames: "example.com", ForwardHost: "invalid$host"})
	assert.ErrorContains(t, err, "forward host must be a valid IP address or hostname")

	err = service.validateProxyHost(&models.ProxyHost{DomainNames: "example.com", ForwardHost: "127.0.0.1", UseDNSChallenge: true})
	assert.ErrorContains(t, err, "dns provider is required")
}

func TestProxyHostService_SameTableDomainConflict_DBError(t *testing.T) {
	t.Parallel()

	db := setupProxyHostTestDB(t)

	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	err = checkSameTableDomainConflict(db, "example.com", &models.ProxyHost{}, 0)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "checking domain uniqueness")
}

func TestProxyHostService_List_DBError(t *testing.T) {
	t.Parallel()

	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	_, err = service.List()
	assert.Error(t, err)
}

// fakeCertCacheInvalidator is a test double for CertificateCacheInvalidator
// that records how many times InvalidateCache was called.
type fakeCertCacheInvalidator struct {
	calls int
}

func (f *fakeCertCacheInvalidator) InvalidateCache() {
	f.calls++
}

func TestProxyHostService_InvalidatesCertificateCache(t *testing.T) {
	t.Parallel()

	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	fake := &fakeCertCacheInvalidator{}
	service.SetCertificateService(fake)

	host := &models.ProxyHost{
		DomainNames: "cache-invalidation.example.com",
		ForwardHost: "127.0.0.1",
		ForwardPort: 8080,
	}

	require.NoError(t, service.Create(host))
	assert.Equal(t, 1, fake.calls, "Create should invalidate the certificate cache")

	host.ForwardPort = 8081
	require.NoError(t, service.Update(host))
	assert.Equal(t, 2, fake.calls, "Update should invalidate the certificate cache")

	require.NoError(t, service.Delete(host.ID))
	assert.Equal(t, 3, fake.calls, "Delete should invalidate the certificate cache")
}

func TestProxyHostService_NoCertificateService_DoesNotPanic(t *testing.T) {
	t.Parallel()

	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	// No SetCertificateService call — invalidateCertCache must be a no-op, not
	// a nil-pointer panic, so import flows that don't wire a cert service keep
	// working unchanged.

	host := &models.ProxyHost{
		DomainNames: "no-cert-service.example.com",
		ForwardHost: "127.0.0.1",
		ForwardPort: 8080,
	}
	require.NoError(t, service.Create(host))
	require.NoError(t, service.Update(host))
	require.NoError(t, service.Delete(host.ID))
}

// Unit cases for the advanced configuration size rule (see checkAdvancedConfigSize).
func TestCheckAdvancedConfigSize(t *testing.T) {
	t.Parallel()
	atLimit := &models.ProxyHost{AdvancedConfig: strings.Repeat("a", MaxAdvancedConfigBytes)}
	overLimit := &models.ProxyHost{AdvancedConfig: strings.Repeat("a", MaxAdvancedConfigBytes+1)}
	stored := hostAdminFields{advancedConfig: canonicalAdvancedConfig(overLimit.AdvancedConfig)}

	assert.NoError(t, checkAdvancedConfigSize(atLimit, 0, hostAdminFields{}), "the limit itself is allowed")
	assert.ErrorIs(t, checkAdvancedConfigSize(overLimit, 0, hostAdminFields{}), ErrAdvancedConfigTooLarge, "a new host is refused")
	assert.ErrorIs(t, checkAdvancedConfigSize(overLimit, 7, hostAdminFields{}), ErrAdvancedConfigTooLarge, "a changed value is refused")
	assert.NoError(t, checkAdvancedConfigSize(overLimit, 7, stored), "a stored value that did not change is kept")
}

// A new host with an oversized advanced configuration is refused with the typed error, and nothing is stored.
func TestProxyHostServiceRefusesOversizedAdvancedConfigOnCreate(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host := &models.ProxyHost{
		UUID:           "oversized-advanced",
		DomainNames:    "oversized-advanced.example.com",
		ForwardHost:    "10.0.0.8",
		ForwardPort:    8080,
		AdvancedConfig: `{"handler":"` + strings.Repeat("a", MaxAdvancedConfigBytes) + `"}`,
	}

	err := service.CreateAs(host, true)

	require.ErrorIs(t, err, ErrAdvancedConfigTooLarge)
	var n int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&n).Error)
	assert.Zero(t, n)
}
