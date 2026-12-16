package services

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/models"
)

// mergeLocationSet returns the location rows an update leaves for a host: an incoming location whose uuid is one of
// the host's stored locations updates that row (same id and uuid); any other incoming location is a new row with a new
// uuid; stored locations not named are removed. ProxyHostID is set to hostID on every row. It never writes into stored.
func mergeLocationSet(hostID uint, stored, incoming []models.Location) []models.Location {
	byUUID := make(map[string]models.Location, len(stored))
	for _, loc := range stored {
		byUUID[loc.UUID] = loc
	}
	// A stored row can be claimed once; a second incoming location with the same uuid is a new row.
	claimed := make(map[uint]bool, len(incoming))
	merged := make([]models.Location, 0, len(incoming))
	for _, in := range incoming {
		row := in
		row.ProxyHostID = hostID
		row.ID = 0
		row.UUID = uuid.NewString()
		if old, ok := byUUID[in.UUID]; ok && in.UUID != "" && !claimed[old.ID] {
			claimed[old.ID] = true
			if sameLocationForward(old, in) {
				// An unchanged row is kept as stored, so the spelling the request sent is never checked or written.
				merged = append(merged, old)
				continue
			}
			row.ID = old.ID
			row.UUID = old.UUID
		}
		merged = append(merged, row)
	}
	return merged
}

// sameLocationValues reports whether two rows hold the same values in the columns a location write changes.
func sameLocationValues(a, b models.Location) bool {
	return a.Path == b.Path && a.ForwardScheme == b.ForwardScheme && a.ForwardHost == b.ForwardHost && a.ForwardPort == b.ForwardPort
}

// writeLocationSet makes the stored location rows of hostID equal to rows: it deletes stored rows not in rows, updates
// the rows with an id whose values differ from the stored ones, and inserts rows without an id. A row equal to its
// stored row gets no statement, so its updated_at is kept. Every statement runs through tx. A row whose id is not
// stored for hostID is a storage error.
func writeLocationSet(tx *gorm.DB, hostID uint, rows []models.Location) error {
	var stored []models.Location
	if err := tx.Where("proxy_host_id = ?", hostID).Find(&stored).Error; err != nil {
		return hostStorageError(fmt.Errorf("read locations of proxy host %d: %w", hostID, err))
	}
	storedByID := make(map[uint]models.Location, len(stored))
	for _, loc := range stored {
		storedByID[loc.ID] = loc
	}

	var keepIDs []uint
	var inserts []models.Location
	var updates []models.Location
	for _, row := range rows {
		if row.ID == 0 {
			inserts = append(inserts, row)
			continue
		}
		old, ok := storedByID[row.ID]
		if !ok {
			return hostStorageError(fmt.Errorf("location %d is not stored for proxy host %d", row.ID, hostID))
		}
		keepIDs = append(keepIDs, row.ID)
		if !sameLocationValues(old, row) {
			updates = append(updates, row)
		}
	}

	removed := tx.Where("proxy_host_id = ?", hostID)
	if len(keepIDs) > 0 {
		removed = removed.Where("id NOT IN ?", keepIDs)
	}
	if err := removed.Delete(&models.Location{}).Error; err != nil {
		return hostStorageError(fmt.Errorf("remove locations of proxy host %d: %w", hostID, err))
	}

	for _, row := range updates {
		values := map[string]any{
			"path":           row.Path,
			"forward_scheme": row.ForwardScheme,
			"forward_host":   row.ForwardHost,
			"forward_port":   row.ForwardPort,
			"updated_at":     time.Now(),
		}
		if err := tx.Model(&models.Location{}).Where("id = ? AND proxy_host_id = ?", row.ID, hostID).Updates(values).Error; err != nil {
			return hostStorageError(fmt.Errorf("update location %d of proxy host %d: %w", row.ID, hostID, err))
		}
	}
	return insertLocationRows(tx, hostID, inserts)
}

// insertLocationRows inserts new location rows for hostID, keeping every value they carry (no column default replaces
// a sent zero value). The rows are copied; the caller's slice is not changed.
func insertLocationRows(tx *gorm.DB, hostID uint, rows []models.Location) error {
	if len(rows) == 0 {
		return nil
	}
	columns, err := AllDefaultColumns(tx, &models.Location{})
	if err != nil {
		return hostStorageError(fmt.Errorf("location columns: %w", err))
	}
	for i := range rows {
		row := rows[i]
		row.ProxyHostID = hostID
		if err := CreateKeepingSent(tx, &row, columns); err != nil {
			return hostStorageError(fmt.Errorf("insert location of proxy host %d: %w", hostID, err))
		}
	}
	return nil
}
