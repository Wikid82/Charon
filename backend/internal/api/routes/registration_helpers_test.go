package routes

import (
	"context"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/cerberus"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/dbmaint"
	"github.com/styxworks/charon/backend/internal/services"
)

// backgroundWaitTimeout bounds how long a test waits for registration's goroutines to return.
const backgroundWaitTimeout = 10 * time.Second

// RegisterForTest runs Register under a context the helper owns. When t ends the context is cancelled and the
// background goroutines registration started are waited for, so none of them outlives the test's database. Open
// the database before calling it, so this cleanup runs before the database closes.
func RegisterForTest(t testing.TB, router *gin.Engine, db *gorm.DB, cfg config.Config) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	reg, err := Register(ctx, router, db, cfg)
	if err != nil {
		cancel()
		t.Fatalf("register routes: %v", err)
	}
	cancelAndWaitOnCleanup(t, cancel, reg)
}

// RegisterWithDepsForTest runs RegisterWithDeps under a context the helper owns and returns that context's cancel
// function, so a test can end the app context itself. The background goroutines are waited for when t ends, as
// RegisterForTest does.
func RegisterWithDepsForTest(
	t testing.TB,
	router *gin.Engine,
	db *gorm.DB,
	cfg config.Config,
	caddyManager *caddy.Manager,
	cerb *cerberus.Cerberus,
	gate *dbmaint.Gate,
	loader *services.PluginLoaderService,
) (Registered, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	reg, err := RegisterWithDeps(ctx, router, db, cfg, caddyManager, cerb, gate, loader)
	if err != nil {
		cancel()
		t.Fatalf("register routes with deps: %v", err)
	}
	cancelAndWaitOnCleanup(t, cancel, reg)
	return reg, cancel
}

// cancelAndWaitOnCleanup cancels the registration context, then waits for the goroutines it started, when t ends.
// Cancelling again later is harmless.
func cancelAndWaitOnCleanup(t testing.TB, cancel context.CancelFunc, reg Registered) {
	t.Helper()
	t.Cleanup(func() {
		cancel()
		waitCtx, stop := context.WithTimeout(context.Background(), backgroundWaitTimeout)
		defer stop()
		if err := reg.WaitBackground(waitCtx); err != nil {
			t.Errorf("registration background work: %v", err)
		}
	})
}
