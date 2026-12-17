package services

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// filterAccessLogLine builds a Caddy access log line written by the request filter.
func filterAccessLogLine(t *testing.T, status int, stage, rule, action string) string {
	t.Helper()

	line := models.CaddyAccessLog{
		Level:              "info",
		Ts:                 1702406400.123,
		Logger:             "http.log.access",
		Msg:                "handled request",
		Status:             status,
		CharonStage:        stage,
		CharonFilterRule:   rule,
		CharonFilterAction: action,
	}
	line.Request.RemoteIP = "192.168.1.100"
	line.Request.Method = "GET"
	line.Request.URI = "/search?q=1"
	line.Request.Host = "example.com"

	encoded, err := json.Marshal(line)
	require.NoError(t, err)
	return string(encoded)
}

func TestParseLogEntryRefusedByRequestFilter(t *testing.T) {
	t.Parallel()

	watcher := NewLogWatcher("/tmp/test.log")
	entry := watcher.ParseLogEntry(filterAccessLogLine(t, 403, "request_filter", "sql_pattern", "block"))

	require.NotNil(t, entry)
	assert.True(t, entry.Blocked)
	assert.Equal(t, "filter", entry.Source)
	assert.Equal(t, "Request matched a blocked pattern", entry.BlockReason)
	assert.Equal(t, "warn", entry.Level)
	assert.Equal(t, "request_filter", entry.Stage)
	assert.False(t, entry.WouldBlock)
	assert.Equal(t, "sql_pattern", entry.Details["filter_rule"])
	assert.Equal(t, "block", entry.Details["filter_action"])
}

func TestParseLogEntryRefusedByRequestFilterUnknownCategoryIsRecorded(t *testing.T) {
	t.Parallel()

	watcher := NewLogWatcher("/tmp/test.log")
	entry := watcher.ParseLogEntry(filterAccessLogLine(t, 403, "request_filter", "free_form_value", "block"))

	require.NotNil(t, entry)
	assert.True(t, entry.Blocked)
	assert.Equal(t, "unknown", entry.Details["filter_rule"])
}

func TestParseLogEntryRequestFilterAllowedRequestIsNotBlocked(t *testing.T) {
	t.Parallel()

	watcher := NewLogWatcher("/tmp/test.log")
	entry := watcher.ParseLogEntry(filterAccessLogLine(t, 200, "request_filter", "", ""))

	require.NotNil(t, entry)
	assert.False(t, entry.Blocked)
	assert.False(t, entry.WouldBlock)
	assert.Equal(t, "normal", entry.Source)
}

func TestParseLogEntryMonitorMatchIsRecordedWithoutBlocking(t *testing.T) {
	t.Parallel()

	watcher := NewLogWatcher("/tmp/test.log")
	entry := watcher.ParseLogEntry(filterAccessLogLine(t, 200, "", "command_pattern", "monitor"))

	require.NotNil(t, entry)
	assert.False(t, entry.Blocked)
	assert.True(t, entry.WouldBlock)
	assert.Equal(t, "filter", entry.Source)
	assert.Equal(t, "warn", entry.Level)
	assert.Equal(t, "command_pattern", entry.Details["filter_rule"])
	assert.Equal(t, "monitor", entry.Details["filter_action"])
}

func TestParseLogEntryMonitorMatchKeepsAuthSource(t *testing.T) {
	t.Parallel()

	watcher := NewLogWatcher("/tmp/test.log")
	entry := watcher.ParseLogEntry(filterAccessLogLine(t, 401, "", "script_pattern", "monitor"))

	require.NotNil(t, entry)
	assert.False(t, entry.Blocked)
	assert.True(t, entry.WouldBlock)
	assert.Equal(t, "auth", entry.Source)
	assert.Equal(t, true, entry.Details["auth_failure"])
	assert.Equal(t, "warn", entry.Level)
}

func TestParseLogEntryMonitorMatchOnServerErrorKeepsErrorLevel(t *testing.T) {
	t.Parallel()

	watcher := NewLogWatcher("/tmp/test.log")
	entry := watcher.ParseLogEntry(filterAccessLogLine(t, 502, "upstream", "dot_segments", "monitor"))

	require.NotNil(t, entry)
	assert.False(t, entry.Blocked)
	assert.True(t, entry.WouldBlock)
	assert.Equal(t, "error", entry.Level)
	assert.Equal(t, "filter", entry.Source)
}

func TestParseLogEntryFilterFieldsWithoutAMatchAreIgnored(t *testing.T) {
	t.Parallel()

	watcher := NewLogWatcher("/tmp/test.log")
	tests := []struct {
		name   string
		status int
		rule   string
		action string
	}{
		{name: "unknown category", status: 200, rule: "not_a_category", action: "monitor"},
		{name: "unknown action", status: 200, rule: "dot_segments", action: "observe"},
		{name: "empty fields", status: 200, rule: "", action: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			entry := watcher.ParseLogEntry(filterAccessLogLine(t, tc.status, "", tc.rule, tc.action))

			require.NotNil(t, entry)
			assert.False(t, entry.WouldBlock)
			assert.Equal(t, "normal", entry.Source)
			assert.NotContains(t, entry.Details, "filter_rule")
		})
	}
}
