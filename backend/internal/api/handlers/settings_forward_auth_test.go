package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/utils"
)

// A public URL change alters sign-in gateway readiness, so every write path re-applies the proxy configuration.
func TestSettingsPublicURL_ReappliesProxyConfig(t *testing.T) {
	t.Run("update setting", func(t *testing.T) {
		db := setupSettingsWave3DB(t)
		mgr := &wave4CaddyManager{}
		h := NewSettingsHandlerWithDeps(db, mgr, &wave4CacheInvalidator{}, nil, "")
		g := gin.New()
		g.Use(func(c *gin.Context) { c.Set("role", "admin"); c.Set("userID", uint(1)); c.Next() })
		g.POST("/settings", h.UpdateSetting)

		req := httptest.NewRequest(http.MethodPost, "/settings",
			strings.NewReader(`{"key":"`+utils.PublicURLSettingKey+`","value":"https://portal.example.com"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		g.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, 1, mgr.calls)
	})

	t.Run("patch config", func(t *testing.T) {
		db := setupSettingsWave3DB(t)
		mgr := &wave4CaddyManager{}
		h := NewSettingsHandlerWithDeps(db, mgr, &wave4CacheInvalidator{}, nil, "")
		w := performPatchConfigRequest(t, h, map[string]any{"app": map[string]any{"public_url": "https://portal.example.com"}})

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, 1, mgr.calls)
	})

	t.Run("refused apply is logged and the write still succeeds", func(t *testing.T) {
		db := setupSettingsWave3DB(t)
		mgr := &wave4CaddyManager{err: errors.New("caddy refused")}
		h := NewSettingsHandlerWithDeps(db, mgr, &wave4CacheInvalidator{}, nil, "")
		g := gin.New()
		g.Use(func(c *gin.Context) { c.Set("role", "admin"); c.Set("userID", uint(1)); c.Next() })
		g.POST("/settings", h.UpdateSetting)

		req := httptest.NewRequest(http.MethodPost, "/settings",
			strings.NewReader(`{"key":"`+utils.PublicURLSettingKey+`","value":"https://portal.example.com"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		g.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, 1, mgr.calls)
	})
}

// No proxy manager is a valid wiring (tests and the emergency path), so the hook does nothing.
func TestSettingsReapplyForPublicURL_NilManagerIsNoOp(t *testing.T) {
	h := &SettingsHandler{}
	assert.NotPanics(t, func() { h.reapplyForPublicURL(context.Background()) })
}
