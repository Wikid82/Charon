package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/services"
)

// A refused forward target in an import commit is reported with the same text the host form shows.
func TestImportCommitReportsARefusedForwardTargetWithTheHostFormText(t *testing.T) {
	t.Parallel()
	handler, mockImport := retentionHandler(t)
	mockImport.importResult = importableHost()
	handler.proxyHostSvc.(*mockProxyHostService).createErr = fmt.Errorf("check: %w", services.ErrForwardTargetAddress)
	path := writeUpload(t, handler.importDir, "forward.caddyfile")
	seedUploadSession(t, handler, "forward-text", path)

	w := postUploadJSON(t, handler, "/commit", map[string]any{"session_uuid": "forward-text", "resolutions": map[string]string{}})

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := decodeBody(t, w)
	errs, ok := body["errors"].([]any)
	require.True(t, ok, "errors is a list")
	require.Len(t, errs, 1)
	assert.Equal(t, "upload.example.com: "+forwardTargetRefusedText, errs[0])
}

func TestHostWriteFailureTextUsesTheForwardTargetMessageForARefusal(t *testing.T) {
	t.Parallel()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	for _, refusal := range []error{services.ErrOrthrusListenerTarget, services.ErrAgentForwardTarget, services.ErrForwardTargetAddress} {
		wrapped := fmt.Errorf("check: %w", refusal)
		assert.Equal(t, forwardTargetRefusedText, hostWriteFailure(c, wrapped))
	}
	assert.Equal(t, "database is locked", hostWriteFailure(c, fmt.Errorf("database is locked")))
}
