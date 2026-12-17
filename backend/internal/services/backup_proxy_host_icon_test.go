package services

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
)

// openIconBackupDB opens a SQLite file at path with the given models migrated, and closes it when the test ends.
func openIconBackupDB(t *testing.T, path string, dst ...any) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(dst...))
	return db
}

// TestRehydrateLiveDatabase_ProxyHostIconsSurviveBackupRestore: a backup holding one icon per source restores every
// icon row with its original id, UUID and stored values.
func TestRehydrateLiveDatabase_ProxyHostIconsSurviveBackupRestore(t *testing.T) {
	livePath := filepath.Join(t.TempDir(), "charon.db")
	live := openIconBackupDB(t, livePath, &models.ProxyHost{}, &models.Location{}, &models.ProxyHostIcon{})

	backupPath := filepath.Join(t.TempDir(), "with-icons.db")
	archive := openIconBackupDB(t, backupPath, &models.ProxyHost{}, &models.Location{}, &models.ProxyHostIcon{})

	png := testPNGBytes()
	icons := []models.ProxyHostIcon{
		{UUID: uuid.NewString(), Source: models.IconSourceSelfhst, Data: png, SHA256: testSHA256Hex(png), SourceRef: "jellyfin"},
		{UUID: uuid.NewString(), Source: models.IconSourceUpload, Data: png, SHA256: testSHA256Hex(png)},
		{UUID: uuid.NewString(), Source: models.IconSourceLucide, LucideName: "gift", FgColor: "#ffffff", BgColor: "#7c3aed"},
		{UUID: uuid.NewString(), Source: models.IconSourceEmoji, Emoji: "🎁"},
	}
	for i, icon := range icons {
		host := models.ProxyHost{UUID: uuid.NewString(), DomainNames: fmt.Sprintf("backup%d.example.com", i), ForwardHost: "10.0.0.3", ForwardPort: 8080}
		require.NoError(t, archive.Create(&host).Error)
		icon.ProxyHostID = host.ID
		require.NoError(t, archive.Create(&icon).Error)
	}
	var want []models.ProxyHostIcon
	require.NoError(t, archive.Order("id").Find(&want).Error)
	require.Len(t, want, 4)

	svc := NewBackupService(&config.Config{DatabasePath: livePath}, nil, nil)
	t.Cleanup(svc.Stop)

	require.NoError(t, svc.rehydrateLiveDatabase(live, backupPath))

	var got []models.ProxyHostIcon
	require.NoError(t, live.Order("id").Find(&got).Error)
	require.Len(t, got, len(want))
	for i := range want {
		assert.Equal(t, want[i].ID, got[i].ID)
		assert.Equal(t, want[i].UUID, got[i].UUID)
		assert.Equal(t, want[i].ProxyHostID, got[i].ProxyHostID)
		assert.Equal(t, want[i].Source, got[i].Source)
		assert.Equal(t, want[i].Data, got[i].Data)
		assert.Equal(t, want[i].SHA256, got[i].SHA256)
		assert.Equal(t, want[i].SourceRef, got[i].SourceRef)
		assert.Equal(t, want[i].LucideName, got[i].LucideName)
		assert.Equal(t, want[i].FgColor, got[i].FgColor)
		assert.Equal(t, want[i].BgColor, got[i].BgColor)
		assert.Equal(t, want[i].Emoji, got[i].Emoji)
	}
}

// TestRehydrateLiveDatabase_PreFeatureBackupLeavesNoIcons: a backup taken before proxy_host_icons existed restores
// without error, and the live icons are cleared because the archive holds none.
func TestRehydrateLiveDatabase_PreFeatureBackupLeavesNoIcons(t *testing.T) {
	livePath := filepath.Join(t.TempDir(), "charon.db")
	live := openIconBackupDB(t, livePath, &models.ProxyHost{}, &models.Location{}, &models.ProxyHostIcon{})
	liveHost := models.ProxyHost{UUID: uuid.NewString(), DomainNames: "live.example.com", ForwardHost: "10.0.0.4", ForwardPort: 8080}
	require.NoError(t, live.Create(&liveHost).Error)
	require.NoError(t, live.Create(&models.ProxyHostIcon{UUID: uuid.NewString(), ProxyHostID: liveHost.ID, Source: models.IconSourceEmoji, Emoji: "🎁"}).Error)

	// The archive has the host table only: the shape of a backup from before this feature.
	backupPath := filepath.Join(t.TempDir(), "pre-feature.db")
	archive := openIconBackupDB(t, backupPath, &models.ProxyHost{}, &models.Location{})
	require.NoError(t, archive.Create(&models.ProxyHost{UUID: uuid.NewString(), DomainNames: "old.example.com", ForwardHost: "10.0.0.5", ForwardPort: 8080}).Error)

	svc := NewBackupService(&config.Config{DatabasePath: livePath}, nil, nil)
	t.Cleanup(svc.Stop)

	require.NoError(t, svc.rehydrateLiveDatabase(live, backupPath))

	var icons int64
	require.NoError(t, live.Model(&models.ProxyHostIcon{}).Count(&icons).Error)
	assert.Zero(t, icons, "a restore from a backup without icons leaves zero icons")

	var domains []string
	require.NoError(t, live.Model(&models.ProxyHost{}).Pluck("domain_names", &domains).Error)
	assert.Equal(t, []string{"old.example.com"}, domains, "the hosts come from the archive")
}
