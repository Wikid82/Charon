package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// importApplyRecorder counts Caddy applies and optionally fails them.
type importApplyRecorder struct {
	calls int
	err   error
}

func (r *importApplyRecorder) ApplyConfig(context.Context) error {
	r.calls++
	return r.err
}

// commitImportedHost runs Commit for one parsed host and returns the response recorder.
func commitImportedHost(t *testing.T, handler *ImportHandler, resolution string) *httptest.ResponseRecorder {
	t.Helper()
	session := models.ImportSession{
		UUID:       "apply-uuid",
		Status:     "reviewing",
		ParsedData: `{"hosts": [{"domain_names": "example.com", "forward_host": "127.0.0.1", "forward_port": 8080}]}`,
	}
	require.NoError(t, handler.db.Create(&session).Error)

	body, err := json.Marshal(map[string]any{
		"session_uuid": "apply-uuid",
		"resolutions":  map[string]string{"example.com": resolution},
	})
	require.NoError(t, err)

	router := gin.New()
	addAdminMiddleware(router)
	router.POST("/import/commit", handler.Commit)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/import/commit", bytes.NewBuffer(body))
	router.ServeHTTP(w, req)
	return w
}

func TestImportHandler_CommitAppliesCaddyConfigAfterWrites(t *testing.T) {
	db := setupImportTestDB(t)
	handler, _, _ := setupTestHandler(t, db)
	applier := &importApplyRecorder{}
	handler.caddyManager = applier

	w := commitImportedHost(t, handler, "import")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, applier.calls, "Commit must apply the Caddy config once after the hosts are written")
}

func TestImportHandler_CommitSkipsApplyWhenNothingWritten(t *testing.T) {
	db := setupImportTestDB(t)
	handler, _, _ := setupTestHandler(t, db)
	applier := &importApplyRecorder{}
	handler.caddyManager = applier

	w := commitImportedHost(t, handler, "skip")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Zero(t, applier.calls)
}

func TestImportHandler_CommitReportsApplyFailure(t *testing.T) {
	db := setupImportTestDB(t)
	handler, _, _ := setupTestHandler(t, db)
	handler.caddyManager = &importApplyRecorder{err: errors.New("caddy refused the config")}

	w := commitImportedHost(t, handler, "import")

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Contains(t, w.Body.String(), "caddy refused the config")
}

func TestNewImportHandlerWithDeps_TypedNilManagerIsNoApplier(t *testing.T) {
	db := setupImportTestDB(t)
	handler := NewImportHandlerWithDeps(db, "echo", t.TempDir(), "", nil, nil)
	assert.Nil(t, handler.caddyManager)
}
