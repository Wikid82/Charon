package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// bearerToken returns the token an Authorization header value carries: the value without an optional "Bearer " prefix.
// An empty result means the header carries no token. extractCredential and the browser origin check share this rule.
func bearerToken(authHeader string) string {
	return strings.TrimPrefix(authHeader, "Bearer ")
}

func extractAuthCookieToken(c *gin.Context) string {
	if c.Request == nil {
		return ""
	}

	token := ""
	for _, cookie := range c.Request.Cookies() {
		if cookie.Name != "auth_token" {
			continue
		}

		if cookie.Value == "" {
			continue
		}

		token = cookie.Value
	}

	return token
}

func RequireRole(role models.UserRole) gin.HandlerFunc {
	return func(c *gin.Context) {
		userRole := CallerRole(c)
		if userRole == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
			return
		}

		if userRole != string(role) && userRole != string(models.RoleAdmin) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Forbidden"})
			return
		}

		c.Next()
	}
}

func RequireManagementAccess() gin.HandlerFunc {
	return func(c *gin.Context) {
		role := CallerRole(c)
		if role == string(models.RolePassthrough) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Pass-through users cannot access management features"})
			return
		}
		c.Next()
	}
}

// AuthMiddleware authenticates session tokens only. It refuses API keys, because no key service is passed. Routes
// that accept keys build a CredentialResolver with the key service and use its Middleware.
func AuthMiddleware(authService *services.AuthService) gin.HandlerFunc {
	return NewCredentialResolver(authService, nil, nil).Middleware()
}
