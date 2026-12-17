package services

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/styxworks/charon/backend/internal/models"
)

// statementRecorder is a GORM logger that records every executed statement, so tests can count queries and check
// which columns were selected. It is the only GORM hook that sees Raw and Scan statements as well.
type statementRecorder struct {
	logger.Interface
	mu    sync.Mutex
	stmts []string
}

func (r *statementRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	r.mu.Lock()
	r.stmts = append(r.stmts, sql)
	r.mu.Unlock()
}

func (r *statementRecorder) reset() {
	r.mu.Lock()
	r.stmts = nil
	r.mu.Unlock()
}

func (r *statementRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.stmts...)
}

// setupLauncherTestDB opens a fresh SQLite database that records its statements.
func setupLauncherTestDB(t *testing.T) (*gorm.DB, *statementRecorder) {
	t.Helper()
	rec := &statementRecorder{Interface: logger.Discard}
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "launcher.db")), &gorm.Config{Logger: rec})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&models.User{}, &models.ProxyHost{}, &models.ProxyHostIcon{}))
	return db, rec
}

type launcherHostSpec struct {
	name      string
	domains   string
	enabled   bool
	sslForced bool
	icon      *models.ProxyHostIcon
}

func createLauncherHost(t *testing.T, db *gorm.DB, spec launcherHostSpec) models.ProxyHost {
	t.Helper()
	host := models.ProxyHost{
		UUID:        uuid.NewString(),
		Name:        spec.name,
		DomainNames: spec.domains,
		ForwardHost: "10.0.0.2",
		ForwardPort: 8080,
		Enabled:     spec.enabled,
		SSLForced:   spec.sslForced,
	}
	require.NoError(t, db.Create(&host).Error)
	// GORM applies the column default (true) to a false value on insert, so a disabled host is switched off after insert.
	if !spec.enabled {
		require.NoError(t, db.Model(&host).Update("enabled", false).Error)
	}
	if spec.icon != nil {
		_, err := NewHostIconService(db).Set(host.ID, *spec.icon)
		require.NoError(t, err)
	}
	return host
}

func createLauncherUser(t *testing.T, db *gorm.DB, role models.UserRole, mode models.PermissionMode, granted ...models.ProxyHost) *models.User {
	t.Helper()
	user := &models.User{UUID: uuid.NewString(), Email: uuid.NewString() + "@example.com", Role: role, PermissionMode: mode, Enabled: true}
	require.NoError(t, db.Create(user).Error)
	if len(granted) > 0 {
		grants := make([]any, 0, len(granted))
		for i := range granted {
			grants = append(grants, &granted[i])
		}
		require.NoError(t, db.Model(user).Association("PermittedHosts").Append(grants...))
	}
	require.NoError(t, db.Preload("PermittedHosts").First(user, user.ID).Error)
	return user
}

func launcherNames(hosts []LauncherHost) []string {
	names := make([]string, 0, len(hosts))
	for _, h := range hosts {
		names = append(names, h.Name)
	}
	return names
}

// loadLauncherUser reloads the user with PermittedHosts, the same way GetAccessibleHosts does before calling the
// service.
func loadLauncherUser(t *testing.T, db *gorm.DB, id uint) *models.User {
	t.Helper()
	var user models.User
	require.NoError(t, db.Preload("PermittedHosts").First(&user, id).Error)
	return &user
}

func TestLauncherHosts_ExcludesWildcardOnlyDisabledAndUngranted(t *testing.T) {
	t.Parallel()
	db, _ := setupLauncherTestDB(t)
	icons := NewHostIconService(db)

	granted := createLauncherHost(t, db, launcherHostSpec{name: "Visible", domains: "visible.example.com", enabled: true})
	wildcardOnly := createLauncherHost(t, db, launcherHostSpec{name: "Wild", domains: "*.wild.example.com", enabled: true})
	disabled := createLauncherHost(t, db, launcherHostSpec{name: "Off", domains: "off.example.com", enabled: false})
	ungranted := createLauncherHost(t, db, launcherHostSpec{name: "Other", domains: "other.example.com", enabled: true})

	user := createLauncherUser(t, db, models.RoleUser, models.PermissionModeDenyAll, granted, wildcardOnly, disabled)
	hosts, err := LauncherHosts(context.Background(), db, icons, user)
	require.NoError(t, err)

	require.Len(t, hosts, 1)
	assert.Equal(t, granted.UUID, hosts[0].UUID)
	assert.NotContains(t, launcherNames(hosts), ungranted.Name)
}

func TestLauncherHosts_UsesFirstNonWildcardDomainAndScheme(t *testing.T) {
	t.Parallel()
	db, _ := setupLauncherTestDB(t)
	icons := NewHostIconService(db)

	secure := createLauncherHost(t, db, launcherHostSpec{name: "Secure", domains: "*.skip.example.com, app.example.com", enabled: true, sslForced: true})
	plain := createLauncherHost(t, db, launcherHostSpec{name: "Plain", domains: "notes.lan", enabled: true})

	user := createLauncherUser(t, db, models.RoleAdmin, models.PermissionModeAllowAll)
	hosts, err := LauncherHosts(context.Background(), db, icons, user)
	require.NoError(t, err)

	require.Len(t, hosts, 2)
	byUUID := map[string]LauncherHost{}
	for _, h := range hosts {
		byUUID[h.UUID] = h
	}
	assert.Equal(t, "https://app.example.com", byUUID[secure.UUID].URL, "first non-wildcard domain, https when SSL is forced")
	assert.Equal(t, "http://notes.lan", byUUID[plain.UUID].URL, "http when SSL is not forced")
}

func TestLauncherHosts_BlankNameFallsBackToLaunchDomain(t *testing.T) {
	t.Parallel()
	db, _ := setupLauncherTestDB(t)
	createLauncherHost(t, db, launcherHostSpec{name: "", domains: "*.blank.example.com, blank.example.com", enabled: true})

	user := createLauncherUser(t, db, models.RoleAdmin, models.PermissionModeAllowAll)
	hosts, err := LauncherHosts(context.Background(), db, NewHostIconService(db), user)
	require.NoError(t, err)

	require.Len(t, hosts, 1)
	assert.Equal(t, "blank.example.com", hosts[0].Name)
}

func TestLauncherHosts_SortsByNameCaseInsensitive(t *testing.T) {
	t.Parallel()
	db, _ := setupLauncherTestDB(t)
	createLauncherHost(t, db, launcherHostSpec{name: "banana", domains: "b.example.com", enabled: true})
	createLauncherHost(t, db, launcherHostSpec{name: "Apple", domains: "a.example.com", enabled: true})
	createLauncherHost(t, db, launcherHostSpec{name: "cherry", domains: "c.example.com", enabled: true})

	user := createLauncherUser(t, db, models.RoleAdmin, models.PermissionModeAllowAll)
	hosts, err := LauncherHosts(context.Background(), db, NewHostIconService(db), user)
	require.NoError(t, err)

	assert.Equal(t, []string{"Apple", "banana", "cherry"}, launcherNames(hosts))
}

func TestLauncherHosts_PermissionModes(t *testing.T) {
	t.Parallel()
	db, _ := setupLauncherTestDB(t)
	a := createLauncherHost(t, db, launcherHostSpec{name: "A", domains: "a.example.com", enabled: true})
	b := createLauncherHost(t, db, launcherHostSpec{name: "B", domains: "b.example.com", enabled: true})

	t.Run("allow_all lists everything except the blocked hosts", func(t *testing.T) {
		user := createLauncherUser(t, db, models.RoleUser, models.PermissionModeAllowAll, b)
		hosts, err := LauncherHosts(context.Background(), db, NewHostIconService(db), loadLauncherUser(t, db, user.ID))
		require.NoError(t, err)
		assert.Equal(t, []string{"A"}, launcherNames(hosts))
	})

	t.Run("deny_all lists only the granted hosts", func(t *testing.T) {
		user := createLauncherUser(t, db, models.RoleUser, models.PermissionModeDenyAll, a)
		hosts, err := LauncherHosts(context.Background(), db, NewHostIconService(db), loadLauncherUser(t, db, user.ID))
		require.NoError(t, err)
		assert.Equal(t, []string{"A"}, launcherNames(hosts))
	})

	t.Run("deny_all with no grants lists nothing and returns an empty slice", func(t *testing.T) {
		user := createLauncherUser(t, db, models.RoleUser, models.PermissionModeDenyAll)
		hosts, err := LauncherHosts(context.Background(), db, NewHostIconService(db), loadLauncherUser(t, db, user.ID))
		require.NoError(t, err)
		assert.NotNil(t, hosts)
		assert.Empty(t, hosts)
	})
}

func TestLauncherHosts_AdminSeesEveryEnabledNonWildcardHost(t *testing.T) {
	t.Parallel()
	db, _ := setupLauncherTestDB(t)
	createLauncherHost(t, db, launcherHostSpec{name: "One", domains: "one.example.com", enabled: true})
	createLauncherHost(t, db, launcherHostSpec{name: "Two", domains: "two.example.com", enabled: true})
	createLauncherHost(t, db, launcherHostSpec{name: "Off", domains: "off.example.com", enabled: false})

	// Admin in deny_all mode with no grants still sees every host, because CanAccessHost is always true for admins.
	admin := createLauncherUser(t, db, models.RoleAdmin, models.PermissionModeDenyAll)
	hosts, err := LauncherHosts(context.Background(), db, NewHostIconService(db), admin)
	require.NoError(t, err)
	assert.Equal(t, []string{"One", "Two"}, launcherNames(hosts))
}

func TestLauncherHosts_IconViewOfEachSource(t *testing.T) {
	t.Parallel()
	db, _ := setupLauncherTestDB(t)
	data := testPNGBytes()
	sum := testSHA256Hex(data)

	upload := createLauncherHost(t, db, launcherHostSpec{name: "Upload", domains: "upload.example.com", enabled: true,
		icon: &models.ProxyHostIcon{Source: models.IconSourceUpload, Data: data}})
	selfhst := createLauncherHost(t, db, launcherHostSpec{name: "Selfhst", domains: "selfhst.example.com", enabled: true,
		icon: &models.ProxyHostIcon{Source: models.IconSourceSelfhst, SourceRef: "jellyfin", Data: data}})
	lucide := createLauncherHost(t, db, launcherHostSpec{name: "Lucide", domains: "lucide.example.com", enabled: true,
		icon: &models.ProxyHostIcon{Source: models.IconSourceLucide, LucideName: "gift", FgColor: "#ffffff", BgColor: "#7c3aed"}})
	emoji := createLauncherHost(t, db, launcherHostSpec{name: "Emoji", domains: "emoji.example.com", enabled: true,
		icon: &models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🍲"}})
	none := createLauncherHost(t, db, launcherHostSpec{name: "Plain", domains: "plain.example.com", enabled: true})

	admin := createLauncherUser(t, db, models.RoleAdmin, models.PermissionModeAllowAll)
	hosts, err := LauncherHosts(context.Background(), db, NewHostIconService(db), admin)
	require.NoError(t, err)

	byUUID := map[string]LauncherHost{}
	for _, h := range hosts {
		byUUID[h.UUID] = h
	}
	require.Len(t, byUUID, 5)

	require.NotNil(t, byUUID[upload.UUID].Icon)
	assert.Equal(t, IconView{Source: models.IconSourceUpload, URL: IconURL(upload.UUID, sum[:iconVersionLength])}, *byUUID[upload.UUID].Icon)

	require.NotNil(t, byUUID[selfhst.UUID].Icon)
	assert.Equal(t, IconView{Source: models.IconSourceSelfhst, URL: IconURL(selfhst.UUID, sum[:iconVersionLength])}, *byUUID[selfhst.UUID].Icon,
		"source_ref is management-only and must not appear in the launcher view")

	require.NotNil(t, byUUID[lucide.UUID].Icon)
	assert.Equal(t, IconView{Source: models.IconSourceLucide, LucideName: "gift", FgColor: "#ffffff", BgColor: "#7c3aed"}, *byUUID[lucide.UUID].Icon)

	require.NotNil(t, byUUID[emoji.UUID].Icon)
	assert.Equal(t, IconView{Source: models.IconSourceEmoji, Emoji: "🍲"}, *byUUID[emoji.UUID].Icon)

	assert.Nil(t, byUUID[none.UUID].Icon, "a host without an icon gets a null icon")
}

func TestLauncherHosts_JSONShape(t *testing.T) {
	t.Parallel()
	db, _ := setupLauncherTestDB(t)
	createLauncherHost(t, db, launcherHostSpec{name: "Emoji", domains: "emoji.example.com", enabled: true,
		icon: &models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🍲"}})
	createLauncherHost(t, db, launcherHostSpec{name: "Plain", domains: "plain.example.com", enabled: true})

	admin := createLauncherUser(t, db, models.RoleAdmin, models.PermissionModeAllowAll)
	hosts, err := LauncherHosts(context.Background(), db, NewHostIconService(db), admin)
	require.NoError(t, err)
	require.Len(t, hosts, 2)
	assert.Equal(t, "Emoji", hosts[0].Name)
	require.NotNil(t, hosts[0].Icon)
	assert.Equal(t, models.IconSourceEmoji, hosts[0].Icon.Source)
	assert.Equal(t, "Plain", hosts[1].Name)
	assert.Nil(t, hosts[1].Icon)
}

func TestLauncherHosts_QueryPlan(t *testing.T) {
	t.Parallel()
	db, rec := setupLauncherTestDB(t)
	granted := createLauncherHost(t, db, launcherHostSpec{name: "Granted", domains: "granted.example.com", enabled: true,
		icon: &models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🍲"}})
	createLauncherHost(t, db, launcherHostSpec{name: "Other", domains: "other.example.com", enabled: true})
	user := createLauncherUser(t, db, models.RoleUser, models.PermissionModeDenyAll, granted)
	loaded := loadLauncherUser(t, db, user.ID)

	rec.reset()
	hosts, err := LauncherHosts(context.Background(), db, NewHostIconService(db), loaded)
	require.NoError(t, err)
	require.Len(t, hosts, 1)

	stmts := rec.snapshot()
	require.Len(t, stmts, 2, "LauncherHosts runs the enabled-host query and the icon view query, nothing else")
	assert.Contains(t, stmts[0], "proxy_hosts")
	assert.Contains(t, stmts[1], "proxy_host_icons")

	dataColumn := regexp.MustCompile(`(?i)[\s"` + "`" + `.,(]data[\s"` + "`" + `,)]`)
	for _, sql := range stmts {
		assert.False(t, dataColumn.MatchString(sql), "no statement may select the image bytes column: %s", sql)
		assert.False(t, strings.Contains(strings.ToLower(sql), "proxy_host_icons.data"), sql)
	}
}
