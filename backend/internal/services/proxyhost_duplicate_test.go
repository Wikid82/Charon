package services

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/styxworks/charon/backend/internal/testutil"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/domainname"
	"github.com/styxworks/charon/backend/internal/models"
)

// dupTestDB opens a private in-memory database with every table a proxy host copy reads or writes.
func dupTestDB(t *testing.T, opts ...testutil.DBOption) *gorm.DB {
	t.Helper()
	db := testutil.OpenMemoryDB(t, opts...)
	require.NoError(t, db.AutoMigrate(
		&models.ProxyHost{}, &models.Location{}, &models.ProxyHostIcon{}, &models.RedirectionHost{},
		&models.ProxyGroup{}, &models.User{}, &models.Setting{}, &models.UptimeMonitor{}, &models.UptimeHeartbeat{},
	))
	return db
}

// seedDupSource stores a source host through the normal create path, so every write rule has already run on it.
func seedDupSource(t *testing.T, db *gorm.DB, mutate func(*models.ProxyHost)) models.ProxyHost {
	t.Helper()
	host := models.ProxyHost{
		UUID:          uuid.NewString(),
		Name:          "Plex",
		DomainNames:   "plex.example.com",
		ForwardScheme: "http",
		ForwardHost:   "127.0.0.1",
		ForwardPort:   32400,
		Enabled:       true,
		Application:   "plex",
	}
	if mutate != nil {
		mutate(&host)
	}
	require.NoError(t, NewProxyHostService(db).Create(&host))
	return host
}

// seedRival stores a row that claims a route (domains and prefix) without running the write checks.
func seedRival(t *testing.T, db *gorm.DB, domains, prefix string) models.ProxyHost {
	t.Helper()
	host := models.ProxyHost{
		UUID: uuid.NewString(), Name: "rival", DomainNames: domains, PathPrefix: prefix,
		ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 8080, Enabled: true,
	}
	require.NoError(t, db.Create(&host).Error)
	return host
}

// dupRowCounts counts the rows of the four tables a copy writes to.
func dupRowCounts(t *testing.T, db *gorm.DB) map[string]int64 {
	t.Helper()
	counts := map[string]int64{}
	for name, model := range map[string]any{
		"proxy_hosts":          &models.ProxyHost{},
		"locations":            &models.Location{},
		"proxy_host_icons":     &models.ProxyHostIcon{},
		"user_permitted_hosts": &models.UserPermittedHost{},
	} {
		var n int64
		require.NoError(t, db.Model(model).Count(&n).Error)
		counts[name] = n
	}
	return counts
}

// dupLongDomain returns a valid entry of exactly length characters. Its labels stay within the 63-character limit.
func dupLongDomain(length int) string {
	prefix := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "."
	return prefix + strings.Repeat("d", length-len(prefix)-len(".com")) + ".com"
}

func TestDuplicateLabel_AttemptsNumberTheCopyLabel(t *testing.T) {
	assert.Equal(t, "copy", duplicateLabel(1))
	assert.Equal(t, "copy-2", duplicateLabel(2))
	assert.Equal(t, "copy-50", duplicateLabel(maxDuplicateAttempts))
}

func TestDuplicateName_DefaultsAndOverrides(t *testing.T) {
	blank := "  "
	renamed := "  Renamed  "
	empty := ""
	tests := []struct {
		name       string
		sourceName string
		override   *string
		want       string
	}{
		{name: "no override", sourceName: "Plex", override: nil, want: "Plex (copy)"},
		{name: "empty source and no override", sourceName: "", override: nil, want: ""},
		{name: "blank override keeps the default", sourceName: "Plex", override: &blank, want: "Plex (copy)"},
		{name: "override is trimmed", sourceName: "Plex", override: &renamed, want: "Renamed"},
		{name: "empty override on empty source", sourceName: "", override: &empty, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, duplicateName(tt.sourceName, tt.override))
		})
	}
}

func TestPlaceholderDomains_LabelsEveryEntryKind(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		attempt int
		want    string
	}{
		{name: "hostname attempt 1", in: "app.example.com", attempt: 1, want: "copy.app.example.com"},
		{name: "hostname attempt 3", in: "app.example.com", attempt: 3, want: "copy-3.app.example.com"},
		{name: "apex", in: "example.com", attempt: 1, want: "copy.example.com"},
		{name: "single label", in: "nas", attempt: 1, want: "copy.nas"},
		{name: "wildcard", in: "*.example.com", attempt: 1, want: "*.copy.example.com"},
		{name: "wildcard attempt 3", in: "*.example.com", attempt: 3, want: "*.copy-3.example.com"},
		{name: "ipv4 uses the reserved tld", in: "10.0.0.5", attempt: 1, want: "copy.invalid"},
		{name: "ipv4 attempt 3", in: "10.0.0.5", attempt: 3, want: "copy-3.invalid"},
		{name: "ipv6 uses the reserved tld", in: "::1", attempt: 1, want: "copy.invalid"},
		{name: "mixed ip and name", in: "10.0.0.5,app.example.com", attempt: 1, want: "copy.invalid,copy.app.example.com"},
		{name: "several names", in: "a.example.com,b.example.com", attempt: 1, want: "copy.a.example.com,copy.b.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := placeholderDomains(tt.in, tt.attempt)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			for _, entry := range strings.Split(got, ",") {
				assert.NoError(t, domainname.Validate(entry), "placeholder %q must be a valid domain name", entry)
			}
		})
	}
}

func TestPlaceholderDomains_TooLongEntryIsRefused(t *testing.T) {
	entry := dupLongDomain(250)
	require.NoError(t, validateDuplicateSource(entry), "the source entry itself is valid")

	_, err := placeholderDomains(entry, 1)
	assert.ErrorIs(t, err, errPlaceholderTooLong)
}

func TestValidateDuplicateSource_ClassifiesInvalidSourceEntries(t *testing.T) {
	tests := []struct {
		name    string
		domains string
		invalid bool
	}{
		{name: "valid list", domains: "a.example.com,b.example.com"},
		{name: "wildcard", domains: "*.example.com"},
		{name: "over 253 characters", domains: dupLongDomain(254), invalid: true},
		{name: "unicode label", domains: "bücher.example.com", invalid: true},
		{name: "embedded slash", domains: "a.example.com/x", invalid: true},
		{name: "bracketed ipv6", domains: "[::1]", invalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateDuplicateSource(tt.domains)
			if tt.invalid {
				assert.ErrorIs(t, err, ErrDuplicateSourceDomainInvalid)
				assert.NotContains(t, err.Error(), tt.domains, "the error must not echo the stored domain")
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestDuplicateAsSnapshot_CopiesEverythingAndLeavesSourceUntouched(t *testing.T) {
	kinds := []models.IconSource{models.IconSourceSelfhst, models.IconSourceUpload, models.IconSourceLucide, models.IconSourceEmoji}
	for _, kind := range kinds {
		t.Run(string(kind), func(t *testing.T) {
			db := dupTestDB(t)
			src := seedDupSource(t, db, func(h *models.ProxyHost) {
				h.AdvancedConfigBackup = `{"handler":"headers"}`
				h.ProxyGroup = nil
				h.Locations = []models.Location{
					{UUID: uuid.NewString(), Path: "/api", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 9001},
					{UUID: uuid.NewString(), Path: "/admin", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 9002},
				}
			})
			icon := dupIconFor(src.ID, kind)
			require.NoError(t, db.Create(&icon).Error)
			users := dupSeedUsers(t, db, 2)
			for _, u := range users {
				require.NoError(t, db.Create(&models.UserPermittedHost{UserID: u.ID, ProxyHostID: src.ID}).Error)
			}
			before := dupReadAll(t, db, src.ID)

			snap, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
			require.NoError(t, err)

			dup := snap.Host
			assert.NotZero(t, dup.ID)
			assert.NotEqual(t, src.ID, dup.ID)
			var stored models.ProxyHost
			require.NoError(t, db.First(&stored, dup.ID).Error)
			assert.NotEqual(t, src.UUID, stored.UUID)
			assert.NotEmpty(t, stored.UUID)
			assert.False(t, stored.Enabled)
			assert.Equal(t, "copy.plex.example.com", stored.DomainNames)
			assert.Empty(t, stored.AdvancedConfigBackup)
			assert.Equal(t, src.Application, stored.Application)
			assert.Equal(t, src.ForwardPort, stored.ForwardPort)

			require.Len(t, snap.Locations, 2)
			for i, loc := range snap.Locations {
				assert.Equal(t, dup.ID, loc.ProxyHostID)
				assert.NotEqual(t, src.Locations[i].UUID, loc.UUID)
				assert.Equal(t, src.Locations[i].Path, loc.Path)
			}

			var copiedIcon models.ProxyHostIcon
			require.NoError(t, db.Where("proxy_host_id = ?", dup.ID).First(&copiedIcon).Error)
			assert.NotEqual(t, icon.UUID, copiedIcon.UUID)
			assert.Equal(t, icon.Source, copiedIcon.Source)
			assert.Equal(t, icon.Emoji, copiedIcon.Emoji)
			assert.Equal(t, icon.LucideName, copiedIcon.LucideName)
			assert.Equal(t, icon.SHA256, copiedIcon.SHA256)
			assert.Equal(t, icon.Data, copiedIcon.Data)

			var copiedPerms []models.UserPermittedHost
			require.NoError(t, db.Where("proxy_host_id = ?", dup.ID).Find(&copiedPerms).Error)
			assert.ElementsMatch(t, []uint{users[0].ID, users[1].ID}, dupUserIDs(copiedPerms))

			var zeroRows int64
			require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", 0).Count(&zeroRows).Error)
			assert.Zero(t, zeroRows, "no row with id 0 may be written")

			assert.Equal(t, before, dupReadAll(t, db, src.ID), "the source, its locations, icon and permissions must not change")
		})
	}
}

func TestDuplicateAsSnapshot_KeepsDefaultedFalseAndNilValues(t *testing.T) {
	boolNil := (*bool)(nil)
	tests := []struct {
		name string
		std  *bool
	}{
		{name: "nil standard headers", std: boolNil},
		{name: "false standard headers", std: new(bool)},
		{name: "true standard headers", std: func() *bool { v := true; return &v }()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := dupTestDB(t)
			src := models.ProxyHost{
				UUID: uuid.NewString(), Name: "Zero", DomainNames: "zero.example.com", ForwardScheme: "https",
				ForwardHost: "127.0.0.1", ForwardPort: 8443, Enabled: false, HTTP2Support: false, BlockExploits: false,
				SecurityHeadersEnabled: false, Application: "none", EnableStandardHeaders: tt.std,
				Locations: []models.Location{{UUID: uuid.NewString(), Path: "/api", ForwardScheme: "https", ForwardHost: "127.0.0.1", ForwardPort: 9443}},
			}
			cols := []string{"enabled", "http2_support", "block_exploits", "security_headers_enabled", "enable_standard_headers"}
			require.NoError(t, CreateKeepingSent(db, &src, cols))

			snap, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
			require.NoError(t, err)

			// Read the stored columns directly, so a NULL and a false are told apart.
			var enabled, http2, blockExploits, securityHeaders, standardHeaders sql.NullBool
			require.NoError(t, db.Raw(
				"SELECT enabled, http2_support, block_exploits, security_headers_enabled, enable_standard_headers FROM proxy_hosts WHERE id = ?",
				snap.Host.ID,
			).Row().Scan(&enabled, &http2, &blockExploits, &securityHeaders, &standardHeaders))
			assert.True(t, enabled.Valid)
			assert.False(t, enabled.Bool, "the copy is stored turned off")
			assert.False(t, http2.Bool)
			assert.False(t, blockExploits.Bool)
			assert.False(t, securityHeaders.Bool)
			if tt.std == nil {
				assert.False(t, standardHeaders.Valid, "a nil value is stored as SQL NULL")
			} else {
				assert.True(t, standardHeaders.Valid)
				assert.Equal(t, *tt.std, standardHeaders.Bool)
			}

			var loc models.Location
			require.NoError(t, db.Where("proxy_host_id = ?", snap.Host.ID).First(&loc).Error)
			assert.Equal(t, "https", loc.ForwardScheme)
			assert.NotZero(t, snap.Host.ID)
		})
	}
}

func TestDuplicateAsSnapshot_CollisionWalk(t *testing.T) {
	t.Run("an existing copy label on the same prefix moves to copy-2", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, nil)
		seedRival(t, db, "copy.plex.example.com", "")
		snap, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		require.NoError(t, err)
		assert.Equal(t, "copy-2.plex.example.com", snap.Host.DomainNames)
	})

	t.Run("a copy label on another prefix does not collide", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, nil)
		seedRival(t, db, "copy.plex.example.com", "/other")
		snap, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		require.NoError(t, err)
		assert.Equal(t, "copy.plex.example.com", snap.Host.DomainNames)
	})

	t.Run("a redirection host on the copy label moves to copy-2", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, nil)
		require.NoError(t, db.Create(&models.RedirectionHost{
			UUID: uuid.NewString(), DomainNames: "copy.plex.example.com", TargetURL: "https://other.example.com",
		}).Error)
		snap, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		require.NoError(t, err)
		assert.Equal(t, "copy-2.plex.example.com", snap.Host.DomainNames)
	})

	t.Run("a location path conflict on the copy label moves to copy-2", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, func(h *models.ProxyHost) {
			h.Locations = []models.Location{{UUID: uuid.NewString(), Path: "/api", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 9001}}
		})
		rival := seedRival(t, db, "copy.plex.example.com", "")
		require.NoError(t, db.Create(&models.Location{UUID: uuid.NewString(), ProxyHostID: rival.ID, Path: "/api", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 9002}).Error)
		snap, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		require.NoError(t, err)
		assert.Equal(t, "copy-2.plex.example.com", snap.Host.DomainNames)
	})

	t.Run("fifty taken labels answer name unavailable and write nothing", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, func(h *models.ProxyHost) {
			h.Locations = []models.Location{{UUID: uuid.NewString(), Path: "/api", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 9001}}
		})
		require.NoError(t, db.Create(&models.ProxyHostIcon{UUID: uuid.NewString(), ProxyHostID: src.ID, Source: models.IconSourceEmoji, Emoji: "🙂"}).Error)
		users := dupSeedUsers(t, db, 1)
		require.NoError(t, db.Create(&models.UserPermittedHost{UserID: users[0].ID, ProxyHostID: src.ID}).Error)
		for attempt := 1; attempt <= maxDuplicateAttempts; attempt++ {
			seedRival(t, db, duplicateLabel(attempt)+".plex.example.com", "")
		}
		before := dupRowCounts(t, db)

		_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		assert.ErrorIs(t, err, ErrDuplicateNameUnavailable)
		assert.Equal(t, before, dupRowCounts(t, db))
	})

	t.Run("a copy label too long for the source is a source error", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, func(h *models.ProxyHost) { h.DomainNames = dupLongDomain(251) })
		_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		assert.ErrorIs(t, err, ErrDuplicateSourceDomainInvalid)
	})

	t.Run("copy taken and copy-2 too long is name unavailable", func(t *testing.T) {
		db := dupTestDB(t)
		entry := dupLongDomain(248)
		src := seedDupSource(t, db, func(h *models.ProxyHost) { h.DomainNames = entry })
		seedRival(t, db, "copy."+entry, "")
		_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		assert.ErrorIs(t, err, ErrDuplicateNameUnavailable)
	})

	t.Run("a legacy invalid source domain is a source error", func(t *testing.T) {
		db := dupTestDB(t)
		src := models.ProxyHost{
			UUID: uuid.NewString(), Name: "legacy", DomainNames: "bad/domain.example.com", ForwardScheme: "http",
			ForwardHost: "127.0.0.1", ForwardPort: 80, Enabled: true,
		}
		require.NoError(t, db.Create(&src).Error)
		_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		assert.ErrorIs(t, err, ErrDuplicateSourceDomainInvalid)
	})

	t.Run("a freed copy label is reused", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, nil)
		svc := NewProxyHostService(db)
		first, err := svc.DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		require.NoError(t, err)
		require.NoError(t, svc.Delete(first.Host.ID))
		second, err := svc.DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		require.NoError(t, err)
		assert.Equal(t, "copy.plex.example.com", second.Host.DomainNames)
	})

	t.Run("ip-only sources share one pool of labels", func(t *testing.T) {
		db := dupTestDB(t)
		first := seedDupSource(t, db, func(h *models.ProxyHost) { h.DomainNames = "10.0.0.5" })
		second := seedDupSource(t, db, func(h *models.ProxyHost) { h.DomainNames = "10.0.0.6" })
		svc := NewProxyHostService(db)
		a, err := svc.DuplicateAsSnapshot(first.UUID, true, DuplicateOptions{})
		require.NoError(t, err)
		b, err := svc.DuplicateAsSnapshot(second.UUID, true, DuplicateOptions{})
		require.NoError(t, err)
		assert.Equal(t, "copy.invalid", a.Host.DomainNames)
		assert.Equal(t, "copy-2.invalid", b.Host.DomainNames)
	})
}

func TestDuplicateAsSnapshot_RefusalsPassThroughAndWriteNothing(t *testing.T) {
	t.Run("unknown source answers record not found", func(t *testing.T) {
		db := dupTestDB(t)
		_, err := NewProxyHostService(db).DuplicateAsSnapshot(uuid.NewString(), true, DuplicateOptions{})
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	})

	t.Run("non-admin with advanced config is refused", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, nil)
		require.NoError(t, db.Model(&src).Update("advanced_config", `{"handler":"headers"}`).Error)
		before := dupRowCounts(t, db)
		_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, false, DuplicateOptions{})
		assert.ErrorIs(t, err, ErrAdminOnlyHostField)
		assert.Equal(t, before, dupRowCounts(t, db))
	})

	t.Run("non-admin with only an advanced config backup is allowed", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, nil)
		require.NoError(t, db.Model(&src).Update("advanced_config_backup", `{"handler":"headers"}`).Error)
		snap, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, false, DuplicateOptions{})
		require.NoError(t, err)
		assert.Empty(t, snap.Host.AdvancedConfigBackup)
	})

	t.Run("forward-auth source with the gateway not ready is refused", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, nil)
		require.NoError(t, db.Model(&src).Update("forward_auth_enabled", true).Error)
		_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		var refused *ForwardAuthRefusedError
		assert.True(t, errors.As(err, &refused), "got %v", err)
	})

	t.Run("over-size advanced config is refused", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, nil)
		big := `{"pad":"` + strings.Repeat("x", MaxAdvancedConfigBytes) + `"}`
		require.NoError(t, db.Model(&src).Update("advanced_config", big).Error)
		before := dupRowCounts(t, db)
		_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		assert.ErrorIs(t, err, ErrAdvancedConfigTooLarge)
		assert.Equal(t, before, dupRowCounts(t, db))
	})
}

func TestDuplicateAsSnapshot_SourceChangedBeforeLockIsRefused(t *testing.T) {
	db := dupTestDB(t)
	src := seedDupSource(t, db, nil)
	duplicatePreflightHook = func() {
		require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", src.ID).Update("forward_host", "10.0.0.9").Error)
	}
	t.Cleanup(func() { duplicatePreflightHook = nil })

	_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
	assert.ErrorIs(t, err, ErrDuplicateSourceChanged)
}

// dupSeedUsers creates count pass-through users in allow_all mode.
func dupSeedUsers(t *testing.T, db *gorm.DB, count int) []models.User {
	t.Helper()
	users := make([]models.User, count)
	for i := range users {
		users[i] = models.User{UUID: uuid.NewString(), Email: fmt.Sprintf("user-%s@example.com", uuid.NewString()), Role: models.RoleUser, PermissionMode: models.PermissionModeAllowAll}
		require.NoError(t, db.Create(&users[i]).Error)
	}
	return users
}

// dupIconFor returns an icon row of the given kind for hostID, filled the way the icon service stores it.
func dupIconFor(hostID uint, kind models.IconSource) models.ProxyHostIcon {
	icon := models.ProxyHostIcon{UUID: uuid.NewString(), ProxyHostID: hostID, Source: kind}
	switch kind {
	case models.IconSourceEmoji:
		icon.Emoji = "🙂"
	case models.IconSourceLucide:
		icon.LucideName = "server"
		icon.FgColor = "#ffffff"
		icon.BgColor = "#000000"
	case models.IconSourceSelfhst:
		icon.Data = []byte{0x89, 'P', 'N', 'G'}
		icon.SHA256 = "abc123"
		icon.SourceRef = "plex"
	default:
		icon.Data = []byte{0x89, 'P', 'N', 'G', 1}
		icon.SHA256 = "def456"
	}
	return icon
}

// dupReadAll reads the stored state of a host, its locations, icon and permission rows, for equality checks.
func dupReadAll(t *testing.T, db *gorm.DB, hostID uint) []any {
	t.Helper()
	var host models.ProxyHost
	require.NoError(t, db.First(&host, hostID).Error)
	var locations []models.Location
	require.NoError(t, db.Where("proxy_host_id = ?", hostID).Order("id").Find(&locations).Error)
	icon, err := readHostIcon(db, hostID)
	require.NoError(t, err)
	var perms []models.UserPermittedHost
	require.NoError(t, db.Where("proxy_host_id = ?", hostID).Order("user_id").Find(&perms).Error)
	return []any{host, locations, icon, perms}
}

func dupUserIDs(rows []models.UserPermittedHost) []uint {
	ids := make([]uint, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.UserID)
	}
	return ids
}

func TestCopyHostPermissions_IsNoOpWithoutRowsAndUsesTheModel(t *testing.T) {
	db := dupTestDB(t)
	src := seedDupSource(t, db, nil)
	dup := seedDupSource(t, db, func(h *models.ProxyHost) { h.DomainNames = "other.example.com" })

	var tables []string
	require.NoError(t, db.Callback().Create().After("gorm:create").Register("test:record_create", func(tx *gorm.DB) {
		tables = append(tables, tx.Statement.Table)
	}))
	require.NoError(t, db.Callback().Delete().After("gorm:delete").Register("test:record_delete", func(tx *gorm.DB) {
		tables = append(tables, tx.Statement.Table)
	}))

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return copyHostPermissions(tx, src.ID, dup.ID)
	}))
	assert.Empty(t, tables, "a source without rows must not reach tx.Create")

	users := dupSeedUsers(t, db, 1)
	require.NoError(t, db.Create(&models.UserPermittedHost{UserID: users[0].ID, ProxyHostID: src.ID}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return copyHostPermissions(tx, src.ID, dup.ID)
	}))
	assert.Contains(t, tables, "user_permitted_hosts")

	tables = nil
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return deleteHostPermissions(tx, dup.ID)
	}))
	assert.Contains(t, tables, "user_permitted_hosts")
}

func TestDuplicateAsSnapshot_PermissionsMatchTheSourceInBothModes(t *testing.T) {
	db := dupTestDB(t)
	src := seedDupSource(t, db, nil)
	allowBlocked := dupSeedUsers(t, db, 1)[0]
	allowOpen := dupSeedUsers(t, db, 1)[0]
	denyGranted := dupSeedUsers(t, db, 1)[0]
	denyDenied := dupSeedUsers(t, db, 1)[0]
	require.NoError(t, db.Model(&denyGranted).Update("permission_mode", models.PermissionModeDenyAll).Error)
	require.NoError(t, db.Model(&denyDenied).Update("permission_mode", models.PermissionModeDenyAll).Error)
	admin := models.User{UUID: uuid.NewString(), Email: "admin-" + uuid.NewString() + "@example.com", Role: models.RoleAdmin, PermissionMode: models.PermissionModeDenyAll}
	require.NoError(t, db.Create(&admin).Error)
	require.NoError(t, db.Create(&models.UserPermittedHost{UserID: allowBlocked.ID, ProxyHostID: src.ID}).Error)
	require.NoError(t, db.Create(&models.UserPermittedHost{UserID: denyGranted.ID, ProxyHostID: src.ID}).Error)

	snap, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		id   uint
		want bool
	}{
		{name: "allow_all blocked", id: allowBlocked.ID, want: false},
		{name: "allow_all open", id: allowOpen.ID, want: true},
		{name: "deny_all granted", id: denyGranted.ID, want: true},
		{name: "deny_all not granted", id: denyDenied.ID, want: false},
		{name: "admin", id: admin.ID, want: true},
	} {
		var u models.User
		require.NoError(t, db.Preload("PermittedHosts").First(&u, tc.id).Error)
		assert.Equal(t, tc.want, u.CanAccessHost(src.ID), "%s on the source", tc.name)
		assert.Equal(t, tc.want, u.CanAccessHost(snap.Host.ID), "%s on the copy", tc.name)
	}

	var srcPerms int64
	require.NoError(t, db.Model(&models.UserPermittedHost{}).Where("proxy_host_id = ?", src.ID).Count(&srcPerms).Error)
	assert.EqualValues(t, 2, srcPerms, "the source keeps its rows")
}

func TestDuplicateAsSnapshot_SourceStaysEditableAndSurvivesItsOwnDelete(t *testing.T) {
	// Foreign keys stay off: DeleteSnapshot does not clear the permitted-user rows of the source (#2320, related #2236),
	// and enforcement rejects that delete on the foreign key. Those rows are part of the state this test asserts on,
	// so they are kept as seeded.
	db := dupTestDB(t, testutil.WithoutForeignKeys())
	src := seedDupSource(t, db, func(h *models.ProxyHost) {
		h.Locations = []models.Location{{UUID: uuid.NewString(), Path: "/api", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 9001}}
	})
	require.NoError(t, db.Create(&models.ProxyHostIcon{UUID: uuid.NewString(), ProxyHostID: src.ID, Source: models.IconSourceEmoji, Emoji: "🙂"}).Error)
	users := dupSeedUsers(t, db, 1)
	require.NoError(t, db.Create(&models.UserPermittedHost{UserID: users[0].ID, ProxyHostID: src.ID}).Error)
	svc := NewProxyHostService(db)

	snap, err := svc.DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
	require.NoError(t, err)
	copyBefore := dupReadAll(t, db, snap.Host.ID)

	var edited models.ProxyHost
	require.NoError(t, db.Preload("Locations").First(&edited, src.ID).Error)
	// An empty set removes the source's own location; the copy's location rows are different rows and must not follow.
	edited.Locations = []models.Location{}
	edited.DomainNames = "moved.example.com"
	edited.PathPrefix = "/web"
	require.NoError(t, svc.UpdateAs(&edited, true))
	var sourceLocations int64
	require.NoError(t, db.Model(&models.Location{}).Where("proxy_host_id = ?", src.ID).Count(&sourceLocations).Error)
	assert.Zero(t, sourceLocations, "an empty location set removes the source's locations")

	edited.DomainNames = "plex.example.com"
	edited.PathPrefix = ""
	require.NoError(t, svc.UpdateAs(&edited, true))

	assert.Equal(t, copyBefore, dupReadAll(t, db, snap.Host.ID), "editing the source leaves the copy alone")

	_, err = svc.DeleteSnapshot(src.ID)
	require.NoError(t, err)
	assert.Equal(t, copyBefore, dupReadAll(t, db, snap.Host.ID), "deleting the source leaves the copy, its rows and permissions intact")
}

func TestDuplicateAsSnapshot_ConcurrentCopiesTakeDistinctLabels(t *testing.T) {
	db, err := database.Connect(filepath.Join(t.TempDir(), "dup.db"))
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.ProxyHost{}, &models.Location{}, &models.ProxyHostIcon{}, &models.RedirectionHost{}, &models.User{}, &models.Setting{}))
	src := seedDupSource(t, db, nil)
	svc := NewProxyHostService(db)

	const copies = 2
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]ProxyHostSnapshot, copies)
	errs := make([]error, copies)
	for i := range copies {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], errs[i] = svc.DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
		}(i)
	}
	close(start)
	wg.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.ElementsMatch(t, []string{"copy.plex.example.com", "copy-2.plex.example.com"},
		[]string{results[0].Host.DomainNames, results[1].Host.DomainNames})
	var hosts int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&hosts).Error)
	assert.EqualValues(t, copies+1, hosts)
}

func TestCloneForDuplicate_ResetsIdentityAndKeepsTheRest(t *testing.T) {
	src := models.ProxyHost{ID: 7, UUID: "source-uuid", Name: "Plex", DomainNames: "plex.example.com", Enabled: true, PathPrefix: "/web"}
	dup := cloneForDuplicate(&src, "Plex (copy)", "copy.plex.example.com")
	assert.Zero(t, dup.ID)
	assert.NotEqual(t, src.UUID, dup.UUID)
	assert.Equal(t, "copy.plex.example.com", dup.DomainNames)
	assert.False(t, dup.Enabled)
	assert.Equal(t, "/web", dup.PathPrefix)
	assert.Nil(t, dup.Locations)
}
