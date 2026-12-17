package routes_test

import (
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/api/routes"
	"github.com/styxworks/charon/backend/internal/config"
)

func TestEndpointInventory_FrontendCanonicalSaveImportContractsExistInBackend(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(routes.IsolatedMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)

	router := gin.New()
	routes.RegisterForTest(t, router, db, routes.ExportedTestConfig(t, config.Config{JWTSecret: "test-secret"}))
	t.Cleanup(routes.RegisterImportHandler(router, db, routes.ExportedTestConfig(t, config.Config{JWTSecret: "test-secret"}), "echo", "/tmp", "/import/Caddyfile", middleware.NewBrowserOriginGuard(nil), nil).Close)

	assertStrictMethodPathMatrix(t, router.Routes(), backendImportSaveInventoryCanonical(), "backend canonical save/import inventory")
}

func TestEndpointInventory_FrontendParityMatchesCurrentContract(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(routes.IsolatedMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)

	router := gin.New()
	routes.RegisterForTest(t, router, db, routes.ExportedTestConfig(t, config.Config{JWTSecret: "test-secret"}))
	t.Cleanup(routes.RegisterImportHandler(router, db, routes.ExportedTestConfig(t, config.Config{JWTSecret: "test-secret"}), "echo", "/tmp", "/import/Caddyfile", middleware.NewBrowserOriginGuard(nil), nil).Close)

	assertStrictMethodPathMatrix(t, router.Routes(), frontendObservedImportSaveInventory(), "frontend observed save/import inventory")
}

func TestEndpointInventory_FrontendParityDetectsActualMismatch(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(routes.IsolatedMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)

	router := gin.New()
	routes.RegisterForTest(t, router, db, routes.ExportedTestConfig(t, config.Config{JWTSecret: "test-secret"}))
	t.Cleanup(routes.RegisterImportHandler(router, db, routes.ExportedTestConfig(t, config.Config{JWTSecret: "test-secret"}), "echo", "/tmp", "/import/Caddyfile", middleware.NewBrowserOriginGuard(nil), nil).Close)

	contractWithMismatch := append([]endpointInventoryEntry{}, frontendObservedImportSaveInventory()...)
	for i := range contractWithMismatch {
		if contractWithMismatch[i].Path == "/api/v1/import/cancel" {
			contractWithMismatch[i].Method = "POST"
			break
		}
	}

	drift := collectRouteMatrixDrift(router.Routes(), contractWithMismatch)

	assert.Contains(
		t,
		drift,
		"method drift for Import cancel (/api/v1/import/cancel): expected POST, registered methods=[DELETE]",
	)
}
