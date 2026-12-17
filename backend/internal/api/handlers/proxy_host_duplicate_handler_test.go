package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// fakeDupApplier stands in for the proxy manager: it counts applies and returns err from each one.
type fakeDupApplier struct {
	err     error
	applied int
	// onApply, when set, runs inside ApplyConfig, after the copy is written and before the handler reloads it.
	onApply func()
}

func (f *fakeDupApplier) ApplyConfig(context.Context) error {
	f.applied++
	if f.onApply != nil {
		f.onApply()
	}
	return f.err
}

func (f *fakeDupApplier) LeftOutHostUUIDs() map[string]struct{} { return nil }

// fakeDupMonitors counts the uptime calls a duplicate must not make.
type fakeDupMonitors struct{ calls int }

func (f *fakeDupMonitors) SyncMonitorForHost(uint) error { f.calls++; return nil }
func (f *fakeDupMonitors) GoSyncAndCheckForHost(uint)    { f.calls++ }
func (f *fakeDupMonitors) RemoveForHost(uint, func() error) error {
	f.calls++
	return nil
}

// dupHandlerEnv is a router with the proxy host routes, a database and fakes for the apply and the uptime monitors.
type dupHandlerEnv struct {
	router  *gin.Engine
	db      *gorm.DB
	applier *fakeDupApplier
	monitor *fakeDupMonitors
}

// newDupHandlerEnv builds the environment for a caller with role ("admin" or "user").
func newDupHandlerEnv(t *testing.T, role string) *dupHandlerEnv {
	t.Helper()
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&models.ProxyHost{}, &models.ProxyHostIcon{}, &models.Location{}, &models.Notification{},
		&models.NotificationProvider{}, &models.Setting{}, &models.RedirectionHost{}, &models.User{},
		&models.UptimeMonitor{}, &models.UptimeHeartbeat{}, &models.ProxyGroup{},
	))
	h := NewProxyHostHandler(db, nil, services.NewNotificationService(db, nil), nil)
	env := &dupHandlerEnv{db: db, applier: &fakeDupApplier{}, monitor: &fakeDupMonitors{}}
	h.caddyManager = env.applier
	h.uptime = env.monitor

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.RoleKey, role)
		c.Next()
	})
	h.RegisterRoutes(r.Group("/api/v1"))
	env.router = r
	return env
}

// seedDupHost stores a host through the create path with the given changes applied.
func (e *dupHandlerEnv) seedDupHost(t *testing.T, mutate func(*models.ProxyHost)) models.ProxyHost {
	t.Helper()
	host := models.ProxyHost{
		UUID: uuid.NewString(), Name: "Plex", DomainNames: "plex.example.com", ForwardScheme: "http",
		ForwardHost: "127.0.0.1", ForwardPort: 32400, Enabled: true,
	}
	if mutate != nil {
		mutate(&host)
	}
	require.NoError(t, services.NewProxyHostService(e.db).Create(&host))
	return host
}

// post sends a duplicate request for uuidStr with body.
func (e *dupHandlerEnv) post(uuidStr, body string) *httptest.ResponseRecorder {
	return e.request(uuidStr, strings.NewReader(body), 0)
}

// request sends a duplicate request. contentLength is set on the request, -1 for a chunked body.
func (e *dupHandlerEnv) request(uuidStr string, body io.Reader, contentLength int64) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/proxy-hosts/"+uuidStr+"/duplicate", body)
	req.Header.Set("Content-Type", "application/json")
	if contentLength == -1 {
		req.ContentLength = -1
		req.TransferEncoding = []string{"chunked"}
	}
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	return w
}

// dupDecode decodes a JSON response body into a generic map.
func dupDecode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return body
}

func TestDuplicateHandler_CreatesDisabledCopyInTheGetShape(t *testing.T) {
	env := newDupHandlerEnv(t, "admin")
	src := env.seedDupHost(t, func(h *models.ProxyHost) { h.ForwardHost = "172.17.0.2" })

	w := env.post(src.UUID, `{"name":"Plex (copy)"}`)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	body := dupDecode(t, w)
	assert.NotEqual(t, src.UUID, body["uuid"])
	assert.Equal(t, "Plex (copy)", body["name"])
	assert.Equal(t, "copy.plex.example.com", body["domain_names"])
	assert.Equal(t, false, body["enabled"])
	assert.Contains(t, body, "locations", "the Get shape preloads the associations")
	assert.NotContains(t, body, "warnings", "a copy never repeats the forward-host warnings")
	assert.Zero(t, env.monitor.calls, "no immediate uptime check for a disabled copy")
	assert.Equal(t, 1, env.applier.applied, "the apply runs once for the copy")
}

func TestDuplicateHandler_BodyFormsThatAreAccepted(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		chunked  bool
		wantName string
	}{
		{name: "absent body", body: ""},
		{name: "chunked empty body", body: "", chunked: true},
		{name: "whitespace body", body: " \n\t "},
		{name: "null", body: "null"},
		{name: "empty object", body: "{}"},
		{name: "name only", body: `{"name":"  Renamed  "}`, wantName: "Renamed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newDupHandlerEnv(t, "admin")
			src := env.seedDupHost(t, nil)

			var w *httptest.ResponseRecorder
			if tt.chunked {
				w = env.request(src.UUID, strings.NewReader(tt.body), -1)
			} else {
				w = env.post(src.UUID, tt.body)
			}

			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			if tt.wantName != "" {
				assert.Equal(t, tt.wantName, dupDecode(t, w)["name"])
			}
		})
	}
}

func TestDuplicateHandler_RefusesBadBodies(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "malformed json", body: `{`},
		{name: "non-string name", body: `{"name":5}`},
		{name: "unknown key", body: `{"domain_names":"x.example.com"}`},
		{name: "trailing data", body: `{} {}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newDupHandlerEnv(t, "admin")
			src := env.seedDupHost(t, nil)
			w := env.post(src.UUID, tt.body)
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "invalid_request")
			assert.Equal(t, 0, env.applier.applied, "a refused body writes nothing")
		})
	}
}

func TestDuplicateHandler_BodyOverTheCapIsTooLarge(t *testing.T) {
	env := newDupHandlerEnv(t, "admin")
	src := env.seedDupHost(t, nil)
	body := strings.Repeat(" ", maxHostRequestBodyBytes+1)
	w := env.post(src.UUID, body)
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), codeRequestTooLarge)
}

func TestDuplicateHandler_UnknownSourceIsNotFound(t *testing.T) {
	env := newDupHandlerEnv(t, "admin")
	w := env.post(uuid.NewString(), "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.JSONEq(t, `{"error":"proxy host not found"}`, w.Body.String())
}

func TestDuplicateHandler_NameUnavailableIsConflict(t *testing.T) {
	env := newDupHandlerEnv(t, "admin")
	src := env.seedDupHost(t, nil)
	for attempt := 1; attempt <= 50; attempt++ {
		label := "copy"
		if attempt > 1 {
			label = "copy-" + strconv.Itoa(attempt)
		}
		require.NoError(t, env.db.Create(&models.ProxyHost{
			UUID: uuid.NewString(), Name: "taken", DomainNames: label + ".plex.example.com", ForwardScheme: "http",
			ForwardHost: "127.0.0.1", ForwardPort: 80, Enabled: true,
		}).Error)
	}

	w := env.post(src.UUID, "")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	body := dupDecode(t, w)
	assert.Equal(t, codeDuplicateNameUnavailable, body["error_code"])
	assert.Equal(t, msgDuplicateNameUnavailable, body["error"])
}

func TestDuplicateHandler_InvalidSourceDomainIsConflict(t *testing.T) {
	env := newDupHandlerEnv(t, "admin")
	src := models.ProxyHost{
		UUID: uuid.NewString(), Name: "legacy", DomainNames: "bad/domain.example.com", ForwardScheme: "http",
		ForwardHost: "127.0.0.1", ForwardPort: 80, Enabled: true,
	}
	require.NoError(t, env.db.Create(&src).Error)

	w := env.post(src.UUID, "")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, codeDuplicateSourceDomainInvalid, dupDecode(t, w)["error_code"])
}

func TestRespondDuplicateError_MapsEachSentinel(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		status   int
		code     string
		handled  bool
		wantBody string
	}{
		{name: "not found", err: gorm.ErrRecordNotFound, status: http.StatusNotFound, handled: true, wantBody: `{"error":"proxy host not found"}`},
		{name: "name unavailable", err: services.ErrDuplicateNameUnavailable, status: http.StatusConflict, code: codeDuplicateNameUnavailable, handled: true},
		{name: "source domain invalid", err: services.ErrDuplicateSourceDomainInvalid, status: http.StatusConflict, code: codeDuplicateSourceDomainInvalid, handled: true},
		{name: "source changed", err: services.ErrDuplicateSourceChanged, status: http.StatusConflict, code: codeDuplicateSourceChanged, handled: true},
		{name: "other errors go to the write mapping", err: errors.New("boom")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/", http.NoBody)

			handled := respondDuplicateError(c, tt.err)
			assert.Equal(t, tt.handled, handled)
			if !handled {
				assert.Zero(t, w.Body.Len(), "an unhandled error must not write a response")
				return
			}
			assert.Equal(t, tt.status, w.Code)
			if tt.wantBody != "" {
				assert.JSONEq(t, tt.wantBody, w.Body.String())
			}
			if tt.code != "" {
				assert.Equal(t, tt.code, dupDecode(t, w)["error_code"])
			}
		})
	}
}

func TestDuplicateHandler_NonAdminGetsTheRedactedShape(t *testing.T) {
	env := newDupHandlerEnv(t, "user")
	src := env.seedDupHost(t, nil)

	w := env.post(src.UUID, "")

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	body := dupDecode(t, w)
	assert.NotContains(t, body, "advanced_config")
	assert.Contains(t, body, "has_advanced_config")
}

func TestDuplicateHandler_NonAdminWithAdvancedConfigIsForbidden(t *testing.T) {
	env := newDupHandlerEnv(t, "user")
	src := env.seedDupHost(t, nil)
	require.NoError(t, env.db.Model(&models.ProxyHost{}).Where("uuid = ?", src.UUID).Update("advanced_config", `{"handler":"headers"}`).Error)

	w := env.post(src.UUID, "")

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, int64(1), dupCountHosts(t, env))
}

func TestDuplicateHandler_RefusedApplyRemovesTheCopy(t *testing.T) {
	env := newDupHandlerEnv(t, "admin")
	src := env.seedDupHost(t, nil)
	env.applier.err = errors.New("caddy refused the configuration")

	w := env.post(src.UUID, "")

	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), codeProxyApplyFailed)
	assert.Equal(t, int64(1), dupCountHosts(t, env), "only the source remains")
}

func TestDuplicateHandler_BumpsTheGatewayDecisionCache(t *testing.T) {
	env := newDupHandlerEnv(t, "admin")
	src := env.seedDupHost(t, nil)
	cache := newForwardAuthDecisionCache(env.db)
	before := cache.generation()

	w := env.post(src.UUID, "")

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Greater(t, cache.generation(), before, "the copy write invalidates cached gateway decisions")
}

func TestDuplicateHandler_GeneratedCaddyConfigIsUnchanged(t *testing.T) {
	env := newDupHandlerEnv(t, "admin")
	src := env.seedDupHost(t, func(h *models.ProxyHost) {
		h.Locations = []models.Location{{UUID: uuid.NewString(), Path: "/api", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 9001}}
	})
	storage := t.TempDir() // one directory for both renders: the generated paths embed it
	before := dupGeneratedConfig(t, env.db, storage)

	w := env.post(src.UUID, "")
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	assert.Equal(t, before, dupGeneratedConfig(t, env.db, storage))
}

// dupGeneratedConfig renders the Caddy configuration from the stored hosts, loaded with the manager's preload chain.
func dupGeneratedConfig(t *testing.T, db *gorm.DB, storageDir string) []byte {
	t.Helper()
	var hosts []models.ProxyHost
	require.NoError(t, db.Preload("Locations").Preload("Certificate").Preload("AccessList").
		Preload("SecurityHeaderProfile").Preload("DNSProvider").Find(&hosts).Error)
	cfg, err := caddy.GenerateConfig(hosts, storageDir, "", "", "", false, false, false, false, false, "", nil, nil, nil, nil, nil)
	require.NoError(t, err)
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	return raw
}

func dupCountHosts(t *testing.T, env *dupHandlerEnv) int64 {
	t.Helper()
	var n int64
	require.NoError(t, env.db.Model(&models.ProxyHost{}).Count(&n).Error)
	return n
}

func TestDuplicateHandler_ReloadFailureAfterCopyIsInternalError(t *testing.T) {
	env := newDupHandlerEnv(t, "admin")
	src := env.seedDupHost(t, nil)
	env.applier.onApply = func() {
		// The copy is already committed. Failing the reload read exercises the handler's 500 after a successful write.
		require.NoError(t, env.db.Callback().Query().Before("gorm:query").Register("test:fail_reload_read", func(tx *gorm.DB) {
			if tx.Statement.Table == "proxy_hosts" {
				_ = tx.AddError(errors.New("injected reload read failure"))
			}
		}))
	}

	w := env.post(src.UUID, "")
	require.NoError(t, env.db.Callback().Query().Remove("test:fail_reload_read"))

	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Equal(t, int64(2), dupCountHosts(t, env), "the copy was written before the reload failed")
}
