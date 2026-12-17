package middleware

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// CredentialKind names the kind of credential that authenticated a request.
type CredentialKind string

const (
	// CredentialSession is a session token, sent as a bearer header or in the auth cookie.
	CredentialSession CredentialKind = "session"
	// CredentialAPIKey is a profile API key, sent only as a bearer header.
	CredentialAPIKey CredentialKind = "api_key"
)

const (
	msgAuthorizationRequired = "Authorization header required"
	msgInvalidToken          = "Invalid token"
)

// CredentialResolver authenticates a request from its Authorization header or auth cookie. Session tokens and API
// keys are both resolved here, so AuthMiddleware and OptionalAuth share one rule for what a credential is.
//
// A request that carries an Authorization header is judged by that header alone; the cookie is ignored. An API key is
// recognised only in that header. A key in the cookie or the query string is never a credential.
type CredentialResolver struct {
	auth    *services.AuthService
	keys    *services.APIKeyService
	limiter *AuthRateLimiter
}

// NewCredentialResolver returns a resolver. API keys are accepted only when both keys and limiter are set. Without a
// limiter every key is charged nowhere, so a key would bypass the throttle; the resolver therefore refuses keys
// (fail closed) rather than panic or run unthrottled.
func NewCredentialResolver(auth *services.AuthService, keys *services.APIKeyService, limiter *AuthRateLimiter) *CredentialResolver {
	if limiter == nil {
		keys = nil
	}
	return &CredentialResolver{auth: auth, keys: keys, limiter: limiter}
}

// Resolve authenticates the request's credential.
//
// When strict, a failure writes the 401 (or 429) response itself and reports handled. When not strict, a failure
// writes nothing and the request continues as anonymous. ok is true only for a credential that authenticated.
func (r *CredentialResolver) Resolve(c *gin.Context, strict bool) (user *models.User, kind CredentialKind, ok, handled bool) {
	token, fromHeader, present := extractCredential(c)
	if !present || r.auth == nil {
		return nil, "", false, r.reject(c, strict, msgAuthorizationRequired)
	}

	// Any header value that starts with the key prefix is a key presentation, even when malformed, so a wrong key is
	// always charged. A session token never begins with the prefix, so this cannot shadow a JWT.
	if fromHeader && strings.HasPrefix(token, services.TokenMarker) {
		return r.resolveAPIKey(c, token, strict)
	}

	user, _, err := r.auth.AuthenticateToken(token)
	if err != nil {
		return nil, "", false, r.reject(c, strict, msgInvalidToken)
	}
	return user, CredentialSession, true, false
}

// resolveAPIKey authenticates a presented key. A key that does not match is charged to the login budget. A spent
// login budget answers 429 before the key is looked up. A matching key draws on its own api_key budget.
func (r *CredentialResolver) resolveAPIKey(c *gin.Context, token string, strict bool) (*models.User, CredentialKind, bool, bool) {
	if r.keys == nil {
		return nil, "", false, r.reject(c, strict, msgInvalidToken)
	}
	if strict {
		if !r.limiter.apiKeyLookupAllowed(c) {
			return nil, "", false, true
		}
	} else if !r.limiter.loginBudgetAvailable(c) {
		// The optional path writes nothing, so a spent login budget means no lookup and an anonymous request.
		return nil, "", false, false
	}

	user, err := r.lookupAPIKey(c, token)
	if errors.Is(err, services.ErrAPIKeyInvalid) {
		if strict && !r.limiter.chargeFailedKey(c) {
			return nil, "", false, true
		}
		return nil, "", false, r.reject(c, strict, msgInvalidToken)
	}
	if err != nil {
		// A storage failure is not a wrong key, so it is not charged. It is refused, as every failure is.
		return nil, "", false, r.reject(c, strict, msgInvalidToken)
	}

	if strict && !r.limiter.AllowAPIKey(c, strconv.FormatUint(uint64(user.ID), 10)) {
		return nil, "", false, true
	}
	return user, CredentialAPIKey, true, false
}

// apiKeyLookup is the outcome of the key lookup for one request. It lets Optional and the strict middleware on the same
// request share one database lookup, and holds only the presented token for matching; it is never logged.
type apiKeyLookup struct {
	token string
	user  *models.User
	err   error
}

const apiKeyLookupCtxKey = "apiKeyLookup"

// lookupAPIKey returns the outcome of looking up token, reusing the outcome already recorded for this request.
func (r *CredentialResolver) lookupAPIKey(c *gin.Context, token string) (*models.User, error) {
	if v, found := c.Get(apiKeyLookupCtxKey); found {
		if cached, ok := v.(apiKeyLookup); ok && cached.token == token {
			return cached.user, cached.err
		}
	}
	user, err := r.keys.Authenticate(token)
	c.Set(apiKeyLookupCtxKey, apiKeyLookup{token: token, user: user, err: err})
	return user, err
}

// reject writes the 401 for a strict failure and reports whether it did so.
func (r *CredentialResolver) reject(c *gin.Context, strict bool, msg string) bool {
	if !strict {
		return false
	}
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": msg})
	return true
}

// Middleware authenticates every request and answers 401 when no credential authenticates. An emergency-bypass
// request is admitted as the emergency caller.
func (r *CredentialResolver) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if IsEmergencyBypass(c) {
			SetCaller(c, 0, "admin")
			c.Next()
			return
		}
		user, kind, ok, _ := r.Resolve(c, true)
		if !ok {
			return
		}
		setCaller(c, user, kind)
		c.Next()
	}
}

// Optional authenticates a request when it can and lets it through otherwise. It never writes a response and never
// charges a budget, so a later Middleware on the same request does not count the attempt twice.
func (r *CredentialResolver) Optional() gin.HandlerFunc {
	return func(c *gin.Context) {
		if r.auth == nil || IsEmergencyBypass(c) || HasCallerRole(c) {
			c.Next()
			return
		}
		user, kind, ok, _ := r.Resolve(c, false)
		if ok {
			setCaller(c, user, kind)
		}
		c.Next()
	}
}

func setCaller(c *gin.Context, user *models.User, kind CredentialKind) {
	SetCaller(c, user.ID, string(user.Role))
	SetCallerCredential(c, kind)
}

// extractCredential returns the token the request presents and whether it came from the Authorization header. The
// header wins whenever it is present; the auth cookie is read only when the header is absent.
func extractCredential(c *gin.Context) (token string, fromHeader, ok bool) {
	if authHeader := c.GetHeader("Authorization"); authHeader != "" {
		token = bearerToken(authHeader)
		return token, true, token != ""
	}
	if cookieToken := extractAuthCookieToken(c); cookieToken != "" {
		return cookieToken, false, true
	}
	return "", false, false
}
