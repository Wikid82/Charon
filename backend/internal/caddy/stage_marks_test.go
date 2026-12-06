package caddy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStageLogHandlerWritesStageFieldToAccessLog(t *testing.T) {
	h := stageLogHandler()

	assert.Equal(t, "log_append", h["handler"])
	assert.Equal(t, accessLogStageKey, h["key"])
	assert.Equal(t, accessLogStageKey, h["value"])
}

func TestStageMarkSetsStageVariable(t *testing.T) {
	h := stageMark(stageWAF)

	assert.Equal(t, "vars", h["handler"])
	assert.Equal(t, stageWAF, h[accessLogStageKey])
	assert.Len(t, h, 2)
}

func TestAppendStagedPlacesMarkBeforeHandler(t *testing.T) {
	waf := Handler{"handler": "waf"}

	got := appendStaged([]Handler{{"handler": "headers"}}, stageWAF, waf)

	require.Len(t, got, 3)
	assert.Equal(t, "headers", got[0]["handler"])
	assert.Equal(t, stageMark(stageWAF), got[1])
	assert.Equal(t, waf, got[2])
}

func TestAppendStagedSkipsNilHandler(t *testing.T) {
	list := []Handler{{"handler": "headers"}}

	got := appendStaged(list, stageCrowdSec, nil)

	assert.Equal(t, list, got)
}

func TestAdvancedHandlerStageUsesWAFOnlyForWAFHandlers(t *testing.T) {
	assert.Equal(t, stageWAF, advancedHandlerStage(Handler{"handler": "waf"}))
	assert.Equal(t, stageCustom, advancedHandlerStage(Handler{"handler": "headers"}))
	assert.Equal(t, stageCustom, advancedHandlerStage(Handler{}))
}

func TestAppendAdvancedHandlerMarksEachHandler(t *testing.T) {
	got := appendAdvancedHandler(nil, Handler{"handler": "headers"})

	require.Len(t, got, 2)
	assert.Equal(t, stageMark(stageCustom), got[0])
	assert.Equal(t, "headers", got[1]["handler"])
}

// functionalHandlers returns handle without the access log field and the stage marks, so tests of the handler
// pipeline read the sequence of handlers that do the work. Mark placement is asserted by the generated-config tests.
func functionalHandlers(handle []Handler) []Handler {
	out := make([]Handler, 0, len(handle))
	for _, h := range handle {
		if h["handler"] == "log_append" {
			continue
		}
		if _, isMark := h[accessLogStageKey]; isMark && h["handler"] == "vars" {
			continue
		}
		out = append(out, h)
	}
	return out
}

func TestStageForwardAuthMarkNamesForwardAuthStage(t *testing.T) {
	h := stageMark(stageForwardAuth)

	assert.Equal(t, "vars", h["handler"])
	assert.Equal(t, "forward_auth", h[accessLogStageKey])
}
