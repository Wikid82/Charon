package dbmaint

import (
	"os"
	"testing"

	"github.com/Wikid82/charon/backend/internal/testutil/tmpguard"
)

func TestMain(m *testing.M) {
	os.Exit(tmpguard.Run(m))
}
