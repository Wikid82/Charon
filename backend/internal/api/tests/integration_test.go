// Package tests contains integration tests for the API.
package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/routes"
	"github.com/styxworks/charon/backend/internal/config"
)

// TestIntegration_WAF_BlockAndMonitor exercises middleware behavior and metrics exposure.
// Note: Actual WAF blocking is handled by Coraza at the Caddy layer, not by the API middleware.
// The cerberus middleware only tracks metrics and handles ACL enforcement.
func TestIntegration_WAF_BlockAndMonitor(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Every path config.Load would derive from its relative defaults goes under a temp directory.
	dataDir := t.TempDir()
	t.Setenv("CHARON_DB_PATH", filepath.Join(dataDir, "charon.db"))
	t.Setenv("CHARON_CADDY_CONFIG_DIR", filepath.Join(dataDir, "caddy"))
	t.Setenv("CHARON_IMPORT_DIR", filepath.Join(dataDir, "imports"))
	t.Setenv("CHARON_CROWDSEC_CONFIG_DIR", filepath.Join(dataDir, "crowdsec"))

	// Helper to spin server with given WAF mode
	newServer := func(mode string) *gin.Engine {
		db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{})
		if err != nil {
			t.Fatalf("db open: %v", err)
		}
		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("load cfg: %v", err)
		}
		cfg.Security.WAFMode = mode
		r := gin.New()
		ctx, cancel := context.WithCancel(context.Background())
		reg, err := routes.Register(ctx, r, db, cfg)
		if err != nil {
			cancel()
			t.Fatalf("register: %v", err)
		}
		t.Cleanup(func() {
			cancel()
			waitCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			if err := reg.WaitBackground(waitCtx); err != nil {
				t.Errorf("registration background work: %v", err)
			}
			if sqlDB, err := db.DB(); err == nil {
				_ = sqlDB.Close()
			}
		})
		return r
	}

	// Block mode: cerberus middleware doesn't block requests - that's Coraza's job at the Caddy layer
	// The API middleware only tracks metrics when WAF is enabled
	rBlock := newServer("block")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/remote-servers?test=<script>", http.NoBody)
	w := httptest.NewRecorder()
	rBlock.ServeHTTP(w, req)
	// Request passes through API layer - actual WAF blocking happens at Caddy/Coraza
	// We just verify the middleware doesn't crash and allows the request through to auth check
	// (returns 401 since no auth token is provided)
	if w.Code != http.StatusUnauthorized && w.Code != http.StatusOK {
		t.Fatalf("unexpected status in block mode: %d, expected 401 (auth required)", w.Code)
	}

	// Monitor mode should allow request but still evaluate (log-only)
	rMon := newServer("monitor")
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/remote-servers?test=<script>", http.NoBody)
	w2 := httptest.NewRecorder()
	rMon.ServeHTTP(w2, req2)
	// Same behavior - request passes through to auth check
	if w2.Code != http.StatusUnauthorized && w2.Code != http.StatusOK {
		t.Fatalf("unexpected status in monitor mode: %d, expected 401 (auth required)", w2.Code)
	}

	// Metrics should be exposed
	reqM := httptest.NewRequest(http.MethodGet, "/metrics", http.NoBody)
	wM := httptest.NewRecorder()
	rMon.ServeHTTP(wM, reqM)
	if wM.Code != http.StatusOK {
		t.Fatalf("metrics not served: %d", wM.Code)
	}
	body := wM.Body.String()
	required := []string{"charon_waf_requests_total", "charon_waf_blocked_total", "charon_crowdsec_blocked_total"}
	for _, k := range required {
		if !strings.Contains(body, k) {
			t.Fatalf("missing metric %s in /metrics output", k)
		}
	}
	// The monitored series was removed: a detection-only WAF match leaves no trace in the access log to count.
	if strings.Contains(body, "charon_waf_monitored_total") {
		t.Fatal("unexpected metric charon_waf_monitored_total in /metrics output")
	}
}
