package services

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
)

// PlexHeaderMigrationMarker is the settings row recording that the one-time Plex
// placeholder header cleanup has run. The "migration." prefix keeps it out of the
// settings API (see isInternalSettingKey).
const PlexHeaderMigrationMarker = "migration.plex_empty_header_strip"

// plexHeaderPrefix marks the X-Plex-* request headers that the retired plex preset
// set from {http.request.header.<name>} placeholders.
const plexHeaderPrefix = "X-Plex-"

// MigratePlexEmptyHeaders removes saved advanced_config header entries that copy a
// client's X-Plex-* header through a placeholder. When the client did not send the
// header, the placeholder resolves to empty and Plex rejects the request. Only entries
// whose value is exactly the same-name placeholder are removed, so a value a user set
// on purpose is kept. Handlers left empty by the removal are dropped, and rows are
// changed with UpdateColumn so updated_at is not touched. It runs once: after the
// marker row is written, later edits are kept. Malformed advanced_config is logged and
// skipped. It returns the number of proxy hosts changed.
func MigratePlexEmptyHeaders(db *gorm.DB) (int64, error) {
	var markers int64
	if countErr := db.Model(&models.Setting{}).
		Where("key = ?", PlexHeaderMigrationMarker).Count(&markers).Error; countErr != nil {
		return 0, fmt.Errorf("check plex header migration marker: %w", countErr)
	}
	if markers > 0 {
		return 0, nil
	}

	var changed int64
	err := db.Transaction(func(tx *gorm.DB) error {
		var hosts []models.ProxyHost
		if findErr := tx.Unscoped().
			Where("application = ? OR advanced_config LIKE ?", "plex", "%"+plexHeaderPrefix+"%").
			Find(&hosts).Error; findErr != nil {
			return fmt.Errorf("load proxy hosts for plex header cleanup: %w", findErr)
		}
		for _, host := range hosts {
			cleaned, touched, cleanErr := stripPlexPlaceholderHeaders(host.AdvancedConfig)
			if cleanErr != nil {
				logger.Log().WithField("host", host.UUID).WithError(cleanErr).
					Warn("Skipping advanced_config that is not valid JSON during plex header cleanup")
				continue
			}
			if !touched {
				continue
			}
			res := tx.Unscoped().Model(&models.ProxyHost{}).Where("id = ?", host.ID).
				UpdateColumn("advanced_config", cleaned)
			if res.Error != nil {
				return fmt.Errorf("update advanced_config of proxy host %s: %w", host.UUID, res.Error)
			}
			changed++
		}

		marker := models.Setting{
			Key:      PlexHeaderMigrationMarker,
			Value:    "done",
			Type:     "string",
			Category: "migration",
		}
		if markerErr := tx.Where(models.Setting{Key: marker.Key}).Attrs(marker).FirstOrCreate(&marker).Error; markerErr != nil {
			return fmt.Errorf("write plex header migration marker: %w", markerErr)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return changed, nil
}

// PlexHeaderRestoreFixup applies MigratePlexEmptyHeaders after a live restore. A backup
// taken before the cleanup has no marker and still holds the placeholder headers, so
// the cleanup runs again; a backup that already has the marker is left alone.
func PlexHeaderRestoreFixup(ctx context.Context, db *gorm.DB) error {
	changed, err := MigratePlexEmptyHeaders(db.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("restore plex header fix-up: %w", err)
	}
	ReportPlexHeaderMigration(changed)
	return nil
}

// ReportPlexHeaderMigration logs one Info line with the count when the cleanup changed any row.
func ReportPlexHeaderMigration(changed int64) {
	if changed > 0 {
		logger.Log().Infof("Removed copied Plex placeholder headers from %d proxy hosts", changed)
	}
}

// stripPlexPlaceholderHeaders removes placeholder X-Plex-* entries from every headers
// handler in a stored advanced_config. The config is either one handler object or an
// array of them. It returns the new JSON, whether anything changed, and a parse error
// when the stored text is not JSON. An empty result is stored as "".
func stripPlexPlaceholderHeaders(raw string) (cleaned string, touched bool, err error) {
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return raw, false, fmt.Errorf("parse advanced_config: %w", err)
	}

	switch v := parsed.(type) {
	case map[string]any:
		if !stripHeaderHandler(v) {
			return raw, false, nil
		}
		if isEmptyHandler(v) {
			return "", true, nil
		}
		out, err := json.Marshal(v)
		if err != nil {
			return raw, false, fmt.Errorf("marshal advanced_config: %w", err)
		}
		return string(out), true, nil
	case []any:
		kept := make([]any, 0, len(v))
		touched := false
		for _, item := range v {
			if handler, ok := item.(map[string]any); ok && stripHeaderHandler(handler) {
				touched = true
				if isEmptyHandler(handler) {
					continue
				}
			}
			kept = append(kept, item)
		}
		if !touched {
			return raw, false, nil
		}
		if len(kept) == 0 {
			return "", true, nil
		}
		out, err := json.Marshal(kept)
		if err != nil {
			return raw, false, fmt.Errorf("marshal advanced_config: %w", err)
		}
		return string(out), true, nil
	default:
		return raw, false, nil
	}
}

// stripHeaderHandler deletes placeholder X-Plex-* entries from a headers handler's
// request.set map. It removes set, and request when they become empty, and reports
// whether it changed the handler.
func stripHeaderHandler(handler map[string]any) bool {
	if handler["handler"] != "headers" {
		return false
	}
	request, ok := handler["request"].(map[string]any)
	if !ok {
		return false
	}
	set, ok := request["set"].(map[string]any)
	if !ok {
		return false
	}

	changed := false
	for name, value := range set {
		if strings.HasPrefix(name, plexHeaderPrefix) && isSameNamePlaceholder(name, value) {
			delete(set, name)
			changed = true
		}
	}
	if !changed {
		return false
	}
	if len(set) == 0 {
		delete(request, "set")
	}
	if len(request) == 0 {
		delete(handler, "request")
	}
	return true
}

// isSameNamePlaceholder reports whether value is exactly {http.request.header.<name>},
// either as a string or as a single-element array (the form Caddy's headers handler uses).
func isSameNamePlaceholder(name string, value any) bool {
	want := "{http.request.header." + name + "}"
	switch v := value.(type) {
	case string:
		return v == want
	case []any:
		return len(v) == 1 && v[0] == want
	default:
		return false
	}
}

// isEmptyHandler reports whether a handler object holds nothing but its "handler" key.
func isEmptyHandler(handler map[string]any) bool {
	return len(handler) == 1 && handler["handler"] == "headers"
}
