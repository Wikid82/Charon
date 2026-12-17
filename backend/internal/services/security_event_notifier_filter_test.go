package services

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestSecurityNoticeSkipsRequestFilterEntries verifies that refusals by the request filter and Monitor matches never
// produce a notification. Refusals are visible in the security log.
func TestSecurityNoticeSkipsRequestFilterEntries(t *testing.T) {
	t.Parallel()

	refused := models.SecurityLogEntry{Blocked: true, Stage: "request_filter", Source: "filter", Status: 403}
	_, ok := securityNoticeForLogEntry(refused)
	assert.False(t, ok, "a request filter refusal sends no notice")

	monitored := models.SecurityLogEntry{Blocked: false, WouldBlock: true, Stage: "", Source: "filter", Status: 200}
	_, ok = securityNoticeForLogEntry(monitored)
	assert.False(t, ok, "a Monitor match sends no notice")
}
