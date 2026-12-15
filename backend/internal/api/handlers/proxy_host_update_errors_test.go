package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/services"
)

// TestRespondHostWriteErrorMapsUpdateOutcomes pins the answer of each outcome of a host write: a missing host is 404, a
// save that kept losing the race is 409 with its error_code, and a storage failure is 500 with the generic text only.
func TestRespondHostWriteErrorMapsUpdateOutcomes(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	storageErr := fmt.Errorf("%w: %w", services.ErrHostStorage, fmt.Errorf("no such table: locations"))

	tests := []struct {
		name      string
		err       error
		status    int
		wantError string
		wantCode  string
	}{
		{"missing host", services.ErrProxyHostNotFound, http.StatusNotFound, "proxy host not found", ""},
		{"changed during save", services.ErrProxyHostChangedDuringSave, http.StatusConflict, services.ErrProxyHostChangedDuringSave.Error(), codeProxyHostChanged},
		{"storage failure", storageErr, http.StatusInternalServerError, msgHostStorage, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			respondHostWriteError(c, tt.err)

			assert.Equal(t, tt.status, rec.Code)
			var body map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, tt.wantError, body["error"])
			if tt.wantCode != "" {
				assert.Equal(t, tt.wantCode, body["error_code"])
			}
			assert.NotContains(t, rec.Body.String(), "no such table")
		})
	}
}

// TestProxyHostUpdateOfAMissingHostIsNotFound checks the front door: the body is read first, then the missing host is a
// 404 with the usual text.
func TestProxyHostUpdateOfAMissingHostIsNotFound(t *testing.T) {
	t.Parallel()
	router, _ := setupTestRouter(t)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/proxy-hosts/"+uuid.NewString(), strings.NewReader(`{"name":"gone"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusNotFound, resp.Code)
	assert.Contains(t, resp.Body.String(), "proxy host not found")
}

// TestProxyHostUpdateStorageFailureAnswersInternalErrorWithoutDriverText drops the locations table, so the stored set
// cannot be read during the save. The answer is 500 with the generic text, and the driver text stays out of it.
func TestProxyHostUpdateStorageFailureAnswersInternalErrorWithoutDriverText(t *testing.T) {
	t.Parallel()
	router, db := setupTestRouter(t)

	host := &models.ProxyHost{
		UUID:        uuid.NewString(),
		Name:        "Storage Host",
		DomainNames: "storage-failure.example.com",
		ForwardHost: "localhost",
		ForwardPort: 8080,
		Enabled:     true,
	}
	require.NoError(t, db.Create(host).Error)
	require.NoError(t, db.Migrator().DropTable(&models.Location{}))

	req := httptest.NewRequest(http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, strings.NewReader(`{"name":"renamed"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusInternalServerError, resp.Code)
	assert.Contains(t, resp.Body.String(), msgHostStorage)
	assert.NotContains(t, resp.Body.String(), "locations")
}

// TestProxyHostUpdateKeepsStoredLocationsUntilTheyAreWritten checks the interim behaviour: a sent location set is
// checked but not written, so the stored set is kept and returned.
func TestProxyHostUpdateKeepsStoredLocationsUntilTheyAreWritten(t *testing.T) {
	t.Parallel()
	router, db := setupTestRouter(t)

	host := &models.ProxyHost{
		UUID:        uuid.NewString(),
		Name:        "Interim Host",
		DomainNames: "interim-locations.example.com",
		ForwardHost: "localhost",
		ForwardPort: 8080,
		Enabled:     true,
		Locations:   []models.Location{{UUID: uuid.NewString(), Path: "/kept", ForwardHost: "localhost", ForwardPort: 8080, ForwardScheme: "http"}},
	}
	require.NoError(t, db.Create(host).Error)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, strings.NewReader(`{"locations":[]}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	require.Equal(t, http.StatusOK, resp.Code)
	var stored []models.Location
	require.NoError(t, db.Where("proxy_host_id = ?", host.ID).Find(&stored).Error)
	assert.Len(t, stored, 1)
}

// TestParseForwardPortFieldRangeUsesTheSharedError checks that every out-of-range value answers the one shared range
// error, so create and update report the same text.
func TestParseForwardPortFieldRangeUsesTheSharedError(t *testing.T) {
	t.Parallel()
	for _, value := range []any{float64(0), float64(70000), 0, -1, "", "0", "70000"} {
		_, err := parseForwardPortField(value)
		assert.ErrorIs(t, err, services.ErrForwardPortRange, "value %v", value)
	}
	_, err := parseForwardPortField("abc")
	assert.NotErrorIs(t, err, services.ErrForwardPortRange)
}
