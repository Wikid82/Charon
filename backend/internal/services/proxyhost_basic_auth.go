package services

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/styxworks/charon/backend/internal/models"
)

// Coded refusals of a host's password-prompt settings. The handler answers 400 with the code as error_code.
const (
	BasicAuthRefusedUsernameRequired    = "basic_auth_username_required"
	BasicAuthRefusedUsernameInvalid     = "basic_auth_username_invalid"
	BasicAuthRefusedPasswordRequired    = "basic_auth_password_required"  //nolint:gosec // G101: error code, not a credential
	BasicAuthRefusedPasswordTooShort    = "basic_auth_password_too_short" //nolint:gosec // G101: error code, not a credential
	BasicAuthRefusedPasswordTooLong     = "basic_auth_password_too_long"  //nolint:gosec // G101: error code, not a credential
	BasicAuthRefusedForwardAuthConflict = "basic_auth_forward_auth_conflict"
	BasicAuthRefusedSelfUpstream        = "basic_auth_self_upstream"
)

// basicAuthRefusalMessages holds the user-facing text of each refusal. None of them contains the submitted username or
// password.
var basicAuthRefusalMessages = map[string]string{
	BasicAuthRefusedUsernameRequired:    "Enter a username for the password prompt.",
	BasicAuthRefusedUsernameInvalid:     "The username can use letters, numbers and symbols, but no spaces, colons or braces, and at most 64 characters.",
	BasicAuthRefusedPasswordRequired:    "Enter a password for the password prompt.",
	BasicAuthRefusedPasswordTooShort:    "The password must be at least 8 characters.",
	BasicAuthRefusedPasswordTooLong:     "The password is too long. Use at most 72 bytes (fewer if it has accents or emoji).",
	BasicAuthRefusedForwardAuthConflict: "Choose either the password prompt or Charon sign-in for this host, not both.",
	BasicAuthRefusedSelfUpstream:        "The password prompt cannot protect Charon itself. Charon has its own sign-in.",
}

// BasicAuthRefusedError is a coded refusal of a host's password-prompt settings. Message never contains the submitted
// password or username.
type BasicAuthRefusedError struct {
	Code    string
	Message string
}

// Error returns the message.
func (e *BasicAuthRefusedError) Error() string { return e.Message }

// basicAuthRefused builds the refusal for code, with its standard message.
func basicAuthRefused(code string) error {
	return &BasicAuthRefusedError{Code: code, Message: basicAuthRefusalMessages[code]}
}

// BasicAuthInput is what a request asked for. Username nil means "not sent" (Update keeps the stored one). Password ""
// means "keep the stored hash".
type BasicAuthInput struct {
	Username *string
	Password string
}

// CheckBasicAuthInput runs the refusals of ApplyBasicAuthInput, in the same order, without hashing and without writing
// host. Handlers call it where the input arrives, so a refused request is answered before any slow work, and then call
// ApplyBasicAuthInput last.
func CheckBasicAuthInput(host *models.ProxyHost, in BasicAuthInput) error {
	_, err := planBasicAuthInput(host, in)
	return err
}

// ApplyBasicAuthInput applies a request's password-prompt input to host in a fixed order:
//  1. Username (when sent): trimmed; "" clears the username and the hash (R6); otherwise it must pass
//     models.ValidBasicAuthUsername or basic_auth_username_invalid is returned.
//  2. Password (when non-empty): refused with basic_auth_username_required when the username that results from step 1
//     is empty (R6a), then the length bounds are checked, then the password is hashed.
//
// It does not touch BasicAuthEnabled. The changes are made on a copy and copied back only when every step succeeds, so a
// refused request leaves host exactly as it was. The hash is the last step, so every refusal is reached before any
// hashing. A caller's own write lock can still refuse after hashing; that refusal is not reached by this function.
func ApplyBasicAuthInput(host *models.ProxyHost, in BasicAuthInput) error {
	return ApplyBasicAuthPending(host, in, NewPendingBasicAuthPassword(in.Password))
}

// PendingBasicAuthPassword is a password whose bcrypt hash is computed at most once, on the first call to Hash. An
// update runs its change twice (outside and inside the write lock); sharing one PendingBasicAuthPassword between the
// runs keeps the hashing out of the lock and to a single computation per request.
type PendingBasicAuthPassword struct {
	password string
	hash     string
	hashed   bool
	err      error
}

// NewPendingBasicAuthPassword wraps password for hashing on first use. An empty password is never hashed.
func NewPendingBasicAuthPassword(password string) *PendingBasicAuthPassword {
	return &PendingBasicAuthPassword{password: password}
}

// Hash returns the bcrypt hash of the password, computing it on the first call only.
func (p *PendingBasicAuthPassword) Hash() (string, error) {
	if !p.hashed {
		p.hash, p.err = models.HashPassword(p.password)
		p.hashed = true
	}
	return p.hash, p.err
}

// ApplyBasicAuthPending is ApplyBasicAuthInput with the hash taken from pending. Every refusal of the input is reached
// before pending is hashed, so a refused request never hashes.
func ApplyBasicAuthPending(host *models.ProxyHost, in BasicAuthInput, pending *PendingBasicAuthPassword) error {
	next, err := planBasicAuthInput(host, in)
	if err != nil {
		return err
	}
	if in.Password != "" {
		hash, hashErr := pending.Hash()
		if hashErr != nil {
			return fmt.Errorf("apply basic auth password: %w", hashErr)
		}
		next.BasicAuthPasswordHash = hash
		next.RefreshBasicAuthState()
	}
	*host = next
	return nil
}

// planBasicAuthInput applies the username step and checks the password step on a copy of host, without hashing. The
// returned copy carries the username; the caller hashes the password.
func planBasicAuthInput(host *models.ProxyHost, in BasicAuthInput) (models.ProxyHost, error) {
	next := *host
	if in.Username != nil {
		username := strings.TrimSpace(*in.Username)
		switch {
		case username == "":
			next.ClearBasicAuthCredentials()
		case !models.ValidBasicAuthUsername(username):
			return models.ProxyHost{}, basicAuthRefused(BasicAuthRefusedUsernameInvalid)
		default:
			next.BasicAuthUsername = username
		}
	}
	if in.Password != "" {
		if next.BasicAuthUsername == "" {
			return models.ProxyHost{}, basicAuthRefused(BasicAuthRefusedUsernameRequired)
		}
		if utf8.RuneCountInString(in.Password) < models.BasicAuthPasswordMinLength {
			return models.ProxyHost{}, basicAuthRefused(BasicAuthRefusedPasswordTooShort)
		}
		if len(in.Password) > models.BasicAuthPasswordMaxBytes {
			return models.ProxyHost{}, basicAuthRefused(BasicAuthRefusedPasswordTooLong)
		}
	}
	return next, nil
}

// checkBasicAuth validates the password-prompt state of host inside checkHostWrite. It runs for every write, so imports
// and restores that go through the service are checked too. The rules are checked in order and the first failure wins.
// A disabled gate with no stored hash and a valid or empty username always passes.
func (s *ProxyHostService) checkBasicAuth(host *models.ProxyHost) error {
	username := host.BasicAuthUsername
	hasHash := host.BasicAuthPasswordHash != ""

	if username != "" && !models.ValidBasicAuthUsername(username) {
		return basicAuthRefused(BasicAuthRefusedUsernameInvalid)
	}
	if (hasHash || host.BasicAuthEnabled) && username == "" {
		return basicAuthRefused(BasicAuthRefusedUsernameRequired)
	}
	if hasHash && !models.ValidBasicAuthPasswordHash(host.BasicAuthPasswordHash) {
		return basicAuthRefused(BasicAuthRefusedPasswordRequired)
	}
	if host.BasicAuthEnabled && !hasHash {
		return basicAuthRefused(BasicAuthRefusedPasswordRequired)
	}
	if !host.BasicAuthEnabled {
		return nil
	}
	if host.ForwardAuthEnabled {
		return basicAuthRefused(BasicAuthRefusedForwardAuthConflict)
	}
	if s.gateway().targetsSelf(host) {
		return basicAuthRefused(BasicAuthRefusedSelfUpstream)
	}
	return nil
}
