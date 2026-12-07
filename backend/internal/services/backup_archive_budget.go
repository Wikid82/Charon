package services

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
)

// maxManifestSize bounds the number of bytes of manifest.json a restore reads.
// It is a var so tests can shrink it.
var maxManifestSize int64 = 8 * 1024 * 1024

// errEntryOverCap reports that an archive entry holds more bytes than its own
// size cap allows.
var errEntryOverCap = errors.New("archive entry is larger than its size cap")

// archiveBudget is the number of bytes one pass over a backup archive may
// still read. Each restore step (manifest read, checksum pass, database
// extraction, file apply) starts with a fresh budget of maxTotalExtractedSize.
type archiveBudget struct {
	remaining int64
}

// newArchiveBudget returns the budget for one pass over an archive.
func newArchiveBudget() *archiveBudget {
	return &archiveBudget{remaining: maxTotalExtractedSize}
}

// archiveOverTotalError is the refusal for an archive whose bytes exceed the
// total limit.
func archiveOverTotalError() error {
	return fmt.Errorf("backup archive is larger than the restore limit of %d bytes", maxTotalExtractedSize)
}

// checkArchiveEntryCount refuses an archive that lists more files than
// maxExtractedEntryCount.
func checkArchiveEntryCount(n int) error {
	if n > maxExtractedEntryCount {
		return fmt.Errorf("backup archive holds more than %d files", maxExtractedEntryCount)
	}
	return nil
}

// entryLimit returns how many bytes the next entry may read: its own cap, or
// what the budget has left when that is smaller. It is never negative.
func (b *archiveBudget) entryLimit(entryCap int64) int64 {
	if b.remaining <= 0 {
		return 0
	}
	if b.remaining < entryCap {
		return b.remaining
	}
	return entryCap
}

// spend charges n bytes read against the budget. It fails once the bytes read
// exceed what the budget allows.
func (b *archiveBudget) spend(n int64) error {
	b.remaining -= n
	if b.remaining < 0 {
		return archiveOverTotalError()
	}
	return nil
}

// copyWithinBudget copies one archive entry from src to dst. It reads no more
// than the entry's cap and what the budget has left, and charges the bytes
// read against the budget. It returns errEntryOverCap when the entry is larger
// than its cap, and the total-limit refusal when the budget runs out first.
func copyWithinBudget(dst io.Writer, src io.Reader, entryCap int64, budget *archiveBudget) (int64, error) {
	limit := budget.entryLimit(entryCap)
	// One byte past the limit reveals an overrun without reading further.
	lr := &io.LimitedReader{R: src, N: limit + 1}
	written, err := io.Copy(dst, lr)
	if err != nil {
		return written, err
	}
	if lr.N == 0 {
		if limit < entryCap {
			return written, archiveOverTotalError()
		}
		return written, errEntryOverCap
	}
	return written, budget.spend(written)
}

// checkManifestBounds refuses a manifest that lists more entries than the
// entry limit, repeats a path, declares a size outside [0, the per-entry cap],
// or declares more bytes in total than the total limit. It runs before any
// archive entry is read.
func checkManifestBounds(m *BackupManifest) error {
	if err := checkArchiveEntryCount(len(m.Contents)); err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(m.Contents))
	var total int64
	for _, entry := range m.Contents {
		if entry.Size < 0 || entry.Size > legacyPerEntryDecompressionCap {
			return fmt.Errorf("backup manifest entry %q has an invalid size", entry.Path)
		}

		cleanPath := filepath.Clean(entry.Path)
		if _, repeated := seen[cleanPath]; repeated {
			return fmt.Errorf("backup manifest lists %q more than once", entry.Path)
		}
		seen[cleanPath] = struct{}{}

		// Compare against the headroom left rather than adding first, so the
		// running total cannot overflow.
		if entry.Size > maxTotalExtractedSize-total {
			return archiveOverTotalError()
		}
		total += entry.Size
	}
	return nil
}
