package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

const forwardSchemeRefusedMessage = "forward scheme must be http or https"

func TestProxyHostCreate_ForwardScheme_Refused(t *testing.T) {
	t.Parallel()
	router, db := setupTestRouter(t)

	body := `{"name":"Scheme","domain_names":"scheme-create.example.com","forward_host":"localhost","forward_port":8080,"forward_scheme":"ftp","enabled":true}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/proxy-hosts", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	require.Equal(t, http.StatusBadRequest, resp.Code)
	assertErrorMessage(t, resp.Body.Bytes(), forwardSchemeRefusedMessage)
	var n int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("domain_names = ?", "scheme-create.example.com").Count(&n).Error)
	assert.Zero(t, n)
}

func TestProxyHostCreate_ForwardScheme_NormalizedToHTTPS(t *testing.T) {
	t.Parallel()
	router, db := setupTestRouter(t)

	body := `{"name":"Scheme","domain_names":"scheme-normal.example.com","forward_host":"localhost","forward_port":8443,"forward_scheme":" HTTPS ","enabled":true}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/proxy-hosts", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	require.Equal(t, http.StatusCreated, resp.Code)
	var stored models.ProxyHost
	require.NoError(t, db.Where("domain_names = ?", "scheme-normal.example.com").First(&stored).Error)
	assert.Equal(t, "https", stored.ForwardScheme)
}

func TestProxyHostCreate_LocationForwardScheme_Refused(t *testing.T) {
	t.Parallel()
	router, db := setupTestRouter(t)

	body := `{"name":"Scheme","domain_names":"loc-scheme.example.com","forward_host":"localhost","forward_port":8080,"enabled":true,` +
		`"locations":[{"path":"/api","forward_host":"localhost","forward_port":9000,"forward_scheme":"gopher"}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/proxy-hosts", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	require.Equal(t, http.StatusBadRequest, resp.Code)
	assertErrorMessage(t, resp.Body.Bytes(), forwardSchemeRefusedMessage)
	var n int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("domain_names = ?", "loc-scheme.example.com").Count(&n).Error)
	assert.Zero(t, n)
}

func TestProxyHostUpdate_ForwardScheme_Refused(t *testing.T) {
	t.Parallel()
	router, db := setupTestRouter(t)

	host := &models.ProxyHost{
		UUID:          "scheme-update-refused",
		Name:          "Scheme Update",
		DomainNames:   "scheme-update.example.com",
		ForwardHost:   "localhost",
		ForwardPort:   8080,
		ForwardScheme: "http",
		Enabled:       true,
	}
	require.NoError(t, db.Create(host).Error)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, strings.NewReader(`{"forward_scheme":"ftp"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	require.Equal(t, http.StatusBadRequest, resp.Code)
	assertErrorMessage(t, resp.Body.Bytes(), forwardSchemeRefusedMessage)
	var stored models.ProxyHost
	require.NoError(t, db.Where("uuid = ?", host.UUID).First(&stored).Error)
	assert.Equal(t, "http", stored.ForwardScheme, "a refused scheme must not be stored")
}

// assertErrorMessage checks the JSON error field of a response body.
func assertErrorMessage(t *testing.T, body []byte, want string) {
	t.Helper()
	var payload struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal(body, &payload))
	assert.Equal(t, want, payload.Error)
}
