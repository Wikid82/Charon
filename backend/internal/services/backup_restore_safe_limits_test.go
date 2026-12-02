package services

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// limitsTestEntry is one zip entry written by writeLimitsArchive.
type limitsTestEntry struct {
	name string
	data []byte
}

// writeLimitsArchive writes a zip named filename into svc.BackupDir. A non-nil
// manifest is written first as manifest.json; nil writes a legacy archive.
func writeLimitsArchive(t *testing.T, svc *BackupService, filename string, entries []limitsTestEntry, manifest *BackupManifest) {
	t.Helper()
	require.NoError(t, os.MkdirAll(svc.BackupDir, 0o700))
	out, err := os.Create(filepath.Join(svc.BackupDir, filename)) // #nosec G304 -- test-controlled path
	require.NoError(t, err)
	w := zip.NewWriter(out)
	write := func(name string, data []byte) {
		entry, createErr := w.Create(name)
		require.NoError(t, createErr)
		_, writeErr := entry.Write(data)
		require.NoError(t, writeErr)
	}
	if manifest != nil {
		raw, marshalErr := json.Marshal(manifest)
		require.NoError(t, marshalErr)
		write("manifest.json", raw)
	}
	for _, e := range entries {
		write(e.name, e.data)
	}
	require.NoError(t, w.Close())
	require.NoError(t, out.Close())
}

// limitsManifest describes entries as a v2 manifest with correct sizes and checksums.
func limitsManifest(entries []limitsTestEntry) *BackupManifest {
	manifest := &BackupManifest{
		FormatVersion: 2,
		CreatedAt:     time.Now().UTC(),
		AppVersion:    "test",
		BackupType:    "manual",
		DatabaseName:  "charon.db",
	}
	for _, e := range entries {
		sum := sha256.Sum256(e.data)
		manifest.Contents = append(manifest.Contents, ManifestEntry{
			Path:   e.name,
			Size:   int64(len(e.data)),
			SHA256: hex.EncodeToString(sum[:]),
		})
	}
	return manifest
}

// limitsDatabaseBytes returns the bytes of the live test database.
func limitsDatabaseBytes(t *testing.T, svc *BackupService) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(svc.DataDir, svc.DatabaseName)) // #nosec G304 -- test-controlled path
	require.NoError(t, err)
	return data
}

func TestRestoreLimits_ArchiveAtTheLimitsIsAccepted(t *testing.T) {
	svc := newHardeningTestService(t)
	db := limitsDatabaseBytes(t, svc)
	entries := []limitsTestEntry{{name: "charon.db", data: db}}

	// Two files (manifest and database) against an entry limit of two, and a
	// total equal to the declared sizes.
	shrinkArchiveLimits(t, int64(len(db)), 2, 8*1024*1024)
	writeLimitsArchive(t, svc, "at-limits.zip", entries, limitsManifest(entries))

	result, err := svc.ValidateBackup("at-limits.zip", "")
	require.NoError(t, err)
	assert.True(t, result.Valid)
}

func TestRestoreLimits_ArchiveWithTooManyFilesIsRefusedBeforeReading(t *testing.T) {
	svc := newHardeningTestService(t)
	db := limitsDatabaseBytes(t, svc)
	entries := []limitsTestEntry{
		{name: "charon.db", data: db},
		{name: "caddy/extra.txt", data: []byte("extra")},
	}
	shrinkArchiveLimits(t, 1<<30, 2, 8*1024*1024)
	writeLimitsArchive(t, svc, "too-many.zip", entries, limitsManifest(entries))

	before := countBackupDirFiles(t, svc)
	_, err := svc.RestoreBackupSafe("too-many.zip", "")
	require.ErrorContains(t, err, "backup archive holds more than 2 files")
	assert.Equal(t, before, countBackupDirFiles(t, svc), "no safety backup is created for a refused archive")
}

func TestRestoreLimits_ManifestOverItsSizeLimitIsRefused(t *testing.T) {
	svc := newHardeningTestService(t)
	db := limitsDatabaseBytes(t, svc)
	entries := []limitsTestEntry{{name: "charon.db", data: db}}
	shrinkArchiveLimits(t, 1<<30, 10, 16)
	writeLimitsArchive(t, svc, "big-manifest.zip", entries, limitsManifest(entries))

	_, err := svc.ValidateBackup("big-manifest.zip", "")
	require.ErrorContains(t, err, "backup manifest is larger than 16 bytes")
}

func TestRestoreLimits_ManifestRepeatingAPathIsRefused(t *testing.T) {
	useScopedTempDir(t)
	svc := newHardeningTestService(t)
	db := limitsDatabaseBytes(t, svc)
	entries := []limitsTestEntry{{name: "charon.db", data: db}}
	manifest := limitsManifest(entries)
	manifest.Contents = append(manifest.Contents, manifest.Contents[0])
	writeLimitsArchive(t, svc, "repeat.zip", entries, manifest)

	_, err := svc.ValidateBackup("repeat.zip", "")
	require.ErrorContains(t, err, "more than once")
}

func TestRestoreLimits_ManifestWithNegativeSizeIsRefused(t *testing.T) {
	svc := newHardeningTestService(t)
	db := limitsDatabaseBytes(t, svc)
	entries := []limitsTestEntry{{name: "charon.db", data: db}}
	manifest := limitsManifest(entries)
	manifest.Contents[0].Size = -1
	writeLimitsArchive(t, svc, "negative.zip", entries, manifest)

	_, err := svc.ValidateBackup("negative.zip", "")
	require.ErrorContains(t, err, `backup manifest entry "charon.db" has an invalid size`)
}

func TestRestoreLimits_ManifestSizesOverTotalLimitAreRefused(t *testing.T) {
	svc := newHardeningTestService(t)
	db := limitsDatabaseBytes(t, svc)
	entries := []limitsTestEntry{{name: "charon.db", data: db}}
	shrinkArchiveLimits(t, int64(len(db))-1, 10, 8*1024*1024)
	writeLimitsArchive(t, svc, "over-total.zip", entries, limitsManifest(entries))

	_, err := svc.ValidateBackup("over-total.zip", "")
	require.ErrorContains(t, err, "larger than the restore limit")
}

// The checksum pass shares one budget across its entries: once the declared
// entries have used the total, an entry that holds more than declared is cut
// off by the total, not by its own slack.
func TestRestoreLimits_ChecksumPassStopsAtTotalLimit(t *testing.T) {
	svc := newHardeningTestService(t)
	db := limitsDatabaseBytes(t, svc)
	extra := make([]byte, 300)
	declared := []limitsTestEntry{
		{name: "charon.db", data: db},
		{name: "extra.bin", data: extra[:100]},
	}
	manifest := limitsManifest(declared)
	shrinkArchiveLimits(t, int64(len(db))+100, 10, 8*1024*1024)
	writeLimitsArchive(t, svc, "checksum-total.zip", []limitsTestEntry{
		{name: "charon.db", data: db},
		{name: "extra.bin", data: extra},
	}, manifest)

	_, err := svc.ValidateBackup("checksum-total.zip", "")
	require.ErrorContains(t, err, "larger than the restore limit")
}

func TestRestoreLimits_DatabaseAndSidecarsShareOneTotal(t *testing.T) {
	svc := newHardeningTestService(t)
	db := limitsDatabaseBytes(t, svc)
	wal := []byte("wal-bytes-that-do-not-fit")
	writeLimitsArchive(t, svc, "sidecars.zip", []limitsTestEntry{
		{name: "charon.db", data: db},
		{name: "charon.db-wal", data: wal},
	}, nil)

	// The database alone fits; the database and its WAL together do not.
	shrinkArchiveLimits(t, int64(len(db))+int64(len(wal))-1, 10, 8*1024*1024)
	_, err := svc.extractDatabaseFromBackupWithSizes(filepath.Join(svc.BackupDir, "sidecars.zip"), nil)
	require.ErrorContains(t, err, "larger than the restore limit")
}

// Each pass over an archive checks the entry count on its own, so a pass
// reached without the manifest check (a legacy archive, the pre-restore
// re-apply) still refuses an archive with too many files before reading it.
func TestRestoreLimits_EveryPassRefusesTooManyFiles(t *testing.T) {
	svc := newHardeningTestService(t)
	db := limitsDatabaseBytes(t, svc)
	entries := []limitsTestEntry{
		{name: "charon.db", data: db},
		{name: "caddy/extra.txt", data: []byte("extra")},
	}
	writeLimitsArchive(t, svc, "many.zip", entries, limitsManifest(entries))
	archivePath := filepath.Join(svc.BackupDir, "many.zip")
	shrinkArchiveLimits(t, 1<<30, 2, 8*1024*1024)

	const refusal = "backup archive holds more than 2 files"
	require.ErrorContains(t, verifyManifestChecksums(archivePath, limitsManifest(entries)), refusal)

	_, err := svc.extractDatabaseFromBackupWithSizes(archivePath, nil)
	require.ErrorContains(t, err, refusal)

	dest := t.TempDir()
	require.ErrorContains(t, svc.extractZip(archivePath, dest, nil, nil), refusal)
	extracted, err := os.ReadDir(dest)
	require.NoError(t, err)
	assert.Empty(t, extracted, "nothing is written before the refusal")
}

func TestRestoreLimits_ValidateRefusalLeavesNoTempFiles(t *testing.T) {
	tmpDir := useScopedTempDir(t)
	svc := newHardeningTestService(t)
	db := limitsDatabaseBytes(t, svc)
	entries := []limitsTestEntry{{name: "charon.db", data: db}}
	manifest := limitsManifest(entries)
	manifest.Contents = append(manifest.Contents, manifest.Contents[0])
	writeLimitsArchive(t, svc, "refused.zip", entries, manifest)

	_, err := svc.ValidateBackup("refused.zip", "")
	require.Error(t, err)
	assertNoRestoreTempFiles(t, tmpDir)
}

// countBackupDirFiles counts the regular files in svc.BackupDir.
func countBackupDirFiles(t *testing.T, svc *BackupService) int {
	t.Helper()
	entries, err := os.ReadDir(svc.BackupDir)
	require.NoError(t, err)
	return len(entries)
}
