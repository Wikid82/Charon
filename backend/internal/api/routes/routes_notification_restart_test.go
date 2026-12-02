package routes

import (
	"context"
	"testing"

	"github.com/Wikid82/charon/backend/internal/config"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/services"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestRegister_ProvidersCreatedAtRuntimeStayEnabledAfterRestart starts the router twice against one database,
// with a provider created in between, and checks the provider is still enabled after the second start.
func TestRegister_ProvidersCreatedAtRuntimeStayEnabledAfterRestart(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(isolatedMemoryDSN(t)), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)

	cfg := config.Config{JWTSecret: "test-secret"}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	require.NoError(t, Register(ctx, gin.New(), db, cfg))

	provider := &models.NotificationProvider{
		Name:    "Runtime Gotify",
		Type:    "gotify",
		URL:     "https://gotify.example.com/message",
		Enabled: true,
	}
	require.NoError(t, services.NewNotificationService(db, nil).CreateProvider(provider))

	require.NoError(t, Register(ctx, gin.New(), db, cfg))

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", provider.ID).Error)
	assert.True(t, stored.Enabled, "provider should stay enabled after a restart")
	assert.Equal(t, "migrated", stored.MigrationState)
}
