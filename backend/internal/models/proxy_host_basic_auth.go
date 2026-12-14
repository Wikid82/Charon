package models

import (
	"fmt"
	"strings"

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

// basicAuthHashPrefixes are the bcrypt version markers Caddy's http_basic provider accepts.
var basicAuthHashPrefixes = []string{"$2a$", "$2b$", "$2y$"}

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

// ValidBasicAuthPasswordHash reports whether hash is a bcrypt MCF hash ($2a$, $2b$ or $2y$) whose cost bcrypt can read
// and that does not exceed BasicAuthMaxHashCost. This is the only implementation of the hash rule.
func ValidBasicAuthPasswordHash(hash string) bool {
	hasPrefix := false
	for _, prefix := range basicAuthHashPrefixes {
		if strings.HasPrefix(hash, prefix) {
			hasPrefix = true
			break
		}
	}
	if !hasPrefix {
		return false
	}
	cost, err := bcrypt.Cost([]byte(hash))
	return err == nil && cost <= BasicAuthMaxHashCost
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
