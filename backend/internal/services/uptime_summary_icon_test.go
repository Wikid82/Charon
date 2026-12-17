package services

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// setupUptimeIconTestDB returns an uptime test DB that also records every statement, so the icon query can be counted.
func setupUptimeIconTestDB(t *testing.T) (*gorm.DB, *statementRecorder) {
	t.Helper()
	db := setupUptimeTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.ProxyHostIcon{}))
	rec := &statementRecorder{}
	return db.Session(&gorm.Session{Logger: rec}), rec
}

// smLinkedMonitor inserts a monitor linked to proxyHostID (nil for an unlinked monitor).
func smLinkedMonitor(t *testing.T, db *gorm.DB, id, name string, proxyHostID *uint) {
	t.Helper()
	m := models.UptimeMonitor{ID: id, Name: name, Type: "http", URL: "https://" + id + ".example.com",
		Enabled: true, Interval: 30, Status: "up", ProxyHostID: proxyHostID}
	require.NoError(t, db.Create(&m).Error)
}

func uintPtr(v uint) *uint { return &v }

func findSummary(t *testing.T, rows []MonitorSummary, id string) MonitorSummary {
	t.Helper()
	for _, r := range rows {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("monitor %s missing from summary", id)
	return MonitorSummary{}
}

func TestUptimeSummary_IconPerSourceFromLinkedHost(t *testing.T) {
	db, _ := setupUptimeIconTestDB(t)
	icons := NewHostIconService(db)
	data := testPNGBytes()

	image := createIconTestHost(t, db, "image.example.com")
	_, err := icons.Set(image.ID, models.ProxyHostIcon{Source: models.IconSourceUpload, Data: data})
	require.NoError(t, err)
	glyph := createIconTestHost(t, db, "glyph.example.com")
	_, err = icons.Set(glyph.ID, models.ProxyHostIcon{Source: models.IconSourceLucide, LucideName: "gift", FgColor: "#ffffff", BgColor: "#7c3aed"})
	require.NoError(t, err)
	emoji := createIconTestHost(t, db, "emoji.example.com")
	_, err = icons.Set(emoji.ID, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🍲"})
	require.NoError(t, err)
	selfhst := createIconTestHost(t, db, "selfhst.example.com")
	_, err = icons.Set(selfhst.ID, models.ProxyHostIcon{Source: models.IconSourceSelfhst, Data: data, SourceRef: "jellyfin"})
	require.NoError(t, err)

	smLinkedMonitor(t, db, "mon-upload", "A Upload", uintPtr(image.ID))
	smLinkedMonitor(t, db, "mon-lucide", "B Lucide", uintPtr(glyph.ID))
	smLinkedMonitor(t, db, "mon-emoji", "C Emoji", uintPtr(emoji.ID))
	smLinkedMonitor(t, db, "mon-selfhst", "D Selfhst", uintPtr(selfhst.ID))

	rows, err := NewUptimeSummaryService(db).GetSummary(context.Background(), 30)
	require.NoError(t, err)

	sha := testSHA256Hex(data)
	require.NotNil(t, findSummary(t, rows, "mon-upload").Icon)
	assert.Equal(t, IconView{
		Source: models.IconSourceUpload,
		URL:    fmt.Sprintf("/api/v1/auth/host-icons/%s?v=%s", image.UUID, sha[:8]),
	}, *findSummary(t, rows, "mon-upload").Icon, "an uploaded icon is served by the host-icons route, with no source_ref")
	assert.Equal(t, IconView{
		Source:     models.IconSourceLucide,
		LucideName: "gift",
		FgColor:    "#ffffff",
		BgColor:    "#7c3aed",
	}, *findSummary(t, rows, "mon-lucide").Icon)
	assert.Equal(t, IconView{Source: models.IconSourceEmoji, Emoji: "🍲"}, *findSummary(t, rows, "mon-emoji").Icon)
	assert.Equal(t, IconView{
		Source: models.IconSourceSelfhst,
		URL:    fmt.Sprintf("/api/v1/auth/host-icons/%s?v=%s", selfhst.UUID, sha[:8]),
	}, *findSummary(t, rows, "mon-selfhst").Icon, "the selfh.st reference is management-only and absent here")
}

func TestUptimeSummary_IconNullWithoutLinkedHostOrIcon(t *testing.T) {
	db, _ := setupUptimeIconTestDB(t)
	bare := createIconTestHost(t, db, "bare.example.com")

	smLinkedMonitor(t, db, "mon-unlinked", "Unlinked", nil)
	smLinkedMonitor(t, db, "mon-bare", "Bare", uintPtr(bare.ID))

	rows, err := NewUptimeSummaryService(db).GetSummary(context.Background(), 30)
	require.NoError(t, err)

	assert.Nil(t, findSummary(t, rows, "mon-unlinked").Icon, "a monitor with no proxy host has no icon")
	assert.Nil(t, findSummary(t, rows, "mon-bare").Icon, "a linked host without an icon yields no icon")

	raw, err := json.Marshal(findSummary(t, rows, "mon-unlinked"))
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &fields))
	assert.Equal(t, "null", string(fields["icon"]), "the icon key is always present and renders null")
}

func TestUptimeSummary_IconsCostOneQueryRegardlessOfMonitorCount(t *testing.T) {
	db, rec := setupUptimeIconTestDB(t)
	icons := NewHostIconService(db)

	for i := 0; i < 6; i++ {
		host := createIconTestHost(t, db, fmt.Sprintf("h%d.example.com", i))
		_, err := icons.Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🍲"})
		require.NoError(t, err)
		smLinkedMonitor(t, db, fmt.Sprintf("mon-%d", i), fmt.Sprintf("Mon %d", i), uintPtr(host.ID))
	}
	smLinkedMonitor(t, db, "mon-unlinked", "Unlinked", nil)

	rec.reset()
	_, err := NewUptimeSummaryService(db).GetSummary(context.Background(), 30)
	require.NoError(t, err)

	stmts := rec.snapshot()
	require.Len(t, stmts, 4, "monitors, recent beats, 24h uptime and one icon view query")
	iconQueries := 0
	for _, sql := range stmts {
		if strings.Contains(strings.ToLower(sql), "proxy_host_icons") {
			iconQueries++
		}
	}
	assert.Equal(t, 1, iconQueries, "icons are read in one batched query, not once per monitor")
}

func TestUptimeSummary_NoIconQueryWhenNoMonitorIsLinked(t *testing.T) {
	db, rec := setupUptimeIconTestDB(t)
	smLinkedMonitor(t, db, "mon-unlinked", "Unlinked", nil)

	rec.reset()
	_, err := NewUptimeSummaryService(db).GetSummary(context.Background(), 30)
	require.NoError(t, err)

	for _, sql := range rec.snapshot() {
		assert.False(t, strings.Contains(strings.ToLower(sql), "proxy_host_icons"), "no icon query without linked hosts: %s", sql)
	}
}

func TestUptimeSummary_CachedSummaryServesIconsWithoutQueries(t *testing.T) {
	db, rec := setupUptimeIconTestDB(t)
	host := createIconTestHost(t, db, "cached.example.com")
	_, err := NewHostIconService(db).Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🍲"})
	require.NoError(t, err)
	smLinkedMonitor(t, db, "mon-cached", "Cached", uintPtr(host.ID))

	svc := NewUptimeSummaryService(db)
	first, err := svc.GetSummary(context.Background(), 30)
	require.NoError(t, err)

	rec.reset()
	second, err := svc.GetSummary(context.Background(), 30)
	require.NoError(t, err)
	assert.Empty(t, rec.snapshot(), "a cache hit runs no queries")
	require.NotNil(t, findSummary(t, second, "mon-cached").Icon)
	assert.Equal(t, findSummary(t, first, "mon-cached").Icon, findSummary(t, second, "mon-cached").Icon)
}
