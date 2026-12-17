package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// launcherSQLRecorder is a GORM logger that keeps every executed statement, so the test can check the query plan.
type launcherSQLRecorder struct {
	logger.Interface
	mu   sync.Mutex
	sqls []string
}

func (r *launcherSQLRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	r.mu.Lock()
	r.sqls = append(r.sqls, sql)
	r.mu.Unlock()
}

// iconVersionFor returns the ?v= prefix the icon URL uses for data.
func iconVersionFor(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:8]
}

func setupAccessibleHostsHandler(t *testing.T) (*AuthHandler, *gorm.DB) {
	t.Helper()
	handler, db := setupAuthHandlerWithDB(t)
	require.NoError(t, db.AutoMigrate(&models.ProxyHostIcon{}))
	return handler, db
}

// TestAuthHandler_GetAccessibleHosts_LauncherShape pins the launcher contract: uuid, name, url and icon per host,
// with icon set to the source-specific IconView or null, and no numeric id or domain_names.
func TestAuthHandler_GetAccessibleHosts_LauncherShape(t *testing.T) {
	t.Parallel()
	handler, db := setupAccessibleHostsHandler(t)
	icons := services.NewHostIconService(db)
	pngData := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}

	upload := &models.ProxyHost{UUID: uuid.NewString(), Name: "Audiobooks", DomainNames: "audio.example.com", SSLForced: true, Enabled: true}
	require.NoError(t, db.Create(upload).Error)
	_, err := icons.Set(upload.ID, models.ProxyHostIcon{Source: models.IconSourceUpload, Data: pngData})
	require.NoError(t, err)

	lucide := &models.ProxyHost{UUID: uuid.NewString(), Name: "Gift manager", DomainNames: "gifts.example.com", SSLForced: true, Enabled: true}
	require.NoError(t, db.Create(lucide).Error)
	_, err = icons.Set(lucide.ID, models.ProxyHostIcon{Source: models.IconSourceLucide, LucideName: "gift", FgColor: "#ffffff", BgColor: "#7c3aed"})
	require.NoError(t, err)

	emoji := &models.ProxyHost{UUID: uuid.NewString(), Name: "Recipes", DomainNames: "recipes.example.com", Enabled: true}
	require.NoError(t, db.Create(emoji).Error)
	_, err = icons.Set(emoji.ID, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🍲"})
	require.NoError(t, err)

	// Blank name falls back to the launch domain; no icon gives a null icon; http because SSL is not forced.
	plain := &models.ProxyHost{UUID: uuid.NewString(), Name: "", DomainNames: "*.notes.lan, notes.lan", Enabled: true}
	require.NoError(t, db.Create(plain).Error)

	// Wildcard-only and disabled hosts are not listed.
	wildcard := &models.ProxyHost{UUID: uuid.NewString(), Name: "Wild", DomainNames: "*.wild.example.com", Enabled: true}
	require.NoError(t, db.Create(wildcard).Error)
	disabled := &models.ProxyHost{UUID: uuid.NewString(), Name: "Off", DomainNames: "off.example.com"}
	require.NoError(t, db.Create(disabled).Error)
	require.NoError(t, db.Model(disabled).Update("enabled", false).Error)

	user := &models.User{UUID: uuid.NewString(), Email: "launcher-shape@example.com", Enabled: true, PermissionMode: models.PermissionModeAllowAll}
	require.NoError(t, db.Create(user).Error)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userID", user.ID)
		c.Next()
	})
	r.GET("/hosts", handler.GetAccessibleHosts)

	req := httptest.NewRequest(http.MethodGet, "/hosts", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "allow_all", resp["permission_mode"])
	assert.Len(t, resp, 2, "response has exactly hosts and permission_mode")

	hosts, ok := resp["hosts"].([]any)
	require.True(t, ok)
	require.Len(t, hosts, 4)
	// Sorted by name, case-insensitively: Audiobooks, Gift manager, notes.lan (blank name, launch domain), Recipes.
	assert.Equal(t, []any{
		map[string]any{
			"uuid": upload.UUID,
			"name": "Audiobooks",
			"url":  "https://audio.example.com",
			"icon": map[string]any{"source": "upload", "url": services.IconURL(upload.UUID, iconVersionFor(pngData))},
		},
		map[string]any{
			"uuid": lucide.UUID,
			"name": "Gift manager",
			"url":  "https://gifts.example.com",
			"icon": map[string]any{"source": "lucide", "lucide_name": "gift", "fg_color": "#ffffff", "bg_color": "#7c3aed"},
		},
		map[string]any{
			"uuid": plain.UUID,
			"name": "notes.lan",
			"url":  "http://notes.lan",
			"icon": nil,
		},
		map[string]any{
			"uuid": emoji.UUID,
			"name": "Recipes",
			"url":  "http://recipes.example.com",
			"icon": map[string]any{"source": "emoji", "emoji": "🍲"},
		},
	}, hosts,
		"hosts are sorted by name and carry uuid, name, url and the source-specific icon")
}

// TestAuthHandler_GetAccessibleHosts_QueryPlan checks that the launcher reads the enabled hosts and the icon views
// once each, and never selects the image bytes. The user load is the handler's own Preload, which GORM issues as
// separate statements.
func TestAuthHandler_GetAccessibleHosts_QueryPlan(t *testing.T) {
	t.Parallel()
	handler, db := setupAccessibleHostsHandler(t)

	host := &models.ProxyHost{UUID: uuid.NewString(), Name: "Plan", DomainNames: "plan.example.com", Enabled: true}
	require.NoError(t, db.Create(host).Error)
	_, err := services.NewHostIconService(db).Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🍲"})
	require.NoError(t, err)
	user := &models.User{UUID: uuid.NewString(), Email: "plan@example.com", Enabled: true, PermissionMode: models.PermissionModeAllowAll}
	require.NoError(t, db.Create(user).Error)

	rec := &launcherSQLRecorder{Interface: logger.Discard}
	recording := db.Session(&gorm.Session{Logger: rec})
	handler.db = recording

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userID", user.ID)
		c.Next()
	})
	r.GET("/hosts", handler.GetAccessibleHosts)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosts", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	hostReads, iconReads := 0, 0
	dataColumn := regexp.MustCompile(`(?i)[\s"` + "`" + `.,(]data[\s"` + "`" + `,)]`)
	for _, sql := range rec.sqls {
		assert.False(t, dataColumn.MatchString(sql), "no statement may select the image bytes column: %s", sql)
		switch {
		case regexp.MustCompile(`FROM\s+[\x60"]?proxy_host_icons`).MatchString(sql):
			iconReads++
		case regexp.MustCompile(`FROM\s+[\x60"]?proxy_hosts[\x60"]?\s`).MatchString(sql) && regexp.MustCompile(`enabled`).MatchString(sql):
			hostReads++
		}
	}
	assert.Equal(t, 1, hostReads, "the enabled hosts are read once")
	assert.Equal(t, 1, iconReads, "the icon views are read once")
}
