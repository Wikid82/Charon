package services

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/logger"
	"github.com/Wikid82/charon/backend/internal/models"
)

const (
	// APIKeyPrefix starts every API key so clients and scanners can recognise one.
	APIKeyPrefix = "charon_"
	// apiKeyRandomBytes is the entropy of a key: 32 bytes, encoded as 43 base64url characters.
	apiKeyRandomBytes = 32
	// apiKeyDisplayLength is how many leading characters of a key are kept for display ("charon_Ab3dE").
	apiKeyDisplayLength = 12
	// apiKeyLastUsedInterval bounds how often a key use rewrites api_key_last_used_at.
	apiKeyLastUsedInterval = time.Minute
)

// ErrAPIKeyInvalid is returned for every key that cannot authenticate: malformed, unknown, for a disabled or
// locked user. The caller answers all of them the same way so a response does not reveal which check failed.
var ErrAPIKeyInvalid = errors.New("api key is invalid")

// APIKeyService issues, authenticates and revokes the per-user API keys. Only a SHA-256 hash of a key is
// stored, so a database copy cannot be replayed as a credential.
type APIKeyService struct {
	db  *gorm.DB
	now func() time.Time
}

// NewAPIKeyService returns a service that reads the time from now.
func NewAPIKeyService(db *gorm.DB, now func() time.Time) *APIKeyService {
	return &APIKeyService{db: db, now: now}
}

// Generate replaces the user's key with a new one. It returns the plaintext key, which the caller must show
// once and never store, together with its display prefix and creation time. The previous key stops working
// at once.
func (s *APIKeyService) Generate(userID uint) (plaintext, prefix string, created time.Time, err error) {
	raw := make([]byte, apiKeyRandomBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", time.Time{}, fmt.Errorf("generate api key entropy: %w", err)
	}
	plaintext = APIKeyPrefix + base64.RawURLEncoding.EncodeToString(raw)
	prefix = plaintext[:apiKeyDisplayLength]
	created = s.now()

	hash := hashAPIKey(plaintext)
	res := s.db.Model(&models.User{}).Where("id = ?", userID).Updates(map[string]any{
		"api_key_hash":         hash,
		"api_key_prefix":       prefix,
		"api_key_created_at":   created,
		"api_key_last_used_at": nil,
	})
	if res.Error != nil {
		return "", "", time.Time{}, fmt.Errorf("store api key for user %d: %w", userID, res.Error)
	}
	if res.RowsAffected == 0 {
		return "", "", time.Time{}, fmt.Errorf("store api key for user %d: user not found", userID)
	}
	return plaintext, prefix, created, nil
}

// Revoke removes the user's key so no key works for that user. Revoking a user without a key succeeds.
func (s *APIKeyService) Revoke(userID uint) error {
	err := s.db.Model(&models.User{}).Where("id = ?", userID).Updates(map[string]any{
		"api_key_hash":         nil,
		"api_key_prefix":       "",
		"api_key_created_at":   nil,
		"api_key_last_used_at": nil,
	}).Error
	if err != nil {
		return fmt.Errorf("revoke api key for user %d: %w", userID, err)
	}
	return nil
}

// Authenticate returns the user that owns raw. Every failure to authenticate, including a disabled or locked
// user, returns ErrAPIKeyInvalid. A successful use refreshes api_key_last_used_at, at most once a minute; a failed refresh is logged and the key still authenticates.
func (s *APIKeyService) Authenticate(raw string) (*models.User, error) {
	if !LooksLikeAPIKey(raw) {
		return nil, ErrAPIKeyInvalid
	}
	var user models.User
	err := s.db.Where("api_key_hash = ?", hashAPIKey(raw)).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAPIKeyInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("look up api key: %w", err)
	}

	now := s.now()
	if !user.Enabled || (user.LockedUntil != nil && user.LockedUntil.After(now)) {
		return nil, ErrAPIKeyInvalid
	}

	// The conditional update keeps the write to at most once a minute, even with concurrent requests. It is best-effort:
	// a failed write is logged, never returned, so a valid key is not refused by a storage fault. The log names the user
	// only, never the key or its hash.
	err = s.db.Model(&models.User{}).
		Where("id = ? AND (api_key_last_used_at IS NULL OR api_key_last_used_at < ?)", user.ID, now.Add(-apiKeyLastUsedInterval)).
		Update("api_key_last_used_at", now).Error
	if err != nil {
		logger.Log().WithError(err).WithField("user_id", user.ID).Warn("could not record api key use")
	}
	return &user, nil
}

// LooksLikeAPIKey reports whether token has the shape of an API key: the prefix followed by 32 random bytes in
// unpadded base64url. It does not check the key against the database.
func LooksLikeAPIKey(token string) bool {
	body, found := strings.CutPrefix(token, APIKeyPrefix)
	if !found {
		return false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(body)
	return err == nil && len(decoded) == apiKeyRandomBytes
}

// hashAPIKey returns the SHA-256 hex digest that is stored in place of a key.
func hashAPIKey(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
