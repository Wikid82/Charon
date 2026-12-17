package routes_test

import (
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/routes"
	"github.com/styxworks/charon/backend/internal/config"
)

func TestRegister_StrictSaveRouteMatrixUsedByImportWorkflows(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(routes.IsolatedMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)

	router := gin.New()
	routes.RegisterForTest(t, router, db, routes.ExportedTestConfig(t, config.Config{JWTSecret: "test-secret"}))

	assertStrictMethodPathMatrix(t, router.Routes(), saveRouteMatrixForImportWorkflows(), "save")
}
