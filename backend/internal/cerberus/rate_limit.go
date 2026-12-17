package cerberus

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/metrics"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/ratelimit"
	"github.com/styxworks/charon/backend/internal/util"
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

// RateLimitEnabled applies the static mode, then lets the runtime setting
// override it in either direction.
func (c *Cerberus) RateLimitEnabled() bool {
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

// Sources name where a budget value came from. "default" is the built-in value, "environment" a positive
// static config value (set in the environment), and "setting" a positive runtime setting.
const (
	APIRateLimitSourceDefault     = "default"
	APIRateLimitSourceEnvironment = "environment"
	APIRateLimitSourceSetting     = "setting"
)

// APIRateLimitSources names the source of each value in an APIRateLimitBudget.
type APIRateLimitSources struct {
	Requests  string `json:"requests"`
	WindowSec string `json:"window_sec"`
	Burst     string `json:"burst"`
}

// APIRateLimitBudget is the management API budget the limiter enforces, with the source of each value.
type APIRateLimitBudget struct {
	Requests  int                 `json:"requests"`
	WindowSec int                 `json:"window_sec"`
	Burst     int                 `json:"burst"`
	Sources   APIRateLimitSources `json:"sources"`
}

// EffectiveAPIRateLimit resolves the budget: built-in defaults, then positive static config values, then positive
// runtime settings. The limiter and the admin report both use this resolution.
func (c *Cerberus) EffectiveAPIRateLimit() APIRateLimitBudget {
	requests, requestsSource := c.resolveBudgetValue(models.StandardRateLimitRequests, c.cfg.RateLimitRequests, models.SecurityRateLimitRequestsSettingKey)
	windowSec, windowSource := c.resolveBudgetValue(models.StandardRateLimitWindowSec, c.cfg.RateLimitWindowSec, models.SecurityRateLimitWindowSettingKey)
	burst, burstSource := c.resolveBudgetValue(models.StandardRateLimitBurst, c.cfg.RateLimitBurst, models.SecurityRateLimitBurstSettingKey)
	return APIRateLimitBudget{
		Requests:  requests,
		WindowSec: windowSec,
		Burst:     burst,
		Sources:   APIRateLimitSources{Requests: requestsSource, WindowSec: windowSource, Burst: burstSource},
	}
}

// resolveBudgetValue applies the precedence for one budget field and reports where the value came from.
func (c *Cerberus) resolveBudgetValue(defaultValue, configValue int, settingKey string) (value int, source string) {
	value, source = defaultValue, APIRateLimitSourceDefault
	if configValue > 0 {
		value, source = configValue, APIRateLimitSourceEnvironment
	}
	if v, ok := c.positiveSetting(settingKey); ok {
		value, source = v, APIRateLimitSourceSetting
	}
	return value, source
}

// reconfigureLimiter applies a budget to the API limiter. It is a variable so tests can force a rejected budget.
var reconfigureLimiter = (*ratelimit.KeyedLimiter).Reconfigure

// applyAPIBudget sets the limiter to requests per windowSec, with burst as the bucket size.
func applyAPIBudget(limiter *ratelimit.KeyedLimiter, requests, windowSec, burst int) error {
	// float64 division: requests and windowSec are ints.
	return reconfigureLimiter(limiter, rate.Limit(float64(requests)/float64(windowSec)), burst)
}

// RouteKey names one route by HTTP method and by the route template gin matched, for example
// {Method: "POST", Path: "/api/v1/auth/login"}. Matching is exact: a URL prefix or a longer path never matches.
type RouteKey struct {
	Method string
	Path   string
}

// isExemptRoute reports whether the request matches one of the exempt routes exactly. An API key is never exempt, so
// a key presented to an exempt route stays under the API budget.
func isExemptRoute(ctx *gin.Context, exempt map[RouteKey]struct{}) bool {
	if len(exempt) == 0 || middleware.CallerCredential(ctx) == middleware.CredentialAPIKey {
		return false
	}
	_, ok := exempt[RouteKey{Method: ctx.Request.Method, Path: ctx.FullPath()}]
	return ok
}

// RateLimitMiddleware enforces the opt-in per-client API limit configured by
// security config and settings. Each call returns an independent limiter.
//
// Requests to the exempt routes are not counted, so a caller can always reach them even when the budget is spent.
// Callers must pass only routes that keep their own sign-in throttle or are trivial reads. Admin session requests
// to the control plane are exempt as well.
//
// A budget the limiter rejects falls back to the built-in defaults, so a request is still limited. If
// the defaults are rejected too, the request is refused with 503 rather than passed through unlimited.
func (c *Cerberus) RateLimitMiddleware(exempt ...RouteKey) gin.HandlerFunc {
	clock := func() time.Time { return c.now() }
	r, b := ratelimit.PerWindow(models.StandardRateLimitRequests, models.StandardRateLimitWindowSec*time.Second)
	limiter := ratelimit.MustNewKeyedLimiter(ratelimit.Config{
		Rate:    r,
		Burst:   b,
		Now:     clock,
		OnEvict: func() { metrics.IncRateLimitEviction(apiRateLimiterName) },
	})
	exemptRoutes := make(map[RouteKey]struct{}, len(exempt))
	for _, route := range exempt {
		exemptRoutes[route] = struct{}{}
	}

	return func(ctx *gin.Context) {
		if middleware.IsEmergencyBypass(ctx) || c.isAdminSecurityControlPlaneRequest(ctx) ||
			isExemptRoute(ctx, exemptRoutes) || !c.RateLimitEnabled() {
			ctx.Next()
			return
		}

		if !c.applyBudgetOrDefault(ctx, limiter) {
			ctx.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Rate limiting is unavailable"})
			return
		}

		key := clientaddr.ThrottleKey(ctx)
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
	budget := c.EffectiveAPIRateLimit()
	err := applyAPIBudget(limiter, budget.Requests, budget.WindowSec, budget.Burst)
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
