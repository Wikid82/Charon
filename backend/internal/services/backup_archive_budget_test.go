package services

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shrinkArchiveLimits lowers the package-level restore limits for one test and
// restores them afterwards. Tests that call it must not run in parallel.
func shrinkArchiveLimits(t *testing.T, total int64, entries int, manifest int64) {
	t.Helper()
	prevTotal, prevEntries, prevManifest := maxTotalExtractedSize, maxExtractedEntryCount, maxManifestSize
	maxTotalExtractedSize, maxExtractedEntryCount, maxManifestSize = total, entries, manifest
	t.Cleanup(func() {
		maxTotalExtractedSize, maxExtractedEntryCount, maxManifestSize = prevTotal, prevEntries, prevManifest
	})
}

func TestArchiveBudget_EntryLimitIsTheSmallerOfEntryCapAndRemaining(t *testing.T) {
	shrinkArchiveLimits(t, 1000, 10, 1)
	budget := newArchiveBudget()

	assert.Equal(t, int64(400), budget.entryLimit(400), "a cap below what is left is the limit")
	assert.Equal(t, int64(1000), budget.entryLimit(5000), "remaining bytes bound a larger cap")

	require.NoError(t, budget.spend(900))
	assert.Equal(t, int64(100), budget.entryLimit(5000))
	assert.Equal(t, int64(100), budget.entryLimit(100))
}

func TestArchiveBudget_SpendFailsBelowZero(t *testing.T) {
	shrinkArchiveLimits(t, 10, 10, 1)
	budget := newArchiveBudget()

	require.NoError(t, budget.spend(10), "spending exactly the budget is allowed")
	err := budget.spend(1)
	require.ErrorContains(t, err, "larger than the restore limit of 10 bytes")
	assert.Equal(t, int64(0), budget.entryLimit(5), "a spent budget leaves no room")
}

func TestCheckArchiveEntryCount_AtAndOverLimit(t *testing.T) {
	shrinkArchiveLimits(t, 10, 3, 1)

	require.NoError(t, checkArchiveEntryCount(3))
	err := checkArchiveEntryCount(4)
	require.ErrorContains(t, err, "backup archive holds more than 3 files")
}

func TestCopyWithinBudget_ExactEntryAndBudgetAreAccepted(t *testing.T) {
	shrinkArchiveLimits(t, 8, 10, 1)
	budget := newArchiveBudget()

	var dst bytes.Buffer
	written, err := copyWithinBudget(&dst, strings.NewReader("12345678"), 8, budget)
	require.NoError(t, err)
	assert.Equal(t, int64(8), written)
	assert.Equal(t, "12345678", dst.String())
	assert.Equal(t, int64(0), budget.entryLimit(1), "the copied bytes are charged")
}

func TestCopyWithinBudget_EntryOverItsCapIsRefused(t *testing.T) {
	shrinkArchiveLimits(t, 100, 10, 1)
	budget := newArchiveBudget()

	_, err := copyWithinBudget(&bytes.Buffer{}, strings.NewReader("123456789"), 8, budget)
	require.ErrorIs(t, err, errEntryOverCap)
}

func TestCopyWithinBudget_EntryOverRemainingBudgetIsRefused(t *testing.T) {
	shrinkArchiveLimits(t, 10, 10, 1)
	budget := newArchiveBudget()
	require.NoError(t, budget.spend(6))

	// The entry's own cap (100) is not the binding bound; 4 bytes are left.
	_, err := copyWithinBudget(&bytes.Buffer{}, strings.NewReader("1234"), 100, budget)
	require.NoError(t, err, "four bytes fit in the four that are left")

	_, err = copyWithinBudget(&bytes.Buffer{}, strings.NewReader("1234567890"), 100, budget)
	require.ErrorContains(t, err, "larger than the restore limit of 10 bytes")
	require.NotErrorIs(t, err, errEntryOverCap)
}

func TestCheckManifestBounds_AcceptsManifestAtEveryLimit(t *testing.T) {
	shrinkArchiveLimits(t, 30, 2, 1)
	manifest := &BackupManifest{Contents: []ManifestEntry{
		{Path: "charon.db", Size: 0},
		{Path: "caddy/config.json", Size: 30},
	}}

	require.NoError(t, checkManifestBounds(manifest))
}

func TestCheckManifestBounds_Refusals(t *testing.T) {
	const perEntryCap = int64(2 * 1024 * 1024 * 1024)
	tests := []struct {
		name     string
		total    int64
		count    int
		contents []ManifestEntry
		wantErr  string
	}{
		{
			name:     "listing more entries than the archive limit",
			total:    100,
			count:    1,
			contents: []ManifestEntry{{Path: "a", Size: 1}, {Path: "b", Size: 1}},
			wantErr:  "backup archive holds more than 1 files",
		},
		{
			name:     "repeating one path",
			total:    100,
			count:    10,
			contents: []ManifestEntry{{Path: "charon.db", Size: 1}, {Path: "./charon.db", Size: 1}},
			wantErr:  `backup manifest lists "./charon.db" more than once`,
		},
		{
			name:     "negative declared size",
			total:    100,
			count:    10,
			contents: []ManifestEntry{{Path: "charon.db", Size: -1}},
			wantErr:  `backup manifest entry "charon.db" has an invalid size`,
		},
		{
			name:     "declared size over the per-entry cap",
			total:    perEntryCap * 4,
			count:    10,
			contents: []ManifestEntry{{Path: "charon.db", Size: perEntryCap + 1}},
			wantErr:  `backup manifest entry "charon.db" has an invalid size`,
		},
		{
			name:     "declared sizes over the total limit",
			total:    10,
			count:    10,
			contents: []ManifestEntry{{Path: "a", Size: 6}, {Path: "b", Size: 6}},
			wantErr:  "backup archive is larger than the restore limit of 10 bytes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shrinkArchiveLimits(t, tt.total, tt.count, 1)
			err := checkManifestBounds(&BackupManifest{Contents: tt.contents})
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}
