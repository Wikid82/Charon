package handlers

import (
	"encoding/json"
	"fmt"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// Keys of an imported host that hold secrets. The stored session keeps the whole import result for the review and the
// commit, so these keys are removed from a session once it is neither pending nor reviewing.
const (
	scrubKeyPasswordHash = "basic_auth_password_hash" // #nosec G101 -- JSON key name, not a credential.
	scrubKeyRawJSON      = "raw_json"
)

// scrubParsedData returns parsed with the basic_auth_password_hash and raw_json keys removed from every host. The keys
// are deleted rather than blanked, so a scrubbed payload holds neither and the sweep does not match it again. Input
// that is not a JSON object returns "" (fail closed).
func scrubParsedData(parsed string) string {
	var result map[string]any
	if err := json.Unmarshal([]byte(parsed), &result); err != nil || result == nil {
		return ""
	}
	hosts, _ := result["hosts"].([]any)
	for _, entry := range hosts {
		if host, ok := entry.(map[string]any); ok {
			delete(host, scrubKeyPasswordHash)
			delete(host, scrubKeyRawJSON)
		}
	}
	scrubbed, err := json.Marshal(result)
	if err != nil {
		return ""
	}
	return string(scrubbed)
}

// scrubClosedSessionData scrubs every session row that is neither pending nor reviewing, mounted sessions included. Only
// rows that still hold one of the keys are written, and UpdateColumn leaves updated_at alone, so the retention clock of
// a closed row does not restart.
func scrubClosedSessionData(db *gorm.DB) error {
	var rows []models.ImportSession
	err := db.Where(
		"status NOT IN ? AND (parsed_data LIKE ? OR parsed_data LIKE ?)",
		liveSessionStatuses,
		`%"`+scrubKeyRawJSON+`":%`,
		`%"`+scrubKeyPasswordHash+`":%`,
	).Find(&rows).Error
	if err != nil {
		return fmt.Errorf("list closed import sessions with stored secrets: %w", err)
	}
	for _, row := range rows {
		scrubbed := scrubParsedData(row.ParsedData)
		if scrubbed == row.ParsedData {
			continue
		}
		if err := db.Model(&models.ImportSession{}).Where("id = ?", row.ID).UpdateColumn("parsed_data", scrubbed).Error; err != nil {
			return fmt.Errorf("scrub import session %s: %w", row.UUID, err)
		}
	}
	return nil
}
