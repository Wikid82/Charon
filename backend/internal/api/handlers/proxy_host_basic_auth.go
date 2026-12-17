package handlers

import (
	"errors"

	"github.com/styxworks/charon/backend/internal/models"
)

// Request fields of the password prompt. Their values are read by the proxy host Create and Update handlers.
const (
	basicAuthEnabledField  = "basic_auth_enabled"
	basicAuthUsernameField = "basic_auth_username"
	basicAuthPasswordField = "basic_auth_password" //nolint:gosec // G101: request field name, not a credential
)

var (
	errBasicAuthEnabledNotBool    = errors.New("basic_auth_enabled must be a boolean")
	errBasicAuthUsernameNotString = errors.New("basic_auth_username must be a string")
	errBasicAuthPasswordNotString = errors.New("basic_auth_password must be a string")
)

// extractBasicAuthPassword removes basic_auth_password from payload and returns it. It always deletes the key, even
// when the value has the wrong type, so no later step (marshal round-trip, requestKeys, error paths, logs) can carry
// the plaintext. sent is false for an absent key or JSON null. err is non-nil for any other non-string value.
func extractBasicAuthPassword(payload map[string]any) (password string, sent bool, err error) {
	raw, present := payload[basicAuthPasswordField]
	delete(payload, basicAuthPasswordField)
	if !present || raw == nil {
		return "", false, nil
	}
	value, isString := raw.(string)
	if !isString {
		return "", false, errBasicAuthPasswordNotString
	}
	return value, true, nil
}

// basicAuthUsernameInput reads basic_auth_username from an Update payload. username is nil when the key is absent;
// err is non-nil when the value is not a string.
func basicAuthUsernameInput(payload map[string]any) (username *string, err error) {
	raw, present := payload[basicAuthUsernameField]
	if !present {
		return nil, nil
	}
	value, isString := raw.(string)
	if !isString {
		return nil, errBasicAuthUsernameNotString
	}
	return &value, nil
}

// basicAuthEnabledInput reads basic_auth_enabled from an Update payload. enabled is nil when the key is absent; err is
// non-nil when the value is not a boolean.
func basicAuthEnabledInput(payload map[string]any) (enabled *bool, err error) {
	raw, present := payload[basicAuthEnabledField]
	if !present {
		return nil, nil
	}
	value, isBool := raw.(bool)
	if !isBool {
		return nil, errBasicAuthEnabledNotBool
	}
	return &value, nil
}

// createCarriesBasicAuth reports whether a Create asks for a password prompt: enabled, a non-empty username, or a
// non-empty password. The defaults are not a password-prompt setting.
func createCarriesBasicAuth(host *models.ProxyHost, password string) bool {
	return host.BasicAuthEnabled || host.BasicAuthUsername != "" || password != ""
}
