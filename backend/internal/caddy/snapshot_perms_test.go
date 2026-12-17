package caddy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/config"
)

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	return info.Mode().Perm()
}

func TestManager_SaveSnapshot_WritesOwnerOnlyMode(t *testing.T) {
	tmp := t.TempDir()
	manager := NewManager(nil, nil, tmp, "", false, config.SecurityConfig{})

	path, err := manager.saveSnapshot(&Config{})
	require.NoError(t, err)

	assert.Equal(t, os.FileMode(0o600), modeOf(t, path))
}

func TestTightenConfigDirPermissions_TightensLooseModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "caddy")
	require.NoError(t, os.Mkdir(dir, 0o755)) //nolint:gosec // G301: intentionally loose fixture; TightenConfigDirPermissions must correct it
	require.NoError(t, os.Chmod(dir, 0o755)) //nolint:gosec // G302: intentionally loose fixture; TightenConfigDirPermissions must correct it

	snapA := filepath.Join(dir, "config-1700000000.json")
	snapB := filepath.Join(dir, "config-1700000001.json")
	other := filepath.Join(dir, "notes.json")
	require.NoError(t, os.WriteFile(snapA, []byte("{}"), 0o644))    //nolint:gosec // G306: intentionally loose fixture; TightenConfigDirPermissions must correct it
	require.NoError(t, os.WriteFile(snapB, []byte("{}"), 0o666))    //nolint:gosec // G306: intentionally world-writable fixture; TightenConfigDirPermissions must correct it
	require.NoError(t, os.WriteFile(other, []byte("{}"), 0o644))    //nolint:gosec // G306: intentionally loose fixture outside the snapshot pattern; must be left unchanged
	require.NoError(t, os.Chmod(snapB, 0o666))                      //nolint:gosec // G302: intentionally world-writable fixture; TightenConfigDirPermissions must correct it
	require.NoError(t, os.Mkdir(filepath.Join(dir, "data"), 0o755)) //nolint:gosec // G301: intentionally loose fixture outside the snapshot pattern; must be left unchanged

	require.NoError(t, TightenConfigDirPermissions(dir))

	assert.Equal(t, os.FileMode(0o700), modeOf(t, dir))
	assert.Equal(t, os.FileMode(0o600), modeOf(t, snapA))
	assert.Equal(t, os.FileMode(0o600), modeOf(t, snapB))
	// Files outside the snapshot naming pattern are left alone.
	assert.Equal(t, os.FileMode(0o644), modeOf(t, other))
	assert.Equal(t, os.FileMode(0o755), modeOf(t, filepath.Join(dir, "data")))
}

func TestTightenConfigDirPermissions_SkipsSymlinkedSnapshots(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "target.json")
	require.NoError(t, os.WriteFile(target, []byte("{}"), 0o644)) //nolint:gosec // G306: intentionally loose symlink target; the symlink must be skipped, not chmod'ed
	link := filepath.Join(dir, "config-1.json")
	require.NoError(t, os.Symlink(target, link))

	require.NoError(t, TightenConfigDirPermissions(dir))

	// The symlink target lives outside the config directory and must not be chmod'ed through the link.
	assert.Equal(t, os.FileMode(0o644), modeOf(t, target))
}

func TestTightenConfigDirPermissions_NoOpWhenAlreadyCorrect(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o700)) //nolint:gosec // G302: false positive; 0o700 is already the tight config dir mode, the call only sets the mode under test
	snap := filepath.Join(dir, "config-1.json")
	require.NoError(t, os.WriteFile(snap, []byte("{}"), 0o600))

	require.NoError(t, TightenConfigDirPermissions(dir))
	require.NoError(t, TightenConfigDirPermissions(dir)) // idempotent

	assert.Equal(t, os.FileMode(0o700), modeOf(t, dir))
	assert.Equal(t, os.FileMode(0o600), modeOf(t, snap))
}

func TestTightenConfigDirPermissions_CreatesMissingDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing", "caddy")

	require.NoError(t, TightenConfigDirPermissions(dir))

	assert.Equal(t, os.FileMode(0o700), modeOf(t, dir))
}

func TestTightenConfigDirPermissions_ErrorsWhenPathIsFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "caddy")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))

	err := TightenConfigDirPermissions(file)
	assert.Error(t, err)
}

var errInjected = errors.New("injected failure")

func TestTightenConfigDirPermissions_ReturnsMkdirAllError(t *testing.T) {
	orig := mkdirAllFunc
	t.Cleanup(func() { mkdirAllFunc = orig })
	mkdirAllFunc = func(string, os.FileMode) error { return errInjected }

	err := TightenConfigDirPermissions(filepath.Join(t.TempDir(), "caddy"))

	require.ErrorIs(t, err, errInjected)
	assert.ErrorContains(t, err, "ensure caddy config directory")
}

func TestTightenConfigDirPermissions_ReturnsDirStatError(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "caddy")
	require.NoError(t, os.Mkdir(dir, 0o700))

	orig := statFunc
	t.Cleanup(func() { statFunc = orig })
	statFunc = func(name string) (os.FileInfo, error) {
		if name == dir {
			return nil, errInjected
		}
		return os.Stat(name)
	}

	err := TightenConfigDirPermissions(dir)

	require.ErrorIs(t, err, errInjected)
	assert.ErrorContains(t, err, "stat caddy")
}

func TestTightenConfigDirPermissions_ReturnsDirChmodError(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "caddy")
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.Chmod(dir, 0o755)) //nolint:gosec // G302: intentionally loose; differs from configDirMode so chmod is attempted

	orig := chmodFunc
	t.Cleanup(func() { chmodFunc = orig })
	chmodFunc = func(string, os.FileMode) error { return errInjected }

	err := TightenConfigDirPermissions(dir)

	require.ErrorIs(t, err, errInjected)
	assert.ErrorContains(t, err, "chmod caddy")
}

func TestTightenConfigDirPermissions_ReturnsReadDirError(t *testing.T) {
	orig := readDirFunc
	t.Cleanup(func() { readDirFunc = orig })
	readDirFunc = func(string) ([]os.DirEntry, error) { return nil, errInjected }

	err := TightenConfigDirPermissions(t.TempDir())

	require.ErrorIs(t, err, errInjected)
	assert.ErrorContains(t, err, "read caddy config directory")
}

func TestTightenConfigDirPermissions_ReturnsSnapshotStatError(t *testing.T) {
	dir := t.TempDir()
	snap := filepath.Join(dir, "config-1.json")
	require.NoError(t, os.WriteFile(snap, []byte("{}"), 0o600))

	orig := statFunc
	t.Cleanup(func() { statFunc = orig })
	statFunc = func(name string) (os.FileInfo, error) {
		if name == snap {
			return nil, errInjected
		}
		return os.Stat(name)
	}

	err := TightenConfigDirPermissions(dir)

	require.ErrorIs(t, err, errInjected)
	assert.ErrorContains(t, err, "stat config-1.json")
}

func TestTightenConfigDirPermissions_ReturnsSnapshotChmodError(t *testing.T) {
	dir := t.TempDir()
	snap := filepath.Join(dir, "config-1.json")
	require.NoError(t, os.WriteFile(snap, []byte("{}"), 0o644)) //nolint:gosec // G306: intentionally loose fixture; must differ from snapshotFileMode to exercise the chmod error path
	require.NoError(t, os.Chmod(snap, 0o644))                   //nolint:gosec // G302: intentionally loose; differs from snapshotFileMode so chmod is attempted

	orig := chmodFunc
	t.Cleanup(func() { chmodFunc = orig })
	chmodFunc = func(name string, mode os.FileMode) error {
		if name == snap {
			return errInjected
		}
		return os.Chmod(name, mode)
	}

	err := TightenConfigDirPermissions(dir)

	require.ErrorIs(t, err, errInjected)
	assert.ErrorContains(t, err, "chmod config-1.json")
}
