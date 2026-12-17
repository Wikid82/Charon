package routes

import (
	"context"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/handlers"
	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/cerberus"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/dbmaint"
	"github.com/styxworks/charon/backend/internal/server"
)

// TestRegisterWithDeps_ReturnsWiredCrowdsecLifecycle pins that the registration hands back the CrowdSec lifecycle
// that the API and the Tier 2 server share. A nil or typed-nil lifecycle would mean the switches are not wired.
func TestRegisterWithDeps_ReturnsWiredCrowdsecLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(isolatedMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)

	frontend := t.TempDir()
	cfg := testConfig(t, config.Config{JWTSecret: "test-secret", FrontendDir: frontend})
	router := server.NewRouter(frontend, "", nil)
	caddyManager := caddy.NewManager(caddy.NewClient(cfg.CaddyAdminAPI), db, cfg.CaddyConfigDir, cfg.FrontendDir, cfg.ACMEStaging, cfg.Security)
	cerb := cerberus.New(cfg.Security, db)
	registered, _ := RegisterWithDepsForTest(t, router, db, cfg, caddyManager, cerb, dbmaint.NewGate(), nil)
	require.NotNil(t, registered.UptimeShutdown)
	require.NotNil(t, registered.CrowdSec, "production registration must wire the CrowdSec lifecycle")
	require.IsType(t, &handlers.CrowdsecHandler{}, registered.CrowdSec)
	require.Equal(t, handlers.LifecycleOrNil(registered.CrowdSec), registered.CrowdSec)
}

// TestRegisterWithDeps_ShutdownStopsWaitingForResetStopAtGrace: a reset stop that never finishes does not hold the
// shutdown past its grace period, and the shutdown drain returns at the bound.
func TestRegisterWithDeps_ShutdownStopsWaitingForResetStopAtGrace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(isolatedMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)

	frontend := t.TempDir()
	cfg := testConfig(t, config.Config{JWTSecret: "test-secret", FrontendDir: frontend})
	router := server.NewRouter(frontend, "", nil)
	caddyManager := caddy.NewManager(caddy.NewClient(cfg.CaddyAdminAPI), db, cfg.CaddyConfigDir, cfg.FrontendDir, cfg.ACMEStaging, cfg.Security)
	cerb := cerberus.New(cfg.Security, db)
	registered, _ := RegisterWithDepsForTest(t, router, db, cfg, caddyManager, cerb, dbmaint.NewGate(), nil)
	h, ok := registered.CrowdSec.(*handlers.CrowdsecHandler)
	require.True(t, ok)

	// The reset counts its stop and no stop ever runs, so the count stays pending.
	require.NoError(t, h.ResetCrowdSecState(func() error { return nil }))
	waitCtx, cancelWait := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelWait()

	start := time.Now()
	err = registered.UptimeShutdown(waitCtx)
	require.ErrorIs(t, err, context.DeadlineExceeded, "the drain reports the grace bound it ran into")
	require.Less(t, time.Since(start), 5*time.Second, "the drain must stop waiting at the grace bound")
}
