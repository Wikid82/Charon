package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/config"
	"github.com/Wikid82/charon/backend/internal/geoip"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/services"
	"github.com/Wikid82/charon/backend/internal/testutil"
)

// TestRegister_ManagementAccessGuardDecidesCountryListWithGeoIP checks the production wiring: the management access
// guard that Register builds judges a country list with the GeoIP service the server runs on. A country list that
// excludes the caller is refused as a lock-out, and the choice is not stored.
func TestRegister_ManagementAccessGuardDecidesCountryListWithGeoIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dbPath := filepath.Join(t.TempDir(), "GeoLite2-Country.mmdb")
	testutil.WriteGeoIPCountryDB(t, dbPath, 1_700_000_000,
		testutil.WithGeoIPDatabaseType("GeoLite2-Country"),
		testutil.WithGeoIPRecordISOCode("US"))
	t.Setenv(geoip.EnvDBPath, dbPath)

	router := gin.New()
	db, err := gorm.Open(sqlite.Open(isolatedMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)
	cfg := config.Config{JWTSecret: "test-secret"}
	cfg.Security.ACLMode = "enabled"
	require.NoError(t, Register(context.Background(), router, db, cfg))

	authSvc := services.NewAuthService(db, cfg)
	admin := &models.User{UUID: uuid.NewString(), APIKey: uuid.NewString(), Email: "admin-mgmt-geo@example.com", Role: models.RoleAdmin, Enabled: true}
	require.NoError(t, db.Create(admin).Error)
	token, err := authSvc.GenerateToken(admin)
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.AccessList{UUID: "geo-guard", Name: "geo-guard", Type: "geo_whitelist", CountryCodes: "DE", Enabled: true}).Error)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/security/management-access", strings.NewReader(`{"list_uuids":["geo-guard"]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(&http.Cookie{Name: "auth_token", Value: token, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	req.RemoteAddr = "192.0.2.10:4242"
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	var body map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "management_access_would_lock_out", body["error_code"])
	stored, err := services.ManagementListUUIDs(db)
	require.NoError(t, err)
	assert.Empty(t, stored, "a refused choice is not stored")
}
