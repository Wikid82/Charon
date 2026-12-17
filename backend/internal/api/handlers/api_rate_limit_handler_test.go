package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/cerberus"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil"
)

func setupAPIRateLimitHandlerDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(testutil.LegacyMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Setting{}, &models.SecurityAudit{}))
	return db
}

// newAPIRateLimitRouter mounts the handler the way routes.go does: admin role required, body size limited on PUT.
func newAPIRateLimitRouter(t *testing.T, db *gorm.DB, cerb *cerberus.Cerberus) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("role", "admin")
		c.Set("userID", uint(3))
		c.Next()
	})
	h := NewAPIRateLimitHandler(db, cerb)
	router.GET("/api/v1/security/api-rate-limit", h.Get)
	router.PUT("/api/v1/security/api-rate-limit", LimitSmallJSONBody(), h.Put)
	return router
}

func doAPIRateLimit(t *testing.T, router *gin.Engine, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/security/api-rate-limit", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

type apiRateLimitBody struct {
	Enabled   bool `json:"enabled"`
	Requests  int  `json:"requests"`
	WindowSec int  `json:"window_sec"`
	Burst     int  `json:"burst"`
	Sources   struct {
		Requests  string `json:"requests"`
		WindowSec string `json:"window_sec"`
		Burst     string `json:"burst"`
	} `json:"sources"`
	Bounds struct {
		MaxRequests  int `json:"max_requests"`
		MaxWindowSec int `json:"max_window_sec"`
		MaxBurst     int `json:"max_burst"`
	} `json:"bounds"`
}

func decodeAPIRateLimit(t *testing.T, w *httptest.ResponseRecorder) apiRateLimitBody {
	t.Helper()
	var resp apiRateLimitBody
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp), w.Body.String())
	return resp
}

func TestAPIRateLimitHandler_GetReportsBudgetSourcesAndBounds(t *testing.T) {
	db := setupAPIRateLimitHandlerDB(t)
	require.NoError(t, db.Create(&models.Setting{Key: models.SecurityRateLimitWindowSettingKey, Value: "90"}).Error)
	cerb := cerberus.New(config.SecurityConfig{RateLimitMode: "enabled", RateLimitBurst: 15}, db)
	router := newAPIRateLimitRouter(t, db, cerb)

	w := doAPIRateLimit(t, router, http.MethodGet, "")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	resp := decodeAPIRateLimit(t, w)
	assert.True(t, resp.Enabled)
	assert.Equal(t, 100, resp.Requests)
	assert.Equal(t, 90, resp.WindowSec)
	assert.Equal(t, 15, resp.Burst)
	assert.Equal(t, "default", resp.Sources.Requests)
	assert.Equal(t, "setting", resp.Sources.WindowSec)
	assert.Equal(t, "environment", resp.Sources.Burst)
	assert.Equal(t, 100000, resp.Bounds.MaxRequests)
	assert.Equal(t, 86400, resp.Bounds.MaxWindowSec)
	assert.Equal(t, 10000, resp.Bounds.MaxBurst)
}

func TestAPIRateLimitHandler_PutSavesInvalidatesCacheAndAudits(t *testing.T) {
	db := setupAPIRateLimitHandlerDB(t)
	cerb := cerberus.New(config.SecurityConfig{RateLimitMode: "enabled"}, db)
	router := newAPIRateLimitRouter(t, db, cerb)

	w := doAPIRateLimit(t, router, http.MethodPut, `{"requests":120,"window_sec":60,"burst":30}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	resp := decodeAPIRateLimit(t, w)
	assert.Equal(t, 120, resp.Requests)
	assert.Equal(t, "setting", resp.Sources.Requests)
	assert.Equal(t, "setting", resp.Sources.Burst)

	var audit models.SecurityAudit
	require.NoError(t, db.Where("action = ?", "update_api_rate_limit").First(&audit).Error)
	assert.Equal(t, "user:3", audit.Actor)
}

func TestAPIRateLimitHandler_PutNullClearsToDefault(t *testing.T) {
	db := setupAPIRateLimitHandlerDB(t)
	require.NoError(t, db.Create(&models.Setting{Key: models.SecurityRateLimitBurstSettingKey, Value: "30"}).Error)
	cerb := cerberus.New(config.SecurityConfig{RateLimitMode: "enabled"}, db)
	router := newAPIRateLimitRouter(t, db, cerb)
	require.Equal(t, "setting", decodeAPIRateLimit(t, doAPIRateLimit(t, router, http.MethodGet, "")).Sources.Burst)

	w := doAPIRateLimit(t, router, http.MethodPut, `{"burst":null}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	resp := decodeAPIRateLimit(t, w)
	assert.Equal(t, 20, resp.Burst)
	assert.Equal(t, "default", resp.Sources.Burst)
}

func TestAPIRateLimitHandler_PutOmittedFieldIsUnchanged(t *testing.T) {
	db := setupAPIRateLimitHandlerDB(t)
	require.NoError(t, db.Create(&models.Setting{Key: models.SecurityRateLimitRequestsSettingKey, Value: "40"}).Error)
	cerb := cerberus.New(config.SecurityConfig{RateLimitMode: "enabled"}, db)
	router := newAPIRateLimitRouter(t, db, cerb)

	w := doAPIRateLimit(t, router, http.MethodPut, `{"window_sec":30}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	resp := decodeAPIRateLimit(t, w)
	assert.Equal(t, 40, resp.Requests)
	assert.Equal(t, 30, resp.WindowSec)
}

func TestAPIRateLimitHandler_PutRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"above maximum", `{"requests":100001}`},
		{"zero", `{"window_sec":0}`},
		{"burst above maximum", `{"burst":10001}`},
		{"string instead of number", `{"requests":"many"}`},
		{"fractional number", `{"requests":1.5}`},
		{"malformed body", `{"requests":`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupAPIRateLimitHandlerDB(t)
			cerb := cerberus.New(config.SecurityConfig{RateLimitMode: "enabled"}, db)
			router := newAPIRateLimitRouter(t, db, cerb)

			w := doAPIRateLimit(t, router, http.MethodPut, tc.body)

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var body map[string]string
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			assert.NotEmpty(t, body["error"])
			var count int64
			require.NoError(t, db.Model(&models.Setting{}).Count(&count).Error)
			assert.Zero(t, count, "a rejected budget must not persist")
		})
	}
}

func TestAPIRateLimitHandler_PutInvalidValueCarriesErrorCode(t *testing.T) {
	db := setupAPIRateLimitHandlerDB(t)
	cerb := cerberus.New(config.SecurityConfig{RateLimitMode: "enabled"}, db)
	router := newAPIRateLimitRouter(t, db, cerb)

	w := doAPIRateLimit(t, router, http.MethodPut, `{"requests":100001}`)

	require.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "invalid_rate_limit_setting", body["error_code"])
}

func TestAPIRateLimitHandler_PutStorageFailureAnswers500(t *testing.T) {
	db := setupAPIRateLimitHandlerDB(t)
	require.NoError(t, db.Migrator().DropTable(&models.Setting{}))
	cerb := cerberus.New(config.SecurityConfig{RateLimitMode: "enabled"}, nil)
	router := newAPIRateLimitRouter(t, db, cerb)

	w := doAPIRateLimit(t, router, http.MethodPut, `{"requests":10}`)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}
