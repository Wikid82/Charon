package cerberus

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"github.com/Wikid82/charon/backend/internal/api/middleware"
	"github.com/Wikid82/charon/backend/internal/metrics"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/ratelimit"
	"github.com/Wikid82/charon/backend/internal/util"
)

// Cap on per-episode WARN lines emitted by the Cerberus limiter.
const (
	rateLimitWarnBurst    = 10
	rateLimitWarnInterval = time.Minute
)

// apiRateLimiterName labels the API limiter in the eviction metric.
const apiRateLimiterName = "api"

// controlPlanePrefixes are the admin configuration paths exempt from the API
// limiter for validated admins, so an admin can always manage security settings.
var controlPlanePrefixes = []string{"/api/v1/security", "/api/v1/settings", "/api/v1/config"}

// isAdminSecurityControlPlaneRequest reports whether the request comes from an admin signed in with a session and
// targets a control-plane path (segment-aware). An API key is never exempt: it stays under the API budget.
func (c *Cerberus) isAdminSecurityControlPlaneRequest(ctx *gin.Context) bool {
	if !c.isAuthenticatedAdmin(ctx) || middleware.CallerCredential(ctx) != middleware.CredentialSession {
		return false
	}

	parsedPath := ctx.Request.URL.Path
	if rawPath := ctx.Request.URL.RawPath; rawPath != "" {
		if decoded, err := url.PathUnescape(rawPath); err == nil {
			parsedPath = decoded
		}
	}

	for _, prefix := range controlPlanePrefixes {
		if parsedPath == prefix || strings.HasPrefix(parsedPath, prefix+"/") {
			return true
		}
	}
	return false
}

// rateLimitEnabled applies the static mode, then lets the runtime setting
// override it in either direction.
func (c *Cerberus) rateLimitEnabled() bool {
	enabled := c.cfg.RateLimitMode == "enabled"
	if v, ok := c.getSetting(models.SecurityRateLimitEnabledSettingKey); ok {
		enabled = strings.EqualFold(v, "true")
	}
	return enabled
}

// positiveSetting returns the setting as a positive int, if present and valid.
func (c *Cerberus) positiveSetting(key string) (int, bool) {
	val, ok := c.getSetting(key)
	if !ok {
		return 0, false
	}
	v, err := strconv.Atoi(val)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

// effectiveRateLimit resolves the budget: built-in defaults, then positive
// static config values, then positive runtime settings.
func (c *Cerberus) effectiveRateLimit() (requests, windowSec, burst int) {
	requests, windowSec, burst = models.StandardRateLimitRequests, models.StandardRateLimitWindowSec, models.StandardRateLimitBurst

	if c.cfg.RateLimitRequests > 0 {
		requests = c.cfg.RateLimitRequests
	}
	if c.cfg.RateLimitWindowSec > 0 {
		windowSec = c.cfg.RateLimitWindowSec
	}
	if c.cfg.RateLimitBurst > 0 {
		burst = c.cfg.RateLimitBurst
	}

	if v, ok := c.positiveSetting("security.rate_limit.requests"); ok {
		requests = v
	}
	if v, ok := c.positiveSetting("security.rate_limit.window"); ok {
		windowSec = v
	}
	if v, ok := c.positiveSetting("security.rate_limit.burst"); ok {
		burst = v
	}
	return requests, windowSec, burst
}

// reconfigureLimiter applies a budget to the API limiter. It is a variable so tests can force a rejected budget.
var reconfigureLimiter = (*ratelimit.KeyedLimiter).Reconfigure

// applyAPIBudget sets the limiter to requests per windowSec, with burst as the bucket size.
func applyAPIBudget(limiter *ratelimit.KeyedLimiter, requests, windowSec, burst int) error {
	// float64 division: requests and windowSec are ints.
	return reconfigureLimiter(limiter, rate.Limit(float64(requests)/float64(windowSec)), burst)
}

// RateLimitMiddleware enforces the opt-in per-client API limit configured by
// security config and settings. Each call returns an independent limiter.
//
// A budget the limiter rejects falls back to the built-in defaults, so a request is still limited. If
// the defaults are rejected too, the request is refused with 503 rather than passed through unlimited.
func (c *Cerberus) RateLimitMiddleware() gin.HandlerFunc {
	clock := func() time.Time { return c.now() }
	r, b := ratelimit.PerWindow(models.StandardRateLimitRequests, models.StandardRateLimitWindowSec*time.Second)
	limiter := ratelimit.MustNewKeyedLimiter(ratelimit.Config{
		Rate:    r,
		Burst:   b,
		Now:     clock,
		OnEvict: func() { metrics.IncRateLimitEviction(apiRateLimiterName) },
	})

	return func(ctx *gin.Context) {
		if middleware.IsEmergencyBypass(ctx) || c.isAdminSecurityControlPlaneRequest(ctx) || !c.rateLimitEnabled() {
			ctx.Next()
			return
		}

		if !c.applyBudgetOrDefault(ctx, limiter) {
			ctx.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Rate limiting is unavailable"})
			return
		}

		key := ratelimit.ClientKey(ctx.ClientIP())
		decision := limiter.Allow(key)
		if decision.Allowed {
			ctx.Next()
			return
		}

		c.logRateLimitDenial(ctx, key, decision)
		ratelimit.Reject(ctx, decision)
	}
}

// applyBudgetOrDefault sets the configured budget on limiter. If the limiter rejects it, the built-in
// defaults are applied instead and the rejection is logged. It reports false only when the defaults are
// rejected too.
func (c *Cerberus) applyBudgetOrDefault(ctx *gin.Context, limiter *ratelimit.KeyedLimiter) bool {
	requests, windowSec, burst := c.effectiveRateLimit()
	err := applyAPIBudget(limiter, requests, windowSec, burst)
	if err == nil {
		return true
	}
	c.logBudgetError(ctx, err, "API rate limiter rejected the configured budget; using built-in defaults")

	err = applyAPIBudget(limiter, models.StandardRateLimitRequests, models.StandardRateLimitWindowSec, models.StandardRateLimitBurst)
	if err == nil {
		return true
	}
	c.logBudgetError(ctx, err, "API rate limiter rejected the built-in budget; request refused")
	return false
}

// logBudgetError logs a rejected budget at ERROR, within the shared WARN budget. No request data is logged.
func (c *Cerberus) logBudgetError(ctx *gin.Context, err error, msg string) {
	if ok, suppressed := c.rateLimitWarn.Take(); ok {
		middleware.GetRequestLogger(ctx).WithError(err).WithField("suppressed", suppressed).Error(msg)
	}
}

// logRateLimitDenial logs the first denial of an episode at WARN (globally
// capped) and everything else at DEBUG. No request data beyond the sanitized
// client key and route template is logged.
func (c *Cerberus) logRateLimitDenial(ctx *gin.Context, key string, d ratelimit.Decision) {
	entry := middleware.GetRequestLogger(ctx).WithFields(map[string]any{
		"client": util.SanitizeForLog(key),
		"route":  util.SanitizeForLog(ctx.FullPath()),
	})
	c.rateLimitWarn.LogDenial(entry, d, "API rate limit exceeded")
}
