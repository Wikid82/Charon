package handlers

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wikid82/charon/backend/internal/api/middleware"
	"github.com/Wikid82/charon/backend/internal/logger"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/security"
	"github.com/Wikid82/charon/backend/internal/services"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type AuthHandler struct {
	authService    *services.AuthService
	db             *gorm.DB
	trustedProxies security.TrustedProxyMatcher
	passwordGuard  PasswordAttemptGuard
}

func NewAuthHandler(authService *services.AuthService, trustedProxies []string) *AuthHandler {
	return &AuthHandler{authService: authService, trustedProxies: security.NewTrustedProxyMatcher(trustedProxies)}
}

// SetPasswordAttemptGuard charges change-password checks to the sign-in budget.
func (h *AuthHandler) SetPasswordAttemptGuard(g PasswordAttemptGuard) {
	h.passwordGuard = g
}

// NewAuthHandlerWithDB creates an AuthHandler with database access for forward auth.
func NewAuthHandlerWithDB(authService *services.AuthService, db *gorm.DB, trustedProxies []string) *AuthHandler {
	return &AuthHandler{authService: authService, db: db, trustedProxies: security.NewTrustedProxyMatcher(trustedProxies)}
}

// requestScheme resolves the scheme the client used. A verified origin record
// from Charon's own proxy, or X-Forwarded-Proto from a trusted peer, supplies it
// (see middleware.ForwardedRequest); otherwise the request's own scheme is used.
func requestScheme(c *gin.Context, trustedProxies security.TrustedProxyMatcher) string {
	if scheme, _ := middleware.ForwardedRequest(c, trustedProxies); scheme != "" {
		return scheme
	}
	if c.Request != nil && c.Request.TLS != nil {
		return "https"
	}
	if c.Request != nil && c.Request.URL != nil && c.Request.URL.Scheme != "" {
		return strings.ToLower(c.Request.URL.Scheme)
	}
	return "http"
}

func normalizeHost(rawHost string) string {
	host := strings.TrimSpace(rawHost)
	if host == "" {
		return ""
	}

	if strings.Contains(host, ":") {
		if parsedHost, _, err := net.SplitHostPort(host); err == nil {
			host = parsedHost
		}
	}

	return strings.Trim(host, "[]")
}

// tailscaleCGNAT is Tailscale's default address range (RFC 6598 "Shared
// Address Space" / carrier-grade NAT) — not covered by net.IP.IsPrivate(),
// which only implements RFC 1918 + IPv6 ULA. Self-hosted access over a
// Tailscale mesh without TLS termination is a legitimate, expected Charon
// deployment mode (Big Picture, CLAUDE.md), so it must be treated the same
// as any other private-network origin for the Secure-cookie downgrade below.
//
// Risk acceptance: unlike RFC 1918 space, a CGNAT pool can in principle be
// shared with mutually-untrusting tenants (mobile carriers, some ISPs) — the
// IP alone can't distinguish "this admin's own Tailscale mesh" from "another
// CGNAT tenant." This is an inherent limitation of the address family, not a
// code defect, and is accepted here as consistent with Charon's self-hosted/
// LAN/VPN-mesh threat model.
var tailscaleCGNAT = func() *net.IPNet {
	_, block, err := net.ParseCIDR("100.64.0.0/10")
	if err != nil {
		panic(err) // unreachable: constant, valid CIDR
	}
	return block
}()

func isLocalOrPrivateHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}

	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}

	if ip.IsLoopback() || ip.IsPrivate() {
		return true
	}

	return tailscaleCGNAT.Contains(ip)
}

func isLocalRequest(c *gin.Context, trustedProxies security.TrustedProxyMatcher) bool {
	if c.Request == nil {
		return false
	}

	// A verified origin record carries the real client address.
	if origin, ok := middleware.RequestOriginFrom(c); ok {
		return isLocalOrPrivateHost(origin.Addr)
	}

	if middleware.TrustedPeer(c, trustedProxies) {
		candidates := []string{normalizeHost(c.Request.Host)}
		if c.Request.URL != nil {
			candidates = append(candidates, normalizeHost(c.Request.URL.Host))
		}
		_, forwardedHosts := middleware.ForwardedRequest(c, trustedProxies)
		for _, forwardedHost := range forwardedHosts {
			candidates = append(candidates, normalizeHost(forwardedHost))
		}
		for _, host := range candidates {
			if host != "" && isLocalOrPrivateHost(host) {
				return true
			}
		}
		return false
	}

	// Untrusted peer: Host, X-Forwarded-Host, Origin, and Referer are all
	// values the connecting client fully controls and the server cannot
	// verify — a raw HTTP client hitting this port directly can set Host to
	// anything ("curl -H 'Host: 127.0.0.1' http://public-charon:8080/") just
	// as trivially as it can set X-Forwarded-Host. The one fact this server
	// can actually trust is who opened the TCP connection.
	peerIP := normalizeHost(c.Request.RemoteAddr)
	return peerIP != "" && isLocalOrPrivateHost(peerIP)
}

// setSecureCookie sets an auth cookie with security best practices
//   - HttpOnly: prevents JavaScript access (XSS protection)
//   - Secure: true for HTTPS, or for any request whose origin is not
//     local/private (fail-safe: a plain-HTTP request from a public host still
//     gets Secure=true, so the browser silently drops the cookie rather than
//     transmit it unencrypted — the Authorization-header token path in
//     extractAuthToken remains available regardless). Secure is false
//     only when scheme != "https" AND isLocalRequest(c) is true (loopback,
//     RFC 1918, IPv6 ULA, or Tailscale/CGNAT 100.64.0.0/10) — this is what
//     lets the cookie-fallback auth path (used by navigation-triggered
//     downloads, see PR #1136) work for Charon's
//     documented self-hosted LAN/VPN-mesh deployment mode without TLS
//     termination.
//   - SameSite: Lax for any local/private-network request (regardless of scheme),
//     Strict otherwise (public HTTPS only)
func setSecureCookie(c *gin.Context, name, value string, maxAge int, trustedProxies security.TrustedProxyMatcher) {
	setCookie(c, name, value, maxAge, cookieOptions{}, trustedProxies)
}

// cookieOptions holds the settings that differ between auth cookies. The zero value
// keeps the host-only, request-derived defaults that the management session cookie uses.
type cookieOptions struct {
	// Domain scopes the cookie. Empty means host-only (the current host).
	Domain string
	// SameSite overrides the request-derived SameSite mode. Zero means derive it from the request.
	SameSite http.SameSite
}

// setCookie sets an auth cookie. Secure, HttpOnly and Path follow the rules described on
// setSecureCookie. Domain and SameSite come from opts unless opts leaves them unset.
func setCookie(c *gin.Context, name, value string, maxAge int, opts cookieOptions, trustedProxies security.TrustedProxyMatcher) {
	scheme := requestScheme(c, trustedProxies)
	secure := true
	sameSite := http.SameSiteStrictMode
	if scheme != "https" {
		sameSite = http.SameSiteLaxMode
	}

	if isLocalRequest(c, trustedProxies) {
		sameSite = http.SameSiteLaxMode
		if scheme != "https" {
			secure = false
		}
	}
	if opts.SameSite != 0 {
		sameSite = opts.SameSite
	}

	c.SetSameSite(sameSite)

	// secure is false only when isLocalRequest(c) AND scheme != "https"
	// (loopback/RFC1918/IPv6-ULA/Tailscale-CGNAT origin over plain HTTP) —
	// every other path (HTTPS, or plain HTTP from a public host) still
	// gets secure=true. See the doc comment on setSecureCookie above for
	// the full truth table and threat-model justification.
	// codeql[go/cookie-secure-not-set]
	c.SetCookie(
		name,        // name
		value,       // value
		maxAge,      // maxAge in seconds
		"/",         // path
		opts.Domain, // domain (empty = current host)
		secure,      // secure
		true,        // httpOnly (no JS access)
	)
}

// clearSecureCookie removes a cookie with the same security settings
func clearSecureCookie(c *gin.Context, name string, trustedProxies security.TrustedProxyMatcher) {
	setSecureCookie(c, name, "", -1, trustedProxies)
}

type LoginRequest struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required"`
}

func (h *AuthHandler) Login(c *gin.Context) {
	var req LoginRequest
	if !bindJSON(c, &req) {
		return
	}

	token, err := h.authService.Login(req.Email, req.Password)
	if err != nil {
		if errors.Is(err, services.ErrInvalidLogin) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": services.ErrInvalidLogin.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": services.ErrLoginUnavailable.Error()})
		return
	}

	// Set secure cookie (scheme-aware) and return token for header fallback
	setSecureCookie(c, "auth_token", token, 3600*24, h.trustedProxies)

	c.JSON(http.StatusOK, gin.H{"token": token})
}

func (h *AuthHandler) Logout(c *gin.Context) {
	if userID, ok := middleware.CallerID(c); ok && userID > 0 {
		if err := h.authService.InvalidateSessions(userID); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to invalidate session"})
			return
		}
	}

	clearSecureCookie(c, "auth_token", h.trustedProxies)
	c.JSON(http.StatusOK, gin.H{"message": "Logged out"})
}

// Refresh creates a new token for the authenticated user.
// Must be called with a valid existing token.
// Supports long-running test sessions by allowing token refresh before expiry.
func (h *AuthHandler) Refresh(c *gin.Context) {
	userID, ok := requireUserID(c)
	if !ok {
		return
	}

	user, err := h.authService.GetUserByID(userID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}

	token, err := h.authService.GenerateToken(user)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate token"})
		return
	}

	// Set secure cookie and return new token
	setSecureCookie(c, "auth_token", token, 3600*24, h.trustedProxies)

	c.JSON(http.StatusOK, gin.H{"token": token})
}

func (h *AuthHandler) Me(c *gin.Context) {
	userID, ok := requireUserID(c)
	if !ok {
		return
	}

	role := middleware.CallerRole(c)

	u, err := h.authService.GetUserByID(userID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"user_id":           userID,
		"role":              role,
		"name":              u.Name,
		"email":             u.Email,
		"changelog_opt_out": u.ChangelogOptOut,
	})
}

type ChangePasswordRequest struct {
	OldPassword string `json:"old_password" binding:"required"`
	NewPassword string `json:"new_password" binding:"required,min=8"`
}

func (h *AuthHandler) ChangePassword(c *gin.Context) {
	var req ChangePasswordRequest
	if !bindJSON(c, &req) {
		return
	}

	userID, ok := requireUserID(c)
	if !ok {
		return
	}
	if !allowPasswordAttempt(h.passwordGuard, c) {
		return
	}

	if err := h.authService.ChangePassword(userID, req.OldPassword, req.NewPassword); err != nil {
		switch {
		case errors.Is(err, services.ErrCurrentPasswordInvalid):
			c.JSON(http.StatusBadRequest, gin.H{"error": "Current password is incorrect"})
		case errors.Is(err, services.ErrUserNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		default:
			middleware.GetRequestLogger(c).WithError(err).Error("Failed to change password")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to change password"})
		}
		return
	}

	// Other sessions ended with the password change; keep the caller signed in.
	token, err := h.authService.TokenForUser(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to refresh session"})
		return
	}
	setSecureCookie(c, "auth_token", token, 3600*24, h.trustedProxies)

	c.JSON(http.StatusOK, gin.H{"message": "Password updated successfully"})
}

// Verify is the forward auth endpoint for Caddy.
// It validates the user's session and checks access permissions for the requested host.
// Used by Caddy's forward_auth directive.
//
// Expected headers from Caddy:
//   - X-Forwarded-Host: The original host being accessed
//   - X-Forwarded-Uri: The original URI being accessed
//
// Response headers on success (200):
//   - X-Forwarded-User: The user's email
//   - X-Forwarded-Groups: The user's role (for future RBAC)
//
// Response on failure:
//   - 401: Not authenticated (redirect to login)
//   - 403: Authenticated but not authorized for this host
func (h *AuthHandler) Verify(c *gin.Context) {
	// Extract token from cookie or Authorization header
	var tokenString string
	authHeader := c.GetHeader("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		tokenString = strings.TrimPrefix(authHeader, "Bearer ")
	}

	// Fall back to cookie (most common for browser requests)
	if tokenString == "" {
		if cookie, err := c.Cookie("auth_token"); err == nil && cookie != "" {
			tokenString = cookie
		}
	}

	// No token found - not authenticated
	if tokenString == "" {
		c.Header("X-Auth-Redirect", "/login")
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}

	// Validate token
	user, _, err := h.authService.AuthenticateToken(tokenString)
	if err != nil {
		c.Header("X-Auth-Redirect", "/login")
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}

	if !h.authorizeForwardedHost(c, user) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": "Access denied to this application",
		})
		return
	}

	// Set headers for downstream services
	c.Header("X-Forwarded-User", user.Email)
	c.Header("X-Forwarded-Groups", string(user.Role))
	c.Header("X-Forwarded-Name", user.Name)

	// Return 200 OK - access granted
	c.Status(http.StatusOK)
}

// forwardedHost returns the host the proxy received the original request for:
// the first X-Forwarded-Host entry, or X-Original-Host when that header is absent.
func forwardedHost(c *gin.Context) string {
	host := c.GetHeader("X-Forwarded-Host")
	if host == "" {
		host = c.GetHeader("X-Original-Host")
	}
	first, _, _ := strings.Cut(host, ",")
	return strings.TrimSpace(first)
}

// authorizeForwardedHost reports whether user may access the proxy host the
// request was forwarded for. It fails closed: an unusable host, an unknown
// host, or any lookup error denies access. A host without forward auth enabled
// accepts any authenticated user.
func (h *AuthHandler) authorizeForwardedHost(c *gin.Context, user *models.User) bool {
	if h.db == nil {
		logger.Log().Warn("forward auth check unavailable: database not configured")
		return false
	}

	hosts, err := services.FindProxyHostsByDomain(h.db, forwardedHost(c))
	if err != nil {
		logger.Log().WithError(err).Debug("forward auth host lookup failed")
		return false
	}
	if len(hosts) == 0 {
		logger.Log().Debug("forward auth request for an unknown host")
		return false
	}

	var permitted *models.User
	for i := range hosts {
		if !hosts[i].ForwardAuthEnabled {
			logger.Log().WithField("host_id", hosts[i].ID).Debug("forward auth not enabled for host; allowing authenticated user")
			continue
		}
		if permitted == nil {
			var loaded models.User
			if err := h.db.Preload("PermittedHosts").First(&loaded, user.ID).Error; err != nil {
				logger.Log().WithError(err).Debug("forward auth permission load failed")
				return false
			}
			permitted = &loaded
		}
		if !permitted.CanAccessHost(hosts[i].ID) {
			return false
		}
	}
	return true
}

// VerifyStatus returns the current auth status without triggering a redirect.
// Useful for frontend to check if user is logged in.
func (h *AuthHandler) VerifyStatus(c *gin.Context) {
	// Extract token
	var tokenString string
	authHeader := c.GetHeader("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		tokenString = strings.TrimPrefix(authHeader, "Bearer ")
	}

	if tokenString == "" {
		if cookie, err := c.Cookie("auth_token"); err == nil && cookie != "" {
			tokenString = cookie
		}
	}

	if tokenString == "" {
		c.JSON(http.StatusOK, gin.H{
			"authenticated": false,
		})
		return
	}

	user, _, err := h.authService.AuthenticateToken(tokenString)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"authenticated": false,
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"authenticated": true,
		"user": gin.H{
			"id":    user.ID,
			"email": user.Email,
			"name":  user.Name,
			"role":  user.Role,
		},
	})
}

// GetAccessibleHosts returns the list of proxy hosts the authenticated user can access.
func (h *AuthHandler) GetAccessibleHosts(c *gin.Context) {
	userID, ok := requireUserID(c)
	if !ok {
		return
	}

	if h.db == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Database not available"})
		return
	}

	// Load user with permitted hosts
	var user models.User
	if err := h.db.Preload("PermittedHosts").First(&user, userID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}

	// Get all enabled proxy hosts
	var allHosts []models.ProxyHost
	if err := h.db.Where("enabled = ?", true).Find(&allHosts).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch hosts"})
		return
	}

	// Filter to accessible hosts
	accessibleHosts := make([]gin.H, 0)
	for _, host := range allHosts {
		if user.CanAccessHost(host.ID) {
			accessibleHosts = append(accessibleHosts, gin.H{
				"id":           host.ID,
				"name":         host.Name,
				"domain_names": host.DomainNames,
			})
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"hosts":           accessibleHosts,
		"permission_mode": user.PermissionMode,
	})
}

// CheckHostAccess checks if the current user can access a specific host.
func (h *AuthHandler) CheckHostAccess(c *gin.Context) {
	userID, ok := requireUserID(c)
	if !ok {
		return
	}

	hostIDStr := c.Param("hostId")
	hostID, err := strconv.ParseUint(hostIDStr, 10, 32)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid host ID"})
		return
	}

	if h.db == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Database not available"})
		return
	}

	// Load user with permitted hosts
	var user models.User
	if err := h.db.Preload("PermittedHosts").First(&user, userID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}

	canAccess := user.CanAccessHost(uint(hostID))

	c.JSON(http.StatusOK, gin.H{
		"host_id":    hostID,
		"can_access": canAccess,
	})
}
