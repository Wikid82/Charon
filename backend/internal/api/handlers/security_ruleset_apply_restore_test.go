package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

const seededRuleSetUUID = "11111111-2222-4333-8444-555555555555"

// refusingRuleSetHandler returns a security handler over a database with rule sets whose proxy apply is refused.
func refusingRuleSetHandler(t *testing.T) (*SecurityHandler, *gorm.DB) {
	t.Helper()
	h, db := setupToggleTest(t)
	require.NoError(t, db.AutoMigrate(&models.SecurityRuleSet{}))
	h.caddyManager = &countingCaddyManager{applyErr: errors.New("caddy refused the config")}
	return h, db
}

// seedEditableRuleSet stores the rule set that the edit tests change.
func seedEditableRuleSet(t *testing.T, db *gorm.DB) models.SecurityRuleSet {
	t.Helper()
	row := models.SecurityRuleSet{
		UUID:        seededRuleSetUUID,
		Name:        "edit-set",
		Mode:        "custom",
		Content:     "SecRule ARGS a id:1,deny",
		LastUpdated: time.Unix(1000, 0),
	}
	require.NoError(t, db.Create(&row).Error)
	return row
}

func postRuleSet(h *SecurityHandler, body string) *httptest.ResponseRecorder {
	c, w := proxyApplyAdminContext(http.MethodPost, "/security/rulesets", []byte(body), context.Background())
	h.UpsertRuleSet(c)
	return w
}

func deleteRuleSetRequest(h *SecurityHandler, ref string) *httptest.ResponseRecorder {
	c, w := proxyApplyAdminContext(http.MethodDelete, "/security/rulesets/"+ref, nil, context.Background())
	c.Params = gin.Params{{Key: "id", Value: ref}}
	h.DeleteRuleSet(c)
	return w
}

func TestRuleSetSaveRefusedByProxyIsPutBackNewRow(t *testing.T) {
	h, db := refusingRuleSetHandler(t)

	res := postRuleSet(h, `{"name":"new-set","mode":"custom","content":"SecRule ARGS x id:1,deny"}`)

	require.Equal(t, http.StatusInternalServerError, res.Code, res.Body.String())
	assert.Contains(t, res.Body.String(), msgModuleApplyFailed)
	var count int64
	require.NoError(t, db.Model(&models.SecurityRuleSet{}).Where("name = ?", "new-set").Count(&count).Error)
	assert.Zero(t, count, "a created rule set the proxy refuses is removed again")
}

func TestRuleSetEditRefusedByProxyIsPutBack(t *testing.T) {
	h, db := refusingRuleSetHandler(t)
	seeded := seedEditableRuleSet(t, db)

	res := postRuleSet(h, `{"name":"edit-set","mode":"owasp","content":"SecRule ARGS b id:2,deny"}`)

	require.Equal(t, http.StatusInternalServerError, res.Code, res.Body.String())
	var stored models.SecurityRuleSet
	require.NoError(t, db.First(&stored, seeded.ID).Error)
	assert.Equal(t, "SecRule ARGS a id:1,deny", stored.Content)
	assert.Equal(t, "custom", stored.Mode)
	assert.Equal(t, int64(1000), stored.LastUpdated.Unix(), "the replaced save time comes back")
}

func TestRuleSetDeleteRefusedByProxyIsPutBack(t *testing.T) {
	h, db := refusingRuleSetHandler(t)
	seeded := seedEditableRuleSet(t, db)

	res := deleteRuleSetRequest(h, seeded.UUID)

	require.Equal(t, http.StatusInternalServerError, res.Code, res.Body.String())
	var back models.SecurityRuleSet
	require.NoError(t, db.First(&back, seeded.ID).Error, "the deleted rule set is back with its id")
	assert.Equal(t, seededRuleSetUUID, back.UUID, "and with its uuid")
}

func TestRuleSetEditAnswersStoredRow(t *testing.T) {
	h, db := setupToggleTest(t)
	require.NoError(t, db.AutoMigrate(&models.SecurityRuleSet{}))
	h.caddyManager = nil
	seedEditableRuleSet(t, db)

	res := postRuleSet(h, `{"name":"edit-set","mode":"owasp","content":"SecRule ARGS b id:2,deny"}`)

	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	var answer struct {
		Ruleset struct {
			UUID        string    `json:"uuid"`
			LastUpdated time.Time `json:"last_updated"`
		} `json:"ruleset"`
	}
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &answer))
	assert.Equal(t, seededRuleSetUUID, answer.Ruleset.UUID, "the answer carries the stored uuid")
	assert.True(t, answer.Ruleset.LastUpdated.After(time.Unix(1000, 0)), "the answer carries a fresh last_updated")
}
