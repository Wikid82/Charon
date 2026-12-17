package services

import (
	"errors"
	"fmt"
	"testing"

	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security"
)

func managementTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.TempDir()+"/management.db"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Setting{}, &models.AccessList{}, &models.ProxyHost{}, &models.SecurityConfig{}))
	return db
}

func seedList(t *testing.T, db *gorm.DB, uuid, name, typ string, enabled, local bool) *models.AccessList {
	t.Helper()
	acl := &models.AccessList{UUID: uuid, Name: name, Type: typ, Enabled: enabled, LocalNetworkOnly: local}
	require.NoError(t, db.Create(acl).Error)
	return acl
}

func TestParseManagementListUUIDs(t *testing.T) {
	got, err := ParseManagementListUUIDs("")
	require.NoError(t, err)
	assert.Equal(t, []string{}, got)

	got, err = ParseManagementListUUIDs(` ["b", " a ", "", "b"] `)
	require.NoError(t, err)
	assert.Equal(t, []string{"b", "a"}, got, "blank and duplicate entries are dropped, order kept")

	_, err = ParseManagementListUUIDs("{")
	require.Error(t, err)
}

func TestManagementListUUIDsAndWrite(t *testing.T) {
	db := managementTestDB(t)
	got, err := ManagementListUUIDs(db)
	require.NoError(t, err)
	assert.Equal(t, []string{}, got, "an absent row reads as no list chosen")

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return WriteManagementLists(tx, []string{"zz", "aa"}) }))
	got, err = ManagementListUUIDs(db)
	require.NoError(t, err)
	assert.Equal(t, []string{"aa", "zz"}, got)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return WriteManagementLists(tx, nil) }))
	got, err = ManagementListUUIDs(db)
	require.NoError(t, err)
	assert.Equal(t, []string{}, got)
}

func TestManagementListUUIDs_ReadError(t *testing.T) {
	db := managementTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	_, err = ManagementListUUIDs(db)
	require.Error(t, err)
}

func TestACLEnabled(t *testing.T) {
	setting := func(value string, ok bool) func(string) (string, bool) {
		return func(string) (string, bool) { return value, ok }
	}
	assert.True(t, ACLEnabled(setting("true", true), config.SecurityConfig{ACLMode: "disabled"}), "a stored switch decides")
	assert.False(t, ACLEnabled(setting("false", true), config.SecurityConfig{ACLMode: "enabled"}), "a stored off beats the static mode")
	assert.True(t, ACLEnabled(setting("", false), config.SecurityConfig{ACLMode: "enabled"}), "no stored switch uses the static mode")
	assert.False(t, ACLEnabled(setting("", false), config.SecurityConfig{ACLMode: "disabled"}))
}

func TestSettingGetter(t *testing.T) {
	db := managementTestDB(t)
	get := SettingGetter(db)
	_, ok := get("security.acl.enabled")
	assert.False(t, ok)
	require.NoError(t, db.Create(&models.Setting{Key: "security.acl.enabled", Value: "true"}).Error)
	value, ok := get("security.acl.enabled")
	assert.True(t, ok)
	assert.Equal(t, "true", value)
}

func TestSeedManagementListsOnce_Matrix(t *testing.T) {
	db := managementTestDB(t)
	seedList(t, db, "white", "white", "whitelist", true, false)
	seedList(t, db, "black", "black", "blacklist", true, false)
	seedList(t, db, "local-white", "local", "whitelist", true, true)
	seedList(t, db, "geo-local", "geo local", "geo_blacklist", true, true)
	seedList(t, db, "geo-plain", "geo plain", "geo_whitelist", true, false)
	seedList(t, db, "off", "off", "blacklist", false, false)

	require.NoError(t, SeedManagementListsOnce(db, true))
	got, err := ManagementListUUIDs(db)
	require.NoError(t, err)
	assert.Equal(t, []string{"black", "local-white", "white"}, got,
		"whitelists, blacklists and local-network lists are carried over; geo lists and disabled lists are not")
}

func TestSeedManagementListsOnce_AclOffStoresEmptySet(t *testing.T) {
	db := managementTestDB(t)
	seedList(t, db, "white", "white", "whitelist", true, false)

	require.NoError(t, SeedManagementListsOnce(db, false))
	got, err := ManagementListUUIDs(db)
	require.NoError(t, err)
	assert.Equal(t, []string{}, got)
}

func TestSeedManagementListsOnce_RunsOnce(t *testing.T) {
	db := managementTestDB(t)
	seedList(t, db, "white", "white", "whitelist", true, false)
	require.NoError(t, SeedManagementListsOnce(db, true))

	// A later change by the operator is kept: the seed never runs again once the row exists.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return WriteManagementLists(tx, nil) }))
	require.NoError(t, SeedManagementListsOnce(db, true))
	got, err := ManagementListUUIDs(db)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestSeedManagementListsOnce_FreshInstallStoresEmptySet(t *testing.T) {
	db := managementTestDB(t)
	require.NoError(t, SeedManagementListsOnce(db, true))
	got, err := ManagementListUUIDs(db)
	require.NoError(t, err)
	assert.Equal(t, []string{}, got)
}

func TestSeedManagementListsOnce_ReadErrorLeavesRowAbsent(t *testing.T) {
	db := managementTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	require.Error(t, SeedManagementListsOnce(db, true))
}

func TestEvaluateManagement_EmptySetIsNotRestricted(t *testing.T) {
	svc := NewAccessListService(managementTestDB(t))
	verdict, err := svc.EvaluateManagement(nil, "", nil, nil)
	require.NoError(t, err, "no list chosen: the caller address is not even read")
	assert.True(t, verdict.Allowed)
}

func TestEvaluateManagement_UnusableClientAddress(t *testing.T) {
	db := managementTestDB(t)
	seedList(t, db, "white", "white", "whitelist", true, false)
	svc := NewAccessListService(db)
	for _, addr := range []string{"", "garbage", "0.0.0.0", "::", "fe80::1%eth0"} {
		_, err := svc.EvaluateManagement([]string{"white"}, addr, nil, nil)
		assert.ErrorIs(t, err, ErrUnusableClientAddress, "address %q", addr)
	}
}

func TestEvaluateManagement_DecisionsAndSkips(t *testing.T) {
	db := managementTestDB(t)
	allow := seedList(t, db, "allow-8", "allow-8", "whitelist", true, false)
	require.NoError(t, db.Model(allow).Update("ip_rules", `[{"cidr":"8.8.8.8/32"}]`).Error)
	seedList(t, db, "block-8", "block-8", "blacklist", true, false)
	svc := NewAccessListService(db)

	verdict, err := svc.EvaluateManagement([]string{"allow-8"}, "8.8.8.8", nil, nil)
	require.NoError(t, err)
	assert.True(t, verdict.Allowed, "the whitelisted caller is admitted")

	verdict, err = svc.EvaluateManagement([]string{"allow-8"}, "203.0.113.5", nil, nil)
	require.NoError(t, err)
	assert.False(t, verdict.Allowed)
	require.NotNil(t, verdict.Refused)
	assert.Equal(t, "allow-8", verdict.Refused.Name)
	assert.Equal(t, ReasonIPNotAllowed, verdict.Decision.Reason)

	verdict, err = svc.EvaluateManagement([]string{"block-8", "gone"}, "203.0.113.5", nil, nil)
	require.NoError(t, err)
	assert.True(t, verdict.Allowed, "a missing list is skipped")
	assert.Equal(t, []string{"gone"}, verdict.Skipped)
}

func TestEvaluateManagement_OverrideReplacesListForReview(t *testing.T) {
	db := managementTestDB(t)
	stored := seedList(t, db, "allow", "allow", "whitelist", true, false)
	require.NoError(t, db.Model(stored).Update("ip_rules", `[{"cidr":"198.51.100.0/24"}]`).Error)
	svc := NewAccessListService(db)

	verdict, err := svc.EvaluateManagement([]string{"allow"}, "198.51.100.7", nil, nil)
	require.NoError(t, err)
	assert.True(t, verdict.Allowed, "the stored list admits the caller")

	proposed := *stored
	proposed.IPRules = `[{"cidr":"203.0.113.0/24"}]`
	verdict, err = svc.EvaluateManagement([]string{"allow"}, "198.51.100.7", nil, &proposed)
	require.NoError(t, err)
	assert.False(t, verdict.Allowed, "the proposed list is judged, not the stored one")
}

func TestEvaluateManagement_AllowTypeErrorRefuses(t *testing.T) {
	db := managementTestDB(t)
	seedList(t, db, "bad-allow", "bad-allow", "whitelist", true, false)
	require.NoError(t, db.Model(&models.AccessList{}).Where("uuid = ?", "bad-allow").Update("ip_rules", `[{"cidr":"bogus"}]`).Error)
	svc := NewAccessListService(db)

	verdict, err := svc.EvaluateManagement([]string{"bad-allow"}, "8.8.8.8", nil, nil)
	require.Error(t, err)
	var listErr *ManagementListError
	require.True(t, errors.As(err, &listErr))
	assert.Equal(t, "bad-allow", listErr.List)
	assert.False(t, verdict.Allowed)
	require.NotNil(t, verdict.Refused)
}

func TestEvaluateManagement_BlockTypeErrorIsSkipped(t *testing.T) {
	db := managementTestDB(t)
	seedList(t, db, "bad-block", "bad-block", "blacklist", true, false)
	require.NoError(t, db.Model(&models.AccessList{}).Where("uuid = ?", "bad-block").Update("ip_rules", `[{"cidr":"bogus"}]`).Error)
	svc := NewAccessListService(db)

	verdict, err := svc.EvaluateManagement([]string{"bad-block"}, "8.8.8.8", nil, nil)
	require.NoError(t, err)
	assert.True(t, verdict.Allowed)
	assert.Equal(t, []string{"bad-block"}, verdict.Skipped)
}

func TestEvaluateManagement_AdminExemptionByAddress(t *testing.T) {
	db := managementTestDB(t)
	seedList(t, db, "allow-8", "allow-8", "whitelist", true, false)
	svc := NewAccessListService(db)

	verdict, err := svc.EvaluateManagement([]string{"allow-8"}, "203.0.113.5", []string{"203.0.113.5/32"}, nil)
	require.NoError(t, err)
	assert.True(t, verdict.Allowed)
}

func TestAccessListService_InUseCountsManagementSet(t *testing.T) {
	db := managementTestDB(t)
	acl := seedList(t, db, "managed", "managed", "whitelist", true, false)
	svc := NewAccessListService(db)

	inUse, err := svc.InUse(acl.ID)
	require.NoError(t, err)
	assert.False(t, inUse)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return WriteManagementLists(tx, []string{"managed"}) }))
	inUse, err = svc.InUse(acl.ID)
	require.NoError(t, err)
	assert.True(t, inUse)

	managed, err := svc.ManagementUses(acl.ID)
	require.NoError(t, err)
	assert.True(t, managed)

	err = svc.Delete(acl.ID)
	assert.ErrorIs(t, err, ErrAccessListManagementInUse, "a list that protects Charon's own interface is not deleted")
}

func TestAccessListService_ManagementUsesMissingList(t *testing.T) {
	svc := NewAccessListService(managementTestDB(t))
	managed, err := svc.ManagementUses(999)
	require.NoError(t, err)
	assert.False(t, managed)
}

func TestAccessListService_ProposedUpdateDoesNotSave(t *testing.T) {
	db := managementTestDB(t)
	acl := seedList(t, db, "p", "p", "whitelist", true, false)
	svc := NewAccessListService(db)

	proposed, err := svc.ProposedUpdate(acl.ID, &models.AccessList{Name: "p", Type: "blacklist", Enabled: false, IPRules: `[{"cidr":"10.0.0.0/8"}]`})
	require.NoError(t, err)
	assert.Equal(t, "blacklist", proposed.Type)
	assert.False(t, proposed.Enabled)

	stored, err := svc.GetByID(acl.ID)
	require.NoError(t, err)
	assert.Equal(t, "whitelist", stored.Type, "the stored list is unchanged")

	_, err = svc.ProposedUpdate(9999, &models.AccessList{})
	assert.ErrorIs(t, err, ErrAccessListNotFound)
}

func TestSecurityConstantsAreUsed(t *testing.T) {
	assert.Equal(t, "security.acl.management_lists", security.ManagementListsSettingKey)
}

func TestManagementListsSetting_SortsAndEncodesEmptySet(t *testing.T) {
	setting, err := ManagementListsSetting([]string{"b-list", "a-list"})
	require.NoError(t, err)
	assert.Equal(t, `["a-list","b-list"]`, setting.Value)
	assert.Equal(t, "json", setting.Type)

	empty, err := ManagementListsSetting(nil)
	require.NoError(t, err)
	assert.Equal(t, "[]", empty.Value, "an empty set is stored as an array, never as an absent row")
}

// A stored empty set (written by the emergency reset) is kept: the boot seed runs only while the row is absent.
func TestSeedManagementListsOnce_KeepsStoredEmptySet(t *testing.T) {
	db := managementTestDB(t)
	seedList(t, db, "wl-kept-out", "Whitelist", "whitelist", true, false)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return WriteManagementLists(tx, []string{}) }))

	require.NoError(t, SeedManagementListsOnce(db, true))

	got, err := ManagementListUUIDs(db)
	require.NoError(t, err)
	assert.Equal(t, []string{}, got)
}

func TestKeepManagementCountryListsExcludingLocal(t *testing.T) {
	t.Run("sets the exclusion on management country lists only and names them", func(t *testing.T) {
		db := managementTestDB(t)
		require.NoError(t, db.Create(&models.AccessList{UUID: "geo-a", Name: "Office country", Type: "geo_whitelist", CountryCodes: "DE", Enabled: true}).Error)
		require.NoError(t, db.Create(&models.AccessList{UUID: "geo-b", Name: "Other country", Type: "geo_whitelist", CountryCodes: "US", Enabled: true}).Error)
		require.NoError(t, db.Create(&models.AccessList{UUID: "ip-c", Name: "Office IPs", Type: "whitelist", IPRules: `[{"cidr":"192.0.2.0/24"}]`, Enabled: true}).Error)
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			return WriteManagementLists(tx, []string{"geo-a", "ip-c"})
		}))

		names, err := KeepManagementCountryListsExcludingLocal(db)
		require.NoError(t, err)
		assert.Equal(t, []string{"Office country"}, names)

		var rows []models.AccessList
		require.NoError(t, db.Order("uuid").Find(&rows).Error)
		excluded := map[string]bool{}
		for _, row := range rows {
			excluded[row.UUID] = row.ExcludeLocalNetwork
		}
		assert.True(t, excluded["geo-a"])
		assert.False(t, excluded["geo-b"], "a country list outside the management set keeps the default")
		assert.False(t, excluded["ip-c"], "IP lists are never changed")
	})

	t.Run("no management set means no change and no names", func(t *testing.T) {
		db := managementTestDB(t)
		require.NoError(t, db.Create(&models.AccessList{UUID: "geo-a", Name: "Country", Type: "geo_whitelist", CountryCodes: "DE", Enabled: true}).Error)

		names, err := KeepManagementCountryListsExcludingLocal(db)
		require.NoError(t, err)
		assert.Equal(t, []string{}, names)

		var row models.AccessList
		require.NoError(t, db.Where("uuid = ?", "geo-a").First(&row).Error)
		assert.False(t, row.ExcludeLocalNetwork)
	})

	t.Run("management set with no country list names nothing", func(t *testing.T) {
		db := managementTestDB(t)
		require.NoError(t, db.Create(&models.AccessList{UUID: "ip-c", Name: "Office IPs", Type: "whitelist", IPRules: `[{"cidr":"192.0.2.0/24"}]`, Enabled: true}).Error)
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return WriteManagementLists(tx, []string{"ip-c"}) }))

		names, err := KeepManagementCountryListsExcludingLocal(db)
		require.NoError(t, err)
		assert.Empty(t, names)
	})

	t.Run("read error is wrapped and returned", func(t *testing.T) {
		db, err := gorm.Open(sqlite.Open("file:"+t.TempDir()+"/no-settings.db"), &gorm.Config{})
		require.NoError(t, err)

		_, err = KeepManagementCountryListsExcludingLocal(db)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "keep management country lists excluding local network")
	})

	t.Run("update error is wrapped and returned", func(t *testing.T) {
		db := managementTestDB(t)
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return WriteManagementLists(tx, []string{"geo-a"}) }))
		require.NoError(t, db.Create(&models.AccessList{UUID: "geo-a", Name: "Country", Type: "geo_whitelist", CountryCodes: "DE", Enabled: true}).Error)
		require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:fail_update", func(tx *gorm.DB) {
			_ = tx.AddError(errors.New("update refused"))
		}))

		_, err := KeepManagementCountryListsExcludingLocal(db)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "keep management country lists excluding local network")
	})
}

// A country allow-list chosen for Charon's own interface judges a local network caller by its switch: admitted by
// default, refused when the list excludes local network addresses, and the admin whitelist still exempts the caller.
func TestEvaluateManagement_CountryListLocalNetworkSwitch(t *testing.T) {
	db := managementTestDB(t)
	require.NoError(t, db.Create(&models.AccessList{UUID: "geo-m", Name: "geo-m", Type: "geo_whitelist", CountryCodes: "DE", Enabled: true}).Error)
	svc := NewAccessListService(db)
	svc.lookup = &fakeCountryLookup{available: true, err: ErrCountryNotFound}

	t.Run("default admits the local caller", func(t *testing.T) {
		verdict, err := svc.EvaluateManagement([]string{"geo-m"}, "192.168.1.20", nil, nil)
		require.NoError(t, err)
		assert.True(t, verdict.Allowed)
	})

	t.Run("excluding local network refuses the local caller", func(t *testing.T) {
		excluding := &models.AccessList{UUID: "geo-m", Name: "geo-m", Type: "geo_whitelist", CountryCodes: "DE", ExcludeLocalNetwork: true, Enabled: true}
		verdict, err := svc.EvaluateManagement([]string{"geo-m"}, "192.168.1.20", nil, excluding)
		require.NoError(t, err)
		assert.False(t, verdict.Allowed)
	})

	t.Run("admin whitelist still exempts the local caller when excluding", func(t *testing.T) {
		excluding := &models.AccessList{UUID: "geo-m", Name: "geo-m", Type: "geo_whitelist", CountryCodes: "DE", ExcludeLocalNetwork: true, Enabled: true}
		verdict, err := svc.EvaluateManagement([]string{"geo-m"}, "192.168.1.20", []string{"192.168.1.0/24"}, excluding)
		require.NoError(t, err)
		assert.True(t, verdict.Allowed)
	})
}

// seedLogEntries returns the Info entries that carry the lists field, which only the seed step writes.
func seedLogEntries(hook *logtest.Hook) []*logrus.Entry {
	var entries []*logrus.Entry
	for _, entry := range hook.AllEntries() {
		if _, ok := entry.Data["lists"]; ok && entry.Level == logrus.InfoLevel {
			entries = append(entries, entry)
		}
	}
	return entries
}

// TestSeedManagementListsOnce_LogNamesCarriedOverLists must not run in parallel: logtest.NewLocal hooks the global logger.
func TestSeedManagementListsOnce_LogNamesCarriedOverLists(t *testing.T) {
	const whiteUUID = "7c1e4a52-0b6d-4f0e-9a3c-1d2e3f4a5b6c"
	const blackUUID = "a9d8c7b6-5e4f-4321-8fed-0c1b2a3d4e5f"
	db := managementTestDB(t)
	seedList(t, db, whiteUUID, "Office Whitelist", "whitelist", true, false)
	seedList(t, db, blackUUID, "Scanner Blocklist", "blacklist", true, false)
	hook := logtest.NewLocal(logger.Log().Logger)
	defer hook.Reset()

	require.NoError(t, SeedManagementListsOnce(db, true))

	entries := seedLogEntries(hook)
	require.Len(t, entries, 1, "exactly one start-up line names the carried-over lists")
	assert.Equal(t, logrus.InfoLevel, entries[0].Level)
	assert.Equal(t, []string{"Office Whitelist", "Scanner Blocklist"}, entries[0].Data["lists"],
		"the line names the lists by name, in the order they are stored")
	for _, entry := range hook.AllEntries() {
		assert.NotContains(t, entry.Message, whiteUUID)
		assert.NotContains(t, entry.Message, blackUUID)
		for key, value := range entry.Data {
			assert.NotContains(t, fmt.Sprint(value), whiteUUID, "field %s", key)
			assert.NotContains(t, fmt.Sprint(value), blackUUID, "field %s", key)
		}
	}
}

// TestSeedManagementListsOnce_NoLogWhenNothingCarriedOver must not run in parallel: logtest.NewLocal hooks the global logger.
func TestSeedManagementListsOnce_NoLogWhenNothingCarriedOver(t *testing.T) {
	cases := []struct {
		name  string
		aclOn bool
		setup func(t *testing.T, db *gorm.DB)
	}{
		{name: "fresh install", aclOn: true, setup: func(*testing.T, *gorm.DB) {}},
		{name: "access control off", aclOn: false, setup: func(t *testing.T, db *gorm.DB) {
			seedList(t, db, "off-white", "Office Whitelist", "whitelist", true, false)
		}},
		{name: "only country lists", aclOn: true, setup: func(t *testing.T, db *gorm.DB) {
			seedList(t, db, "geo-white", "Country Allow", "geo_whitelist", true, false)
			seedList(t, db, "geo-local", "Country Local", "geo_whitelist", true, true)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := managementTestDB(t)
			tc.setup(t, db)
			hook := logtest.NewLocal(logger.Log().Logger)
			defer hook.Reset()

			require.NoError(t, SeedManagementListsOnce(db, tc.aclOn))

			assert.Empty(t, seedLogEntries(hook), "no start-up line when nothing was carried over")
		})
	}
}

func TestEvaluateManagement_CountryListsDecidedByTypeOnly(t *testing.T) {
	tests := []struct {
		name        string
		typ         string
		legacyLocal bool
		wantRefused bool
	}{
		{name: "allow type refuses with the legacy flag set", typ: "geo_whitelist", legacyLocal: true, wantRefused: true},
		{name: "allow type refuses with the legacy flag clear", typ: "geo_whitelist", legacyLocal: false, wantRefused: true},
		{name: "block type skipped with the legacy flag set", typ: "geo_blacklist", legacyLocal: true},
		{name: "block type skipped with the legacy flag clear", typ: "geo_blacklist", legacyLocal: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := managementTestDB(t)
			seedList(t, db, "geo", "geo", tt.typ, true, tt.legacyLocal)
			svc := NewAccessListService(db)

			// A malformed admin whitelist entry makes Evaluate fail for any enabled list.
			verdict, err := svc.EvaluateManagement([]string{"geo"}, "8.8.8.8", []string{"not-an-address"}, nil)
			if tt.wantRefused {
				var listErr *ManagementListError
				require.True(t, errors.As(err, &listErr))
				assert.False(t, verdict.Allowed)
				return
			}
			require.NoError(t, err)
			assert.True(t, verdict.Allowed)
			assert.Equal(t, []string{"geo"}, verdict.Skipped)
		})
	}
}
