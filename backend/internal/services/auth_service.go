package services

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/forwardauth"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/hkdf"
	"gorm.io/gorm"
)

type AuthService struct {
	db     *gorm.DB
	config config.Config
}

func NewAuthService(db *gorm.DB, cfg config.Config) *AuthService {
	return &AuthService{db: db, config: cfg}
}

type Claims struct {
	UserID         uint   `json:"user_id"`
	Role           string `json:"role"`
	SessionVersion uint   `json:"session_version"`
	// CookieDomain is set on forward-auth tokens only: the sign-in gateway cookie domain the token was issued under.
	// Verify refuses a token whose domain no longer matches the configured one. Session tokens leave it empty.
	CookieDomain string `json:"cookie_domain,omitempty"`
	jwt.RegisteredClaims
}

// Sign-in policy constants.
const (
	// MaxFailedLoginAttempts is the number of consecutive failed sign-ins that locks an account.
	MaxFailedLoginAttempts = 5
	// LockDuration is how long an account stays locked once the threshold is reached.
	LockDuration = 15 * time.Minute
)

var (
	// ErrInvalidLogin is returned for every sign-in failure cause so callers
	// present one uniform message.
	ErrInvalidLogin = errors.New("invalid credentials")
	// ErrLoginUnavailable is returned when sign-in cannot be evaluated because of an internal error.
	ErrLoginUnavailable = errors.New("login unavailable")
	// ErrCurrentPasswordInvalid is returned when the password given for a change does not match.
	ErrCurrentPasswordInvalid = errors.New("invalid current password")
	// ErrUserNotFound is returned when the account to change a password for does not exist.
	ErrUserNotFound = errors.New("user not found")
)

var (
	dummyHashOnce sync.Once
	dummyHash     []byte
)

// comparePasswordHash is the bcrypt comparison used by the uniform-cost login paths in this file. It is a
// variable only so the login cost test can count comparisons. Tests that swap it must not call t.Parallel,
// because the swap is process-wide. Production code never reassigns it.
var comparePasswordHash = bcrypt.CompareHashAndPassword

// placeholderHash returns a bcrypt hash used to keep password-check cost uniform
// when no stored hash applies. It is generated at bcrypt.DefaultCost, the same
// cost models.User.SetPassword uses; if stored hashes ever move to another cost,
// this must follow.
func placeholderHash() []byte {
	dummyHashOnce.Do(func() {
		h, err := bcrypt.GenerateFromPassword([]byte(uuid.New().String()), bcrypt.DefaultCost)
		if err != nil {
			panic(fmt.Errorf("generate placeholder hash: %w", err))
		}
		dummyHash = h
	})
	return dummyHash
}

// failedLoginState is the row state returned by the atomic failure update.
type failedLoginState struct {
	FailedLoginAttempts int
	LockedUntil         *time.Time
}

// recordFailedLogin atomically records one failed attempt for an enabled,
// currently-unlocked account. The counter restarts at 1 once a previous lock has
// expired, and the lock is set in the same statement when the threshold is reached.
// Times are compared with julianday() so stored values in any offset or precision
// compare correctly. It returns the number of rows affected (0 when the account
// was locked or disabled in the meantime).
func (s *AuthService) recordFailedLogin(userID uint, now time.Time) (int64, error) {
	now = now.UTC()
	lockUntil := now.Add(LockDuration)
	const q = `UPDATE users SET
		failed_login_attempts = CASE WHEN locked_until IS NOT NULL AND julianday(locked_until) <= julianday(?) THEN 1 ELSE failed_login_attempts + 1 END,
		locked_until = CASE WHEN (CASE WHEN locked_until IS NOT NULL AND julianday(locked_until) <= julianday(?) THEN 1 ELSE failed_login_attempts + 1 END) >= ? THEN ? ELSE NULL END
		WHERE id = ? AND enabled = ? AND (locked_until IS NULL OR julianday(locked_until) <= julianday(?))
		RETURNING failed_login_attempts, locked_until`
	var state failedLoginState
	res := s.db.Raw(q, now, now, MaxFailedLoginAttempts, lockUntil, userID, true, now).Scan(&state)
	if res.Error != nil {
		return 0, fmt.Errorf("record failed login: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// checkPasswordUniformCost verifies the password against the stored hash. Accounts
// without a stored hash (for example, invitations not yet accepted) are compared
// against the placeholder hash instead and never match, so each call performs one
// full-cost comparison.
func checkPasswordUniformCost(user *models.User, password string) bool {
	if user.PasswordHash == "" {
		_ = comparePasswordHash(placeholderHash(), []byte(password))
		return false
	}
	return comparePasswordHash([]byte(user.PasswordHash), []byte(password)) == nil
}

// Login verifies credentials and returns a session token. All sign-in failures
// returns ErrInvalidLogin and performs exactly one bcrypt comparison.
func (s *AuthService) Login(email, password string) (string, error) {
	email = strings.ToLower(email)
	var user models.User
	if err := s.db.Where("email = ?", email).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			_ = comparePasswordHash(placeholderHash(), []byte(password))
			return "", ErrInvalidLogin
		}
		logger.Log().WithError(err).Error("login: user lookup failed")
		return "", ErrLoginUnavailable
	}

	passwordOK := checkPasswordUniformCost(&user, password)
	now := time.Now().UTC()

	if !user.Enabled || (user.LockedUntil != nil && user.LockedUntil.After(now)) {
		return "", ErrInvalidLogin
	}

	if !passwordOK {
		if _, err := s.recordFailedLogin(user.ID, now); err != nil {
			logger.Log().WithError(err).Error("login: failed to record attempt")
			return "", ErrLoginUnavailable
		}
		// Zero rows means the account was locked or disabled concurrently.
		return "", ErrInvalidLogin
	}

	res := s.db.Model(&models.User{}).
		Where("id = ? AND enabled = ?", user.ID, true).
		Updates(map[string]any{
			"failed_login_attempts": 0,
			"locked_until":          nil,
			"last_login":            now,
		})
	if res.Error != nil {
		logger.Log().WithError(res.Error).Error("login: failed to record success")
		return "", ErrLoginUnavailable
	}
	if res.RowsAffected == 0 {
		return "", ErrInvalidLogin
	}

	return s.GenerateToken(&user)
}

func (s *AuthService) GenerateToken(user *models.User) (string, error) {
	expirationTime := time.Now().Add(24 * time.Hour)
	claims := &Claims{
		UserID:         user.ID,
		Role:           string(user.Role),
		SessionVersion: user.SessionVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(expirationTime),
			Issuer:    "charon",
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(s.config.JWTSecret))
}

// ChangePassword verifies the current password and stores the new one. In the same
// transaction it advances the session version (ending other sessions) and clears
// failed-attempt and lock state. Callers that keep the user signed in must issue a
// fresh token afterwards.
func (s *AuthService) ChangePassword(userID uint, oldPassword, newPassword string) error {
	var user models.User
	if err := s.db.Where("id = ?", userID).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrUserNotFound
		}
		return fmt.Errorf("load user: %w", err)
	}

	if !user.CheckPassword(oldPassword) {
		return ErrCurrentPasswordInvalid
	}

	if err := user.SetPassword(newPassword); err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	if err := s.db.Transaction(func(tx *gorm.DB) error {
		return ApplyPasswordChange(tx, userID, user.PasswordHash)
	}); err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	return nil
}

// ApplyPasswordChange stores a new password hash for the user and, in the same
// statement, advances the session version and clears failed-attempt and lock state.
// A pending invite is closed as well, so its link cannot replace the new password later;
// the account's enabled state is left alone. Every password change (self-service,
// administrative or the recovery command) goes through it and must run inside a transaction.
func ApplyPasswordChange(tx *gorm.DB, userID uint, passwordHash string) error {
	res := tx.Model(&models.User{}).Where("id = ?", userID).Updates(map[string]any{
		"password_hash":         passwordHash,
		"session_version":       gorm.Expr("session_version + 1"),
		"failed_login_attempts": 0,
		"locked_until":          nil,
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("user not found")
	}

	if err := tx.Model(&models.User{}).
		Where("id = ? AND invite_status = ?", userID, models.InviteStatusPending).
		Updates(map[string]any{
			"invite_token_hash": "",
			"invite_token":      "",
			"invite_expires":    nil,
			"invite_status":     "",
		}).Error; err != nil {
		return fmt.Errorf("close pending invite: %w", err)
	}
	return nil
}

func (s *AuthService) ValidateToken(tokenString string) (*Claims, error) {
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, func(token *jwt.Token) (interface{}, error) {
		return []byte(s.config.JWTSecret), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))

	if err != nil {
		return nil, err
	}

	if !token.Valid {
		return nil, errors.New("invalid token")
	}

	// Session tokens never carry an audience. A token that does belongs to another
	// surface (forward auth) and must not authenticate the management API.
	if len(claims.Audience) > 0 {
		return nil, errors.New("invalid token")
	}

	return claims, nil
}

func (s *AuthService) AuthenticateToken(tokenString string) (*models.User, *Claims, error) {
	claims, err := s.ValidateToken(tokenString)
	if err != nil {
		return nil, nil, err
	}

	user, err := s.GetUserByID(claims.UserID)
	if err != nil || !user.Enabled {
		return nil, nil, errors.New("invalid token")
	}

	if claims.SessionVersion != user.SessionVersion {
		return nil, nil, errors.New("invalid token")
	}

	return user, claims, nil
}

func (s *AuthService) InvalidateSessions(userID uint) error {
	result := s.db.Model(&models.User{}).
		Where("id = ?", userID).
		Update("session_version", gorm.Expr("session_version + 1"))
	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return errors.New("user not found")
	}

	return nil
}

func (s *AuthService) GetUserByID(id uint) (*models.User, error) {
	var user models.User
	if err := s.db.Where("id = ?", id).First(&user).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

// TokenForUser issues a session token reflecting the user's current session version.
func (s *AuthService) TokenForUser(userID uint) (string, error) {
	user, err := s.GetUserByID(userID)
	if err != nil {
		return "", fmt.Errorf("load user: %w", err)
	}
	return s.GenerateToken(user)
}

// forwardAuthKeyLen is the signing key length for HS256 (SHA-256 output size).
const forwardAuthKeyLen = sha256.Size

// deriveForwardAuthKey derives the forward-auth signing key from the JWT secret with
// HKDF-SHA256. The info label keeps it separate from the session key, so a forward-auth
// token cannot verify as a session token even before the audience check runs.
func deriveForwardAuthKey(secret string) ([]byte, error) {
	key := make([]byte, forwardAuthKeyLen)
	reader := hkdf.New(sha256.New, []byte(secret), nil, []byte(forwardauth.HKDFInfo))
	if _, err := io.ReadFull(reader, key); err != nil {
		return nil, fmt.Errorf("derive forward-auth key: %w", err)
	}
	return key, nil
}

// GenerateForwardAuthToken issues a forward-auth token for the user. It carries the same
// claims and 24h lifetime as a session token, plus the forward-auth audience and the cookie
// domain it was issued under, and is signed with the derived key.
func (s *AuthService) GenerateForwardAuthToken(user *models.User, cookieDomain string) (string, error) {
	key, err := deriveForwardAuthKey(s.config.JWTSecret)
	if err != nil {
		return "", err
	}
	claims := &Claims{
		UserID:         user.ID,
		Role:           string(user.Role),
		SessionVersion: user.SessionVersion,
		CookieDomain:   cookieDomain,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(24 * time.Hour)),
			Issuer:    "charon",
			Audience:  jwt.ClaimStrings{forwardauth.Audience},
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
	if err != nil {
		return "", fmt.Errorf("sign forward-auth token: %w", err)
	}
	return signed, nil
}

// ParseForwardAuthToken checks a forward-auth token's signature, algorithm, audience and expiry against the derived
// key. It reads no database rows, so a caller can use the claims as a cache key before it pays for a user lookup.
func (s *AuthService) ParseForwardAuthToken(tokenString string) (*Claims, error) {
	key, err := deriveForwardAuthKey(s.config.JWTSecret)
	if err != nil {
		return nil, err
	}
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(tokenString, claims,
		func(*jwt.Token) (interface{}, error) { return key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithAudience(forwardauth.Audience),
	)
	if err != nil {
		return nil, err
	}
	if !token.Valid {
		return nil, errors.New("invalid token")
	}
	return claims, nil
}

// AuthenticateForwardAuthToken verifies a forward-auth token (see ParseForwardAuthToken), then applies the same user
// checks as AuthenticateToken: the account must be enabled and the session version must be current.
func (s *AuthService) AuthenticateForwardAuthToken(tokenString string) (*models.User, *Claims, error) {
	claims, err := s.ParseForwardAuthToken(tokenString)
	if err != nil {
		return nil, nil, err
	}

	user, err := s.GetUserByID(claims.UserID)
	if err != nil || !user.Enabled {
		return nil, nil, errors.New("invalid token")
	}
	if claims.SessionVersion != user.SessionVersion {
		return nil, nil, errors.New("invalid token")
	}
	return user, claims, nil
}
