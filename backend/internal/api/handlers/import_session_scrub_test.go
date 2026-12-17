package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil"
)

// gatedStoredResult returns the gated import result with its raw JSON carrying the hash, as a stored session has it,
// and the hash itself.
func gatedStoredResult(t *testing.T) (result *caddy.ImportResult, hash string) {
	t.Helper()
	result, hash = gatedImportResult(t)
	result.Hosts[0].RawJSON = `{"handle":[{"handler":"authentication","password":"` + hash + `"}]}`
	return result, hash
}

// assertNoStoredPassword fails when a stored session payload keeps the hash or either password key.
func assertNoStoredPassword(t *testing.T, parsed, hash string) {
	t.Helper()
	assert.NotContains(t, parsed, hash)
	assert.NotContains(t, parsed, `"basic_auth_password_hash"`)
	assert.NotContains(t, parsed, `"raw_json"`)
}

// assertSessionScrubbed loads the session row and checks that its stored payload carries no password.
func assertSessionScrubbed(t *testing.T, db *gorm.DB, uuid, hash string) {
	t.Helper()
	var row models.ImportSession
	require.NoError(t, db.Where("uuid = ?", uuid).First(&row).Error)
	assertNoStoredPassword(t, row.ParsedData, hash)
}

func TestScrubParsedDataRemovesPasswordKeysAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	result, hash := gatedStoredResult(t)
	result.Hosts[0].Warnings = []string{"kept warning"}

	scrubbed := scrubParsedData(string(mustMarshal(result)))

	assertNoStoredPassword(t, scrubbed, hash)
	var got caddy.ImportResult
	require.NoError(t, json.Unmarshal([]byte(scrubbed), &got))
	require.Len(t, got.Hosts, 1)
	assert.Equal(t, "ba.example.com", got.Hosts[0].DomainNames)
	assert.Equal(t, []string{"kept warning"}, got.Hosts[0].Warnings)
	assert.True(t, got.Hosts[0].BasicAuthEnabled)
	assert.Equal(t, "alice", got.Hosts[0].BasicAuthUsername)
}

func TestScrubParsedDataFailsClosedOnUnreadableInput(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"", "not json", "[]", "null"} {
		assert.Empty(t, scrubParsedData(input), "input %q", input)
	}
}

func TestCommitScrubsStoredPasswordFromSession(t *testing.T) {
	testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
		handler, _, mockImport := setupTestHandler(t, tx)
		handler.proxyHostSvc = &recordingProxyHostService{mockProxyHostService: &mockProxyHostService{}}
		result, hash := gatedStoredResult(t)
		mockImport.importResult = result
		handler.importerservice = &mockImporterAdapter{mockImport}
		path := writeUpload(t, handler.importDir, "scrub-commit.caddyfile")
		seedUploadSession(t, handler, "scrub-commit", path)

		w := gatePost(t, handler, "/api/v1/import/commit", map[string]any{
			"session_uuid": "scrub-commit",
			"resolutions":  map[string]string{"ba.example.com": "create"},
		})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		assertSessionScrubbed(t, tx, "scrub-commit", hash)
	})
}

func TestCommitScrubsPasswordFromMountedSessionFill(t *testing.T) {
	testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
		handler, _, mockImport := setupTestHandler(t, tx)
		handler.proxyHostSvc = &recordingProxyHostService{mockProxyHostService: &mockProxyHostService{}}
		mountPath := filepath.Join(handler.importDir, "mounted.caddyfile")
		require.NoError(t, os.WriteFile(mountPath, []byte("ba.example.com { basic_auth {} }"), 0o600))
		handler.mountPath = mountPath
		result, hash := gatedStoredResult(t)
		mockImport.importResult = result
		handler.importerservice = &mockImporterAdapter{mockImport}

		w := gatePost(t, handler, "/api/v1/import/commit", map[string]any{
			"session_uuid": "mount-commit",
			"resolutions":  map[string]string{"ba.example.com": "create"},
		})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		assertSessionScrubbed(t, tx, "mount-commit", hash)
	})
}

func TestCancelScrubsStoredPasswordFromSession(t *testing.T) {
	testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
		handler, _, mockImport := setupTestHandler(t, tx)
		result, hash := gatedStoredResult(t)
		mockImport.importResult = result
		handler.importerservice = &mockImporterAdapter{mockImport}
		path := writeUpload(t, handler.importDir, "scrub-cancel.caddyfile")
		seedUploadSession(t, handler, "scrub-cancel", path)

		router := adminRouter(func(r *gin.Engine) { r.DELETE("/cancel", handler.Cancel) })
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/cancel?session_uuid=scrub-cancel", http.NoBody))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		assertSessionScrubbed(t, tx, "scrub-cancel", hash)
	})
}

func TestSupersedeScrubsExpiredSessionPassword(t *testing.T) {
	t.Parallel()
	db := setupImportTestDB(t)
	importDir := t.TempDir()
	result, hash := gatedStoredResult(t)
	path := writeUpload(t, importDir, "superseded.caddyfile")
	require.NoError(t, db.Create(&models.ImportSession{
		UUID:       "superseded",
		SourceFile: path,
		Status:     "pending",
		ParsedData: string(mustMarshal(result)),
	}).Error)

	require.NoError(t, supersedeUploadSessions(db, importDir, "replacement"))

	var row models.ImportSession
	require.NoError(t, db.Where("uuid = ?", "superseded").First(&row).Error)
	assert.Equal(t, "expired", row.Status)
	assertNoStoredPassword(t, row.ParsedData, hash)
}

func TestSweepScrubsClosedSessionsAndSecondSweepWritesNothing(t *testing.T) {
	t.Parallel()
	db := setupImportTestDB(t)
	importDir := t.TempDir()
	mountPath := filepath.Join(importDir, "mounted.caddyfile")
	require.NoError(t, os.WriteFile(mountPath, []byte("x"), 0o600))
	result, hash := gatedStoredResult(t)
	stored := string(mustMarshal(result))
	now := time.Now()

	rows := []models.ImportSession{
		{UUID: "committed-old", SourceFile: "", Status: "committed", ParsedData: stored},
		{UUID: "mount-committed", SourceFile: mountPath, Status: "committed", ParsedData: stored},
		{UUID: "live", SourceFile: "", Status: "reviewing", ParsedData: stored},
	}
	for i := range rows {
		require.NoError(t, db.Create(&rows[i]).Error)
	}

	require.NoError(t, sweepImportUploads(db, importDir, mountPath, now))

	assertSessionScrubbed(t, db, "committed-old", hash)
	assertSessionScrubbed(t, db, "mount-committed", hash)
	var live models.ImportSession
	require.NoError(t, db.Where("uuid = ?", "live").First(&live).Error)
	assert.Contains(t, live.ParsedData, hash, "a session that still waits for a commit keeps its payload")

	var updates int
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:count_import_session_updates",
		func(tx *gorm.DB) {
			if tx.Statement.Table == "import_sessions" {
				updates++
			}
		}))
	require.NoError(t, sweepImportUploads(db, importDir, mountPath, now))
	assert.Zero(t, updates, "a second sweep finds nothing to scrub")
}

func TestScrubClosedSessionDataSkipsRowWithoutHostSecrets(t *testing.T) {
	t.Parallel()
	db := setupImportTestDB(t)
	// The raw_json key sits outside every host, so the scrub leaves the payload unchanged and the row must not be written.
	stored := string(mustMarshal(map[string]any{
		"hosts":    []any{map[string]any{"domain_names": "plain.example.com"}},
		"raw_json": "note outside the hosts",
	}))
	require.NoError(t, db.Create(&models.ImportSession{
		UUID:       "closed-plain",
		SourceFile: "",
		Status:     "committed",
		ParsedData: stored,
	}).Error)

	var updates int
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:count_scrub_row_updates",
		func(tx *gorm.DB) {
			if tx.Statement.Table == "import_sessions" {
				updates++
			}
		}))
	require.NoError(t, scrubClosedSessionData(db))

	assert.Zero(t, updates, "a closed row with nothing to scrub is not rewritten")
	var row models.ImportSession
	require.NoError(t, db.Where("uuid = ?", "closed-plain").First(&row).Error)
	assert.Equal(t, stored, row.ParsedData)
}
