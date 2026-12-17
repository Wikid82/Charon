package handlers

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/ratelimit"
)

// PasswordAttemptGuard charges one account-password verification against the
// caller's sign-in budget. It returns false after writing the 429 response.
// Implemented by *middleware.AuthRateLimiter.
type PasswordAttemptGuard interface {
	AllowPasswordAttempt(c *gin.Context) bool
}

// unconfiguredGuardWarn caps the Error line written for refused checks.
var unconfiguredGuardWarn = ratelimit.NewWarnBudget(1, time.Minute, time.Now)

// allowPasswordAttempt charges one account-password check to guard. A nil guard
// refuses with 503 before any password is verified: a route that reaches a
// password check without its sign-in budget is a wiring error, never a pass.
func allowPasswordAttempt(guard PasswordAttemptGuard, c *gin.Context) bool {
	if guard != nil {
		return guard.AllowPasswordAttempt(c)
	}
	if ok, _ := unconfiguredGuardWarn.Take(); ok {
		middleware.GetRequestLogger(c).Error("Password check refused: sign-in protection is not configured for this route")
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Sign-in protection is unavailable"})
	return false
}
