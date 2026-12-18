package handlers

import (
	"context"
	"github.com/styxworks/charon/backend/internal/testutil"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/crowdsec"
	"github.com/styxworks/charon/backend/internal/crowdsec/bouncerkey"
	"github.com/styxworks/charon/backend/internal/models"
)

func TestCrowdsecWave7_ReadAcquisitionConfig_ReadErrorOnDirectory(t *testing.T) {
	tmpDir := t.TempDir()
	acqDir := filepath.Join(tmpDir, "acq")
	require.NoError(t, os.MkdirAll(acqDir, 0o750))

	_, err := readAcquisitionConfig(acqDir)
	require.Error(t, err)
	require.Contains(t, err.Error(), "read acquisition config")
}

func TestCrowdsecWave7_Start_CreateSecurityConfigFailsOnReadOnlyDB(t *testing.T) {

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "crowdsec-readonly.db")

	rwDB := testutil.OpenFileDBAt(t, dbPath)
	require.NoError(t, rwDB.AutoMigrate(&models.SecurityConfig{}, &models.Setting{}))

	sqlDB, err := rwDB.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	roDB := testutil.OpenFileDBReadOnly(t, dbPath)
	t.Cleanup(func() {
		if roSQLDB, sqlErr := roDB.DB(); sqlErr == nil {
			_ = roSQLDB.Close()
		}
	})

	h := newTestCrowdsecHandler(t, roDB, &fakeExec{}, "/bin/false", t.TempDir())

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/crowdsec/start", http.NoBody)

	h.Start(c)

	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.Contains(t, w.Body.String(), "Failed to persist configuration")
}

func TestCrowdsecWave7_EnsureBouncerRegistration_InvalidFileKeyReRegisters(t *testing.T) {
	tmpDir := t.TempDir()
	keyPath := tmpDir + "/bouncer_key"
	require.NoError(t, crowdsec.SaveBouncerKey(keyPath, "invalid-file-key"))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()

	db := setupCrowdDB(t)
	handler := newTestCrowdsecHandler(t, db, &fakeExec{}, "/bin/false", tmpDir)
	redirectLocalKeyChecks(handler, server.URL)
	t.Setenv("CHARON_CROWDSEC_BOUNCER_KEY_PATH", keyPath)

	cfg := models.SecurityConfig{
		UUID: uuid.New().String(),
		Name: "default",
	}
	require.NoError(t, db.Create(&cfg).Error)

	mockCmdExec := new(MockCommandExecutor)
	mockCmdExec.On("Execute", mock.Anything, "cscli", mock.MatchedBy(func(args []string) bool {
		return len(args) >= 2 && args[0] == "bouncers" && args[1] == "delete"
	})).Return([]byte("deleted"), nil)
	mockCmdExec.On("Execute", mock.Anything, "cscli", mock.MatchedBy(func(args []string) bool {
		return len(args) >= 2 && args[0] == "bouncers" && args[1] == "add"
	})).Return([]byte("new-file-key-1234567890"), nil)
	handler.CmdExec = mockCmdExec

	res, err := handler.ensureBouncerRegistration(context.Background())
	require.NoError(t, err)
	require.Equal(t, bouncerkey.OutcomeRegistered, res.Outcome)
	require.Equal(t, "new-file-key-1234567890", res.Key)
	require.Equal(t, "new-file-key-1234567890", bouncerkey.ReadFile(keyPath))
	mockCmdExec.AssertExpectations(t)
}
