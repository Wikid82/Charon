package routes

import (
	"path/filepath"
	"testing"

	"github.com/styxworks/charon/backend/internal/config"
)

// testConfig returns cfg with DatabasePath under t.TempDir() when it is empty, so every file Register
// derives from it (CA keys, backups, logos) lands in a per-test directory.
func testConfig(t *testing.T, cfg config.Config) config.Config {
	t.Helper()
	if cfg.DatabasePath == "" {
		cfg.DatabasePath = filepath.Join(t.TempDir(), "charon.db")
	}
	return cfg
}

func TestTestConfigDefaultsDatabasePathToTempDir(t *testing.T) {
	cfg := testConfig(t, config.Config{JWTSecret: "test-secret"})

	if cfg.JWTSecret != "test-secret" {
		t.Fatalf("JWTSecret changed: %q", cfg.JWTSecret)
	}
	if filepath.Dir(cfg.DatabasePath) == "." || !filepath.IsAbs(cfg.DatabasePath) {
		t.Fatalf("DatabasePath %q is not under a temp directory", cfg.DatabasePath)
	}
}

func TestTestConfigKeepsExplicitDatabasePath(t *testing.T) {
	explicit := filepath.Join(t.TempDir(), "explicit.db")

	cfg := testConfig(t, config.Config{DatabasePath: explicit})

	if cfg.DatabasePath != explicit {
		t.Fatalf("DatabasePath = %q, want %q", cfg.DatabasePath, explicit)
	}
}
