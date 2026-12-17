package middleware

import (
	"github.com/gin-gonic/gin"
	"github.com/styxworks/charon/backend/internal/services"
)

// OptionalAuth is the best-effort form of AuthMiddleware: it sets the caller when a session token authenticates and
// lets every request through otherwise. Routes that accept API keys build a CredentialResolver with the key service
// and use its Optional handler instead.
func OptionalAuth(authService *services.AuthService) gin.HandlerFunc {
	return NewCredentialResolver(authService, nil, nil).Optional()
}
