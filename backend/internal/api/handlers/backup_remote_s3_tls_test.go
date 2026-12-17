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

// postS3Target sends a create request for an S3 target. useSSL and allowUnencrypted
// are written only when set, so the request mirrors what the form sends.
func postS3Target(t *testing.T, router http.Handler, name string, useSSL, allowUnencrypted bool) *httptest.ResponseRecorder {
	t.Helper()
	config := map[string]any{"endpoint": "203.0.113.10:9000", "bucket": "backups"}
	if useSSL {
		config["use_ssl"] = true
	}
	if allowUnencrypted {
		config["allow_unencrypted"] = true
	}
	body, err := json.Marshal(map[string]any{
		"name":   name,
		"type":   "s3",
		"config": config,
		"secrets": map[string]any{
			"access_key_id":     "id",
			"secret_access_key": "secret",
		},
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/remote-targets", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	return resp
}

func TestBackupRemoteHandler_Create_S3TLSOffWithoutOptIn_Returns400WithMessage(t *testing.T) {
	router, db := setupBackupRemoteHandlerTest(t, testEncryptionService(t))

	resp := postS3Target(t, router, "Plain S3", false, false)
	require.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())

	var body map[string]string
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
	assert.Equal(t, `Turn on "Use SSL", or turn on "Allow unencrypted connection" for this destination.`, body["error"])
	assert.Equal(t, "s3_tls_required", body["error_code"])

	var count int64
	require.NoError(t, db.Model(&models.RemoteStorageTarget{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestBackupRemoteHandler_Create_S3TLSOffWithOptIn_Saved(t *testing.T) {
	router, db := setupBackupRemoteHandlerTest(t, testEncryptionService(t))

	resp := postS3Target(t, router, "Opted-in S3", false, true)
	require.Equal(t, http.StatusCreated, resp.Code, resp.Body.String())

	var count int64
	require.NoError(t, db.Model(&models.RemoteStorageTarget{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestBackupRemoteHandler_Create_S3TLSOn_Saved(t *testing.T) {
	router, _ := setupBackupRemoteHandlerTest(t, testEncryptionService(t))

	resp := postS3Target(t, router, "Secure S3", true, false)
	require.Equal(t, http.StatusCreated, resp.Code, resp.Body.String())
}
