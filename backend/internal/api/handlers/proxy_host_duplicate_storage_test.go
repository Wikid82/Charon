package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestProxyHostDuplicateStorageFailureAnswersInternalError refuses the copy's host insert and checks the answer: 500
// with the generic text only, and no driver text.
func TestProxyHostDuplicateStorageFailureAnswersInternalError(t *testing.T) {
	t.Parallel()
	router, db := setupTestRouter(t)

	resp := postCreateChecksPayload(t, router, createChecksPayload("dup-storage.example.com", nil))
	require.Equal(t, http.StatusCreated, resp.Code, resp.Body.String())
	var source models.ProxyHost
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &source))

	require.NoError(t, db.Exec("CREATE TRIGGER refuse_dup_host_insert BEFORE INSERT ON proxy_hosts BEGIN SELECT RAISE(ABORT, 'refused by test'); END;").Error)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/proxy-hosts/"+source.UUID+"/duplicate", bytes.NewReader([]byte("{}")))
	req.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	router.ServeHTTP(out, req)

	require.Equal(t, http.StatusInternalServerError, out.Code, out.Body.String())
	assert.Contains(t, out.Body.String(), "Could not save the proxy host.")
	assert.NotContains(t, out.Body.String(), "refused by test")
}
