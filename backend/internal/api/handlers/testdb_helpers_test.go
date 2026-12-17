package handlers

import (
	"testing"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil"
)

// handlerModels is the schema every handler test database starts with. Handler tests that need more tables
// migrate them with their own AutoMigrate call.
var handlerModels = []any{
	&models.User{},
	&models.ProxyHost{},
	&models.ProxyHostIcon{},
	&models.Location{},
	&models.RemoteServer{},
	&models.Notification{},
	&models.NotificationProvider{},
	&models.NotificationTemplate{},
	&models.NotificationConfig{},
	&models.Setting{},
	&models.SecurityConfig{},
	&models.SecurityDecision{},
	&models.SecurityAudit{},
	&models.SecurityRuleSet{},
	&models.SecurityHeaderProfile{},
	&models.SSLCertificate{},
	&models.AccessList{},
	&models.UptimeMonitor{},
	&models.UptimeHeartbeat{},
	&models.UptimeHost{},
	&models.UptimeNotificationEvent{},
	&models.ImportSession{},
	&models.CaddyConfig{},
	&models.Domain{},
	&models.CrowdsecConsoleEnrollment{},
	&models.CrowdsecApplyJob{},
	&models.CrowdSecWhitelist{},
	&models.Plugin{},
	&models.DNSProvider{},
	&models.DNSProviderCredential{},
	&models.EncryptionKeyVersion{},
}

// OpenTestDB opens a database unique to this test, on the production driver and pragmas, with the CrowdSec
// whitelist table migrated. Production migrates that table at start-up, and an import rewrites the whitelist
// file from it.
func OpenTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return testutil.OpenMemoryDB(t, testutil.WithModels(&models.CrowdSecWhitelist{}))
}

// OpenTestDBWithMigrations opens a database unique to this test and migrates every model in handlerModels.
func OpenTestDBWithMigrations(t *testing.T) *gorm.DB {
	t.Helper()
	return testutil.OpenMemoryDB(t, testutil.WithModels(handlerModels...))
}
