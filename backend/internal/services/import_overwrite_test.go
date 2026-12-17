package services

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

const (
	// nosemgrep: generic.secrets.security.detected-bcrypt-hash.detected-bcrypt-hash -- placeholder strings shaped like a hash; not credentials.
	overwriteStoredHash = "$2a$10$storedstoredstoredstoredstoredstoredstoredstoredstoredstore"
	// nosemgrep: generic.secrets.security.detected-bcrypt-hash.detected-bcrypt-hash -- placeholder strings shaped like a hash; not credentials.
	overwriteImportedHash = "$2a$10$importedimportedimportedimportedimportedimportedimport12"
)

// overwriteStoredHost is a stored host with a setting in every group a Replace must keep.
func overwriteStoredHost() models.ProxyHost {
	aclID := uint(3)
	dnsID := uint(4)
	profileID := uint(5)
	groupID := uint(6)
	return models.ProxyHost{
		ID:                      7,
		UUID:                    "stored-uuid",
		Name:                    "App",
		DomainNames:             "app.example.com, www.app.example.com",
		ForwardScheme:           "https",
		ForwardHost:             "app.internal",
		ForwardPort:             8443,
		SSLForced:               false,
		HTTP2Support:            true,
		HSTSEnabled:             true,
		HSTSSubdomains:          true,
		BlockExploits:           true,
		WebsocketSupport:        false,
		Application:             "plex",
		Enabled:                 false,
		AccessListID:            &aclID,
		AdvancedConfig:          `{"handler":"headers"}`,
		AdvancedConfigBackup:    `{"handler":"old"}`,
		SecurityHeadersEnabled:  true,
		SecurityHeaderProfileID: &profileID,
		DNSProviderID:           &dnsID,
		UseDNSChallenge:         true,
		ProxyGroupID:            &groupID,
		WAFDisabled:             true,
		Locations: []models.Location{
			{UUID: "loc-1", Path: "/api", ForwardScheme: "http", ForwardHost: "api.internal", ForwardPort: 9000},
		},
	}
}

func TestMergeImportedHost_KeepsEveryStoredSettingExceptTheUpstream(t *testing.T) {
	stored := overwriteStoredHost()
	upd := ImportedHostUpdate{ForwardScheme: "http", ForwardHost: "new.internal", ForwardPort: 8080, SSLForced: true, WebsocketSupport: true}

	merged, codes := MergeImportedHost(stored, upd)

	assert.Empty(t, codes)
	assert.Equal(t, "http", merged.ForwardScheme)
	assert.Equal(t, "new.internal", merged.ForwardHost)
	assert.Equal(t, 8080, merged.ForwardPort)
	assert.True(t, merged.SSLForced)
	assert.True(t, merged.WebsocketSupport)

	assert.Equal(t, stored.DomainNames, merged.DomainNames, "domain list is kept")
	assert.Equal(t, stored.Enabled, merged.Enabled, "switched on or off state is kept")
	assert.Equal(t, stored.BlockExploits, merged.BlockExploits)
	assert.Equal(t, stored.HTTP2Support, merged.HTTP2Support)
	assert.Equal(t, stored.HSTSEnabled, merged.HSTSEnabled)
	assert.Equal(t, stored.HSTSSubdomains, merged.HSTSSubdomains)
	assert.Equal(t, stored.Application, merged.Application)
	assert.Equal(t, stored.SecurityHeadersEnabled, merged.SecurityHeadersEnabled)
	assert.Equal(t, stored.AccessListID, merged.AccessListID, "access list is kept")
	assert.Equal(t, stored.SecurityHeaderProfileID, merged.SecurityHeaderProfileID)
	assert.Equal(t, stored.AdvancedConfig, merged.AdvancedConfig)
	assert.Equal(t, stored.AdvancedConfigBackup, merged.AdvancedConfigBackup)
	assert.Equal(t, stored.DNSProviderID, merged.DNSProviderID)
	assert.Equal(t, stored.UseDNSChallenge, merged.UseDNSChallenge)
	assert.Equal(t, stored.ProxyGroupID, merged.ProxyGroupID)
	assert.Equal(t, stored.WAFDisabled, merged.WAFDisabled)
	assert.Equal(t, stored.Locations, merged.Locations, "locations are kept")
}

func TestMergeImportedHost_NameRules(t *testing.T) {
	cases := []struct {
		name, imported, want string
	}{
		{name: "empty import name keeps the stored name", imported: "", want: "App"},
		{name: "a name equal to the stored one is no change", imported: "App", want: "App"},
		{name: "a different name is applied", imported: "Renamed", want: "Renamed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			merged, codes := MergeImportedHost(overwriteStoredHost(), ImportedHostUpdate{Name: tc.imported})
			assert.Equal(t, tc.want, merged.Name)
			assert.Empty(t, codes, "a name change is not a protection change")
		})
	}
}

func TestMergeImportedHost_PromptRulesAndChangeCodes(t *testing.T) {
	prompt := &ImportedBasicAuth{Username: "imported", PasswordHash: overwriteImportedHash}

	t.Run("no prompt in the file keeps the stored prompt", func(t *testing.T) {
		stored := overwriteStoredHost()
		stored.BasicAuthEnabled, stored.BasicAuthUsername, stored.BasicAuthPasswordHash = true, "kept", overwriteStoredHash
		merged, codes := MergeImportedHost(stored, ImportedHostUpdate{})
		assert.Empty(t, codes)
		assert.True(t, merged.BasicAuthEnabled)
		assert.Equal(t, "kept", merged.BasicAuthUsername)
		assert.Equal(t, overwriteStoredHash, merged.BasicAuthPasswordHash)
	})

	t.Run("a prompt is added to a host without a gate", func(t *testing.T) {
		merged, codes := MergeImportedHost(overwriteStoredHost(), ImportedHostUpdate{BasicAuth: prompt})
		assert.Equal(t, []string{ImportChangeBasicAuthAdded}, codes)
		assert.True(t, merged.BasicAuthEnabled)
		assert.Equal(t, "imported", merged.BasicAuthUsername)
		assert.Equal(t, overwriteImportedHash, merged.BasicAuthPasswordHash)
	})

	t.Run("a prompt replaces the stored prompt", func(t *testing.T) {
		stored := overwriteStoredHost()
		stored.BasicAuthEnabled, stored.BasicAuthUsername, stored.BasicAuthPasswordHash = true, "old", overwriteStoredHash
		merged, codes := MergeImportedHost(stored, ImportedHostUpdate{BasicAuth: prompt})
		assert.Equal(t, []string{ImportChangeBasicAuthReplaced}, codes)
		assert.True(t, merged.BasicAuthEnabled)
		assert.Equal(t, "imported", merged.BasicAuthUsername)
		assert.Equal(t, overwriteImportedHash, merged.BasicAuthPasswordHash)
	})

	t.Run("sign-in wins over a prompt in the file", func(t *testing.T) {
		stored := overwriteStoredHost()
		stored.ForwardAuthEnabled = true
		merged, codes := MergeImportedHost(stored, ImportedHostUpdate{BasicAuth: prompt})
		assert.Equal(t, []string{ImportChangeBasicAuthNotAppliedSignIn}, codes)
		assert.False(t, merged.BasicAuthEnabled, "the prompt is not applied")
		assert.Empty(t, merged.BasicAuthUsername)
		assert.Empty(t, merged.BasicAuthPasswordHash)
		assert.True(t, merged.ForwardAuthEnabled, "sign-in is kept")
	})

	t.Run("sign-in wins even when a stored prompt is also on", func(t *testing.T) {
		stored := overwriteStoredHost()
		stored.ForwardAuthEnabled = true
		stored.BasicAuthEnabled, stored.BasicAuthUsername, stored.BasicAuthPasswordHash = true, "old", overwriteStoredHash
		merged, codes := MergeImportedHost(stored, ImportedHostUpdate{BasicAuth: prompt})
		assert.Equal(t, []string{ImportChangeBasicAuthNotAppliedSignIn}, codes)
		assert.Equal(t, "old", merged.BasicAuthUsername)
		assert.Equal(t, overwriteStoredHash, merged.BasicAuthPasswordHash)
	})
}

func TestHasGate(t *testing.T) {
	cases := []struct {
		name string
		host models.ProxyHost
		want bool
	}{
		{name: "prompt only", host: models.ProxyHost{BasicAuthEnabled: true}, want: true},
		{name: "sign-in only", host: models.ProxyHost{ForwardAuthEnabled: true}, want: true},
		{name: "access list only is not a gate", host: models.ProxyHost{AccessListID: new(uint)}, want: false},
		{name: "no gate", host: models.ProxyHost{}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, HasGate(&tc.host))
		})
	}
}

// overwriteNameLookups stubs the name lookups of an overwrite test. answers maps a name to its addresses.
func overwriteNameLookups(t *testing.T, answers map[string][]string) {
	t.Helper()
	setHostSideAddrs(t)
	isolateGatewayAddrs(t, nil)
	forwardNameCache.entries = map[string]cachedVerdict{}
	var calls atomic.Int32
	stubLookup(t, resolverAnswers(&calls, answers))
}

// seedOverwriteHost stores host with its locations, without the save checks.
func seedOverwriteHost(t *testing.T, host models.ProxyHost) (svc *ProxyHostService, id uint) {
	t.Helper()
	db := setupProxyHostTestDB(t)
	require.NoError(t, db.Create(&host).Error)
	return NewProxyHostService(db), host.ID
}

// dialConfig is an advanced configuration with one reverse proxy dial to name.
func dialConfig(name string) string {
	return fmt.Sprintf(`{"handle":[{"handler":"reverse_proxy","upstreams":[{"dial":"%s:80"}]}]}`, name)
}

func TestOverwriteImported_RefusesAnAdvancedDialThatResolvesToARefusedAddress(t *testing.T) {
	overwriteNameLookups(t, map[string][]string{"blocked.internal": {"169.254.169.254"}})
	svc, id := seedOverwriteHost(t, models.ProxyHost{
		UUID: "dial-uuid", DomainNames: "dial.example.com", ForwardHost: "old.internal", ForwardPort: 80,
		Enabled: true, AdvancedConfig: dialConfig("blocked.internal"),
	})
	budget := NewImportNameBudget()
	defer budget.Close()

	err := svc.OverwriteImported(budget, id, ImportedHostUpdate{ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 8080})

	assert.ErrorIs(t, err, ErrForwardTargetAddress)
	var stored models.ProxyHost
	require.NoError(t, svc.DB().First(&stored, id).Error)
	assert.Equal(t, "old.internal", stored.ForwardHost, "the refused overwrite leaves the row unchanged")
}

func TestOverwriteImported_RefusesALocationTargetThatResolvesToARefusedAddress(t *testing.T) {
	overwriteNameLookups(t, map[string][]string{"loc.internal": {"169.254.169.254"}})
	svc, id := seedOverwriteHost(t, models.ProxyHost{
		UUID: "loc-uuid", DomainNames: "loc.example.com", ForwardHost: "old.internal", ForwardPort: 80, Enabled: true,
		Locations: []models.Location{{UUID: "loc-refused", Path: "/api", ForwardScheme: "http", ForwardHost: "loc.internal", ForwardPort: 9000}},
	})
	budget := NewImportNameBudget()
	defer budget.Close()

	err := svc.OverwriteImported(budget, id, ImportedHostUpdate{ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 8080})

	assert.ErrorIs(t, err, ErrForwardTargetAddress)
	var stored models.ProxyHost
	require.NoError(t, svc.DB().First(&stored, id).Error)
	assert.Equal(t, "old.internal", stored.ForwardHost)
}

func TestOverwriteImported_KeepsStoredLocationsAndSettings(t *testing.T) {
	overwriteNameLookups(t, map[string][]string{"loc.import.example": {"10.0.0.40"}})
	svc, id := seedOverwriteHost(t, models.ProxyHost{
		UUID: "keep-uuid", DomainNames: "keep.example.com", Name: "App", ForwardHost: "old.internal", ForwardPort: 80,
		Enabled: false, BlockExploits: true,
		Locations: []models.Location{{UUID: "loc-kept", Path: "/api", ForwardScheme: "http", ForwardHost: "loc.import.example", ForwardPort: 9000}},
	})
	require.NoError(t, svc.DB().Model(&models.ProxyHost{}).Where("id = ?", id).Update("enabled", false).Error, "the column default would otherwise switch the zero value on")
	budget := NewImportNameBudget()
	defer budget.Close()

	require.NoError(t, svc.OverwriteImported(budget, id, ImportedHostUpdate{ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 8080, Name: "App"}))

	var stored models.ProxyHost
	require.NoError(t, svc.DB().Preload("Locations").First(&stored, id).Error)
	assert.Equal(t, "10.0.0.7", stored.ForwardHost)
	assert.False(t, stored.Enabled)
	assert.True(t, stored.BlockExploits)
	require.Len(t, stored.Locations, 1)
	assert.Equal(t, "loc-kept", stored.Locations[0].UUID)
	assert.Equal(t, "loc.import.example", stored.Locations[0].ForwardHost)
	assert.Equal(t, 9000, stored.Locations[0].ForwardPort)
}

// setAdvancedDial rewrites the stored advanced configuration of host id, as a concurrent writer would.
func setAdvancedDial(t *testing.T, svc *ProxyHostService, id uint, name string) {
	t.Helper()
	require.NoError(t, svc.DB().Model(&models.ProxyHost{}).Where("id = ?", id).Update("advanced_config", dialConfig(name)).Error)
}

func TestOverwriteImported_RetriesOnceWhenTheNamesChange(t *testing.T) {
	overwriteNameLookups(t, map[string][]string{
		"h1.import.example":  {"10.0.0.31"},
		"h2.import.example":  {"10.0.0.32"},
		"loc.import.example": {"10.0.0.40"},
	})
	svc, id := seedOverwriteHost(t, models.ProxyHost{
		UUID: "retry-uuid", DomainNames: "retry.example.com", ForwardHost: "old.internal", ForwardPort: 80, Enabled: true,
		AdvancedConfig: dialConfig("h1.import.example"),
		Locations:      []models.Location{{UUID: "loc-retry", Path: "/api", ForwardScheme: "http", ForwardHost: "loc.import.example", ForwardPort: 9000}},
	})
	budget := NewImportNameBudget()
	defer budget.Close()
	upd := ImportedHostUpdate{ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 8080}

	var hooks int
	err := svc.overwriteImported(budget, id, upd, func() {
		hooks++
		if hooks == 1 {
			setAdvancedDial(t, svc, id, "h2.import.example")
		}
	})

	require.NoError(t, err)
	assert.Equal(t, 2, hooks, "the names changed once, so the host was preflighted again")
	var stored models.ProxyHost
	require.NoError(t, svc.DB().Preload("Locations").First(&stored, id).Error)
	assert.Equal(t, "10.0.0.7", stored.ForwardHost)
	assert.Contains(t, stored.AdvancedConfig, "h2.import.example", "the retry writes the configuration read after the change")
	require.Len(t, stored.Locations, 1)
	assert.Equal(t, "loc-retry", stored.Locations[0].UUID)
}

func TestOverwriteImported_SecondNameChangeReturnsErrImportHostChanged(t *testing.T) {
	overwriteNameLookups(t, map[string][]string{
		"h1.import.example": {"10.0.0.31"},
		"h2.import.example": {"10.0.0.32"},
		"h3.import.example": {"10.0.0.33"},
	})
	svc, id := seedOverwriteHost(t, models.ProxyHost{
		UUID: "changed-uuid", DomainNames: "changed.example.com", ForwardHost: "old.internal", ForwardPort: 80, Enabled: true,
		AdvancedConfig: dialConfig("h1.import.example"),
	})
	budget := NewImportNameBudget()
	defer budget.Close()

	var hooks int
	err := svc.overwriteImported(budget, id, ImportedHostUpdate{ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 8080}, func() {
		hooks++
		setAdvancedDial(t, svc, id, fmt.Sprintf("h%d.import.example", hooks+1))
	})

	assert.ErrorIs(t, err, ErrImportHostChanged)
	assert.Equal(t, 2, hooks, "one retry and no third attempt")
	var stored models.ProxyHost
	require.NoError(t, svc.DB().First(&stored, id).Error)
	assert.Equal(t, "old.internal", stored.ForwardHost, "the host is not written after a second change")
}

func TestOverwriteImported_MissingHostIsAnError(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)
	budget := NewImportNameBudget()
	defer budget.Close()

	assert.Error(t, svc.OverwriteImported(budget, 999, ImportedHostUpdate{ForwardScheme: "http", ForwardHost: "10.0.0.7", ForwardPort: 80}))
}

func TestMergeImportedHost_SwitchesOffWhenAPromptWasNotImported(t *testing.T) {
	cases := []struct {
		name        string
		stored      func(*models.ProxyHost)
		wantEnabled bool
		wantCodes   []string
	}{
		{name: "prompt kept on the host stays on", stored: func(h *models.ProxyHost) { h.BasicAuthEnabled = true }, wantEnabled: true},
		{name: "sign-in stays on", stored: func(h *models.ProxyHost) { h.ForwardAuthEnabled = true }, wantEnabled: true},
		{name: "access list only switches off", stored: func(h *models.ProxyHost) { h.AccessListID = new(uint) }, wantEnabled: false, wantCodes: []string{ImportChangeHostSwitchedOff}},
		{name: "no gate switches off", stored: func(*models.ProxyHost) {}, wantEnabled: false, wantCodes: []string{ImportChangeHostSwitchedOff}},
		{name: "a host already off gets no change code", stored: func(h *models.ProxyHost) { h.Enabled = false }, wantEnabled: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stored := overwriteStoredHost()
			stored.Enabled = true
			tc.stored(&stored)
			merged, codes := MergeImportedHost(stored, ImportedHostUpdate{PromptNotImported: true})
			assert.Equal(t, tc.wantEnabled, merged.Enabled)
			assert.Equal(t, tc.wantCodes, codes)
		})
	}
}

func TestMergeImportedHost_KeepsStoredMonitorFlag(t *testing.T) {
	stored := overwriteStoredHost()
	stored.BlockExploitsMonitor = true

	merged, _ := MergeImportedHost(stored, ImportedHostUpdate{ForwardScheme: "http", ForwardHost: "new.internal", ForwardPort: 8080})

	assert.True(t, merged.BlockExploitsMonitor, "an overwrite keeps a host that was set to Monitor")
}
