package services

import (
	"testing"

	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Until the generator routes path prefixes (a later commit), the service refuses any non-empty prefix on both write
// paths and stores nothing.
func TestProxyHostService_PathPrefixRefusedUntilSupported(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)

	host := &models.ProxyHost{UUID: "pp1", DomainNames: "app.example.com", ForwardHost: "127.0.0.1", ForwardPort: 80, PathPrefix: "/deploy"}
	assert.EqualError(t, svc.Create(host), "path prefixes are not supported yet")

	var count int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&count).Error)
	assert.Zero(t, count)

	plain := &models.ProxyHost{UUID: "pp2", DomainNames: "app.example.com", ForwardHost: "127.0.0.1", ForwardPort: 80}
	require.NoError(t, svc.Create(plain))
	plain.PathPrefix = "/deploy"
	assert.EqualError(t, svc.Update(plain), "path prefixes are not supported yet")
}

func TestProxyHostService_EmptyPathPrefixAccepted(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)

	host := &models.ProxyHost{UUID: "pp3", DomainNames: "app.example.com", ForwardHost: "127.0.0.1", ForwardPort: 80, PathPrefix: ""}
	require.NoError(t, svc.Create(host))
}
