package handlers

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/api/middleware"
	"github.com/Wikid82/charon/backend/internal/caddy"
	"github.com/Wikid82/charon/backend/internal/config"
	"github.com/Wikid82/charon/backend/internal/hosticon"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/network"
	"github.com/Wikid82/charon/backend/internal/security"
	"github.com/Wikid82/charon/backend/internal/services"
)

// fakeIconLibrary stands in for the selfh.st library so handler tests never reach a network.
type fakeIconLibrary struct {
	entries   []hosticon.LibraryEntry
	searchErr error
	lastLimit int
	lastQuery string
	fetchData []byte
	fetchErr  error
	fetched   []string
}

func (f *fakeIconLibrary) Search(_ context.Context, q string, limit int) ([]hosticon.LibraryEntry, error) {
	f.lastQuery = q
	f.lastLimit = limit
	return f.entries, f.searchErr
}

func (f *fakeIconLibrary) Fetch(_ context.Context, reference string) ([]byte, error) {
	f.fetched = append(f.fetched, reference)
	return f.fetchData, f.fetchErr
}

func (f *fakeIconLibrary) PreviewURL(reference string) string {
	return "https://cdn.example.test/webp/" + reference + ".webp"
}

// hostIconEnv is a router with the icon routes, the proxy host delete route and a caller taken from headers.
type hostIconEnv struct {
	router  *gin.Engine
	db      *gorm.DB
	lib     *fakeIconLibrary
	host    models.ProxyHost
	handler *HostIconHandler
}

// newHostIconEnv builds the env. When caddyURL is empty, proxy host deletes skip the Caddy apply entirely.
func newHostIconEnv(t *testing.T, caddyURL string) *hostIconEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&models.ProxyHost{},
		&models.Location{},
		&models.Setting{},
		&models.Notification{},
		&models.NotificationProvider{},
		&models.User{},
		&models.ProxyHostIcon{},
	))

	host := models.ProxyHost{
		UUID:          uuid.NewString(),
		Name:          "Jellyfin",
		DomainNames:   "jellyfin.example.com",
		ForwardScheme: "http",
		ForwardHost:   "10.0.0.5",
		ForwardPort:   8096,
		Enabled:       true,
	}
	require.NoError(t, db.Create(&host).Error)

	var mgr *caddy.Manager
	if caddyURL != "" {
		port := mustListenerPort(t, caddyURL)
		mgr = caddy.NewManager(caddy.NewClientWithExpectedPort(caddyURL, port), db, t.TempDir(), "", false, config.SecurityConfig{})
	}

	lib := &fakeIconLibrary{}
	icons := NewHostIconHandler(db, services.NewHostIconService(db), lib)
	r := gin.New()
	r.Use(iconTestCaller)
	api := r.Group("/api/v1")
	icons.RegisterManagementRoutes(api)
	api.GET("/auth/host-icons/:uuid", icons.Serve)
	NewProxyHostHandler(db, mgr, services.NewNotificationService(db, nil), nil).RegisterRoutes(api)

	return &hostIconEnv{router: r, db: db, lib: lib, host: host, handler: icons}
}

// iconTestCaller sets the caller from the X-Test-Role and X-Test-User headers. The default is admin, user 1.
func iconTestCaller(c *gin.Context) {
	role := c.GetHeader("X-Test-Role")
	if role == "" {
		role = string(models.RoleAdmin)
	}
	id := uint(1)
	if raw := c.GetHeader("X-Test-User"); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			panic(err)
		}
		id = uint(parsed)
	}
	middleware.SetCaller(c, id, role)
	c.Next()
}

// mustListenerPort returns the TCP port of an httptest server URL.
func mustListenerPort(t *testing.T, rawURL string) int {
	t.Helper()
	host, port, err := net.SplitHostPort(strings.TrimPrefix(rawURL, "http://"))
	require.NoError(t, err)
	require.NotEmpty(t, host)
	p, err := strconv.Atoi(port)
	require.NoError(t, err)
	return p
}

// newRefusingCaddy answers every config load with a refusal, so any proxy host apply fails.
func newRefusingCaddy(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"refused"}`))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func (e *hostIconEnv) do(method, path string, body io.Reader, contentType string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	return w
}

func (e *hostIconEnv) iconPath() string {
	return "/api/v1/proxy-hosts/" + e.host.UUID + "/icon"
}

func (e *hostIconEnv) serveURL() string {
	return "/api/v1/auth/host-icons/" + e.host.UUID
}

// uploadIcon posts data as a multipart icon upload.
func (e *hostIconEnv) uploadIcon(t *testing.T, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	body, contentType := multipartIcon(t, "icon", data)
	return e.do(http.MethodPost, e.iconPath(), body, contentType, nil)
}

// putJSON sends a PUT with a JSON body to the icon route.
func (e *hostIconEnv) putJSON(t *testing.T, payload any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return e.do(http.MethodPut, e.iconPath(), bytes.NewReader(raw), "application/json", nil)
}

// multipartIcon builds a multipart body with one file part.
func multipartIcon(t *testing.T, field string, data []byte) (body *bytes.Buffer, contentType string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile(field, "icon.png")
	require.NoError(t, err)
	_, err = part.Write(data)
	require.NoError(t, err)
	require.NoError(t, mw.Close())
	return &buf, mw.FormDataContentType()
}

// iconPNG returns a small valid PNG.
func iconPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, w, h))))
	return buf.Bytes()
}

// paddedPNG returns a valid PNG of exactly total bytes, padded with a tEXt chunk before IEND.
func paddedPNG(t *testing.T, total int) []byte {
	t.Helper()
	base := iconPNG(t, 2, 2)
	iend := len(base) - 12
	payload := append([]byte("pad\x00"), bytes.Repeat([]byte{'a'}, total-len(base)-12-len("pad\x00"))...)
	chunk := make([]byte, 8, 12+len(payload))
	binary.BigEndian.PutUint32(chunk[0:4], uint32(len(payload))) //nolint:gosec // G115: fixture length, always below 2^32
	copy(chunk[4:8], "tEXt")
	chunk = append(chunk, payload...)
	crc := make([]byte, 4)
	binary.BigEndian.PutUint32(crc, crc32.ChecksumIEEE(chunk[4:]))
	out := append(bytes.Clone(base[:iend]), chunk...)
	out = append(out, crc...)
	out = append(out, base[iend:]...)
	require.Len(t, out, total)
	return out
}

// decodeBody parses a JSON response body into a map.
func decodeIconBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
	return out
}

// requireIconError asserts the status and the error_code of an icon error response.
func requireIconError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	require.Equal(t, status, w.Code, w.Body.String())
	assert.Equal(t, code, decodeIconBody(t, w)["error_code"], w.Body.String())
}

// responseIcon returns the icon object of a management response and fails if host_uuid is missing or wrong.
func responseIcon(t *testing.T, w *httptest.ResponseRecorder, hostUUID string) map[string]any {
	t.Helper()
	body := decodeIconBody(t, w)
	assert.Equal(t, hostUUID, body["host_uuid"], "responses carry the proxy host UUID")
	icon, ok := body["icon"].(map[string]any)
	require.True(t, ok, "response has an icon object: %s", w.Body.String())
	return icon
}

func TestHostIcon_UploadCRUDCycle(t *testing.T) {
	e := newHostIconEnv(t, "")

	w := e.uploadIcon(t, iconPNG(t, 32, 32))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	icon := responseIcon(t, w, e.host.UUID)
	assert.Equal(t, "upload", icon["source"])
	assert.Regexp(t, `^/api/v1/auth/host-icons/`+e.host.UUID+`\?v=[0-9a-f]{8}$`, icon["url"])
	assert.NotContains(t, w.Body.String(), `"id"`)

	// The management read returns the same icon.
	w = e.do(http.MethodGet, e.iconPath(), nil, "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, icon["url"], responseIcon(t, w, e.host.UUID)["url"])

	// The serve route returns the stored PNG.
	w = e.do(http.MethodGet, e.serveURL(), nil, "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Delete removes the icon, and the read then reports it missing.
	w = e.do(http.MethodDelete, e.iconPath(), nil, "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "Icon removed", decodeIconBody(t, w)["message"])

	w = e.do(http.MethodGet, e.iconPath(), nil, "", nil)
	requireIconError(t, w, http.StatusNotFound, "icon_not_found")
	w = e.do(http.MethodGet, e.serveURL(), nil, "", nil)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestHostIcon_DeleteWithNoIconIsIdempotent(t *testing.T) {
	e := newHostIconEnv(t, "")
	w := e.do(http.MethodDelete, e.iconPath(), nil, "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestHostIcon_UploadExactly512KiBAcceptedAndOneByteMoreRejected(t *testing.T) {
	e := newHostIconEnv(t, "")

	w := e.uploadIcon(t, paddedPNG(t, hosticon.MaxUploadBytes))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = e.uploadIcon(t, paddedPNG(t, hosticon.MaxUploadBytes+1))
	requireIconError(t, w, http.StatusRequestEntityTooLarge, "icon_too_large")
}

func TestHostIcon_UploadRefusesUnsupportedTypes(t *testing.T) {
	tests := map[string][]byte{
		"svg with script": []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"svg no script":   []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`),
		"plain html":      []byte("<!DOCTYPE html><html><script>alert(1)</script></html>"),
		"gif":             []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"),
	}
	for name, data := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			w := e.uploadIcon(t, data)
			requireIconError(t, w, http.StatusBadRequest, "icon_type_unsupported")
			assert.Contains(t, w.Body.String(), "PNG, JPEG or WebP")
		})
	}
}

func TestHostIcon_UploadRefusesTruncatedAndOversizedDimensions(t *testing.T) {
	e := newHostIconEnv(t, "")

	full := iconPNG(t, 64, 64)
	w := e.uploadIcon(t, full[:len(full)/2])
	requireIconError(t, w, http.StatusBadRequest, "icon_image_invalid")

	huge := iconPNG(t, 1, 1)
	copy(huge[16:20], []byte{0, 0, 0x27, 0x10}) // width 10000
	copy(huge[20:24], []byte{0, 0, 0x27, 0x10}) // height 10000
	binary.BigEndian.PutUint32(huge[29:33], crc32.ChecksumIEEE(huge[12:29]))
	w = e.uploadIcon(t, huge)
	requireIconError(t, w, http.StatusBadRequest, "icon_dimensions_too_large")
}

func TestHostIcon_UploadMissingFieldIsRejected(t *testing.T) {
	e := newHostIconEnv(t, "")
	body, contentType := multipartIcon(t, "other", iconPNG(t, 2, 2))
	w := e.do(http.MethodPost, e.iconPath(), body, contentType, nil)
	requireIconError(t, w, http.StatusBadRequest, "icon_missing")
}

func TestHostIcon_UploadResizesLargeImages(t *testing.T) {
	e := newHostIconEnv(t, "")
	w := e.uploadIcon(t, iconPNG(t, 2048, 1024))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	stored, err := services.NewHostIconService(e.db).Get(e.hostID(t))
	require.NoError(t, err)
	img, err := png.Decode(bytes.NewReader(stored.Data))
	require.NoError(t, err)
	assert.Equal(t, hosticon.OutputMaxSide, img.Bounds().Dx())
	assert.Equal(t, hosticon.OutputMaxSide/2, img.Bounds().Dy())
}

func (e *hostIconEnv) hostID(t *testing.T) uint {
	t.Helper()
	var host models.ProxyHost
	require.NoError(t, e.db.Where("uuid = ?", e.host.UUID).First(&host).Error)
	return host.ID
}

func TestHostIcon_SelfhstPutStoresLibraryIcon(t *testing.T) {
	e := newHostIconEnv(t, "")
	e.lib.fetchData = iconPNG(t, 16, 16)

	w := e.putJSON(t, map[string]any{"source": "selfhst", "reference": "jellyfin"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	icon := responseIcon(t, w, e.host.UUID)
	assert.Equal(t, "selfhst", icon["source"])
	assert.Equal(t, "jellyfin", icon["source_ref"], "management responses name the library reference")
	assert.Equal(t, []string{"jellyfin"}, e.lib.fetched)
}

func TestHostIcon_SelfhstErrorMapping(t *testing.T) {
	tests := []struct {
		name   string
		ref    string
		err    error
		status int
		code   string
	}{
		{"empty reference", "", nil, http.StatusBadRequest, "icon_reference_invalid"},
		{"unknown reference", "nope", hosticon.ErrUnknownReference, http.StatusBadRequest, "icon_reference_invalid"},
		{"download failed", "jellyfin", hosticon.ErrDownloadFailed, http.StatusBadGateway, "icon_download_failed"},
		{"library offline", "jellyfin", hosticon.ErrLibraryUnavailable, http.StatusServiceUnavailable, "icon_library_unavailable"},
		{"bad image", "jellyfin", hosticon.ErrInvalidImage, http.StatusBadRequest, "icon_image_invalid"},
		{"unsupported type", "jellyfin", hosticon.ErrUnsupportedType, http.StatusBadRequest, "icon_type_unsupported"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			e.lib.fetchErr = tt.err
			w := e.putJSON(t, map[string]any{"source": "selfhst", "reference": tt.ref})
			requireIconError(t, w, tt.status, tt.code)
		})
	}
}

func TestHostIcon_PutRejectsSourcesItDoesNotAccept(t *testing.T) {
	tests := map[string]map[string]any{
		"missing source":           {"reference": "jellyfin"},
		"upload uses POST":         {"source": "upload"},
		"unknown source":           {"source": "gif"},
		"foreign field on selfhst": {"source": "selfhst", "reference": "jellyfin", "emoji": "🎁"},
	}
	for name, payload := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			w := e.putJSON(t, payload)
			requireIconError(t, w, http.StatusBadRequest, "icon_source_invalid")
			assert.Empty(t, e.lib.fetched, "no download happens for a refused body")
		})
	}
}

func TestHostIcon_PutMalformedJSONIsSourceInvalid(t *testing.T) {
	e := newHostIconEnv(t, "")
	w := e.do(http.MethodPut, e.iconPath(), strings.NewReader("not json"), "application/json", nil)
	requireIconError(t, w, http.StatusBadRequest, "icon_source_invalid")
}

func TestHostIcon_PutOversizedBodyIs413(t *testing.T) {
	e := newHostIconEnv(t, "")
	body := []byte(`{"source":"emoji","emoji":"` + strings.Repeat("a", maxSmallJSONBodyBytes) + `"}`)
	w := e.do(http.MethodPut, e.iconPath(), bytes.NewReader(body), "application/json", nil)
	requireIconError(t, w, http.StatusRequestEntityTooLarge, "request_too_large")
	assert.Empty(t, e.lib.fetched, "no download happens for an oversized body")
}

func TestHostIcon_UnknownHostIsNotFoundOnEveryManagementRoute(t *testing.T) {
	e := newHostIconEnv(t, "")
	missing := "/api/v1/proxy-hosts/" + uuid.NewString() + "/icon"
	body, contentType := multipartIcon(t, "icon", iconPNG(t, 2, 2))

	for name, call := range map[string]func() *httptest.ResponseRecorder{
		"get":    func() *httptest.ResponseRecorder { return e.do(http.MethodGet, missing, nil, "", nil) },
		"delete": func() *httptest.ResponseRecorder { return e.do(http.MethodDelete, missing, nil, "", nil) },
		"put": func() *httptest.ResponseRecorder {
			return e.do(http.MethodPut, missing, strings.NewReader(`{"source":"selfhst","reference":"x"}`), "application/json", nil)
		},
		"post": func() *httptest.ResponseRecorder {
			return e.do(http.MethodPost, missing, bytes.NewReader(body.Bytes()), contentType, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := call()
			assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		})
	}
}

func TestHostIcon_ResponsesNeverCarryTheIconRowUUID(t *testing.T) {
	e := newHostIconEnv(t, "")
	w := e.uploadIcon(t, iconPNG(t, 4, 4))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var row models.ProxyHostIcon
	require.NoError(t, e.db.Where("proxy_host_id = ?", e.hostID(t)).First(&row).Error)
	assert.NotContains(t, w.Body.String(), row.UUID)
	assert.Contains(t, w.Body.String(), e.host.UUID)
}

func TestHostIcon_ServeHeadersAndConditionalRequest(t *testing.T) {
	e := newHostIconEnv(t, "")
	require.Equal(t, http.StatusOK, e.uploadIcon(t, iconPNG(t, 8, 8)).Code)

	var row models.ProxyHostIcon
	require.NoError(t, e.db.Where("proxy_host_id = ?", e.hostID(t)).First(&row).Error)

	w := e.do(http.MethodGet, e.serveURL(), nil, "", nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "image/png", w.Header().Get("Content-Type"))
	assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "default-src 'none'; sandbox", w.Header().Get("Content-Security-Policy"))
	assert.Equal(t, "private, max-age=86400", w.Header().Get("Cache-Control"))
	assert.Equal(t, `"`+row.SHA256+`"`, w.Header().Get("ETag"))
	assert.Equal(t, row.Data, w.Body.Bytes())

	w = e.do(http.MethodGet, e.serveURL(), nil, "", map[string]string{"If-None-Match": `"` + row.SHA256 + `"`})
	assert.Equal(t, http.StatusNotModified, w.Code)
	assert.Empty(t, w.Body.Bytes())
}

// TestHostIcon_ServeNotFoundIsIdenticalForEveryHiddenCase proves that a host the caller may not open cannot be told
// apart from a host with no image icon, a glyph icon, a disabled host or an unknown UUID.
func TestHostIcon_ServeNotFoundIsIdenticalForEveryHiddenCase(t *testing.T) {
	e := newHostIconEnv(t, "")

	// A passthrough account with nothing granted.
	passthrough := models.User{Email: "guest@example.com", Role: models.RolePassthrough, Enabled: true, PermissionMode: models.PermissionModeDenyAll}
	require.NoError(t, e.db.Create(&passthrough).Error)
	guestHeaders := map[string]string{"X-Test-Role": string(models.RolePassthrough), "X-Test-User": strconv.FormatUint(uint64(passthrough.ID), 10)}

	// The host has a real image, so every 404 below is a policy decision and not a missing row.
	require.Equal(t, http.StatusOK, e.uploadIcon(t, iconPNG(t, 4, 4)).Code)

	cases := map[string]func() *httptest.ResponseRecorder{
		"passthrough without grant": func() *httptest.ResponseRecorder {
			return e.do(http.MethodGet, e.serveURL(), nil, "", guestHeaders)
		},
		"unknown uuid": func() *httptest.ResponseRecorder {
			return e.do(http.MethodGet, "/api/v1/auth/host-icons/"+uuid.NewString(), nil, "", nil)
		},
	}
	var want string
	for name, call := range cases {
		w := call()
		require.Equal(t, http.StatusNotFound, w.Code, name)
		if want == "" {
			want = w.Body.String()
		}
		assert.Equal(t, want, w.Body.String(), name)
	}

	// No icon at all, and a glyph icon with no bytes, both answer the same 404 for an admin.
	require.NoError(t, e.db.Where("proxy_host_id = ?", e.hostID(t)).Delete(&models.ProxyHostIcon{}).Error)
	w := e.do(http.MethodGet, e.serveURL(), nil, "", nil)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, want, w.Body.String(), "no icon")

	glyph := models.ProxyHostIcon{ProxyHostID: e.hostID(t), UUID: uuid.NewString(), Source: models.IconSourceEmoji, Emoji: "🎁"}
	require.NoError(t, e.db.Create(&glyph).Error)
	w = e.do(http.MethodGet, e.serveURL(), nil, "", nil)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, want, w.Body.String(), "glyph icon")
}

func TestHostIcon_ServeAccessRulesByRole(t *testing.T) {
	e := newHostIconEnv(t, "")
	require.Equal(t, http.StatusOK, e.uploadIcon(t, iconPNG(t, 4, 4)).Code)

	// Admin and user roles may read any host's icon.
	for _, role := range []models.UserRole{models.RoleAdmin, models.RoleUser} {
		w := e.do(http.MethodGet, e.serveURL(), nil, "", map[string]string{"X-Test-Role": string(role)})
		assert.Equal(t, http.StatusOK, w.Code, string(role))
	}

	// A passthrough account gets the icon only when granted, and only while the host is enabled.
	guest := models.User{Email: "family@example.com", Role: models.RolePassthrough, Enabled: true, PermissionMode: models.PermissionModeDenyAll}
	require.NoError(t, e.db.Create(&guest).Error)
	guestHeaders := map[string]string{"X-Test-Role": string(models.RolePassthrough), "X-Test-User": strconv.FormatUint(uint64(guest.ID), 10)}

	w := e.do(http.MethodGet, e.serveURL(), nil, "", guestHeaders)
	assert.Equal(t, http.StatusNotFound, w.Code, "ungranted")

	require.NoError(t, e.db.Model(&guest).Association("PermittedHosts").Append(&e.host))
	w = e.do(http.MethodGet, e.serveURL(), nil, "", guestHeaders)
	assert.Equal(t, http.StatusOK, w.Code, "granted")

	require.NoError(t, e.db.Model(&e.host).Update("enabled", false).Error)
	w = e.do(http.MethodGet, e.serveURL(), nil, "", guestHeaders)
	assert.Equal(t, http.StatusNotFound, w.Code, "granted but disabled")
}

func TestHostIcon_RefusedHostDeleteKeepsIconIntact(t *testing.T) {
	e := newHostIconEnv(t, newRefusingCaddy(t))
	require.Equal(t, http.StatusOK, e.uploadIcon(t, iconPNG(t, 8, 8)).Code)

	var before models.ProxyHostIcon
	require.NoError(t, e.db.Where("proxy_host_id = ?", e.hostID(t)).First(&before).Error)

	// The delete removes the icon with the host, Caddy refuses the new config, and the restore puts both back.
	w := e.do(http.MethodDelete, "/api/v1/proxy-hosts/"+e.host.UUID, nil, "", nil)
	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())

	var after models.ProxyHostIcon
	require.NoError(t, e.db.Where("proxy_host_id = ?", e.hostID(t)).First(&after).Error)
	assert.Equal(t, before.ID, after.ID)
	assert.Equal(t, before.UUID, after.UUID)
	assert.Equal(t, before.SHA256, after.SHA256)
	assert.Equal(t, before.Data, after.Data)

	w = e.do(http.MethodGet, e.serveURL(), nil, "", nil)
	assert.Equal(t, http.StatusOK, w.Code, "the icon still serves after the refused delete")
}

func TestHostIcon_DeletingHostRemovesIcon(t *testing.T) {
	e := newHostIconEnv(t, "")
	require.Equal(t, http.StatusOK, e.uploadIcon(t, iconPNG(t, 4, 4)).Code)

	w := e.do(http.MethodDelete, "/api/v1/proxy-hosts/"+e.host.UUID, nil, "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var count int64
	require.NoError(t, e.db.Model(&models.ProxyHostIcon{}).Count(&count).Error)
	assert.Zero(t, count, "the icon row goes with its host")
}

func TestHostIcon_LibrarySearchResponseAndLimits(t *testing.T) {
	e := newHostIconEnv(t, "")
	e.lib.entries = []hosticon.LibraryEntry{{Reference: "jellyfin", Name: "Jellyfin"}}

	w := e.do(http.MethodGet, "/api/v1/host-icons/library?q=jelly", nil, "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := decodeIconBody(t, w)
	icons := body["icons"].([]any)
	require.Len(t, icons, 1)
	first := icons[0].(map[string]any)
	assert.Equal(t, "jellyfin", first["reference"])
	assert.Equal(t, "Jellyfin", first["name"])
	assert.Equal(t, "https://cdn.example.test/webp/jellyfin.webp", first["preview_url"])
	attribution := body["attribution"].(map[string]any)
	assert.Equal(t, "CC BY 4.0", attribution["license"])
	assert.Equal(t, "https://selfh.st/icons/", attribution["url"])
	assert.Equal(t, 24, e.lib.lastLimit, "default limit")

	for raw, want := range map[string]int{"0": 1, "999": 50, "7": 7, "junk": 24} {
		w = e.do(http.MethodGet, "/api/v1/host-icons/library?q=x&limit="+raw, nil, "", nil)
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, want, e.lib.lastLimit, "limit=%s", raw)
	}
}

func TestHostIcon_LibrarySearchRejectsBadQueries(t *testing.T) {
	tests := map[string]string{
		"empty":           "/api/v1/host-icons/library?q=%20%20",
		"missing":         "/api/v1/host-icons/library",
		"too long":        "/api/v1/host-icons/library?q=" + strings.Repeat("a", 65),
		"control char":    "/api/v1/host-icons/library?q=a%00b",
		"newline in term": "/api/v1/host-icons/library?q=a%0Ab",
	}
	for name, path := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			w := e.do(http.MethodGet, path, nil, "", nil)
			requireIconError(t, w, http.StatusBadRequest, "icon_query_invalid")
		})
	}
}

func TestHostIcon_LibraryUnavailableIs503(t *testing.T) {
	e := newHostIconEnv(t, "")
	e.lib.searchErr = hosticon.ErrLibraryUnavailable
	w := e.do(http.MethodGet, "/api/v1/host-icons/library?q=jelly", nil, "", nil)
	requireIconError(t, w, http.StatusServiceUnavailable, "icon_library_unavailable")
}

// iconRow reads the host's icon row straight from the database, so tests can check which columns a write cleared.
func (e *hostIconEnv) iconRow(t *testing.T) models.ProxyHostIcon {
	t.Helper()
	var icon models.ProxyHostIcon
	require.NoError(t, e.db.Where("proxy_host_id = ?", e.hostID(t)).First(&icon).Error)
	return icon
}

func TestHostIcon_PutLucideStoresGlyphWithLowercaseColours(t *testing.T) {
	e := newHostIconEnv(t, "")

	w := e.putJSON(t, map[string]any{"source": "lucide", "lucide_name": "gift", "fg_color": "#FFFFFF", "bg_color": "#7C3AED"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	icon := responseIcon(t, w, e.host.UUID)
	assert.Equal(t, "lucide", icon["source"])
	assert.Equal(t, "gift", icon["lucide_name"])
	assert.Equal(t, "#ffffff", icon["fg_color"])
	assert.Equal(t, "#7c3aed", icon["bg_color"])
	assert.NotContains(t, icon, "url", "glyph icons have no image URL")

	row := e.iconRow(t)
	assert.Equal(t, models.IconSourceLucide, row.Source)
	assert.Empty(t, row.Data)
	assert.Empty(t, row.SHA256)
	assert.Empty(t, row.SourceRef)
	assert.Empty(t, row.Emoji)
}

func TestHostIcon_PutLucideErrorMapping(t *testing.T) {
	tests := []struct {
		name    string
		payload map[string]any
		code    string
	}{
		{"empty name", map[string]any{"lucide_name": "", "fg_color": "#ffffff", "bg_color": "#000000"}, "icon_lucide_name_invalid"},
		{"name with path", map[string]any{"lucide_name": "../x", "fg_color": "#ffffff", "bg_color": "#000000"}, "icon_lucide_name_invalid"},
		{"short colour", map[string]any{"lucide_name": "gift", "fg_color": "#fff", "bg_color": "#000000"}, "icon_color_invalid"},
		{"css colour", map[string]any{"lucide_name": "gift", "fg_color": "#ffffff", "bg_color": "red;background:url(x)"}, "icon_color_invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			payload := map[string]any{"source": "lucide"}
			for k, v := range tt.payload {
				payload[k] = v
			}
			w := e.putJSON(t, payload)
			requireIconError(t, w, http.StatusBadRequest, tt.code)
		})
	}
}

func TestHostIcon_PutEmojiStoresTrimmedGlyph(t *testing.T) {
	e := newHostIconEnv(t, "")

	w := e.putJSON(t, map[string]any{"source": "emoji", "emoji": "  🍲 "})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	icon := responseIcon(t, w, e.host.UUID)
	assert.Equal(t, "emoji", icon["source"])
	assert.Equal(t, "🍲", icon["emoji"])
	assert.NotContains(t, icon, "url", "emoji icons have no image URL")

	row := e.iconRow(t)
	assert.Equal(t, models.IconSourceEmoji, row.Source)
	assert.Equal(t, "🍲", row.Emoji)
	assert.Empty(t, row.Data)
	assert.Empty(t, row.LucideName)
}

func TestHostIcon_PutEmojiErrorMapping(t *testing.T) {
	tests := map[string]string{
		"empty":           "",
		"plain letter":    "a",
		"two emoji":       "🎁🎁",
		"bidi override":   "\u202e🎁",
		"control char":    "🎁\u0000",
		"over 64 bytes":   strings.Repeat("🎁", 17),
		"whitespace only": "   ",
	}
	for name, emoji := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			w := e.putJSON(t, map[string]any{"source": "emoji", "emoji": emoji})
			requireIconError(t, w, http.StatusBadRequest, "icon_emoji_invalid")
		})
	}
}

func TestHostIcon_PutRejectsFieldsOfAnotherSource(t *testing.T) {
	tests := map[string]map[string]any{
		"lucide carries reference":  {"source": "lucide", "lucide_name": "gift", "fg_color": "#ffffff", "bg_color": "#000000", "reference": "jellyfin"},
		"lucide carries emoji":      {"source": "lucide", "lucide_name": "gift", "fg_color": "#ffffff", "bg_color": "#000000", "emoji": "🎁"},
		"emoji carries reference":   {"source": "emoji", "emoji": "🎁", "reference": "jellyfin"},
		"emoji carries lucide name": {"source": "emoji", "emoji": "🎁", "lucide_name": "gift"},
		"emoji carries colour":      {"source": "emoji", "emoji": "🎁", "bg_color": "#000000"},
		"selfhst carries colour":    {"source": "selfhst", "reference": "jellyfin", "fg_color": "#ffffff"},
	}
	for name, payload := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			w := e.putJSON(t, payload)
			requireIconError(t, w, http.StatusBadRequest, "icon_source_invalid")
			assert.Empty(t, e.lib.fetched)
		})
	}
}

func TestHostIcon_GlyphCRUDCycle(t *testing.T) {
	bodies := map[string]map[string]any{
		"lucide": {"source": "lucide", "lucide_name": "gift", "fg_color": "#ffffff", "bg_color": "#7c3aed"},
		"emoji":  {"source": "emoji", "emoji": "🎁"},
	}
	for source, payload := range bodies {
		t.Run(source, func(t *testing.T) {
			e := newHostIconEnv(t, "")

			w := e.putJSON(t, payload)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Equal(t, source, responseIcon(t, w, e.host.UUID)["source"])

			w = e.do(http.MethodGet, e.iconPath(), nil, "", nil)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Equal(t, source, responseIcon(t, w, e.host.UUID)["source"])

			// A glyph has no bytes, so the serve route answers the same 404 it gives a host with no icon.
			w = e.do(http.MethodGet, e.serveURL(), nil, "", nil)
			requireIconError(t, w, http.StatusNotFound, "icon_not_found")

			w = e.do(http.MethodDelete, e.iconPath(), nil, "", nil)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			w = e.do(http.MethodGet, e.iconPath(), nil, "", nil)
			requireIconError(t, w, http.StatusNotFound, "icon_not_found")
		})
	}
}

func TestHostIcon_SwitchingImageToGlyphClearsImageColumns(t *testing.T) {
	e := newHostIconEnv(t, "")
	require.Equal(t, http.StatusOK, e.uploadIcon(t, iconPNG(t, 8, 8)).Code)
	before := e.iconRow(t)
	require.NotEmpty(t, before.Data)

	w := e.putJSON(t, map[string]any{"source": "emoji", "emoji": "🎁"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	row := e.iconRow(t)
	assert.Equal(t, models.IconSourceEmoji, row.Source)
	assert.Empty(t, row.Data, "the upload bytes are cleared")
	assert.Empty(t, row.SHA256, "the upload's hash is cleared")
	assert.Equal(t, before.UUID, row.UUID, "the icon row is replaced in place, keeping its identity")

	w = e.do(http.MethodGet, e.serveURL(), nil, "", nil)
	assert.Equal(t, http.StatusNotFound, w.Code, "a stale image URL is no longer served")
}

func TestHostIcon_SwitchingGlyphToUploadClearsGlyphColumns(t *testing.T) {
	e := newHostIconEnv(t, "")
	w := e.putJSON(t, map[string]any{"source": "lucide", "lucide_name": "gift", "fg_color": "#ffffff", "bg_color": "#000000"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	require.Equal(t, http.StatusOK, e.uploadIcon(t, iconPNG(t, 8, 8)).Code)

	row := e.iconRow(t)
	assert.Equal(t, models.IconSourceUpload, row.Source)
	assert.Empty(t, row.LucideName)
	assert.Empty(t, row.FgColor)
	assert.Empty(t, row.BgColor)
}

// trustingLinkClient returns a link client that can reach a loopback TLS test server. Only the test swaps in this
// client: production clients keep the default SSRF rules, and the dial guards still apply to loopback here.
func trustingLinkClient(t *testing.T, server *httptest.Server) *http.Client {
	t.Helper()
	client := network.NewSafeHTTPClient(network.WithTimeout(5*time.Second), network.WithAllowLocalhost())
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return client
}

// newLinkServer starts an HTTPS test server that answers every request with status and body.
func newLinkServer(t *testing.T, status int, body []byte) *httptest.Server {
	t.Helper()
	server, _ := newCountingLinkServer(t, status, body)
	return server
}

// newCountingLinkServer is newLinkServer that also counts the requests it answers, so a test can prove none arrived.
func newCountingLinkServer(t *testing.T, status int, body []byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

// useLinkServer points the env's link fetches at server, trusting its certificate. The URL validator is relaxed to
// allow the loopback literal only; the production client still refuses it at dial time if validation were bypassed.
func (e *hostIconEnv) useLinkServer(t *testing.T, server *httptest.Server) {
	t.Helper()
	e.handler.linkClient = trustingLinkClient(t, server)
	e.handler.linkValidate = func(rawURL string) (string, error) {
		return security.ValidateExternalURL(rawURL, security.WithAllowLocalhost())
	}
}

func TestHostIcon_LinkFetchStoresNormalizedImageAsUpload(t *testing.T) {
	e := newHostIconEnv(t, "")
	server := newLinkServer(t, http.StatusOK, iconPNG(t, 16, 16))
	e.useLinkServer(t, server)

	w := e.putJSON(t, map[string]any{"source": "link", "url": server.URL + "/icon.png"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	icon := responseIcon(t, w, e.host.UUID)
	assert.Equal(t, "upload", icon["source"], "a link is stored exactly like an upload")
	assert.NotContains(t, icon, "source_ref", "nothing is remembered for a later re-fetch")

	row := e.iconRow(t)
	assert.Equal(t, models.IconSourceUpload, row.Source)
	assert.Empty(t, row.SourceRef)
	_, err := png.Decode(bytes.NewReader(row.Data))
	require.NoError(t, err, "stored bytes are the re-encoded PNG")
	assert.Empty(t, e.lib.fetched, "the selfh.st library is not consulted for a link")
}

func TestHostIcon_LinkRejectsNonHTTPSURLsBeforeAnyRequest(t *testing.T) {
	tests := map[string]string{
		"plain http":  "http://cdn.example.test/icon.png",
		"ftp scheme":  "ftp://cdn.example.test/icon.png",
		"file scheme": "file:///etc/passwd",
	}
	for name, rawURL := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			server := newLinkServer(t, http.StatusOK, iconPNG(t, 4, 4))
			e.useLinkServer(t, server)
			w := e.putJSON(t, map[string]any{"source": "link", "url": rawURL})
			requireIconError(t, w, http.StatusBadRequest, "icon_link_invalid")
			assert.Contains(t, w.Body.String(), "https", "the refusal names the allowed scheme")
			assert.Zero(t, e.iconRowCount(t), "no icon is written")
		})
	}
}

func TestHostIcon_LinkRejectsMalformedURLs(t *testing.T) {
	tests := map[string]string{
		"empty":        "",
		"unparseable":  "https://%zz/icon.png",
		"no host":      "https:///icon.png",
		"control char": "https://cdn.example.test/\x7ficon.png",
	}
	for name, rawURL := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			w := e.putJSON(t, map[string]any{"source": "link", "url": rawURL})
			requireIconError(t, w, http.StatusBadRequest, "icon_link_invalid")
		})
	}
}

func TestHostIcon_LinkRejectsFieldsOfAnotherSource(t *testing.T) {
	tests := map[string]map[string]any{
		"link carries reference": {"source": "link", "url": "https://cdn.example.test/i.png", "reference": "jellyfin"},
		"link carries lucide":    {"source": "link", "url": "https://cdn.example.test/i.png", "lucide_name": "gift"},
		"link carries emoji":     {"source": "link", "url": "https://cdn.example.test/i.png", "emoji": "🎁"},
		"selfhst carries url":    {"source": "selfhst", "reference": "jellyfin", "url": "https://cdn.example.test/i.png"},
		"lucide carries url":     {"source": "lucide", "lucide_name": "gift", "fg_color": "#ffffff", "bg_color": "#000000", "url": "https://cdn.example.test/i.png"},
		"emoji carries url":      {"source": "emoji", "emoji": "🎁", "url": "https://cdn.example.test/i.png"},
	}
	for name, payload := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			w := e.putJSON(t, payload)
			requireIconError(t, w, http.StatusBadRequest, "icon_source_invalid")
			assert.Empty(t, e.lib.fetched)
		})
	}
}

func TestHostIcon_LinkNon200IsDownloadFailure(t *testing.T) {
	e := newHostIconEnv(t, "")
	server := newLinkServer(t, http.StatusNotFound, []byte("gone"))
	e.useLinkServer(t, server)

	w := e.putJSON(t, map[string]any{"source": "link", "url": server.URL + "/missing.png"})
	requireIconError(t, w, http.StatusBadGateway, "icon_download_failed")
}

func TestHostIcon_LinkOversizedBodyIsTooLarge(t *testing.T) {
	e := newHostIconEnv(t, "")
	server := newLinkServer(t, http.StatusOK, paddedPNG(t, int(hosticon.MaxUploadBytes)+1))
	e.useLinkServer(t, server)

	w := e.putJSON(t, map[string]any{"source": "link", "url": server.URL + "/big.png"})
	requireIconError(t, w, http.StatusRequestEntityTooLarge, "icon_too_large")
	assert.Zero(t, e.iconRowCount(t), "no icon is written")
}

func TestHostIcon_LinkNonImageBodyIsRefused(t *testing.T) {
	e := newHostIconEnv(t, "")
	server := newLinkServer(t, http.StatusOK, []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	e.useLinkServer(t, server)

	w := e.putJSON(t, map[string]any{"source": "link", "url": server.URL + "/icon.svg"})
	requireIconError(t, w, http.StatusBadRequest, "icon_type_unsupported")
}

func TestHostIcon_LinkToLoopbackIsRefusedByProductionClient(t *testing.T) {
	e := newHostIconEnv(t, "")
	// Default validation and client are both production defaults: a loopback TLS server is never reached. The
	// validator now refuses the loopback literal before any connection, so this is a 400 rather than a dial-time 502.
	server := newLinkServer(t, http.StatusOK, iconPNG(t, 4, 4))

	w := e.putJSON(t, map[string]any{"source": "link", "url": server.URL + "/icon.png"})
	requireIconError(t, w, http.StatusBadRequest, "icon_link_invalid")
	assert.Zero(t, e.iconRowCount(t), "no icon is written")
}

// iconRowCount returns how many icon rows the host has: zero when no icon was written.
func (e *hostIconEnv) iconRowCount(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, e.db.Model(&models.ProxyHostIcon{}).Where("proxy_host_id = ?", e.hostID(t)).Count(&count).Error)
	return count
}

// linkPreviewPath is the POST route that downloads and normalizes an icon link for the crop step.
const linkPreviewPath = "/api/v1/host-icons/link-preview"

// postPreview sends a link preview request. A []byte payload is sent as the raw body, anything else as JSON.
func (e *hostIconEnv) postPreview(t *testing.T, payload any) *httptest.ResponseRecorder {
	t.Helper()
	raw, ok := payload.([]byte)
	if !ok {
		var err error
		raw, err = json.Marshal(payload)
		require.NoError(t, err)
	}
	return e.do(http.MethodPost, linkPreviewPath, bytes.NewReader(raw), "application/json", nil)
}

// allIconRowCount counts every icon row, for any host: zero proves a preview stored nothing.
func (e *hostIconEnv) allIconRowCount(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, e.db.Model(&models.ProxyHostIcon{}).Count(&count).Error)
	return count
}

func TestHostIconLinkPreview_ReturnsNormalizedPNGDataURL(t *testing.T) {
	e := newHostIconEnv(t, "")
	server := newLinkServer(t, http.StatusOK, iconPNG(t, 600, 300))
	e.useLinkServer(t, server)

	w := e.postPreview(t, map[string]any{"url": server.URL + "/icon.png"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	dataURL, ok := decodeIconBody(t, w)["data_url"].(string)
	require.True(t, ok, w.Body.String())
	const prefix = "data:image/png;base64,"
	require.True(t, strings.HasPrefix(dataURL, prefix), "data_url is a PNG data URL")
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, prefix))
	require.NoError(t, err)
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	require.NoError(t, err)
	assert.Equal(t, 256, cfg.Width, "normalized to 256 px a side")
	assert.Equal(t, 128, cfg.Height, "aspect ratio kept")

	assert.Zero(t, e.allIconRowCount(t), "a preview stores nothing")
	assert.Empty(t, e.lib.fetched)
}

func TestHostIconLinkPreview_ReencodesJPEGAndWebPAsPNG(t *testing.T) {
	// WebP decoding is covered in the hosticon package; the handler test uses JPEG only.
	e := newHostIconEnv(t, "")
	var jpg bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpg, image.NewNRGBA(image.Rect(0, 0, 16, 16)), nil))
	server := newLinkServer(t, http.StatusOK, jpg.Bytes())
	e.useLinkServer(t, server)

	w := e.postPreview(t, map[string]any{"url": server.URL + "/icon.jpg"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	dataURL, ok := decodeIconBody(t, w)["data_url"].(string)
	require.True(t, ok)
	assert.True(t, strings.HasPrefix(dataURL, "data:image/png;base64,"), "JPEG comes back as PNG")
}

func TestHostIconLinkPreview_DoesNotTouchAnExistingIcon(t *testing.T) {
	e := newHostIconEnv(t, "")
	require.Equal(t, http.StatusOK, e.uploadIcon(t, iconPNG(t, 16, 16)).Code)
	before := e.iconRow(t)

	server := newLinkServer(t, http.StatusOK, iconPNG(t, 32, 32))
	e.useLinkServer(t, server)
	w := e.postPreview(t, map[string]any{"url": server.URL + "/icon.png"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	after := e.iconRow(t)
	assert.Equal(t, before.SHA256, after.SHA256)
	assert.Equal(t, before.Source, after.Source)
	assert.Equal(t, before.Data, after.Data)
	assert.True(t, before.UpdatedAt.Equal(after.UpdatedAt), "the stored icon is not rewritten")
}

func TestHostIconLinkPreview_RejectsNonHTTPSBeforeAnyRequest(t *testing.T) {
	server, hits := newCountingLinkServer(t, http.StatusOK, iconPNG(t, 4, 4))
	host := strings.TrimPrefix(server.URL, "https://")
	tests := map[string]string{
		"plain http":  "http://" + host + "/icon.png",
		"ftp scheme":  "ftp://" + host + "/icon.png",
		"file scheme": "file:///etc/passwd",
	}
	for name, rawURL := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			w := e.postPreview(t, map[string]any{"url": rawURL})
			requireIconError(t, w, http.StatusBadRequest, "icon_link_invalid")
			assert.Equal(t, iconLinkRefusedMessage, decodeIconBody(t, w)["error"], "the refusal names the allowed scheme")
			assert.Zero(t, e.allIconRowCount(t), "no icon is written")
		})
	}
	assert.Zero(t, hits.Load(), "no request reached the server")
}

func TestHostIconLinkPreview_RejectsMalformedURLs(t *testing.T) {
	tests := map[string]string{
		"empty":                "",
		"unparseable":          "https://%zz/icon.png",
		"no host":              "https:///icon.png",
		"control char":         "https://cdn.example.test/\x7ficon.png",
		"embedded credentials": "https://u:p@cdn.example.test/i.png",
	}
	for name, rawURL := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			w := e.postPreview(t, map[string]any{"url": rawURL})
			requireIconError(t, w, http.StatusBadRequest, "icon_link_invalid")
			assert.Equal(t, iconLinkRefusedMessage, decodeIconBody(t, w)["error"])
		})
	}
}

// TestHostIconLinkPreview_RefusalDoesNotLeakValidatorDetail is the regression test for the information leak in the
// old link path: the validator's text named internal hosts, resolved addresses and block reasons. Every refusal must
// answer with the one fixed body.
func TestHostIconLinkPreview_RefusalDoesNotLeakValidatorDetail(t *testing.T) {
	targets := []struct {
		rawURL string
		host   string
	}{
		{"https://127.0.0.1/i.png", "127.0.0.1"},
		{"https://10.0.0.5/i.png", "10.0.0.5"},
		{"https://169.254.169.254/latest/meta-data", "169.254.169.254"},
		{"https://nonexistent.invalid/i.png", "nonexistent.invalid"},
	}
	const wantBody = `{"error":"Icon links must be public https:// addresses","error_code":"icon_link_invalid"}`
	banned := []string{"private", "loopback", "blocked", "detected", "dns"}
	for _, target := range targets {
		t.Run(target.host, func(t *testing.T) {
			e := newHostIconEnv(t, "") // production validator, no test seam
			w := e.postPreview(t, map[string]any{"url": target.rawURL})
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Equal(t, wantBody, w.Body.String(), "body is the fixed refusal and nothing else")

			lower := strings.ToLower(w.Body.String())
			assert.NotContains(t, lower, target.host, "the target host is not echoed")
			for _, word := range banned {
				assert.NotContains(t, lower, word, "the validator's block reason is not echoed")
			}
		})
	}
}

func TestHostIconLinkPreview_RejectsBadBodies(t *testing.T) {
	tests := map[string][]byte{
		"not json":     []byte("not json"),
		"empty object": []byte(`{}`),
		"url is 5":     []byte(`{"url":5}`),
		"url is null":  []byte(`{"url":null}`),
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			w := e.postPreview(t, body)
			requireIconError(t, w, http.StatusBadRequest, "icon_link_invalid")
		})
	}
}

func TestHostIconLinkPreview_OversizedJSONBodyIs413(t *testing.T) {
	e := newHostIconEnv(t, "")
	body := []byte(`{"url":"` + strings.Repeat("a", maxSmallJSONBodyBytes) + `"}`)
	w := e.postPreview(t, body)
	requireIconError(t, w, http.StatusRequestEntityTooLarge, "request_too_large")
}

func TestHostIconLinkPreview_Non200IsDownloadFailure(t *testing.T) {
	e := newHostIconEnv(t, "")
	server := newLinkServer(t, http.StatusNotFound, []byte("gone"))
	e.useLinkServer(t, server)

	w := e.postPreview(t, map[string]any{"url": server.URL + "/missing.png"})
	requireIconError(t, w, http.StatusBadGateway, "icon_download_failed")
}

func TestHostIconLinkPreview_RedirectIsDownloadFailure(t *testing.T) {
	e := newHostIconEnv(t, "")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere.png", http.StatusFound)
	}))
	t.Cleanup(server.Close)
	e.useLinkServer(t, server)

	w := e.postPreview(t, map[string]any{"url": server.URL + "/icon.png"})
	requireIconError(t, w, http.StatusBadGateway, "icon_download_failed")
}

func TestHostIconLinkPreview_TimeoutIsDownloadFailure(t *testing.T) {
	e := newHostIconEnv(t, "")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(server.Close)
	e.useLinkServer(t, server)
	e.handler.linkClient.Timeout = 200 * time.Millisecond

	w := e.postPreview(t, map[string]any{"url": server.URL + "/slow.png"})
	requireIconError(t, w, http.StatusBadGateway, "icon_download_failed")
}

func TestHostIconLinkPreview_SizeBoundary(t *testing.T) {
	tests := map[string]struct {
		total  int
		status int
		code   string
	}{
		"exactly the cap": {int(hosticon.MaxUploadBytes), http.StatusOK, ""},
		"one byte over":   {int(hosticon.MaxUploadBytes) + 1, http.StatusRequestEntityTooLarge, "icon_too_large"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			server := newLinkServer(t, http.StatusOK, paddedPNG(t, tt.total))
			e.useLinkServer(t, server)

			w := e.postPreview(t, map[string]any{"url": server.URL + "/icon.png"})
			if tt.code == "" {
				require.Equal(t, tt.status, w.Code, w.Body.String())
				return
			}
			requireIconError(t, w, tt.status, tt.code)
			assert.Zero(t, e.allIconRowCount(t))
		})
	}
}

func TestHostIconLinkPreview_NonImageBodyIsRefused(t *testing.T) {
	tests := map[string]string{
		"svg with script": `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		"html page":       `<!DOCTYPE html><html><body>hello</body></html>`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			e := newHostIconEnv(t, "")
			server := newLinkServer(t, http.StatusOK, []byte(body))
			e.useLinkServer(t, server)

			w := e.postPreview(t, map[string]any{"url": server.URL + "/icon"})
			requireIconError(t, w, http.StatusBadRequest, "icon_type_unsupported")
		})
	}
}

func TestHostIconLinkPreview_CorruptImageIsInvalid(t *testing.T) {
	e := newHostIconEnv(t, "")
	// The 8-byte signature and the 25-byte IHDR chunk survive; the image data after them does not.
	truncated := iconPNG(t, 4, 4)[:33]
	server := newLinkServer(t, http.StatusOK, truncated)
	e.useLinkServer(t, server)

	w := e.postPreview(t, map[string]any{"url": server.URL + "/icon.png"})
	requireIconError(t, w, http.StatusBadRequest, "icon_image_invalid")
}

func TestHostIconLinkPreview_OversizedDimensionsAreRefused(t *testing.T) {
	e := newHostIconEnv(t, "")
	server := newLinkServer(t, http.StatusOK, iconPNG(t, 2049, 1))
	e.useLinkServer(t, server)

	w := e.postPreview(t, map[string]any{"url": server.URL + "/wide.png"})
	requireIconError(t, w, http.StatusBadRequest, "icon_dimensions_too_large")
}

func TestHostIconLinkPreview_LoopbackRefusedByProductionValidator(t *testing.T) {
	e := newHostIconEnv(t, "") // no useLinkServer: production validator and client
	server, hits := newCountingLinkServer(t, http.StatusOK, iconPNG(t, 4, 4))

	w := e.postPreview(t, map[string]any{"url": server.URL + "/icon.png"})
	requireIconError(t, w, http.StatusBadRequest, "icon_link_invalid")
	assert.Equal(t, iconLinkRefusedMessage, decodeIconBody(t, w)["error"])
	assert.Zero(t, hits.Load(), "no request reached the loopback server")
}

func TestHostIconLinkPreview_CancelledRequestIs499(t *testing.T) {
	e := newHostIconEnv(t, "")
	server, hits := newCountingLinkServer(t, http.StatusOK, iconPNG(t, 4, 4))
	e.useLinkServer(t, server)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	raw, err := json.Marshal(map[string]any{"url": server.URL + "/icon.png"})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, linkPreviewPath, bytes.NewReader(raw)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)

	assert.Equal(t, statusClientClosedRequest, w.Code)
	assert.Empty(t, w.Body.String(), "a client abort gets no body")
	assert.Zero(t, hits.Load(), "the cancelled fetch never reached the server")
}
