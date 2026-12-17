package middleware

import (
	"fmt"
	"maps"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"

	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/metrics"
	"github.com/styxworks/charon/backend/internal/ratelimit"
	"github.com/styxworks/charon/backend/internal/security"
	"github.com/styxworks/charon/backend/internal/util"
)

// AuthRateLimitClass selects which per-client budget a route draws on.
type AuthRateLimitClass string

// Sign-in throttle classes (issue #1317).
const (
	// AuthRateLimitLogin is the strict budget shared by every password verification.
	AuthRateLimitLogin AuthRateLimitClass = "login"
	// AuthRateLimitSession is the looser budget for token and status routes.
	AuthRateLimitSession AuthRateLimitClass = "session"
	// AuthRateLimitVerify is the gateway check (GET /auth/verify). A valid gateway cookie is never charged; a cookie that
	// fails verification is charged to the session budget through ChargeFailedVerify.
	AuthRateLimitVerify AuthRateLimitClass = "verify"
	// AuthRateLimitExempt routes are never throttled.
	AuthRateLimitExempt AuthRateLimitClass = "exempt"
	// AuthRateLimitAccount labels the per-account password budget in metrics.
	// It is never assigned to a route; see AllowPasswordAttempt.
	AuthRateLimitAccount AuthRateLimitClass = "account"
	// AuthRateLimitAPIKey is the budget of one API key, keyed by its user. A key that does not match draws on the login budget instead.
	AuthRateLimitAPIKey AuthRateLimitClass = "api_key"
)

// Global cap on first-denial WARN lines, shared by all classes.
const (
	authThrottleWarnBurst    = 10
	authThrottleWarnInterval = time.Minute
)

// authEvictionWarnMsg is logged once per episode when a sign-in limiter drops its oldest tracked clients.
const authEvictionWarnMsg = "Login protection is tracking its maximum number of clients; the oldest are being dropped"

// detectorWarnInterval is the minimum spacing of forwarded-header WARNs per scope.
const detectorWarnInterval = 15 * time.Minute

const trustedProxiesDoc = "docs/configuration/trusted-proxies.md"

// authRouteClasses classifies every /api/v1/auth route by "METHOD full-path
// template". Routes missing from the table are throttled as session; the route
// inventory test fails until they are classified here.
var authRouteClasses = map[string]AuthRateLimitClass{
	"POST /api/v1/auth/login":                AuthRateLimitLogin,
	"POST /api/v1/auth/change-password":      AuthRateLimitSession,
	"POST /api/v1/auth/refresh":              AuthRateLimitSession,
	"GET /api/v1/auth/status":                AuthRateLimitSession,
	"GET /api/v1/auth/verify":                AuthRateLimitVerify,
	"POST /api/v1/auth/forward-auth/session": AuthRateLimitSession,
	"GET /api/v1/auth/me":                    AuthRateLimitExempt,
	"POST /api/v1/auth/logout":               AuthRateLimitExempt,
	"GET /api/v1/auth/accessible-hosts":      AuthRateLimitExempt,
	"GET /api/v1/auth/check-host/:uuid":      AuthRateLimitExempt,
	"GET /api/v1/auth/host-icons/:uuid":      AuthRateLimitExempt,
}

// AuthRouteClasses returns a copy of the route classification table.
func AuthRouteClasses() map[string]AuthRateLimitClass {
	return maps.Clone(authRouteClasses)
}

// AuthRouteClass returns the class for a route; unknown routes are session.
func AuthRouteClass(method, fullPath string) AuthRateLimitClass {
	if class, ok := authRouteClasses[method+" "+fullPath]; ok {
		return class
	}
	return AuthRateLimitSession
}

// AuthRateLimitBudget is one class's effective budget.
type AuthRateLimitBudget struct {
	Requests      int `json:"requests"`
	WindowSeconds int `json:"window_seconds"`
}

// ForwardedHeaderObservation records forwarded client-address headers sent by
// untrusted peers of one scope.
type ForwardedHeaderObservation struct {
	Count         uint64     `json:"count"`
	LastSeen      *time.Time `json:"last_seen"`
	LastPeer      string     `json:"last_peer"`
	LastPeerScope string     `json:"last_peer_scope"`
}

// ForwardedHeaderObservations splits observations by peer scope so public
// noise never masks a local (loopback/private) misconfiguration signal.
type ForwardedHeaderObservations struct {
	Local  ForwardedHeaderObservation `json:"local"`
	Public ForwardedHeaderObservation `json:"public"`
}

// AuthRateLimitStatus is the admin-visible state of the sign-in throttle.
type AuthRateLimitStatus struct {
	Enabled                   bool                        `json:"enabled"`
	Login                     AuthRateLimitBudget         `json:"login"`
	Session                   AuthRateLimitBudget         `json:"session"`
	APIKey                    AuthRateLimitBudget         `json:"api_key"`
	TrustedProxyCount         int                         `json:"trusted_proxy_count"`
	UntrustedForwardedHeaders ForwardedHeaderObservations `json:"untrusted_forwarded_headers"`
}

// AuthRateLimiterOption customizes NewAuthRateLimiter.
type AuthRateLimiterOption func(*AuthRateLimiter)

// WithAuthRateLimitClock injects the clock used by buckets and log caps (tests).
func WithAuthRateLimitClock(now func() time.Time) AuthRateLimiterOption {
	return func(a *AuthRateLimiter) { a.now = now }
}

// AuthRateLimiter is the always-on per-client throttle for sign-in and
// password-verifying routes, plus the forwarded-header detector.
type AuthRateLimiter struct {
	cfg   config.AuthRateLimitConfig
	now   func() time.Time
	login *ratelimit.KeyedLimiter
	// account holds one budget per signed-in user for password re-checks; it
	// applies on top of the per-address login budget.
	account *ratelimit.KeyedLimiter
	session *ratelimit.KeyedLimiter
	// apiKey holds one budget per API key, keyed by user ID.
	apiKey   *ratelimit.KeyedLimiter
	trusted  security.TrustedProxyMatcher
	warn     *ratelimit.WarnBudget
	detector *forwardedHeaderDetector
	// evictMu guards evictWarnedAt, the start of the last episode that logged an eviction WARN.
	evictMu       sync.Mutex
	evictWarnedAt time.Time
	// evictLog receives the eviction WARN; tests replace it to capture the line.
	evictLog *logrus.Entry
}

// NewAuthRateLimiter builds the throttle from cfg (normalized again here so
// hand-built configs get secure defaults) and the effective trusted-proxy list.
func NewAuthRateLimiter(cfg config.AuthRateLimitConfig, trustedProxies []string, opts ...AuthRateLimiterOption) (*AuthRateLimiter, error) {
	cfg, _ = cfg.Normalize()
	a := &AuthRateLimiter{
		cfg:      cfg,
		now:      time.Now,
		trusted:  security.NewTrustedProxyMatcher(trustedProxies),
		evictLog: logger.Log(),
	}
	for _, opt := range opts {
		opt(a)
	}

	var err error
	if a.login, err = newClassLimiter(cfg.LoginRequests, cfg.LoginWindowSec, a.now, a.evictionHook(AuthRateLimitLogin)); err != nil {
		return nil, fmt.Errorf("create login throttle: %w", err)
	}
	if a.session, err = newClassLimiter(cfg.SessionRequests, cfg.SessionWindowSec, a.now, a.evictionHook(AuthRateLimitSession)); err != nil {
		return nil, fmt.Errorf("create session throttle: %w", err)
	}
	if a.apiKey, err = newClassLimiter(cfg.ScriptRequests, cfg.ScriptWindowSec, a.now, a.evictionHook(AuthRateLimitAPIKey)); err != nil {
		return nil, fmt.Errorf("create api key throttle: %w", err)
	}
	if a.account, err = newClassLimiter(cfg.LoginRequests, cfg.LoginWindowSec, a.now, a.evictionHook(AuthRateLimitAccount)); err != nil {
		return nil, fmt.Errorf("create account throttle: %w", err)
	}
	a.warn = ratelimit.NewWarnBudget(authThrottleWarnBurst, authThrottleWarnInterval, a.now)
	a.detector = newForwardedHeaderDetector(a.now)
	return a, nil
}

func newClassLimiter(requests, windowSec int, now func() time.Time, onEvict func()) (*ratelimit.KeyedLimiter, error) {
	r, b := ratelimit.PerWindow(requests, time.Duration(windowSec)*time.Second)
	return ratelimit.NewKeyedLimiter(ratelimit.Config{Rate: r, Burst: b, Now: now, OnEvict: onEvict})
}

// evictionHook returns the OnEvict callback for the class limiter.
func (a *AuthRateLimiter) evictionHook(class AuthRateLimitClass) func() {
	return func() { a.recordEviction(class) }
}

// recordEviction counts one client dropped from the class limiter at its tracking cap. It logs one WARN per
// authThrottleWarnInterval episode, through the same budget as the denial WARNs.
func (a *AuthRateLimiter) recordEviction(class AuthRateLimitClass) {
	metrics.IncRateLimitEviction(string(class))

	a.evictMu.Lock()
	defer a.evictMu.Unlock()
	now := a.now()
	if !a.evictWarnedAt.IsZero() && now.Sub(a.evictWarnedAt) < authThrottleWarnInterval {
		return
	}
	if ok, suppressed := a.warn.Take(); ok {
		a.evictWarnedAt = now
		a.evictLog.WithFields(map[string]any{
			"class":      string(class),
			"suppressed": suppressed,
		}).Warn(authEvictionWarnMsg)
	}
}

// Middleware throttles the /api/v1/auth group per route class. The detector
// runs on every request, including exempt and bypassed ones.
func (a *AuthRateLimiter) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if a.admit(c, AuthRouteClass(c.Request.Method, c.FullPath())) {
			c.Next()
		}
	}
}

// Limit returns a handler that charges every request to class's budget and
// stops the chain with 429 once the budget is spent. Routes outside the /auth
// group use it for their own sign-in checks. It panics for the exempt class,
// which has no budget to charge (a wiring error caught at start-up).
func (a *AuthRateLimiter) Limit(class AuthRateLimitClass) gin.HandlerFunc {
	if class == AuthRateLimitExempt || class == AuthRateLimitVerify {
		panic("middleware: the exempt and verify classes have no per-request budget to charge")
	}
	return func(c *gin.Context) {
		if a.admit(c, class) {
			c.Next()
		}
	}
}

// AllowPasswordAttempt charges one password verification outside the /auth
// group. The caller's address draws on the login budget; when the caller is
// signed in, the account draws on its own budget as well, so the allowance
// follows the account across addresses. It returns false after writing the
// standard 429 response.
func (a *AuthRateLimiter) AllowPasswordAttempt(c *gin.Context) bool {
	a.detector.observe(c, a.trusted)
	if a.skip(c) {
		return true
	}
	if !a.allow(c, AuthRateLimitLogin) {
		return false
	}
	if id, ok := CallerID(c); ok && id > 0 {
		return a.allowAccount(c, id)
	}
	return true
}

// ChargeFailedVerify charges a gateway check that presented a cookie which did not verify. The charge draws on the
// session budget for the client address, so guessing cookies is throttled while valid cookies stay free. It returns
// false after writing the 429 response.
func (a *AuthRateLimiter) ChargeFailedVerify(c *gin.Context) bool {
	if a.skip(c) {
		return true
	}
	return a.allow(c, AuthRateLimitSession)
}

// allowAccount consumes one token from the signed-in account's password budget,
// or rejects with 429. A token already taken from the address budget is kept.
func (a *AuthRateLimiter) allowAccount(c *gin.Context, userID uint) bool {
	key := "user:" + strconv.FormatUint(uint64(userID), 10)
	decision := a.account.Allow(key)
	if decision.Allowed {
		return true
	}

	metrics.IncAuthRateLimited(string(AuthRateLimitAccount))
	entry := GetRequestLogger(c).WithFields(map[string]any{
		"class":   string(AuthRateLimitAccount),
		"user_id": userID,
		"route":   util.SanitizeForLog(c.FullPath()),
	})
	a.warn.LogDenial(entry, decision, "Password checks for one account were limited")
	ratelimit.Reject(c, decision)
	return false
}

// AllowAPIKey charges one request made with the API key of keyID (the key's user ID) to that key's own budget. It
// returns false after writing the 429 response.
func (a *AuthRateLimiter) AllowAPIKey(c *gin.Context, keyID string) bool {
	if a.skip(c) {
		return true
	}
	return a.charge(c, AuthRateLimitAPIKey, "apikey:"+keyID)
}

// apiKeyLookupAllowed checks, without charging, that the client still has login budget before a presented key is
// looked up. A spent budget answers 429 and no lookup happens, so a flood of wrong keys costs no database work. A
// key that does not match is then charged through chargeFailedKey.
func (a *AuthRateLimiter) apiKeyLookupAllowed(c *gin.Context) bool {
	if a.loginBudgetAvailable(c) {
		return true
	}
	key := clientaddr.ThrottleKey(c)
	a.deny(c, AuthRateLimitLogin, key, a.login.Peek(key))
	return false
}

// loginBudgetAvailable reports, without charging and without writing a response, whether the client address still has
// login budget. The optional resolver uses it to skip key lookups that the strict check would refuse.
func (a *AuthRateLimiter) loginBudgetAvailable(c *gin.Context) bool {
	return a.skip(c) || a.login.Peek(clientaddr.ThrottleKey(c)).Allowed
}

// chargeFailedKey charges a presented key that did not match to the client's login budget. It returns false after
// writing the 429 response.
func (a *AuthRateLimiter) chargeFailedKey(c *gin.Context) bool {
	if a.skip(c) {
		return true
	}
	return a.allow(c, AuthRateLimitLogin)
}

// allow consumes one token from the class bucket of the client address, or rejects with 429.
func (a *AuthRateLimiter) allow(c *gin.Context, class AuthRateLimitClass) bool {
	return a.charge(c, class, clientaddr.ThrottleKey(c))
}

// charge consumes one token from the class bucket for key, or rejects with 429.
func (a *AuthRateLimiter) charge(c *gin.Context, class AuthRateLimitClass, key string) bool {
	decision := a.limiterFor(class).Allow(key)
	if decision.Allowed {
		return true
	}
	a.deny(c, class, key, decision)
	return false
}

// limiterFor returns the bucket set that class draws on.
func (a *AuthRateLimiter) limiterFor(class AuthRateLimitClass) *ratelimit.KeyedLimiter {
	switch class {
	case AuthRateLimitLogin:
		return a.login
	case AuthRateLimitAPIKey:
		return a.apiKey
	default:
		return a.session
	}
}

// deny records a refused request and writes the 429 response. The log names the class and the bucket key only; a
// presented credential is never logged.
func (a *AuthRateLimiter) deny(c *gin.Context, class AuthRateLimitClass, key string, decision ratelimit.Decision) {
	metrics.IncAuthRateLimited(string(class))
	entry := GetRequestLogger(c).WithFields(map[string]any{
		"class":  string(class),
		"client": util.SanitizeForLog(key),
		"route":  util.SanitizeForLog(c.FullPath()),
	})
	a.warn.LogDenial(entry, decision, "Sign-in throttle limited a client")
	ratelimit.Reject(c, decision)
}

// admit runs the detector, honours the disabled switch and the emergency
// bypass, and charges class unless it is exempt. It returns false after
// writing the 429 response.
func (a *AuthRateLimiter) admit(c *gin.Context, class AuthRateLimitClass) bool {
	a.detector.observe(c, a.trusted)
	if a.skip(c) {
		return true
	}
	return class == AuthRateLimitExempt || class == AuthRateLimitVerify || a.allow(c, class)
}

// Status reports the effective budgets, trust list size and detector state.
func (a *AuthRateLimiter) Status() AuthRateLimitStatus {
	return AuthRateLimitStatus{
		Enabled:                   !a.cfg.Disabled,
		Login:                     AuthRateLimitBudget{Requests: a.cfg.LoginRequests, WindowSeconds: a.cfg.LoginWindowSec},
		Session:                   AuthRateLimitBudget{Requests: a.cfg.SessionRequests, WindowSeconds: a.cfg.SessionWindowSec},
		APIKey:                    AuthRateLimitBudget{Requests: a.cfg.ScriptRequests, WindowSeconds: a.cfg.ScriptWindowSec},
		TrustedProxyCount:         a.trusted.Len(),
		UntrustedForwardedHeaders: a.detector.snapshot(),
	}
}

func (a *AuthRateLimiter) skip(c *gin.Context) bool {
	return a.cfg.Disabled || IsEmergencyBypass(c)
}

// --- forwarded-header detector ----------------------------------------------------

type observationRecord struct {
	count    uint64
	lastSeen time.Time
	lastPeer netip.Addr
	scope    ratelimit.AddrScope
	warn     *ratelimit.WarnBudget
}

func (r *observationRecord) snapshot() ForwardedHeaderObservation {
	if r.count == 0 {
		return ForwardedHeaderObservation{}
	}
	seen := r.lastSeen
	peer := ""
	if r.lastPeer.IsValid() {
		peer = r.lastPeer.String()
	}
	return ForwardedHeaderObservation{Count: r.count, LastSeen: &seen, LastPeer: peer, LastPeerScope: string(r.scope)}
}

// forwardedHeaderDetector records requests whose TCP peer is not a trusted
// proxy but which carry X-Forwarded-For or X-Real-IP (headers Gin ignores).
type forwardedHeaderDetector struct {
	mu     sync.Mutex
	now    func() time.Time
	local  observationRecord
	public observationRecord
}

func newForwardedHeaderDetector(now func() time.Time) *forwardedHeaderDetector {
	return &forwardedHeaderDetector{
		now:    now,
		local:  observationRecord{warn: ratelimit.NewWarnBudget(1, detectorWarnInterval, now)},
		public: observationRecord{warn: ratelimit.NewWarnBudget(1, detectorWarnInterval, now)},
	}
}

func (d *forwardedHeaderDetector) observe(c *gin.Context, trusted security.TrustedProxyMatcher) {
	xff := c.GetHeader("X-Forwarded-For")
	realIP := c.GetHeader("X-Real-IP")
	if xff == "" && realIP == "" {
		return
	}

	peer, err := netip.ParseAddr(c.RemoteIP())
	if err == nil {
		peer = peer.WithZone("").Unmap()
	}
	if trusted.Contains(peer) {
		if !forwardedHeadersWellFormed(xff, realIP) {
			GetRequestLogger(c).WithField("peer", peer.String()).
				Debug("Trusted proxy sent a malformed forwarded client-address header; using the proxy address")
		}
		return
	}

	scope := ratelimit.ClassifyAddr(peer)
	d.mu.Lock()
	rec := &d.public
	if scope != ratelimit.ScopePublic {
		rec = &d.local
	}
	rec.count++
	rec.lastSeen = d.now().UTC()
	rec.lastPeer = peer
	rec.scope = scope
	count := rec.count
	emit, _ := rec.warn.Take()
	d.mu.Unlock()

	if emit {
		logUntrustedForwardedHeaders(c, peer, scope, count)
	}
}

func (d *forwardedHeaderDetector) snapshot() ForwardedHeaderObservations {
	d.mu.Lock()
	defer d.mu.Unlock()
	return ForwardedHeaderObservations{Local: d.local.snapshot(), Public: d.public.snapshot()}
}

// logUntrustedForwardedHeaders emits the scope-aware WARN. For public peers it
// never suggests trusting the address: anyone can send these headers.
func logUntrustedForwardedHeaders(c *gin.Context, peer netip.Addr, scope ratelimit.AddrScope, count uint64) {
	peerStr := ""
	if peer.IsValid() {
		peerStr = peer.String()
	}
	entry := GetRequestLogger(c).WithFields(map[string]any{"peer": peerStr, "scope": string(scope), "count": count})
	if scope == ratelimit.ScopePublic {
		entry.Warn("Ignored forwarded client-address headers sent from a public address that is not a trusted proxy. " +
			"This is usually a client sending forged headers and needs no action. See " + trustedProxiesDoc + ".")
		return
	}
	suffix := "/128"
	if peer.Is4() {
		suffix = "/32"
	}
	entry.Warn(fmt.Sprintf("Sign-in requests carry forwarded client-address headers from %s, which is not a trusted proxy, "+
		"so every visitor behind it shares one sign-in budget. If %s is your reverse proxy, add %s%s to "+
		"CHARON_TRUSTED_PROXIES. See %s.", peerStr, peerStr, peerStr, suffix, trustedProxiesDoc))
}

// forwardedHeadersWellFormed reports whether every X-Forwarded-For hop and the
// X-Real-IP value (when present) parse as IP addresses, as Gin requires.
func forwardedHeadersWellFormed(xff, realIP string) bool {
	if xff != "" {
		for _, hop := range strings.Split(xff, ",") {
			if net.ParseIP(strings.TrimSpace(hop)) == nil {
				return false
			}
		}
	}
	return realIP == "" || net.ParseIP(strings.TrimSpace(realIP)) != nil
}
