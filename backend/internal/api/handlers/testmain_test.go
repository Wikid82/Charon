package handlers

import (
	"os"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/testutil/tmpguard"
)

func TestMain(m *testing.M) {
	if isStubCrowdsec() {
		runStubCrowdsec()
	}
	gin.SetMode(gin.TestMode)
	database.SyncIntegrityCheckForTesting()
	os.Exit(tmpguard.Run(m))
}
