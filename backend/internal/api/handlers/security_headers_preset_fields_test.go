package handlers

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestSecurityHeadersCreate_IgnoresPresetMarkers describes a create that sends the preset markers: the client cannot make
// a profile a preset, so the stored profile carries no preset marker.
func TestSecurityHeadersCreate_IgnoresPresetMarkers(t *testing.T) {
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.SecurityHeaderProfile{}, &models.ProxyHost{}))
	router := roleStampRouter("admin")
	handler := NewSecurityHeadersHandler(db, nil)
	router.POST("/api/v1/security/headers/profiles", handler.CreateProfile)

	w := serveJSON(t, router, http.MethodPost, "/api/v1/security/headers/profiles",
		`{"name":"sneaky","is_preset":true,"preset_type":"strict"}`)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var stored models.SecurityHeaderProfile
	require.NoError(t, db.Where("name = ?", "sneaky").First(&stored).Error)
	assert.False(t, stored.IsPreset)
	assert.Equal(t, "", stored.PresetType)
}

// TestSecurityHeadersUpdate_KeepsCreatedAtAndPresetMarkers describes an update that sends new preset markers and a new
// creation time: the stored creation time and markers are kept, and the other fields are updated.
func TestSecurityHeadersUpdate_KeepsCreatedAtAndPresetMarkers(t *testing.T) {
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.SecurityHeaderProfile{}, &models.ProxyHost{}))
	require.NoError(t, db.Create(&models.SecurityHeaderProfile{UUID: "6f1c2b3a-4d5e-4f60-8a7b-9c0d1e2f3a4b", Name: "before", PresetType: "custom-marker"}).Error)
	var original models.SecurityHeaderProfile
	require.NoError(t, db.Where("uuid = ?", "6f1c2b3a-4d5e-4f60-8a7b-9c0d1e2f3a4b").First(&original).Error)

	router := roleStampRouter("admin")
	handler := NewSecurityHeadersHandler(db, nil)
	router.PUT("/api/v1/security/headers/profiles/:uuid", handler.UpdateProfile)

	w := serveJSON(t, router, http.MethodPut, "/api/v1/security/headers/profiles/"+original.UUID,
		`{"name":"after","is_preset":true,"preset_type":"strict","created_at":"2001-01-01T00:00:00Z"}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var stored models.SecurityHeaderProfile
	require.NoError(t, db.First(&stored, original.ID).Error)
	assert.Equal(t, "after", stored.Name)
	assert.False(t, stored.IsPreset)
	assert.Equal(t, "custom-marker", stored.PresetType)
	assert.True(t, original.CreatedAt.Equal(stored.CreatedAt), "created_at is kept: got %s want %s", stored.CreatedAt, original.CreatedAt)
}
