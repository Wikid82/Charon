package services

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/utils"
)

// setupForwardAuthTestDB opens an isolated in-memory database with the tables the sign-in gateway reads and writes.
func setupForwardAuthTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&models.ProxyHost{},
		&models.Location{},
		&models.Setting{},
		&models.SecurityAudit{},
	))
	return db
}

// setForwardAuthSetting writes one settings row directly, for fixtures.
func setForwardAuthSetting(t *testing.T, db *gorm.DB, key, value string) {
	t.Helper()
	require.NoError(t, db.Where("key = ?", key).Delete(&models.Setting{}).Error)
	require.NoError(t, db.Create(&models.Setting{Key: key, Value: value, Type: "string", Category: "test"}).Error)
}

// readyForwardAuthService returns a service on a single-container deployment with the public URL and cookie domain example.com set.
func readyForwardAuthService(t *testing.T, db *gorm.DB) *ForwardAuthService {
	t.Helper()
	setForwardAuthSetting(t, db, utils.PublicURLSettingKey, "https://portal.example.com")
	setForwardAuthSetting(t, db, ForwardAuthCookieDomainKey, "example.com")
	svc := NewForwardAuthService(db)
	svc.SetDeployment(true, "8080")
	return svc
}

func TestNormalizeCookieDomain(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "lowercases and drops a trailing dot", raw: "Example.COM.", want: "example.com"},
		{name: "registrable subdomain is accepted", raw: "team.example.com", want: "team.example.com"},
		{name: "IDN is stored as punycode", raw: "bücher.de", want: "xn--bcher-kva.de"},
		{name: "empty clears the domain", raw: "  ", want: ""},
		{name: "public suffix is refused", raw: "co.uk", wantErr: true},
		{name: "private public suffix is refused", raw: "github.io", wantErr: true},
		{name: "bare TLD is refused", raw: "com", wantErr: true},
		{name: "single label is refused", raw: "localhost", wantErr: true},
		{name: "IPv4 literal is refused", raw: "10.0.0.1", wantErr: true},
		{name: "wildcard is refused", raw: "*.example.com", wantErr: true},
		{name: "space is refused", raw: "exa mple.com", wantErr: true},
		{name: "leading hyphen label is refused", raw: "-bad.example.com", wantErr: true},
		{name: "empty label is refused", raw: "a..example.com", wantErr: true},
		{name: "scheme is refused", raw: "https://example.com", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := normalizeCookieDomain(tt.raw)
			if tt.wantErr {
				require.ErrorIs(t, err, ErrInvalidCookieDomain)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestForwardAuthStatus_Problems(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)

	svc := NewForwardAuthService(db)
	status, err := svc.Status()
	require.NoError(t, err)
	assert.False(t, status.Ready)
	assert.NotNil(t, status.Problems, "problems must serialise as an array, never null")
	codes := problemCodes(status)
	assert.Contains(t, codes, ForwardAuthCodeCookieDomainMissing)
	assert.Contains(t, codes, ForwardAuthCodePublicURLMissing)
	assert.Contains(t, codes, ForwardAuthCodeSplitDeployment)

	svc.SetDeployment(true, "8080")
	setForwardAuthSetting(t, db, utils.PublicURLSettingKey, "https://portal.example.com")
	setForwardAuthSetting(t, db, ForwardAuthCookieDomainKey, "example.com")
	status, err = svc.Status()
	require.NoError(t, err)
	assert.True(t, status.Ready)
	assert.Empty(t, status.Problems)
	assert.Equal(t, "example.com", status.CookieDomain)
	assert.Equal(t, "https://portal.example.com", status.PublicURL)
}

func TestForwardAuthStatus_PublicURLOutsideCookieDomain(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	setForwardAuthSetting(t, db, utils.PublicURLSettingKey, "https://portal.other.org")
	setForwardAuthSetting(t, db, ForwardAuthCookieDomainKey, "example.com")
	svc := NewForwardAuthService(db)
	svc.SetDeployment(true, "8080")

	status, err := svc.Status()
	require.NoError(t, err)
	assert.False(t, status.Ready)
	assert.Contains(t, problemCodes(status), ForwardAuthCodePublicURLOutsideCookieDomain)
}

func TestForwardAuthStatus_InvalidStoredCookieDomain(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	setForwardAuthSetting(t, db, utils.PublicURLSettingKey, "https://portal.example.com")
	setForwardAuthSetting(t, db, ForwardAuthCookieDomainKey, "co.uk")
	svc := NewForwardAuthService(db)
	svc.SetDeployment(true, "8080")

	status, err := svc.Status()
	require.NoError(t, err)
	assert.False(t, status.Ready)
	assert.Contains(t, problemCodes(status), ForwardAuthCodeCookieDomainInvalid)
}

func TestForwardAuthStatus_CountsProtectedHosts(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	require.NoError(t, db.Create(&models.ProxyHost{UUID: "a", Name: "a", DomainNames: "a.example.com", ForwardHost: "up", ForwardPort: 80, ForwardAuthEnabled: true}).Error)
	require.NoError(t, db.Create(&models.ProxyHost{UUID: "b", Name: "b", DomainNames: "b.example.com", ForwardHost: "up", ForwardPort: 80}).Error)

	status, err := NewForwardAuthService(db).Status()
	require.NoError(t, err)
	assert.Equal(t, 1, status.ProtectedHosts)
}

func TestSetCookieDomain_SavesAndReturnsStatus(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	setForwardAuthSetting(t, db, utils.PublicURLSettingKey, "https://portal.example.com")
	svc := NewForwardAuthService(db)
	svc.SetDeployment(true, "8080")

	status, err := svc.SetCookieDomain("Example.com")
	require.NoError(t, err)
	assert.True(t, status.Ready)
	assert.Equal(t, "example.com", status.CookieDomain)

	stored, err := svc.Status()
	require.NoError(t, err)
	assert.Equal(t, "example.com", stored.CookieDomain)
}

func TestSetCookieDomain_Refusals(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	setForwardAuthSetting(t, db, utils.PublicURLSettingKey, "https://portal.example.com")
	svc := NewForwardAuthService(db)
	svc.SetDeployment(true, "8080")

	_, err := svc.SetCookieDomain("co.uk")
	require.ErrorIs(t, err, ErrInvalidCookieDomain)

	_, err = svc.SetCookieDomain("other.org")
	require.ErrorIs(t, err, ErrInvalidCookieDomain, "public URL host must sit under the cookie domain")

	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "in", Name: "in", DomainNames: "app.example.com", ForwardHost: "up", ForwardPort: 80, ForwardAuthEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "out", Name: "out", DomainNames: "app.elsewhere.net", ForwardHost: "up", ForwardPort: 80, ForwardAuthEnabled: true,
	}).Error)
	_, err = svc.SetCookieDomain("example.com")
	require.ErrorIs(t, err, ErrForwardAuthDomainMismatch)
	var mismatch *ForwardAuthDomainMismatchError
	require.ErrorAs(t, err, &mismatch)
	require.Len(t, mismatch.Hosts, 1)
	assert.Equal(t, "out", mismatch.Hosts[0].UUID)
	assert.Equal(t, "out", mismatch.Hosts[0].Name)
}

func TestSetCookieDomain_ClearRefusedWhileHostsEnabled(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	svc := readyForwardAuthService(t, db)
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "on", Name: "on", DomainNames: "app.example.com", ForwardHost: "up", ForwardPort: 80, ForwardAuthEnabled: true,
	}).Error)

	_, err := svc.SetCookieDomain("")
	require.ErrorIs(t, err, ErrForwardAuthHostsEnabled)

	require.NoError(t, db.Model(&models.ProxyHost{}).Where("uuid = ?", "on").Update("forward_auth_enabled", false).Error)
	status, err := svc.SetCookieDomain("")
	require.NoError(t, err)
	assert.Empty(t, status.CookieDomain)
	assert.Contains(t, problemCodes(status), ForwardAuthCodeCookieDomainMissing)
}

func TestSetCookieDomain_WriteFailureIsWrapped(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	svc := NewForwardAuthService(db)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	_, err = svc.SetCookieDomain("example.com")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrInvalidCookieDomain)
}

func TestCheckHostWrite_DisabledHostIsNotChecked(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	svc := NewForwardAuthService(db)

	host := &models.ProxyHost{DomainNames: "10.0.0.5", ForwardHost: "localhost", ForwardPort: 8080}
	require.NoError(t, svc.CheckHostWrite(db, host, 0))
}

func TestCheckHostWrite_EnablingRequiresReadiness(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	svc := NewForwardAuthService(db)

	host := &models.ProxyHost{DomainNames: "app.example.com", ForwardHost: "up", ForwardPort: 80, ForwardAuthEnabled: true}
	err := svc.CheckHostWrite(db, host, 0)
	requireRefusal(t, err, ForwardAuthRefusedNotReady)
}

func TestCheckHostWrite_HostRules(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	svc := readyForwardAuthService(t, db)

	tests := []struct {
		name     string
		host     models.ProxyHost
		locs     []models.Location
		wantCode string
	}{
		{
			name:     "IPv4 literal domain is refused",
			host:     models.ProxyHost{DomainNames: "10.0.0.5", ForwardHost: "up", ForwardPort: 80},
			wantCode: ForwardAuthRefusedIPDomain,
		},
		{
			name:     "IPv6 literal domain is refused",
			host:     models.ProxyHost{DomainNames: "[2001:db8::1]", ForwardHost: "up", ForwardPort: 80},
			wantCode: ForwardAuthRefusedIPDomain,
		},
		{
			name:     "domain outside the cookie domain is refused",
			host:     models.ProxyHost{DomainNames: "app.elsewhere.net", ForwardHost: "up", ForwardPort: 80},
			wantCode: ForwardAuthRefusedDomainOutside,
		},
		{
			name:     "one outside name among several is refused",
			host:     models.ProxyHost{DomainNames: "app.example.com,app.elsewhere.net", ForwardHost: "up", ForwardPort: 80},
			wantCode: ForwardAuthRefusedDomainOutside,
		},
		{
			name:     "main upstream that is Charon itself is refused",
			host:     models.ProxyHost{DomainNames: "app.example.com", ForwardHost: "localhost", ForwardPort: 8080},
			wantCode: ForwardAuthRefusedSelfUpstream,
		},
		{
			name:     "location upstream that is Charon itself is refused",
			host:     models.ProxyHost{DomainNames: "app.example.com", ForwardHost: "up", ForwardPort: 80},
			locs:     []models.Location{{Path: "/api", ForwardHost: "127.0.0.1", ForwardPort: 8080}},
			wantCode: ForwardAuthRefusedSelfUpstream,
		},
		{
			name: "eligible host is accepted",
			host: models.ProxyHost{DomainNames: "app.example.com,*.team.example.com", ForwardHost: "up", ForwardPort: 80},
			locs: []models.Location{{Path: "/api", ForwardHost: "up", ForwardPort: 9000}},
		},
		{
			name: "IDN name inside the cookie domain is accepted",
			host: models.ProxyHost{DomainNames: "bücher.example.com", ForwardHost: "up", ForwardPort: 80},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := tt.host
			host.ForwardAuthEnabled = true
			host.Locations = tt.locs
			err := svc.CheckHostWrite(db, &host, 0)
			if tt.wantCode == "" {
				require.NoError(t, err)
				return
			}
			requireRefusal(t, err, tt.wantCode)
		})
	}
}

func TestCheckHostWrite_StoredEnabledHostSkipsReadiness(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	// Stored enabled before the public URL was removed: readiness is not re-checked on an edit (the 503 route covers it).
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "kept", Name: "kept", DomainNames: "app.example.com", ForwardHost: "up", ForwardPort: 80, ForwardAuthEnabled: true,
	}).Error)
	setForwardAuthSetting(t, db, ForwardAuthCookieDomainKey, "example.com")
	svc := NewForwardAuthService(db)
	svc.SetDeployment(true, "8080")

	var stored models.ProxyHost
	require.NoError(t, db.Where("uuid = ?", "kept").First(&stored).Error)
	stored.Name = "renamed"
	require.NoError(t, svc.CheckHostWrite(db, &stored, stored.ID))
}

func TestCheckHostWrite_StoredEnabledHostWithoutCookieDomainKeepsEdits(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	svc := NewForwardAuthService(db)
	svc.SetDeployment(true, "8080")
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "kept", Name: "kept", DomainNames: "app.example.com", ForwardHost: "up", ForwardPort: 80, ForwardAuthEnabled: true,
	}).Error)

	var stored models.ProxyHost
	require.NoError(t, db.Where("uuid = ?", "kept").First(&stored).Error)
	stored.Name = "renamed"
	require.NoError(t, svc.CheckHostWrite(db, &stored, stored.ID))

	// A new host still needs the prerequisites.
	fresh := &models.ProxyHost{DomainNames: "new.example.com", ForwardHost: "up", ForwardPort: 80, ForwardAuthEnabled: true}
	requireRefusal(t, svc.CheckHostWrite(db, fresh, 0), ForwardAuthRefusedNotReady)
}

func TestCheckHostWrite_ReadinessLookupFailureIsReturned(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	svc := readyForwardAuthService(t, db)
	require.NoError(t, db.Migrator().DropTable(&models.Setting{}))

	host := &models.ProxyHost{DomainNames: "app.example.com", ForwardHost: "up", ForwardPort: 80, ForwardAuthEnabled: true}
	require.Error(t, svc.CheckHostWrite(db, host, 7))
}

func TestValidateReturnURL(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	svc := readyForwardAuthService(t, db)

	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "app", Name: "app", DomainNames: "app.example.com", ForwardHost: "up", ForwardPort: 80,
		Enabled: true, ForwardAuthEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "tls", Name: "tls", DomainNames: "secure.example.com", ForwardHost: "up", ForwardPort: 80,
		Enabled: true, ForwardAuthEnabled: true, SSLForced: true,
	}).Error)
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "idn", Name: "idn", DomainNames: "bücher.example.com", ForwardHost: "up", ForwardPort: 80,
		Enabled: true, ForwardAuthEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "plain", Name: "plain", DomainNames: "plain.example.com", ForwardHost: "up", ForwardPort: 80,
		Enabled: true, ForwardAuthEnabled: false,
	}).Error)
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "off", Name: "off", DomainNames: "off.example.com", ForwardHost: "up", ForwardPort: 80,
		Enabled: false, ForwardAuthEnabled: true,
	}).Error)
	// GORM applies default:true to a false Enabled on create, so the host is disabled after insert.
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("uuid = ?", "off").Update("enabled", false).Error)

	tests := []struct {
		name string
		raw  string
		want string
		ok   bool
	}{
		{name: "https to an enabled host", raw: "https://app.example.com/path?x=1", want: "https://app.example.com/path?x=1", ok: true},
		{name: "http to a host without a certificate", raw: "http://app.example.com/", want: "http://app.example.com/", ok: true},
		{name: "http to a host with forced SSL is refused", raw: "http://secure.example.com/", ok: false},
		{name: "https to a host with forced SSL is accepted", raw: "https://secure.example.com/", want: "https://secure.example.com/", ok: true},
		{name: "mixed-case host is matched", raw: "https://APP.Example.COM/a", want: "https://app.example.com/a", ok: true},
		{name: "trailing dot is matched", raw: "https://app.example.com./a", want: "https://app.example.com/a", ok: true},
		{name: "port is kept", raw: "https://app.example.com:8443/a", want: "https://app.example.com:8443/a", ok: true},
		{name: "fragment is dropped", raw: "https://app.example.com/a#frag", want: "https://app.example.com/a", ok: true},
		{name: "IDN host is matched through punycode", raw: "https://xn--bcher-kva.example.com/", want: "https://xn--bcher-kva.example.com/", ok: true},
		{name: "userinfo trick is refused", raw: "https://app.example.com@evil.com/", ok: false},
		{name: "backslash trick is refused", raw: `https://evil.com\@app.example.com/`, ok: false},
		{name: "scheme-relative is refused", raw: "//app.example.com/", ok: false},
		{name: "javascript scheme is refused", raw: "javascript:alert(1)", ok: false},
		{name: "ftp scheme is refused", raw: "ftp://app.example.com/", ok: false},
		{name: "foreign host is refused", raw: "https://evil.com/", ok: false},
		{name: "host without forward auth is refused", raw: "https://plain.example.com/", ok: false},
		{name: "disabled host is refused", raw: "https://off.example.com/", ok: false},
		{name: "empty is refused", raw: "", ok: false},
		{name: "unparseable is refused", raw: "https://[::1", ok: false},
		{name: "host-less URL is refused", raw: "https:///path", ok: false},
		{name: "host outside the cookie domain is refused", raw: "https://app.other.org/", ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := svc.ValidateReturnURL(tt.raw)
			assert.Equal(t, tt.ok, ok)
			if tt.ok {
				assert.Equal(t, tt.want, got)
			} else {
				assert.Empty(t, got)
			}
		})
	}
}

func TestValidateReturnURL_LookupFailureRefusesRedirect(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	svc := readyForwardAuthService(t, db)
	require.NoError(t, db.Migrator().DropTable(&models.ProxyHost{}))

	got, ok := svc.ValidateReturnURL("https://app.example.com/")
	assert.False(t, ok)
	assert.Empty(t, got)
}

func problemCodes(status ForwardAuthStatus) []string {
	codes := make([]string, 0, len(status.Problems))
	for _, p := range status.Problems {
		codes = append(codes, p.Code)
	}
	return codes
}

// requireRefusal asserts err is a ForwardAuthRefusedError with the given code.
func requireRefusal(t *testing.T, err error, code string) {
	t.Helper()
	require.Error(t, err)
	var refused *ForwardAuthRefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, code, refused.Code)
	assert.NotEmpty(t, refused.Message)
}

func TestForwardAuthService_CookieDomain(t *testing.T) {
	db := setupForwardAuthTestDB(t)
	service := NewForwardAuthService(db)

	domain, err := service.CookieDomain()
	require.NoError(t, err)
	assert.Empty(t, domain, "no cookie domain is stored yet")

	setForwardAuthSetting(t, db, ForwardAuthCookieDomainKey, "example.com")
	domain, err = service.CookieDomain()
	require.NoError(t, err)
	assert.Equal(t, "example.com", domain)
}

func TestForwardAuthService_CookieDomain_ReadFailureIsWrapped(t *testing.T) {
	db := setupForwardAuthTestDB(t)
	service := NewForwardAuthService(db)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	_, err = service.CookieDomain()
	require.Error(t, err)
	assert.ErrorContains(t, err, "read setting")
}

// TestStoredGatewayEnabled reads the gateway flag of the stored row: none for a new host, the caller's row when given,
// otherwise the row in the database.
func TestStoredGatewayEnabled(t *testing.T) {
	db := setupForwardAuthTestDB(t)
	host := models.ProxyHost{UUID: "stored-gateway", DomainNames: "stored.example.com", ForwardHost: "app", ForwardPort: 80, ForwardAuthEnabled: true}
	require.NoError(t, db.Create(&host).Error)

	enabled, err := storedGatewayEnabled(db, 0, nil)
	require.NoError(t, err)
	assert.False(t, enabled, "a new host has no stored gateway")

	enabled, err = storedGatewayEnabled(db, host.ID, &models.ProxyHost{ForwardAuthEnabled: false})
	require.NoError(t, err)
	assert.False(t, enabled, "the caller's stored row is used as given")

	enabled, err = storedGatewayEnabled(db, host.ID, nil)
	require.NoError(t, err)
	assert.True(t, enabled, "the stored row is read from the database")

	enabled, err = storedGatewayEnabled(db, host.ID+100, nil)
	require.NoError(t, err)
	assert.False(t, enabled, "a missing row has no gateway")
}

// TestGatewayHostReadsReportStorageErrors answers a failed read of the host table as a storage error.
func TestGatewayHostReadsReportStorageErrors(t *testing.T) {
	db := setupForwardAuthTestDB(t)
	require.NoError(t, db.Migrator().DropTable(&models.ProxyHost{}))

	_, err := storedGatewayEnabled(db, 1, nil)
	require.ErrorIs(t, err, ErrHostStorage)
	assert.ErrorContains(t, err, "read stored proxy host")

	_, err = countGatewayHosts(db)
	require.ErrorIs(t, err, ErrHostStorage)
	assert.ErrorContains(t, err, "count gateway hosts")

	require.ErrorIs(t, validateDomainAgainstState(db, "example.com"), ErrHostStorage)
}
