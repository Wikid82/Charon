package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

const retiredSecurityEventSettingKey = "feature.notifications.security_provider_events.enabled"

// setupFeatureFlagsSecurityEventDB returns a database holding a stored "true" row for the retired security event
// setting, so each test proves the key stays out of the feature flag API even when a legacy row exists.
func setupFeatureFlagsSecurityEventDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Setting{}, &models.SecurityConfig{}))
	require.NoError(t, db.Create(&models.Setting{
		Key:      retiredSecurityEventSettingKey,
		Value:    "true",
		Type:     "bool",
		Category: "feature",
	}).Error)
	return db
}

func TestRetiredSecurityEventSettingIsNotListedOrStored(t *testing.T) {
	db := setupFeatureFlagsSecurityEventDB(t)
	handler := NewFeatureFlagsHandler(db, nil, nil)

	// GET does not list the key, even with a stored row.
	getWriter := httptest.NewRecorder()
	getCtx, _ := gin.CreateTestContext(getWriter)
	getCtx.Request = httptest.NewRequest(http.MethodGet, "/feature-flags", http.NoBody)
	handler.GetFlags(getCtx)
	require.Equal(t, http.StatusOK, getWriter.Code)

	var flags map[string]bool
	require.NoError(t, json.Unmarshal(getWriter.Body.Bytes(), &flags))
	_, listed := flags[retiredSecurityEventSettingKey]
	assert.False(t, listed, "GET /feature-flags must not list the retired security event setting")

	// PUT with the key answers OK but stores nothing: the stored row keeps its value.
	body, err := json.Marshal(map[string]bool{retiredSecurityEventSettingKey: false})
	require.NoError(t, err)
	putWriter := httptest.NewRecorder()
	putCtx, _ := gin.CreateTestContext(putWriter)
	putCtx.Request = httptest.NewRequest(http.MethodPut, "/feature-flags", bytes.NewReader(body))
	putCtx.Request.Header.Set("Content-Type", "application/json")
	handler.UpdateFlags(putCtx)
	require.Equal(t, http.StatusOK, putWriter.Code)

	var stored models.Setting
	require.NoError(t, db.Where("key = ?", retiredSecurityEventSettingKey).First(&stored).Error)
	assert.Equal(t, "true", stored.Value, "PUT must not change the retired security event setting")
}
