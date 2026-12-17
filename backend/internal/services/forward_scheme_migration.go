package services

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
)

// ForwardSchemeMigrationMarker is the settings row recording that the one-time
// forward scheme reset has run. The "migration." prefix keeps it out of the
// settings API (see isInternalSettingKey).
const ForwardSchemeMigrationMarker = "migration.forward_scheme_tls_upstreams"

// MigrateForwardSchemes sets the forward scheme of every stored proxy host and
// custom location whose scheme is https (in any case, with surrounding space)
// to http. It runs once: after the marker row is written, later https choices
// are kept. Rows are changed with UpdateColumn so updated_at is not touched,
// because this is a data repair and not a user edit. It returns the number of
// proxy hosts and locations changed.
func MigrateForwardSchemes(db *gorm.DB) (hosts, locations int64, err error) {
	var markers int64
	if countErr := db.Model(&models.Setting{}).
		Where("key = ?", ForwardSchemeMigrationMarker).Count(&markers).Error; countErr != nil {
		return 0, 0, fmt.Errorf("check forward scheme migration marker: %w", countErr)
	}
	if markers > 0 {
		return 0, 0, nil
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		hostRes := tx.Unscoped().Model(&models.ProxyHost{}).
			Where("lower(trim(forward_scheme)) = ?", "https").
			UpdateColumn("forward_scheme", "http")
		if hostRes.Error != nil {
			return fmt.Errorf("reset proxy host forward schemes: %w", hostRes.Error)
		}
		locRes := tx.Unscoped().Model(&models.Location{}).
			Where("lower(trim(forward_scheme)) = ?", "https").
			UpdateColumn("forward_scheme", "http")
		if locRes.Error != nil {
			return fmt.Errorf("reset location forward schemes: %w", locRes.Error)
		}
		hosts, locations = hostRes.RowsAffected, locRes.RowsAffected

		marker := models.Setting{
			Key:      ForwardSchemeMigrationMarker,
			Value:    "done",
			Type:     "string",
			Category: "migration",
		}
		if markerErr := tx.Where(models.Setting{Key: marker.Key}).Attrs(marker).FirstOrCreate(&marker).Error; markerErr != nil {
			return fmt.Errorf("write forward scheme migration marker: %w", markerErr)
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return hosts, locations, nil
}

// ForwardSchemeRestoreFixup applies MigrateForwardSchemes after a live restore.
// A backup taken before the reset has no marker and still holds https schemes,
// so the reset runs again; a backup that already has the marker is left alone.
func ForwardSchemeRestoreFixup(ctx context.Context, db *gorm.DB) error {
	hosts, locations, err := MigrateForwardSchemes(db.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("restore forward scheme fix-up: %w", err)
	}
	ReportForwardSchemeMigration(hosts, locations)
	return nil
}

// ReportForwardSchemeMigration logs one Info line with the counts when the reset changed any row.
func ReportForwardSchemeMigration(hosts, locations int64) {
	if hosts+locations > 0 {
		logger.Log().Infof("Upstream scheme set to http for %d proxy hosts and %d custom locations; choose HTTPS on a host whose app serves HTTPS", hosts, locations)
	}
}
