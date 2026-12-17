package database_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/testutil"
)

// TestPragmaParity_TestHelpersMatchProduction fails when a production connection pragma changes without the
// test database helper following it, so tests keep running with the pragmas production uses.
func TestPragmaParity_TestHelpersMatchProduction(t *testing.T) {
	require.Equal(t, database.ConnectionPragmasForTesting(), testutil.ConnectionPragmas())
}
