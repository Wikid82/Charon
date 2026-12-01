package routes

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/caddy"
	"github.com/Wikid82/charon/backend/internal/cerberus"
	"github.com/Wikid82/charon/backend/internal/config"
	"github.com/Wikid82/charon/backend/internal/dbmaint"
	"github.com/Wikid82/charon/backend/internal/logger"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/server"
	"github.com/Wikid82/charon/backend/internal/services"
)

// TestRegisterWithDeps_SetsStoredHTTPSSchemesToHTTPOnce starts registration on a database holding an https host and
// an https location without the scheme marker, and expects both set to http, the marker written and one Info line
// with the counts. A plain http host is left as it is.
func TestRegisterWithDeps_SetsStoredHTTPSSchemesToHTTPOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := &bytes.Buffer{}
	logger.Init(false, logs)
	t.Cleanup(func() { logger.Init(false, io.Discard) })

	db, err := gorm.Open(sqlite.Open(isolatedMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.ProxyHost{}, &models.Location{}, &models.Setting{}))
	tlsHost := models.ProxyHost{
		UUID: "scheme-tls", DomainNames: "tls.example.test", ForwardScheme: "https", ForwardHost: "app.lan", ForwardPort: 8443, Enabled: true,
		Locations: []models.Location{{UUID: "scheme-tls-loc", Path: "/api", ForwardScheme: "HTTPS", ForwardHost: "api.lan", ForwardPort: 8443}},
	}
	require.NoError(t, db.Create(&tlsHost).Error)
	plainHost := models.ProxyHost{UUID: "scheme-plain", DomainNames: "plain.example.test", ForwardScheme: "http", ForwardHost: "web.lan", ForwardPort: 8080, Enabled: true}
	require.NoError(t, db.Create(&plainHost).Error)

	frontend := t.TempDir()
	cfg := config.Config{JWTSecret: "test-secret", FrontendDir: frontend}
	router := server.NewRouter(frontend, "", nil)
	caddyManager := caddy.NewManager(caddy.NewClient(cfg.CaddyAdminAPI), db, cfg.CaddyConfigDir, cfg.FrontendDir, cfg.ACMEStaging, cfg.Security)
	cerb := cerberus.New(cfg.Security, db)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	_, err = RegisterWithDeps(ctx, router, db, cfg, caddyManager, cerb, dbmaint.NewGate(), nil)
	require.NoError(t, err)

	schemeOf := func(model any, uuid string) string {
		var scheme string
		require.NoError(t, db.Model(model).Where("uuid = ?", uuid).Pluck("forward_scheme", &scheme).Error)
		return scheme
	}
	assert.Equal(t, "http", schemeOf(&models.ProxyHost{}, "scheme-tls"))
	assert.Equal(t, "http", schemeOf(&models.Location{}, "scheme-tls-loc"))
	assert.Equal(t, "http", schemeOf(&models.ProxyHost{}, "scheme-plain"))

	var markers int64
	require.NoError(t, db.Model(&models.Setting{}).Where("key = ?", services.ForwardSchemeMigrationMarker).Count(&markers).Error)
	assert.Equal(t, int64(1), markers)
	assert.Contains(t, logs.String(), "Upstream scheme set to http for 1 proxy hosts and 1 custom locations")
}
