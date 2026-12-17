package tests

import (
	"fmt"
	"os"
	"testing"
)

// legacyDataDir is the package-relative directory config.Load created when the tests ran with its default
// paths. The tests point every config.Load path at t.TempDir(), so it must stay absent before and after the run.
const legacyDataDir = "data"

func TestMain(m *testing.M) {
	if err := os.RemoveAll(legacyDataDir); err != nil {
		fmt.Fprintf(os.Stderr, "clear stale %s: %v\n", legacyDataDir, err)
		os.Exit(1)
	}
	code := m.Run()
	if _, err := os.Stat(legacyDataDir); err == nil {
		fmt.Fprintf(os.Stderr, "api tests left %s in the package directory\n", legacyDataDir)
		code = 1
	}
	os.Exit(code)
}
