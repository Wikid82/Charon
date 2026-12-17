package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// A duplicate keeps the source's password prompt, and its computed flag follows the copied hash.
func TestCloneForDuplicateCarriesBasicAuthGate(t *testing.T) {
	t.Parallel()
	src := models.ProxyHost{BasicAuthEnabled: true, BasicAuthUsername: "alice"}
	require.NoError(t, src.SetBasicAuthPassword("correct horse"))

	clone := cloneForDuplicate(&src, "copy", "copy.example.com")

	assert.True(t, clone.BasicAuthEnabled)
	assert.Equal(t, "alice", clone.BasicAuthUsername)
	assert.Equal(t, src.BasicAuthPasswordHash, clone.BasicAuthPasswordHash)
	assert.True(t, clone.BasicAuthPasswordSet)
}

func TestCloneForDuplicateWithoutPasswordReportsNoPasswordSet(t *testing.T) {
	t.Parallel()
	src := models.ProxyHost{BasicAuthPasswordSet: true}

	clone := cloneForDuplicate(&src, "copy", "copy.example.com")

	assert.False(t, clone.BasicAuthPasswordSet, "the flag is derived from the hash, not copied as stored")
}
