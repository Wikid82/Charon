package caddy_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// TestManagerApplyConfig_OmitsHostsWithNamelessLocations applies the real listener
// target guard through the manager and checks the config pushed to the server.
// Hosts whose location forward host names no host are left out, on any port.
func TestManagerApplyConfig_OmitsHostsWithNamelessLocations(t *testing.T) {
	var mu sync.Mutex
	var pushed []byte
	caddyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err == nil && r.URL.Path == "/load" {
			mu.Lock()
			pushed = body
			mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer caddyServer.Close()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(
		&models.OrthrusAgent{}, &models.ProxyHost{}, &models.Location{},
		&models.Setting{}, &models.CaddyConfig{}, &models.SSLCertificate{},
	))

	hosts := []models.ProxyHost{
		{
			UUID: "empty-location", DomainNames: "empty-location.example.com",
			ForwardHost: "10.0.0.5", ForwardPort: 8080, Enabled: true,
			Locations: []models.Location{{UUID: "loc-empty", Path: "/a", ForwardHost: "", ForwardPort: 9101}},
		},
		{
			UUID: "bracket-location", DomainNames: "bracket-location.example.com",
			ForwardHost: "10.0.0.6", ForwardPort: 8080, Enabled: true,
			Locations: []models.Location{{UUID: "loc-brackets", Path: "/b", ForwardHost: "[]", ForwardPort: 9102}},
		},
		{
			UUID: "served", DomainNames: "served.example.com",
			ForwardHost: "10.0.0.7", ForwardPort: 8080, Enabled: true,
		},
	}
	for i := range hosts {
		require.NoError(t, db.Create(&hosts[i]).Error)
	}

	adminURL, err := url.Parse(caddyServer.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(adminURL.Port())
	require.NoError(t, err)
	manager := caddy.NewManager(caddy.NewClientWithExpectedPort(caddyServer.URL, port), db, t.TempDir(), "", false, config.SecurityConfig{})
	manager.SetForwardTargetGuard(services.NewListenerTargetGuard(db))

	require.NoError(t, manager.ApplyConfig(context.Background()))

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, pushed, "a config must reach the server")
	body := string(pushed)
	assert.Contains(t, body, "served.example.com", "a valid host stays in the config")
	assert.NotContains(t, body, "empty-location.example.com")
	assert.NotContains(t, body, "bracket-location.example.com")
	assert.NotContains(t, body, "9101", "no dial on the nameless location port")
	assert.NotContains(t, body, "9102", "no dial on the nameless location port")
	assert.Equal(t, map[string]struct{}{"empty-location": {}, "bracket-location": {}}, manager.LeftOutHostUUIDs())
}
