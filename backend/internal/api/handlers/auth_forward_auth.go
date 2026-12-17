package handlers

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/forwardauth"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/utils"
)

// Sign-in gateway codes and limits.
const (
	codeForwardAuthNotConfigured = "forward_auth_not_configured"
	// forwardAuthSessionMaxAge is the gateway cookie lifetime, the same 24 hours as a management session.
	forwardAuthSessionMaxAge = 24 * 60 * 60
	gatewayForbiddenMessage  = "Access denied to this application"
	gatewayForbiddenPage     = `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Access denied</title></head>` +
		`<body><h1>Access denied</h1><p>Your Charon account does not have access to this application.</p></body></html>`
)

// VerifyFailureCharger charges a gateway check whose cookie did not verify. It returns false after writing the 429
// response, and the caller must stop.
type VerifyFailureCharger interface {
	ChargeFailedVerify(c *gin.Context) bool
}

// SetForwardAuth wires the sign-in gateway settings that the session endpoint reads.
func (h *AuthHandler) SetForwardAuth(svc *services.ForwardAuthService) {
	h.forwardAuth = svc
}

// SetVerifyFailureCharger charges gateway cookies that fail verification to the sign-in throttle.
func (h *AuthHandler) SetVerifyFailureCharger(g VerifyFailureCharger) {
	h.verifyCharger = g
}

// Verify is the gateway check Caddy runs before the upstream of a sign-in gateway host (GitHub #1395).
//
// Only Caddy's verified self-hop is trusted. The hop secret must verify, and the host the hop names is the host the
// client asked for. Any other caller gets 403, whatever headers it sends. The gateway cookie is the only credential
// read. A request without a valid cookie is redirected to sign-in when it is a browser navigation, and gets 401
// otherwise. An invalid cookie is charged to the sign-in throttle first.
//
// On success it answers 200 with X-Forwarded-User, X-Forwarded-Groups and X-Forwarded-Name, which Caddy copies to the
// upstream. Those headers are built here from the user record and are never taken from the request.
func (h *AuthHandler) Verify(c *gin.Context) {
	origin, verified := middleware.RequestOriginFrom(c)
	if !verified || origin.Host == "" {
		respondGatewayForbidden(c)
		return
	}

	raw, err := c.Cookie(forwardauth.CookieName)
	if err != nil || raw == "" {
		h.denyUnauthenticated(c, origin)
		return
	}

	// The parse reads no rows, so a cache hit costs no database work at all.
	claims, err := h.authService.ParseForwardAuthToken(raw)
	if err != nil {
		h.refuseInvalidCookie(c, origin)
		return
	}
	key := forwardAuthDecisionKey{userID: claims.UserID, sessionVersion: claims.SessionVersion, host: strings.ToLower(origin.Host)}
	if decision, ok := h.decisions.get(key); ok {
		setGatewayIdentity(c, decision)
		c.Status(http.StatusOK)
		return
	}

	// Read the generation before the lookups, so an invalidation that lands while they run is not cached over.
	generation := h.decisions.generation()
	user, _, err := h.authService.AuthenticateForwardAuthToken(raw)
	if err != nil || !h.tokenMatchesCookieDomain(claims) {
		h.refuseInvalidCookie(c, origin)
		return
	}
	if !h.authorizeHost(origin.Host, user) {
		respondGatewayForbidden(c)
		return
	}

	decision := forwardAuthDecision{email: user.Email, name: user.Name, role: string(user.Role)}
	h.decisions.put(key, decision, generation)
	setGatewayIdentity(c, decision)
	c.Status(http.StatusOK)
}

// tokenMatchesCookieDomain reports whether a forward-auth token was issued under the cookie domain configured now. A
// domain change therefore ends every session issued under the old one, and so does a token issued before the claim
// existed. A missing or unreadable domain refuses the token.
func (h *AuthHandler) tokenMatchesCookieDomain(claims *services.Claims) bool {
	if h.forwardAuth == nil {
		return false
	}
	domain, err := h.forwardAuth.CookieDomain()
	if err != nil || domain == "" {
		return false
	}
	return claims.CookieDomain == domain
}

// refuseInvalidCookie charges a gateway cookie that did not verify, then answers as for a missing cookie. A throttled
// client gets 429 from the charge and nothing else.
func (h *AuthHandler) refuseInvalidCookie(c *gin.Context, origin middleware.RequestOrigin) {
	if h.verifyCharger != nil && !h.verifyCharger.ChargeFailedVerify(c) {
		return
	}
	h.denyUnauthenticated(c, origin)
}

// denyUnauthenticated sends a browser navigation to the sign-in page, and every other request 401. Without a
// configured public URL there is nowhere to send the browser, so it gets 401 as well.
func (h *AuthHandler) denyUnauthenticated(c *gin.Context, origin middleware.RequestOrigin) {
	if isBrowserNavigation(c) {
		if loginURL, ok := h.signInURL(c, origin); ok {
			c.Redirect(http.StatusFound, loginURL)
			return
		}
	}
	c.AbortWithStatus(http.StatusUnauthorized)
}

// signInURL builds {public_url}/login?rd=... where rd is the URL the browser asked for. The scheme and host come from
// the verified hop, and the path and query from the URI Caddy forwarded. ok is false when no public URL is configured.
func (h *AuthHandler) signInURL(c *gin.Context, origin middleware.RequestOrigin) (string, bool) {
	if h.db == nil {
		return "", false
	}
	publicURL, ok := utils.GetConfiguredPublicURL(h.db)
	if !ok {
		return "", false
	}
	scheme := origin.Scheme
	if scheme == "" {
		scheme = "http"
	}
	uri := c.GetHeader("X-Forwarded-Uri")
	if !strings.HasPrefix(uri, "/") {
		uri = "/"
	}
	rd := scheme + "://" + origin.Host + uri
	return publicURL + "/login?rd=" + url.QueryEscape(rd), true
}

// respondGatewayForbidden answers 403: an HTML page for a browser navigation, JSON for everything else.
func respondGatewayForbidden(c *gin.Context) {
	if acceptsHTML(c) {
		c.Data(http.StatusForbidden, "text/html; charset=utf-8", []byte(gatewayForbiddenPage))
		c.Abort()
		return
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": gatewayForbiddenMessage})
}

// setGatewayIdentity sets the identity headers Caddy copies to the upstream.
func setGatewayIdentity(c *gin.Context, decision forwardAuthDecision) {
	c.Header("X-Forwarded-User", decision.email)
	c.Header("X-Forwarded-Groups", decision.role)
	c.Header("X-Forwarded-Name", decision.name)
}

// acceptsHTML reports whether the client asked for an HTML document.
func acceptsHTML(c *gin.Context) bool {
	return strings.Contains(c.GetHeader("Accept"), "text/html")
}

// isBrowserNavigation reports whether the request is a page load, which can follow a redirect.
func isBrowserNavigation(c *gin.Context) bool {
	return (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) && acceptsHTML(c)
}

// authorizeHost reports whether user may access the proxy host the request was forwarded for. It fails closed: an
// unknown host, or any lookup error, denies access. A host without the gateway accepts any signed-in user.
func (h *AuthHandler) authorizeHost(host string, user *models.User) bool {
	if h.db == nil {
		logger.Log().Warn("forward auth check unavailable: database not configured")
		return false
	}

	hosts, err := services.FindProxyHostsByDomain(h.db, host)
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

// forwardAuthSessionRequest optionally names the page the user asked for before signing in.
type forwardAuthSessionRequest struct {
	RD string `json:"rd"`
}

// ForwardAuthSession issues the gateway cookie for the signed-in caller. The cookie is scoped to the configured cookie
// domain. The response names the return URL only when rd is one the gateway may redirect to, and is null otherwise.
// The endpoint answers 409 until the gateway is ready.
func (h *AuthHandler) ForwardAuthSession(c *gin.Context) {
	userID, ok := requireUserID(c)
	if !ok {
		return
	}
	if h.forwardAuth == nil {
		respondGatewayNotConfigured(c)
		return
	}
	status, err := h.forwardAuth.Status()
	if err != nil {
		respondInternalError(c, "Could not read the sign-in gateway settings.", err)
		return
	}
	if !status.Ready {
		respondGatewayNotConfigured(c)
		return
	}

	// The body is optional: a request without one asks for no return URL.
	var req forwardAuthSessionRequest
	if c.Request.ContentLength != 0 && !bindJSON(c, &req) {
		return
	}

	user, err := h.authService.GetUserByID(userID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		return
	}
	token, err := h.authService.GenerateForwardAuthToken(user, status.CookieDomain)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate token"})
		return
	}
	setCookie(c, forwardauth.CookieName, token, forwardAuthSessionMaxAge,
		cookieOptions{Domain: status.CookieDomain, SameSite: http.SameSiteLaxMode}, h.trustedProxies)

	var redirect *string
	if req.RD != "" {
		if target, ok := h.forwardAuth.ValidateReturnURL(req.RD); ok {
			redirect = &target
		}
	}
	c.JSON(http.StatusOK, gin.H{"redirect": redirect})
}

// respondGatewayNotConfigured answers 409 while the sign-in gateway cannot issue cookies.
func respondGatewayNotConfigured(c *gin.Context) {
	c.JSON(http.StatusConflict, gin.H{
		"error":      "The sign-in gateway is not configured yet.",
		"error_code": codeForwardAuthNotConfigured,
	})
}

// clearGatewayCookie expires the gateway cookie on the cookie domain it was issued for. When the domain cannot be read,
// the host-only cookie is cleared. Logout also bumps the session version, so a copy that survives the clear is refused.
func (h *AuthHandler) clearGatewayCookie(c *gin.Context) {
	domain := ""
	if h.forwardAuth != nil {
		status, err := h.forwardAuth.Status()
		if err != nil {
			logger.Log().WithError(err).Warn("sign-in gateway cookie domain unavailable at logout")
		} else {
			domain = status.CookieDomain
		}
	}
	setCookie(c, forwardauth.CookieName, "", -1, cookieOptions{Domain: domain, SameSite: http.SameSiteLaxMode}, h.trustedProxies)
}
