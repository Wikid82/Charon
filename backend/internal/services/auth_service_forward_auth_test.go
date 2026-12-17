package services

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/forwardauth"
)

const forwardAuthTestSecret = "forward-auth-test-secret" // #nosec G101 -- test fixture

// forwardAuthTestDomain is the cookie domain the service tests issue tokens under.
const forwardAuthTestDomain = "example.com"

// newForwardAuthTestService returns a service with one enabled user and a session token for that user.
func newForwardAuthTestService(t *testing.T) (*AuthService, *models.User, string) {
	t.Helper()
	db := setupAuthTestDB(t)
	service := NewAuthService(db, config.Config{JWTSecret: forwardAuthTestSecret})
	user, err := registerTestUser(service, "gateway@example.com", "Gateway User")
	require.NoError(t, err)
	session, err := service.Login("gateway@example.com", "password123")
	require.NoError(t, err)
	return service, user, session
}

// signTestToken signs claims with the given method and key, bypassing the service
// so tests can construct tokens the service would never issue.
func signTestToken(t *testing.T, method jwt.SigningMethod, key []byte, claims *Claims) string {
	t.Helper()
	signed, err := jwt.NewWithClaims(method, claims).SignedString(key)
	require.NoError(t, err)
	return signed
}

func TestAuthService_CurrentSessionTokenStillValidates(t *testing.T) {
	service, user, session := newForwardAuthTestService(t)

	claims, err := service.ValidateToken(session)
	require.NoError(t, err)
	assert.Equal(t, user.ID, claims.UserID)
	assert.Empty(t, claims.Audience, "session tokens must not carry an audience")

	authUser, _, err := service.AuthenticateToken(session)
	require.NoError(t, err)
	assert.Equal(t, user.ID, authUser.ID)
}

func TestAuthService_ValidateToken_RejectsNonHS256(t *testing.T) {
	service, user, _ := newForwardAuthTestService(t)
	token := signTestToken(t, jwt.SigningMethodHS512, []byte(forwardAuthTestSecret), &Claims{
		UserID:           user.ID,
		Role:             string(user.Role),
		SessionVersion:   user.SessionVersion,
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))},
	})

	_, err := service.ValidateToken(token)
	assert.Error(t, err)
	_, _, err = service.AuthenticateToken(token)
	assert.Error(t, err)
}

func TestAuthService_ValidateToken_RejectsAudienceToken(t *testing.T) {
	service, user, _ := newForwardAuthTestService(t)
	// Signed with the session key, so only the audience check can reject it.
	token := signTestToken(t, jwt.SigningMethodHS256, []byte(forwardAuthTestSecret), &Claims{
		UserID:         user.ID,
		Role:           string(user.Role),
		SessionVersion: user.SessionVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			Audience:  jwt.ClaimStrings{forwardauth.Audience},
		},
	})

	_, err := service.ValidateToken(token)
	assert.Error(t, err)
	_, _, err = service.AuthenticateToken(token)
	assert.Error(t, err)
}

func TestAuthService_GenerateForwardAuthToken_RoundTrip(t *testing.T) {
	service, user, _ := newForwardAuthTestService(t)

	token, err := service.GenerateForwardAuthToken(user, forwardAuthTestDomain)
	require.NoError(t, err)

	authUser, claims, err := service.AuthenticateForwardAuthToken(token)
	require.NoError(t, err)
	assert.Equal(t, user.ID, authUser.ID)
	assert.Equal(t, user.ID, claims.UserID)
	assert.Equal(t, string(user.Role), claims.Role)
	assert.Equal(t, user.SessionVersion, claims.SessionVersion)
	assert.Equal(t, jwt.ClaimStrings{forwardauth.Audience}, claims.Audience)
	assert.WithinDuration(t, time.Now().Add(24*time.Hour), claims.ExpiresAt.Time, time.Minute)
}

func TestAuthService_ForwardAuthToken_RejectedBySessionPath(t *testing.T) {
	service, user, _ := newForwardAuthTestService(t)
	token, err := service.GenerateForwardAuthToken(user, forwardAuthTestDomain)
	require.NoError(t, err)

	_, _, err = service.AuthenticateToken(token)
	assert.Error(t, err)
}

func TestAuthService_SessionToken_RejectedByForwardAuthPath(t *testing.T) {
	service, _, session := newForwardAuthTestService(t)

	_, _, err := service.AuthenticateForwardAuthToken(session)
	assert.Error(t, err)
}

func TestAuthService_ForwardAuthToken_RejectsSessionKeyWithAudience(t *testing.T) {
	service, user, _ := newForwardAuthTestService(t)
	token := signTestToken(t, jwt.SigningMethodHS256, []byte(forwardAuthTestSecret), &Claims{
		UserID:         user.ID,
		Role:           string(user.Role),
		SessionVersion: user.SessionVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			Audience:  jwt.ClaimStrings{forwardauth.Audience},
		},
	})

	_, _, err := service.AuthenticateForwardAuthToken(token)
	assert.Error(t, err, "the session key must not verify a forward-auth token")
}

func TestAuthService_ForwardAuthToken_RejectsNonHS256(t *testing.T) {
	service, user, _ := newForwardAuthTestService(t)
	key, err := deriveForwardAuthKey(forwardAuthTestSecret)
	require.NoError(t, err)
	token := signTestToken(t, jwt.SigningMethodHS512, key, &Claims{
		UserID:           user.ID,
		Role:             string(user.Role),
		SessionVersion:   user.SessionVersion,
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)), Audience: jwt.ClaimStrings{forwardauth.Audience}},
	})

	_, _, err = service.AuthenticateForwardAuthToken(token)
	assert.Error(t, err)
}

func TestAuthService_ForwardAuthToken_RejectsStaleOrDisabledUser(t *testing.T) {
	service, user, _ := newForwardAuthTestService(t)
	token, err := service.GenerateForwardAuthToken(user, forwardAuthTestDomain)
	require.NoError(t, err)

	require.NoError(t, service.InvalidateSessions(user.ID))
	_, _, err = service.AuthenticateForwardAuthToken(token)
	assert.Error(t, err, "a bumped session version must end the gateway session")

	fresh, err := service.GenerateForwardAuthToken(user, forwardAuthTestDomain)
	require.NoError(t, err)
	require.NoError(t, service.db.Model(&models.User{}).Where("id = ?", user.ID).Update("enabled", false).Error)
	_, _, err = service.AuthenticateForwardAuthToken(fresh)
	assert.Error(t, err, "a disabled user must not pass the gateway")
}

func TestAuthService_ForwardAuthToken_UnknownUser(t *testing.T) {
	service, _, _ := newForwardAuthTestService(t)
	token := forwardAuthTokenFor(t, forwardAuthTestSecret, &Claims{UserID: 987654})

	_, _, err := service.AuthenticateForwardAuthToken(token)
	assert.Error(t, err)
}

func TestDeriveForwardAuthKey(t *testing.T) {
	first, err := deriveForwardAuthKey(forwardAuthTestSecret)
	require.NoError(t, err)
	again, err := deriveForwardAuthKey(forwardAuthTestSecret)
	require.NoError(t, err)
	other, err := deriveForwardAuthKey("a-different-secret")
	require.NoError(t, err)

	assert.Len(t, first, 32)
	assert.Equal(t, first, again, "derivation must be deterministic")
	assert.NotEqual(t, first, other, "different secrets must yield different keys")
	assert.NotEqual(t, []byte(forwardAuthTestSecret), first, "the signing key must not be the raw secret")
}

// forwardAuthTokenFor signs a forward-auth token with the derived key, letting a test
// set claims the service would never produce on its own.
func forwardAuthTokenFor(t *testing.T, secret string, claims *Claims) string {
	t.Helper()
	key, err := deriveForwardAuthKey(secret)
	require.NoError(t, err)
	claims.RegisteredClaims = jwt.RegisteredClaims{
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		Audience:  jwt.ClaimStrings{forwardauth.Audience},
	}
	return signTestToken(t, jwt.SigningMethodHS256, key, claims)
}

func TestAuthService_ParseForwardAuthToken_VerifiesWithoutDatabase(t *testing.T) {
	service, user, session := newForwardAuthTestService(t)
	token, err := service.GenerateForwardAuthToken(user, forwardAuthTestDomain)
	require.NoError(t, err)

	claims, err := service.ParseForwardAuthToken(token)
	require.NoError(t, err)
	assert.Equal(t, user.ID, claims.UserID)
	assert.Equal(t, user.SessionVersion, claims.SessionVersion)

	_, err = service.ParseForwardAuthToken(session)
	assert.Error(t, err, "session tokens are not gateway tokens")

	sessionKeyed := signTestToken(t, jwt.SigningMethodHS256, []byte(forwardAuthTestSecret), &Claims{UserID: user.ID,
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}})
	_, err = service.ParseForwardAuthToken(sessionKeyed)
	assert.Error(t, err, "a session-keyed token without the audience is not a gateway token")

	_, err = service.ParseForwardAuthToken("not-a-token")
	assert.Error(t, err)
}

func TestAuthService_ForwardAuthToken_CarriesCookieDomain(t *testing.T) {
	service, user, _ := newForwardAuthTestService(t)
	token, err := service.GenerateForwardAuthToken(user, forwardAuthTestDomain)
	require.NoError(t, err)

	claims, err := service.ParseForwardAuthToken(token)
	require.NoError(t, err)
	assert.Equal(t, forwardAuthTestDomain, claims.CookieDomain)
}

func TestAuthService_SessionToken_HasNoCookieDomain(t *testing.T) {
	_, _, session := newForwardAuthTestService(t)

	claims := &Claims{}
	_, _, err := jwt.NewParser().ParseUnverified(session, claims)
	require.NoError(t, err)
	assert.Empty(t, claims.CookieDomain, "session tokens must not carry the gateway cookie domain")
}
