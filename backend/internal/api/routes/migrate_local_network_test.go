package routes

import (
	"testing"

	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/security"
)

// excludedLocalNetworkByUUID reads the stored exclusion flag of every access list, keyed by UUID.
func excludedLocalNetworkByUUID(t *testing.T, db *gorm.DB) map[string]bool {
	t.Helper()
	type row struct {
		UUID                string
		ExcludeLocalNetwork bool `gorm:"column:exclude_local_network"`
	}
	var rows []row
	require.NoError(t, db.Table("access_lists").Select("uuid", "exclude_local_network").Scan(&rows).Error)
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		out[r.UUID] = r.ExcludeLocalNetwork
	}
	return out
}

// TestMigrateSchema_UpgradeKeepsManagementCountryListsExcludingLocalNetwork pins the one-time upgrade step on a
// previous-release database: the column is added, management country lists are switched to refuse local network
// addresses, other lists keep the default, and a later start changes nothing.
func TestMigrateSchema_UpgradeKeepsManagementCountryListsExcludingLocalNetwork(t *testing.T) {
	db := openConnectedPreviousRelease(t, previousReleaseSchemaFixture)
	require.NoError(t, db.Exec(`INSERT INTO access_lists (uuid, name, type, country_codes, ip_rules, enabled) VALUES
		('geo-a', 'Office country', 'geo_whitelist', 'DE', '', 1),
		('geo-b', 'Other country', 'geo_whitelist', 'US', '', 1),
		('ip-c', 'Office IPs', 'whitelist', '', '[{"cidr":"192.0.2.0/24"}]', 1)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO settings (key, value, category, type) VALUES (?, ?, 'security', 'json')`,
		security.ManagementListsSettingKey, `["geo-a","ip-c"]`).Error)

	hook := logtest.NewLocal(logger.Log().Logger)
	defer hook.Reset()

	require.NoError(t, MigrateSchema(db))
	assert.Equal(t, map[string]bool{"geo-a": true, "geo-b": false, "ip-c": false}, excludedLocalNetworkByUUID(t, db))

	entries := upgradeStepEntries(hook)
	require.Len(t, entries, 1, "one passive line names the lists it changed")
	assert.Equal(t, []string{"Office country"}, entries[0].Data["lists"])

	// Run-once marker: with the column present, a later start does not run the step again.
	require.NoError(t, db.Exec(`UPDATE access_lists SET exclude_local_network = ? WHERE uuid = ?`, false, "geo-a").Error)
	hook.Reset()
	require.NoError(t, MigrateSchema(db))
	assert.False(t, excludedLocalNetworkByUUID(t, db)["geo-a"], "a second start does not change the stored switch")
	assert.Empty(t, upgradeStepEntries(hook), "a second start logs nothing for the upgrade step")
}

// upgradeStepLogMessage is the passive Info line the one-time upgrade step writes when it changed lists.
const upgradeStepLogMessage = "Country allow-lists protecting Charon's own interface refuse local network visitors; turn on Allow local network visitors to change this"

// upgradeStepEntries returns only the upgrade step's own log entries. The hook sees the process-wide logger, which
// background services started by other tests in this package (via Register) may write to at any time, so asserting on
// every captured entry would be timing-dependent.
func upgradeStepEntries(hook *logtest.Hook) []*logrus.Entry {
	var out []*logrus.Entry
	for _, entry := range hook.AllEntries() {
		if entry.Message == upgradeStepLogMessage {
			out = append(out, entry)
		}
	}
	return out
}

// TestMigrateSchema_FreshDatabaseNeedsNoLocalNetworkBackfill pins that a fresh install, which has no access list table
// before migration, runs no backfill and stores the default for every list.
func TestMigrateSchema_FreshDatabaseNeedsNoLocalNetworkBackfill(t *testing.T) {
	db := openFileDatabase(t)
	hook := logtest.NewLocal(logger.Log().Logger)
	defer hook.Reset()

	require.NoError(t, MigrateSchema(db))
	assert.True(t, db.Migrator().HasColumn("access_lists", "exclude_local_network"))
	assert.Empty(t, upgradeStepEntries(hook))
}
