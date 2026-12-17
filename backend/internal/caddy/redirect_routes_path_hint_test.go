package caddy

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/styxworks/charon/backend/internal/logger"
)

func TestClaimRoutes_PathEntrySkipWarnPointsToPathField(t *testing.T) {
	buf := &bytes.Buffer{}
	logger.Init(true, buf)
	t.Cleanup(func() { logger.Init(false, io.Discard) })

	claimed := map[string]bool{}
	domains, _ := claimRoutes("site.example.com/deploy", "", claimed, "proxy_host", "uuid-1")

	assert.Empty(t, domains)
	assert.Contains(t, buf.String(), "Move the path into the host's Path field.")
}

func TestClaimRoutes_PlainInvalidEntrySkipWarnHasNoPathHint(t *testing.T) {
	buf := &bytes.Buffer{}
	logger.Init(true, buf)
	t.Cleanup(func() { logger.Init(false, io.Discard) })

	claimed := map[string]bool{}
	domains, _ := claimRoutes("example.com:8080", "", claimed, "proxy_host", "uuid-2")

	assert.Empty(t, domains)
	assert.NotContains(t, buf.String(), "Move the path into the host's Path field.")
}

func TestResetRecoveryPaths_ReturnsACopy(t *testing.T) {
	paths := ResetRecoveryPaths()
	assert.Equal(t, resetRecoveryPaths, paths)

	paths[0] = "/changed"
	assert.NotEqual(t, "/changed", resetRecoveryPaths[0], "callers cannot change the generator's recovery paths")
}
