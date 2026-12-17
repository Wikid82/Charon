package services

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
)

// captureWarnings routes the shared logger to a buffer for the duration of one test. Tests using it must not run in
// parallel, because the logger is process-wide.
func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	logger.Init(true, buf)
	t.Cleanup(func() { logger.Init(false, io.Discard) })
	return buf
}

func TestWarnInvalidStoredDomainNames_PathEntryPointsToPathField(t *testing.T) {
	db := setupProxyHostTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.RedirectionHost{}))
	require.NoError(t, db.Create(&models.ProxyHost{UUID: "legacy-path", DomainNames: "site.example.com/deploy", ForwardHost: "10.0.0.1", ForwardPort: 80}).Error)
	buf := captureWarnings(t)

	flagged := WarnInvalidStoredDomainNames(db)

	assert.Equal(t, 1, flagged)
	assert.Contains(t, buf.String(), "Move the path into the host's Path field.")
}

func TestWarnInvalidStoredDomainNames_SchemeEntryOmitsPathHint(t *testing.T) {
	db := setupProxyHostTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.RedirectionHost{}))
	require.NoError(t, db.Create(&models.ProxyHost{UUID: "legacy-port", DomainNames: "example.com:8080", ForwardHost: "10.0.0.1", ForwardPort: 80}).Error)
	buf := captureWarnings(t)

	assert.Equal(t, 1, WarnInvalidStoredDomainNames(db))
	assert.NotContains(t, buf.String(), "Move the path into the host's Path field.")
}
