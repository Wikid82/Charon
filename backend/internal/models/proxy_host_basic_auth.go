package models

import (
	"fmt"
	"regexp"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// Basic auth gate limits. The minimum matches the Charon account password policy; the byte maximum is bcrypt's input
// limit, past which bcrypt refuses the password. The cost cap keeps an imported hash from making every failed guess
// cost seconds of CPU.
const (
	BasicAuthPasswordMinLength = 8  // counted in runes
	BasicAuthPasswordMaxBytes  = 72 // counted in bytes
	BasicAuthUsernameMaxLength = 64
	BasicAuthMaxHashCost       = 14
)

// basicAuthHashPattern is the shape of a full bcrypt MCF hash: a $2a$, $2b$ or $2y$ version marker (the markers Caddy's
// http_basic provider accepts), a two-digit cost, and the 53-character salt and digest body.
var basicAuthHashPattern = regexp.MustCompile(`^\$2[aby]\$\d{2}\$[./A-Za-z0-9]{53}$`)

// ValidBasicAuthUsername reports whether username is 1-64 printable ASCII characters (0x21-0x7E) without ':', '{' or
// '}'. ':' is forbidden in Basic credentials (RFC 7617) and braces are Caddy placeholder syntax. This is the only
// implementation of the username rule.
func ValidBasicAuthUsername(username string) bool {
	if username == "" || len(username) > BasicAuthUsernameMaxLength {
		return false
	}
	for i := 0; i < len(username); i++ {
		c := username[i]
		if c < 0x21 || c > 0x7E || c == ':' || c == '{' || c == '}' {
			return false
		}
	}
	return true
}

// ValidBasicAuthPasswordHash reports whether hash is a complete bcrypt MCF hash whose cost lies between bcrypt.MinCost
// and BasicAuthMaxHashCost. The shape is checked first: bcrypt.Cost reads only the prefix, so a truncated or padded
// value would otherwise pass and then fail every login. This is the only implementation of the hash rule.
func ValidBasicAuthPasswordHash(hash string) bool {
	if !basicAuthHashPattern.MatchString(hash) {
		return false
	}
	cost, err := bcrypt.Cost([]byte(hash))
	return err == nil && cost >= bcrypt.MinCost && cost <= BasicAuthMaxHashCost
}

// SetBasicAuthPassword hashes plaintext with HashPassword and stores the hash. The length policy is checked by the
// caller (services.ApplyBasicAuthInput) so the coded error stays in the service layer.
func (h *ProxyHost) SetBasicAuthPassword(plaintext string) error {
	hash, err := HashPassword(plaintext)
	if err != nil {
		return fmt.Errorf("set basic auth password: %w", err)
	}
	h.BasicAuthPasswordHash = hash
	h.RefreshBasicAuthState()
	return nil
}

// ClearBasicAuthCredentials empties the stored username and password hash.
func (h *ProxyHost) ClearBasicAuthCredentials() {
	h.BasicAuthUsername = ""
	h.BasicAuthPasswordHash = ""
	h.RefreshBasicAuthState()
}

// BasicAuthCredentialsUsable reports whether the stored pair can be handed to Caddy: a valid username and a valid
// bcrypt hash.
func (h *ProxyHost) BasicAuthCredentialsUsable() bool {
	return ValidBasicAuthUsername(h.BasicAuthUsername) && ValidBasicAuthPasswordHash(h.BasicAuthPasswordHash)
}

// RefreshBasicAuthState recomputes BasicAuthPasswordSet from the stored hash. Client input for the flag is never
// trusted.
func (h *ProxyHost) RefreshBasicAuthState() {
	h.BasicAuthPasswordSet = h.BasicAuthPasswordHash != ""
}

// AfterFind keeps BasicAuthPasswordSet in step with the stored hash on every read, including preloads.
func (h *ProxyHost) AfterFind(_ *gorm.DB) error {
	h.RefreshBasicAuthState()
	return nil
}
