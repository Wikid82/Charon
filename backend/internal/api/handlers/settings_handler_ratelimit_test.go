package handlers_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/api/handlers"
	"github.com/styxworks/charon/backend/internal/models"
)

var apiRateLimitSettingCases = []struct {
	name   string
	key    string
	value  string
	wantOK bool
}{
	{"requests_not_a_number", "security.rate_limit.requests", "abc", false},
	{"requests_zero", "security.rate_limit.requests", "0", false},
	{"requests_negative", "security.rate_limit.requests", "-1", false},
	{"requests_above_max", "security.rate_limit.requests", "100001", false},
	{"requests_unset", "security.rate_limit.requests", "", true},
	{"requests_valid", "security.rate_limit.requests", "100", true},
	{"window_above_max", "security.rate_limit.window", "86401", false},
	{"window_valid", "security.rate_limit.window", "60", true},
	{"burst_above_max", "security.rate_limit.burst", "10001", false},
	{"burst_valid", "security.rate_limit.burst", "20", true},
}

func TestSettingsHandler_UpdateSetting_APIRateLimitValidation(t *testing.T) {
	for _, tc := range apiRateLimitSettingCases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupSettingsTestDB(t)
			handler := handlers.NewSettingsHandler(db)
			router := newAdminRouter()
			router.POST("/settings", handler.UpdateSetting)

			body, _ := json.Marshal(map[string]string{"key": tc.key, "value": tc.value, "category": "security", "type": "string"})
			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodPost, "/settings", bytes.NewBuffer(body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(w, req)

			if tc.wantOK {
				assert.NotEqual(t, http.StatusBadRequest, w.Code, w.Body.String())
				return
			}
			assert.Equal(t, http.StatusBadRequest, w.Code)
			var resp map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, "invalid_rate_limit_setting", resp["error_code"])

			var count int64
			db.Model(&models.Setting{}).Where("key = ?", tc.key).Count(&count)
			assert.Equal(t, int64(0), count, "a rejected rate limit write must not persist")
		})
	}
}

func TestSettingsHandler_PatchConfig_APIRateLimitValidation(t *testing.T) {
	cases := []struct {
		name   string
		value  any
		wantOK bool
	}{
		{"not_a_number", "abc", false},
		{"zero", "0", false},
		{"negative", "-1", false},
		{"above_max", "100001", false},
		{"valid", "100", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupSettingsTestDB(t)
			require.NoError(t, db.Create(&models.Setting{
				Key: "security.rate_limit.requests", Value: "50", Type: "int", Category: "security",
			}).Error)

			w := patchConfigUptime(t, db, map[string]any{
				"security": map[string]any{"rate_limit": map[string]any{"requests": tc.value}},
			})

			var s models.Setting
			require.NoError(t, db.Where("key = ?", "security.rate_limit.requests").First(&s).Error)
			if tc.wantOK {
				assert.NotEqual(t, http.StatusBadRequest, w.Code, w.Body.String())
				return
			}
			assert.Equal(t, http.StatusBadRequest, w.Code)
			var resp map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, "invalid_rate_limit_setting", resp["error_code"])
			assert.Equal(t, "50", s.Value, "stored value must be unchanged")
		})
	}
}
