package routes_test

import (
	"github.com/styxworks/charon/backend/internal/testutil"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/api/routes"
	"github.com/styxworks/charon/backend/internal/config"
)

func TestRegister_StrictSaveRouteMatrixUsedByImportWorkflows(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db := testutil.OpenMemoryDB(t)

	router := gin.New()
	routes.RegisterForTest(t, router, db, routes.ExportedTestConfig(t, config.Config{JWTSecret: "test-secret"}))

	assertStrictMethodPathMatrix(t, router.Routes(), saveRouteMatrixForImportWorkflows(), "save")
}
