package routes

import (
	"fmt"
	"os"
	"testing"
)

// legacyCAKeysDir is the package-relative directory the CA fixture lands in when a routes test does not point
// DatabasePath at t.TempDir(). It must stay absent before and after the run.
const legacyCAKeysDir = "keys"

func TestMain(m *testing.M) {
	if err := os.RemoveAll(legacyCAKeysDir); err != nil {
		fmt.Fprintf(os.Stderr, "clear stale %s: %v\n", legacyCAKeysDir, err)
		os.Exit(1)
	}
	code := m.Run()
	if _, err := os.Stat(legacyCAKeysDir); err == nil {
		fmt.Fprintf(os.Stderr, "routes tests left %s in the package directory\n", legacyCAKeysDir)
		code = 1
	}
	os.Exit(code)
}
