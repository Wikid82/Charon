package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

func setupHostIconTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "icons.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&models.ProxyHost{}, &models.ProxyHostIcon{}))
	return db
}

func createIconTestHost(t *testing.T, db *gorm.DB, domains string) models.ProxyHost {
	t.Helper()
	host := models.ProxyHost{UUID: uuid.NewString(), Name: "App", DomainNames: domains, ForwardHost: "10.0.0.2", ForwardPort: 8080}
	require.NoError(t, db.Create(&host).Error)
	return host
}

func testPNGBytes() []byte {
	return []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
}

func testSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestHostIconService_SetUploadStoresBytesAndComputesSHA(t *testing.T) {
	db := setupHostIconTestDB(t)
	host := createIconTestHost(t, db, "app.example.com")
	svc := NewHostIconService(db)
	data := testPNGBytes()

	saved, err := svc.Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceUpload, Data: data})
	require.NoError(t, err)
	require.NotEmpty(t, saved.UUID)
	assert.Equal(t, testSHA256Hex(data), saved.SHA256, "the service computes the sha256 of the stored bytes")

	got, err := svc.Get(host.ID)
	require.NoError(t, err)
	assert.Equal(t, data, got.Data)
	assert.Equal(t, models.IconSourceUpload, got.Source)
	assert.Equal(t, host.ID, got.ProxyHostID)
	assert.Equal(t, saved.UUID, got.UUID)
}

func TestHostIconService_SetReplacesRowKeepingIDAndUUID(t *testing.T) {
	db := setupHostIconTestDB(t)
	host := createIconTestHost(t, db, "app.example.com")
	svc := NewHostIconService(db)

	first, err := svc.Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceUpload, Data: testPNGBytes()})
	require.NoError(t, err)

	// Switching to a glyph source clears every image column in the same upsert.
	second, err := svc.Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceLucide, LucideName: "gift", FgColor: "#ffffff", BgColor: "#7c3aed"})
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID)
	assert.Equal(t, first.UUID, second.UUID)

	got, err := svc.Get(host.ID)
	require.NoError(t, err)
	assert.Equal(t, models.IconSourceLucide, got.Source)
	assert.Equal(t, "gift", got.LucideName)
	assert.Empty(t, got.Data)
	assert.Empty(t, got.SHA256)

	var count int64
	require.NoError(t, db.Model(&models.ProxyHostIcon{}).Count(&count).Error)
	assert.Equal(t, int64(1), count, "one icon row per host")
}

func TestHostIconService_SetStoresSelfhstReference(t *testing.T) {
	db := setupHostIconTestDB(t)
	host := createIconTestHost(t, db, "app.example.com")
	svc := NewHostIconService(db)

	_, err := svc.Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceSelfhst, Data: testPNGBytes(), SourceRef: "jellyfin"})
	require.NoError(t, err)

	meta, err := svc.Meta(host.ID)
	require.NoError(t, err)
	assert.Equal(t, models.IconSourceSelfhst, meta.Source)
	assert.Equal(t, "jellyfin", meta.SourceRef)
}

func TestHostIconService_SetRejectsInvalidIconWithoutWriting(t *testing.T) {
	db := setupHostIconTestDB(t)
	host := createIconTestHost(t, db, "app.example.com")
	svc := NewHostIconService(db)

	// An emoji source with no emoji fails Validate, so nothing is written.
	_, err := svc.Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceEmoji})
	require.Error(t, err)

	_, err = svc.Get(host.ID)
	assert.ErrorIs(t, err, ErrIconNotFound)
}

func TestHostIconService_SetMissingHostReturnsErrHostNotFound(t *testing.T) {
	db := setupHostIconTestDB(t)
	svc := NewHostIconService(db)

	_, err := svc.Set(9999, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🎁"})
	assert.ErrorIs(t, err, ErrHostNotFound)

	var count int64
	require.NoError(t, db.Model(&models.ProxyHostIcon{}).Count(&count).Error)
	assert.Equal(t, int64(0), count)
}

func TestHostIconService_GetMissingReturnsErrIconNotFound(t *testing.T) {
	db := setupHostIconTestDB(t)
	host := createIconTestHost(t, db, "app.example.com")

	_, err := NewHostIconService(db).Get(host.ID)
	assert.ErrorIs(t, err, ErrIconNotFound)

	_, err = NewHostIconService(db).Meta(host.ID)
	assert.ErrorIs(t, err, ErrIconNotFound)
}

func TestHostIconService_MetaOmitsData(t *testing.T) {
	db := setupHostIconTestDB(t)
	host := createIconTestHost(t, db, "app.example.com")
	svc := NewHostIconService(db)
	_, err := svc.Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceUpload, Data: testPNGBytes()})
	require.NoError(t, err)

	meta, err := svc.Meta(host.ID)
	require.NoError(t, err)
	assert.Empty(t, meta.Data, "metadata reads never load the image bytes")
	assert.NotEmpty(t, meta.SHA256)
}

func TestHostIconService_DeleteRemovesAndIsIdempotent(t *testing.T) {
	db := setupHostIconTestDB(t)
	host := createIconTestHost(t, db, "app.example.com")
	svc := NewHostIconService(db)
	_, err := svc.Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🎁"})
	require.NoError(t, err)

	require.NoError(t, svc.Delete(host.ID))
	_, err = svc.Get(host.ID)
	assert.ErrorIs(t, err, ErrIconNotFound)

	require.NoError(t, svc.Delete(host.ID), "deleting a host with no icon is not an error")
}

func TestHostIconService_ViewsReturnsLauncherViewPerIconedHost(t *testing.T) {
	db := setupHostIconTestDB(t)
	svc := NewHostIconService(db)

	imageHost := createIconTestHost(t, db, "img.example.com")
	data := testPNGBytes()
	_, err := svc.Set(imageHost.ID, models.ProxyHostIcon{Source: models.IconSourceSelfhst, Data: data, SourceRef: "jellyfin"})
	require.NoError(t, err)

	glyphHost := createIconTestHost(t, db, "glyph.example.com")
	_, err = svc.Set(glyphHost.ID, models.ProxyHostIcon{Source: models.IconSourceLucide, LucideName: "gift", FgColor: "#ffffff", BgColor: "#7c3aed"})
	require.NoError(t, err)

	emojiHost := createIconTestHost(t, db, "emoji.example.com")
	_, err = svc.Set(emojiHost.ID, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🍲"})
	require.NoError(t, err)

	bare := createIconTestHost(t, db, "bare.example.com")

	views, err := svc.Views(context.Background(), []uint{imageHost.ID, glyphHost.ID, emojiHost.ID, bare.ID})
	require.NoError(t, err)
	require.Len(t, views, 3, "a host without an icon has no entry")

	sha := testSHA256Hex(data)
	assert.Equal(t, IconView{
		Source: models.IconSourceSelfhst,
		URL:    "/api/v1/auth/host-icons/" + imageHost.UUID + "?v=" + sha[:8],
	}, views[imageHost.ID], "the launcher view omits the selfh.st reference")
	assert.Equal(t, IconView{
		Source:     models.IconSourceLucide,
		LucideName: "gift",
		FgColor:    "#ffffff",
		BgColor:    "#7c3aed",
	}, views[glyphHost.ID])
	assert.Equal(t, IconView{Source: models.IconSourceEmoji, Emoji: "🍲"}, views[emojiHost.ID])
}

func TestHostIconService_ViewsEmptyInput(t *testing.T) {
	db := setupHostIconTestDB(t)
	views, err := NewHostIconService(db).Views(context.Background(), nil)
	require.NoError(t, err)
	assert.Empty(t, views)
}

func TestHostIconService_ViewsCancelledContext(t *testing.T) {
	db := setupHostIconTestDB(t)
	host := createIconTestHost(t, db, "app.example.com")
	_, err := NewHostIconService(db).Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🎁"})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = NewHostIconService(db).Views(ctx, []uint{host.ID})
	assert.Error(t, err)
}

func TestViewOf(t *testing.T) {
	const hostUUID = "6f1c0000-0000-4000-8000-000000000000"
	sha := testSHA256Hex(testPNGBytes())

	selfhst := &models.ProxyHostIcon{Source: models.IconSourceSelfhst, SHA256: sha, SourceRef: "jellyfin"}
	withRef := ViewOf(hostUUID, selfhst, true)
	assert.Equal(t, "jellyfin", withRef.SourceRef)
	assert.Equal(t, "/api/v1/auth/host-icons/"+hostUUID+"?v="+sha[:8], withRef.URL)

	withoutRef := ViewOf(hostUUID, selfhst, false)
	assert.Empty(t, withoutRef.SourceRef, "launcher views never carry the reference")

	upload := ViewOf(hostUUID, &models.ProxyHostIcon{Source: models.IconSourceUpload, SHA256: sha, SourceRef: ""}, true)
	assert.Equal(t, models.IconSourceUpload, upload.Source)
	assert.NotEmpty(t, upload.URL)
	assert.Empty(t, upload.SourceRef)

	lucide := ViewOf(hostUUID, &models.ProxyHostIcon{Source: models.IconSourceLucide, LucideName: "gift", FgColor: "#ffffff", BgColor: "#000000"}, true)
	assert.Equal(t, IconView{Source: models.IconSourceLucide, LucideName: "gift", FgColor: "#ffffff", BgColor: "#000000"}, lucide)

	emoji := ViewOf(hostUUID, &models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🎁"}, true)
	assert.Equal(t, IconView{Source: models.IconSourceEmoji, Emoji: "🎁"}, emoji)
}

func TestIconURL(t *testing.T) {
	assert.Equal(t, "/api/v1/auth/host-icons/abc?v=12345678", IconURL("abc", "12345678"))
}
