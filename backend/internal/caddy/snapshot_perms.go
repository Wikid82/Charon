package caddy

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	// configDirMode restricts the Caddy config directory to its owner.
	configDirMode os.FileMode = 0o700
	// snapshotFileMode restricts config snapshots to their owner; they embed provider credentials.
	snapshotFileMode os.FileMode = 0o600
	// snapshotGlob matches the rollback snapshot files written by saveSnapshot.
	snapshotGlob = "config-*.json"
)

// Test hooks for the filesystem calls whose failures cannot be triggered reliably
// (for example, chmod denial is not possible when tests run as root). readDirFunc
// and statFunc are shared with manager.go.
var (
	mkdirAllFunc = os.MkdirAll
	chmodFunc    = os.Chmod
)

// TightenConfigDirPermissions ensures dir exists with owner-only permissions and
// tightens any existing rollback snapshots in it. os.MkdirAll and os.WriteFile never
// change the mode of pre-existing paths, so this runs on every startup to correct
// installs created by earlier versions or images. It is idempotent and only chmods
// entries whose mode differs from the target.
func TightenConfigDirPermissions(dir string) error {
	dir = filepath.Clean(dir)

	if err := mkdirAllFunc(dir, configDirMode); err != nil {
		return fmt.Errorf("ensure caddy config directory: %w", err)
	}
	if err := chmodIfNeeded(dir, configDirMode); err != nil {
		return err
	}

	entries, err := readDirFunc(dir)
	if err != nil {
		return fmt.Errorf("read caddy config directory: %w", err)
	}
	for _, entry := range entries {
		// Only regular files: skips subdirectories and symlinks, so chmod never follows a link out of dir.
		if !entry.Type().IsRegular() {
			continue
		}
		// snapshotGlob is a constant, well-formed pattern, so Match cannot return ErrBadPattern.
		if matched, _ := filepath.Match(snapshotGlob, entry.Name()); !matched {
			continue
		}
		if err := chmodIfNeeded(filepath.Join(dir, entry.Name()), snapshotFileMode); err != nil {
			return err
		}
	}

	return nil
}

// chmodIfNeeded changes path to want only when its permission bits differ.
func chmodIfNeeded(path string, want os.FileMode) error {
	info, err := statFunc(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", filepath.Base(path), err)
	}
	if info.Mode().Perm() == want {
		return nil
	}
	if err := chmodFunc(path, want); err != nil {
		return fmt.Errorf("chmod %s: %w", filepath.Base(path), err)
	}
	return nil
}
