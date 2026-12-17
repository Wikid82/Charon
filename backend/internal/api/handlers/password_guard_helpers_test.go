package handlers

import (
	"time"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/ratelimit"
)

// fakePasswordGuard records calls and denies with the standard 429 when allow is false.
type fakePasswordGuard struct {
	allow bool
	calls int
}

func (g *fakePasswordGuard) AllowPasswordAttempt(c *gin.Context) bool {
	g.calls++
	if !g.allow {
		ratelimit.Reject(c, ratelimit.Decision{RetryAfter: time.Minute})
	}
	return g.allow
}

// allowAllPasswordGuard admits every password check. Handler tests that do not
// exercise throttling install it so guarded paths run to their normal answers.
type allowAllPasswordGuard struct{}

func (allowAllPasswordGuard) AllowPasswordAttempt(*gin.Context) bool { return true }
