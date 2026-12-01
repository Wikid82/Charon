package routes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/config"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/util"
)

const registerLegacyInviteToken = "register-legacy-invite-fixture"

// openDBWithLegacyInvite returns a database holding one pending invitee whose token is in the legacy column.
func openDBWithLegacyInvite(t *testing.T) (db *gorm.DB, userID uint) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(isolatedMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.User{}))
	expires := time.Now().Add(time.Hour)
	user := models.User{
		UUID:              uuid.NewString(),
		APIKey:            uuid.NewString(),
		Email:             "register-legacy@example.com",
		Role:              models.RoleUser,
		LegacyInviteToken: registerLegacyInviteToken,
		InviteExpires:     &expires,
		InviteStatus:      models.InviteStatusPending,
	}
	require.NoError(t, db.Create(&user).Error)
	return db, user.ID
}

func reloadRegisterUser(t *testing.T, db *gorm.DB, id uint) models.User {
	t.Helper()
	var user models.User
	require.NoError(t, db.First(&user, id).Error)
	return user
}

func TestRegister_HashesLegacyInviteTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, id := openDBWithLegacyInvite(t)

	require.NoError(t, Register(context.Background(), gin.New(), db, config.Config{JWTSecret: "test-secret"}))

	stored := reloadRegisterUser(t, db, id)
	assert.Equal(t, util.HashInviteToken(registerLegacyInviteToken), stored.InviteTokenHash)
	assert.Empty(t, stored.LegacyInviteToken)
}

func TestRegister_InviteHashFailureDoesNotStopStartup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, id := openDBWithLegacyInvite(t)
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:refuse_invite_hash", func(tx *gorm.DB) {
		if fields, ok := tx.Statement.Dest.(map[string]any); ok {
			if _, hashing := fields["invite_token_hash"]; hashing {
				_ = tx.AddError(errors.New("update refused by test"))
			}
		}
	}))

	require.NoError(t, Register(context.Background(), gin.New(), db, config.Config{JWTSecret: "test-secret"}))

	require.NoError(t, db.Callback().Update().Remove("test:refuse_invite_hash"))
	stored := reloadRegisterUser(t, db, id)
	assert.Equal(t, registerLegacyInviteToken, stored.LegacyInviteToken)
	assert.Empty(t, stored.InviteTokenHash)
}
