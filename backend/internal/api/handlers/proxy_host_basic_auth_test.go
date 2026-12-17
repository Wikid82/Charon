package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

const gateTestPassword = "correct horse"

// gateBody merges gate fields into a minimal valid proxy host body. The upstream is a private address, so the create
// response takes the warnings path, which serializes through ProxyHostResponse.
func gateBody(gate map[string]any) map[string]any {
	body := map[string]any{
		"name": "gated", "domain_names": "gate.test.com", "forward_scheme": "http",
		"forward_host": "10.0.0.5", "forward_port": 80,
	}
	for k, v := range gate {
		body[k] = v
	}
	return body
}

// seedBasicAuthHost stores a host, with its gate enabled or not, and hashes password when it is not empty.
func seedBasicAuthHost(t *testing.T, db *gorm.DB, enabled bool, username, password string) models.ProxyHost {
	t.Helper()
	host := models.ProxyHost{
		UUID: uuid.NewString(), Name: "gated", DomainNames: "gate.test.com",
		ForwardScheme: "http", ForwardHost: "10.0.0.5", ForwardPort: 80, Enabled: true,
		BasicAuthEnabled: enabled, BasicAuthUsername: username,
	}
	if password != "" {
		require.NoError(t, host.SetBasicAuthPassword(password))
	}
	require.NoError(t, db.Create(&host).Error)
	return host
}

func storedBasicAuthHost(t *testing.T, db *gorm.DB, id uint) models.ProxyHost {
	t.Helper()
	var host models.ProxyHost
	require.NoError(t, db.First(&host, id).Error)
	return host
}

func hostCount(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&count).Error)
	return count
}

// assertNoCredentialLeak fails when a response body carries the plaintext password, a bcrypt hash or the hash field.
func assertNoCredentialLeak(t *testing.T, body string) {
	t.Helper()
	assert.NotContains(t, body, gateTestPassword)
	assert.NotContains(t, body, "$2a$")
	assert.NotContains(t, body, "basic_auth_password_hash")
}

func decodeGateResponse(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &out), body)
	return out
}

func TestProxyHostBasicAuthCreateSessionStoresHashedGate(t *testing.T) {
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialSession)

	w := sendJSON(t, r, http.MethodPost, "/api/v1/proxy-hosts", gateBody(map[string]any{
		"basic_auth_enabled": true, "basic_auth_username": " alice ", "basic_auth_password": gateTestPassword,
		"basic_auth_password_set": false,
	}))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assertNoCredentialLeak(t, w.Body.String())

	out := decodeGateResponse(t, w.Body.String())
	assert.Equal(t, true, out["basic_auth_enabled"])
	assert.Equal(t, "alice", out["basic_auth_username"])
	assert.Equal(t, true, out["basic_auth_password_set"], "the flag is recomputed from the stored hash")

	stored := storedBasicAuthHost(t, db, uint(1))
	assert.Equal(t, "alice", stored.BasicAuthUsername)
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(stored.BasicAuthPasswordHash), []byte(gateTestPassword)))
}

func TestProxyHostBasicAuthCreateValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		gate    map[string]any
		status  int
		code    string
		message string
	}{
		{
			name:   "password shorter than 8 characters is refused",
			gate:   map[string]any{"basic_auth_enabled": true, "basic_auth_username": "alice", "basic_auth_password": "short"},
			status: http.StatusBadRequest, code: services.BasicAuthRefusedPasswordTooShort,
		},
		{
			name: "password of 73 bytes is refused",
			gate: map[string]any{"basic_auth_enabled": true, "basic_auth_username": "alice",
				"basic_auth_password": strings.Repeat("a", 73)},
			status: http.StatusBadRequest, code: services.BasicAuthRefusedPasswordTooLong,
		},
		{
			name:   "username with a colon is refused",
			gate:   map[string]any{"basic_auth_enabled": true, "basic_auth_username": "bob:x", "basic_auth_password": gateTestPassword},
			status: http.StatusBadRequest, code: services.BasicAuthRefusedUsernameInvalid,
		},
		{
			name:   "enabled without a password is refused",
			gate:   map[string]any{"basic_auth_enabled": true, "basic_auth_username": "alice"},
			status: http.StatusBadRequest, code: services.BasicAuthRefusedPasswordRequired,
		},
		{
			name:   "enabled with a password but no username is refused",
			gate:   map[string]any{"basic_auth_enabled": true, "basic_auth_password": gateTestPassword},
			status: http.StatusBadRequest, code: services.BasicAuthRefusedUsernameRequired,
		},
		{
			name:   "empty username with a password is refused before hashing",
			gate:   map[string]any{"basic_auth_username": "", "basic_auth_password": gateTestPassword},
			status: http.StatusBadRequest, code: services.BasicAuthRefusedUsernameRequired,
		},
		{
			name:    "numeric password is refused as a type error",
			gate:    map[string]any{"basic_auth_password": 123},
			status:  http.StatusBadRequest,
			message: "basic_auth_password must be a string",
		},
		{
			name:    "non-boolean enabled is refused",
			gate:    map[string]any{"basic_auth_enabled": "yes"},
			status:  http.StatusBadRequest,
			message: "",
		},
		{
			name:    "numeric username is refused",
			gate:    map[string]any{"basic_auth_username": 5},
			status:  http.StatusBadRequest,
			message: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, db := setupKeyProxyHostRouter(t, middleware.CredentialSession)

			w := sendJSON(t, r, http.MethodPost, "/api/v1/proxy-hosts", gateBody(tt.gate))

			assert.Equal(t, tt.status, w.Code, w.Body.String())
			assertNoCredentialLeak(t, w.Body.String())
			if tt.code != "" {
				assert.Contains(t, w.Body.String(), tt.code)
			}
			if tt.message != "" {
				assert.Contains(t, w.Body.String(), tt.message)
			}
			assert.Zero(t, hostCount(t, db), "a refused create stores nothing")
		})
	}
}

func TestProxyHostBasicAuthCreateNullPasswordIsNotSent(t *testing.T) {
	t.Parallel()
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialSession)

	w := sendJSON(t, r, http.MethodPost, "/api/v1/proxy-hosts", gateBody(map[string]any{"basic_auth_password": nil}))

	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	stored := storedBasicAuthHost(t, db, uint(1))
	assert.Empty(t, stored.BasicAuthPasswordHash)
	assert.False(t, stored.BasicAuthEnabled)
}

func TestProxyHostBasicAuthCreateWithForwardAuthIsRefused(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthProxyHostTest(t, true)

	w := postProxyHost(t, r, `{"name":"both","domain_names":"app.example.com","forward_host":"10.0.0.5","forward_port":80,`+
		`"forward_auth_enabled":true,"basic_auth_enabled":true,"basic_auth_username":"alice",`+
		`"basic_auth_password":"correct horse"}`)

	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), services.BasicAuthRefusedForwardAuthConflict)
	assert.Zero(t, hostCount(t, db))
}

func TestProxyHostBasicAuthCreateTargetingCharonIsRefused(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthProxyHostTest(t, true)

	w := postProxyHost(t, r, `{"name":"self","domain_names":"app.example.com","forward_host":"localhost","forward_port":8080,`+
		`"basic_auth_enabled":true,"basic_auth_username":"alice","basic_auth_password":"correct horse"}`)

	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), services.BasicAuthRefusedSelfUpstream)
	assert.Zero(t, hostCount(t, db))
}

func TestProxyHostBasicAuthCreateByAPIKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		gate   map[string]any
		status int
	}{
		{name: "enabling the prompt is refused", gate: map[string]any{"basic_auth_enabled": true}, status: http.StatusForbidden},
		{name: "a username is refused", gate: map[string]any{"basic_auth_username": "alice"}, status: http.StatusForbidden},
		{name: "a password is refused before hashing", gate: map[string]any{"basic_auth_password": gateTestPassword},
			status: http.StatusForbidden},
		{name: "the defaults are allowed", gate: map[string]any{"basic_auth_enabled": false, "basic_auth_username": "",
			"basic_auth_password": ""}, status: http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, db := setupKeyProxyHostRouter(t, middleware.CredentialAPIKey)

			w := sendJSON(t, r, http.MethodPost, "/api/v1/proxy-hosts", gateBody(tt.gate))

			assert.Equal(t, tt.status, w.Code, w.Body.String())
			if tt.status == http.StatusForbidden {
				assert.Contains(t, w.Body.String(), "session_required")
				assert.Zero(t, hostCount(t, db))
			}
		})
	}
}

func TestProxyHostBasicAuthUpdateSessionEnablesGate(t *testing.T) {
	t.Parallel()
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialSession)
	host := seedBasicAuthHost(t, db, false, "", "")

	w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{
		"basic_auth_enabled": true, "basic_auth_username": "alice", "basic_auth_password": gateTestPassword,
	})

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assertNoCredentialLeak(t, w.Body.String())
	stored := storedBasicAuthHost(t, db, host.ID)
	assert.True(t, stored.BasicAuthEnabled)
	assert.Equal(t, "alice", stored.BasicAuthUsername)
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(stored.BasicAuthPasswordHash), []byte(gateTestPassword)))
}

func TestProxyHostBasicAuthUpdateSessionCredentialRules(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		seedEnable bool
		seedUser   string
		body       map[string]any
		status     int
		code       string
		message    string
		wantUser   string
		wantHash   bool
		wantEnable bool
	}{
		{
			name: "a blank password keeps the stored hash", seedEnable: true, seedUser: "alice",
			body: map[string]any{"name": "renamed", "basic_auth_password": ""}, status: http.StatusOK,
			wantUser: "alice", wantHash: true, wantEnable: true,
		},
		{
			name: "a null password keeps the stored hash", seedEnable: true, seedUser: "alice",
			body: map[string]any{"basic_auth_password": nil}, status: http.StatusOK,
			wantUser: "alice", wantHash: true, wantEnable: true,
		},
		{
			name: "changing only the username keeps the hash", seedEnable: true, seedUser: "alice",
			body: map[string]any{"basic_auth_username": "bob"}, status: http.StatusOK,
			wantUser: "bob", wantHash: true, wantEnable: true,
		},
		{
			name: "clearing the username while enabled is refused", seedEnable: true, seedUser: "alice",
			body: map[string]any{"basic_auth_username": ""}, status: http.StatusBadRequest,
			code: services.BasicAuthRefusedUsernameRequired, wantUser: "alice", wantHash: true, wantEnable: true,
		},
		{
			name: "clearing the username while disabled clears the hash", seedUser: "alice",
			body: map[string]any{"basic_auth_username": ""}, status: http.StatusOK,
			wantUser: "", wantHash: false, wantEnable: false,
		},
		{
			name: "disabling keeps the username and hash", seedEnable: true, seedUser: "alice",
			body: map[string]any{"basic_auth_enabled": false}, status: http.StatusOK,
			wantUser: "alice", wantHash: true, wantEnable: false,
		},
		{
			name: "an invalid username is refused", seedEnable: true, seedUser: "alice",
			body: map[string]any{"basic_auth_username": "a b"}, status: http.StatusBadRequest,
			code: services.BasicAuthRefusedUsernameInvalid, wantUser: "alice", wantHash: true, wantEnable: true,
		},
		{
			name: "a password without a username is refused", seedEnable: false,
			body: map[string]any{"basic_auth_password": gateTestPassword}, status: http.StatusBadRequest,
			code: services.BasicAuthRefusedUsernameRequired, wantUser: "", wantHash: false, wantEnable: false,
		},
		{
			name: "a short password is refused", seedEnable: true, seedUser: "alice",
			body: map[string]any{"basic_auth_password": "short"}, status: http.StatusBadRequest,
			code: services.BasicAuthRefusedPasswordTooShort, wantUser: "alice", wantHash: true, wantEnable: true,
		},
		{
			name: "a non-string password is a type error", seedEnable: true, seedUser: "alice",
			body: map[string]any{"basic_auth_password": 123}, status: http.StatusBadRequest,
			message: "basic_auth_password must be a string", wantUser: "alice", wantHash: true, wantEnable: true,
		},
		{
			name: "a non-boolean enabled is a type error", seedEnable: true, seedUser: "alice",
			body: map[string]any{"basic_auth_enabled": "yes"}, status: http.StatusBadRequest,
			message: "basic_auth_enabled must be a boolean", wantUser: "alice", wantHash: true, wantEnable: true,
		},
		{
			name: "a non-string username is a type error", seedEnable: true, seedUser: "alice",
			body: map[string]any{"basic_auth_username": 5}, status: http.StatusBadRequest,
			message: "basic_auth_username must be a string", wantUser: "alice", wantHash: true, wantEnable: true,
		},
		{
			name: "the client cannot set the computed password flag", seedUser: "",
			body: map[string]any{"basic_auth_password_set": true}, status: http.StatusOK,
			wantUser: "", wantHash: false, wantEnable: false,
		},
		{
			name: "an enabled host with a hash but no username is refused on any save", seedEnable: true,
			body: map[string]any{"name": "renamed"}, status: http.StatusBadRequest,
			code: services.BasicAuthRefusedUsernameRequired, wantUser: "", wantHash: true, wantEnable: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, db := setupKeyProxyHostRouter(t, middleware.CredentialSession)
			seedPassword := ""
			if tt.seedUser != "" || tt.seedEnable {
				seedPassword = gateTestPassword
			}
			host := seedBasicAuthHost(t, db, tt.seedEnable, tt.seedUser, seedPassword)
			if tt.name == "an enabled host with a hash but no username is refused on any save" {
				// A manual database edit: the hash survives while the username is gone.
				require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", host.ID).
					Update("basic_auth_username", "").Error)
			}
			before := storedBasicAuthHost(t, db, host.ID).BasicAuthPasswordHash

			w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, tt.body)

			assert.Equal(t, tt.status, w.Code, w.Body.String())
			assertNoCredentialLeak(t, w.Body.String())
			if tt.code != "" {
				assert.Contains(t, w.Body.String(), tt.code)
			}
			if tt.message != "" {
				assert.Contains(t, w.Body.String(), tt.message)
			}
			stored := storedBasicAuthHost(t, db, host.ID)
			if tt.status != http.StatusOK {
				assert.Equal(t, before, stored.BasicAuthPasswordHash, "a refused save keeps the stored hash")
				return
			}
			assert.Equal(t, tt.wantUser, stored.BasicAuthUsername)
			assert.Equal(t, tt.wantEnable, stored.BasicAuthEnabled)
			assert.Equal(t, tt.wantHash, stored.BasicAuthPasswordHash != "")
			if tt.wantHash && tt.body["basic_auth_password"] == nil {
				assert.Equal(t, before, stored.BasicAuthPasswordHash)
			}
		})
	}
}

func TestProxyHostBasicAuthUpdateSessionNewPasswordReplacesHash(t *testing.T) {
	t.Parallel()
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialSession)
	host := seedBasicAuthHost(t, db, true, "alice", gateTestPassword)
	before := storedBasicAuthHost(t, db, host.ID).BasicAuthPasswordHash

	w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{
		"basic_auth_password": "a new passphrase",
	})

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	after := storedBasicAuthHost(t, db, host.ID).BasicAuthPasswordHash
	assert.NotEqual(t, before, after)
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(after), []byte("a new passphrase")))
}

func TestProxyHostBasicAuthUpdateSessionForwardAuthConflict(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthProxyHostTest(t, true)
	host := seedBasicAuthHost(t, db, false, "", "")
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", host.ID).
		Update("domain_names", "app.example.com").Error)

	w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{
		"forward_auth_enabled": true, "basic_auth_enabled": true, "basic_auth_username": "alice",
		"basic_auth_password": gateTestPassword,
	})

	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), services.BasicAuthRefusedForwardAuthConflict)
	assert.False(t, storedBasicAuthHost(t, db, host.ID).BasicAuthEnabled)
}

func TestProxyHostBasicAuthUpdateSessionTargetingCharonIsRefused(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthProxyHostTest(t, true)
	host := seedBasicAuthHost(t, db, false, "", "")
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", host.ID).
		Update("domain_names", "app.example.com").Error)

	w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{
		"forward_host": "localhost", "forward_port": 8080, "basic_auth_enabled": true,
		"basic_auth_username": "alice", "basic_auth_password": gateTestPassword,
	})

	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), services.BasicAuthRefusedSelfUpstream)
}

func TestProxyHostBasicAuthUpdateAPIKeyRules(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		seedEnable bool
		seedUser   string
		seedPass   string
		body       map[string]any
		status     int
	}{
		{
			name: "enabling the prompt is refused", body: map[string]any{"basic_auth_enabled": true},
			status: http.StatusForbidden,
		},
		{
			name: "disabling the prompt is refused", seedEnable: true, seedUser: "alice", seedPass: gateTestPassword,
			body: map[string]any{"basic_auth_enabled": false}, status: http.StatusForbidden,
		},
		{
			name: "changing the username is refused", seedEnable: true, seedUser: "alice", seedPass: gateTestPassword,
			body: map[string]any{"basic_auth_username": "bob"}, status: http.StatusForbidden,
		},
		{
			name: "a new password is refused before hashing", seedEnable: true, seedUser: "alice", seedPass: gateTestPassword,
			body: map[string]any{"basic_auth_password": "a new passphrase"}, status: http.StatusForbidden,
		},
		{
			name: "a blank password with an unrelated change is allowed", seedEnable: true, seedUser: "alice",
			seedPass: gateTestPassword, body: map[string]any{"name": "renamed", "basic_auth_password": ""},
			status: http.StatusOK,
		},
		{
			name: "re-sending unchanged gate values is allowed", seedEnable: true, seedUser: "alice",
			seedPass: gateTestPassword, body: map[string]any{"basic_auth_enabled": true, "basic_auth_username": "alice"},
			status: http.StatusOK,
		},
		{
			name: "forward auth off stays off", body: map[string]any{"forward_auth_enabled": false, "name": "renamed"},
			status: http.StatusOK,
		},
		{
			name: "turning forward auth on is refused", body: map[string]any{"forward_auth_enabled": true},
			status: http.StatusForbidden,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, db := setupKeyProxyHostRouter(t, middleware.CredentialAPIKey)
			host := seedBasicAuthHost(t, db, tt.seedEnable, tt.seedUser, tt.seedPass)
			before := storedBasicAuthHost(t, db, host.ID)

			w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, tt.body)

			assert.Equal(t, tt.status, w.Code, w.Body.String())
			assertNoCredentialLeak(t, w.Body.String())
			after := storedBasicAuthHost(t, db, host.ID)
			if tt.status == http.StatusForbidden {
				assert.Contains(t, w.Body.String(), "session_required")
				assert.Equal(t, before.BasicAuthEnabled, after.BasicAuthEnabled)
				assert.Equal(t, before.BasicAuthUsername, after.BasicAuthUsername)
				assert.Equal(t, before.BasicAuthPasswordHash, after.BasicAuthPasswordHash)
			}
		})
	}
}

func TestProxyHostBasicAuthUpdateAPIKeyBlankPasswordKeepsHash(t *testing.T) {
	t.Parallel()
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialAPIKey)
	host := seedBasicAuthHost(t, db, true, "alice", gateTestPassword)
	before := storedBasicAuthHost(t, db, host.ID).BasicAuthPasswordHash

	w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{
		"name": "renamed", "basic_auth_password": "",
	})

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, before, storedBasicAuthHost(t, db, host.ID).BasicAuthPasswordHash)
}

func TestProxyHostBasicAuthUpdateByAPIKeyForwardAuthChangeIsRefused(t *testing.T) {
	t.Parallel()
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialAPIKey)
	host := seedBasicAuthHost(t, db, false, "", "")

	w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{"forward_auth_enabled": true})

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.False(t, storedBasicAuthHost(t, db, host.ID).ForwardAuthEnabled)
}

func TestExtractBasicAuthPasswordRemovesKeyAlways(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		payload  map[string]any
		password string
		sent     bool
		wantErr  bool
	}{
		{name: "absent", payload: map[string]any{"name": "x"}},
		{name: "null is not sent", payload: map[string]any{"basic_auth_password": nil}},
		{name: "empty string is sent", payload: map[string]any{"basic_auth_password": ""}, sent: true},
		{name: "string is sent", payload: map[string]any{"basic_auth_password": "secret"}, password: "secret", sent: true},
		{name: "number is a type error", payload: map[string]any{"basic_auth_password": 1.0}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			password, sent, err := extractBasicAuthPassword(tt.payload)

			assert.Equal(t, tt.wantErr, err != nil)
			assert.Equal(t, tt.password, password)
			assert.Equal(t, tt.sent, sent)
			assert.NotContains(t, tt.payload, "basic_auth_password", "the plaintext never stays in the payload")
		})
	}
}

func TestBasicAuthUsernameInput(t *testing.T) {
	t.Parallel()

	absent, err := basicAuthUsernameInput(map[string]any{})
	require.NoError(t, err)
	assert.Nil(t, absent)

	sent, err := basicAuthUsernameInput(map[string]any{"basic_auth_username": "alice"})
	require.NoError(t, err)
	require.NotNil(t, sent)
	assert.Equal(t, "alice", *sent)

	_, err = basicAuthUsernameInput(map[string]any{"basic_auth_username": 5})
	assert.EqualError(t, err, "basic_auth_username must be a string")
}

func TestBasicAuthEnabledInput(t *testing.T) {
	t.Parallel()

	absent, err := basicAuthEnabledInput(map[string]any{})
	require.NoError(t, err)
	assert.Nil(t, absent)

	on, err := basicAuthEnabledInput(map[string]any{"basic_auth_enabled": true})
	require.NoError(t, err)
	require.NotNil(t, on)
	assert.True(t, *on)

	_, err = basicAuthEnabledInput(map[string]any{"basic_auth_enabled": "yes"})
	assert.EqualError(t, err, "basic_auth_enabled must be a boolean")
}

func TestCreateCarriesBasicAuth(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		host models.ProxyHost
		pw   string
		want bool
	}{
		{name: "defaults are not a gate setting", host: models.ProxyHost{}, want: false},
		{name: "enabled is a gate setting", host: models.ProxyHost{BasicAuthEnabled: true}, want: true},
		{name: "a username is a gate setting", host: models.ProxyHost{BasicAuthUsername: "alice"}, want: true},
		{name: "a password is a gate setting", host: models.ProxyHost{}, pw: "secret", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, createCarriesBasicAuth(&tt.host, tt.pw))
		})
	}
}

func TestKeyChangesProtectedHostFieldsCoversSignInFields(t *testing.T) {
	t.Parallel()
	base := models.ProxyHost{}
	tests := []struct {
		name   string
		mutate func(h *models.ProxyHost)
		want   bool
	}{
		{name: "no change", mutate: func(*models.ProxyHost) {}, want: false},
		{name: "forward auth", mutate: func(h *models.ProxyHost) { h.ForwardAuthEnabled = true }, want: true},
		{name: "password prompt switch", mutate: func(h *models.ProxyHost) { h.BasicAuthEnabled = true }, want: true},
		{name: "password prompt username", mutate: func(h *models.ProxyHost) { h.BasicAuthUsername = "alice" }, want: true},
		{name: "password prompt hash", mutate: func(h *models.ProxyHost) { h.BasicAuthPasswordHash = "$2a$x" }, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			after := base
			tt.mutate(&after)
			assert.Equal(t, tt.want, keyChangesProtectedHostFields(&base, &after))
		})
	}
}

func TestRespondBasicAuthRefusedWritesCodedError(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	handled := respondBasicAuthRefused(c, &services.BasicAuthRefusedError{
		Code: services.BasicAuthRefusedPasswordRequired, Message: "Enter a password for the password prompt.",
	})

	assert.True(t, handled)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), services.BasicAuthRefusedPasswordRequired)
}

func TestRespondBasicAuthRefusedIgnoresOtherErrors(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	assert.False(t, respondBasicAuthRefused(c, errors.New("unrelated")))
	assert.Equal(t, http.StatusOK, w.Code, "an unrelated error is left for the caller")
}

// A host with a password prompt is duplicated only in a session: the copy carries the stored hash, so an API key must
// not be able to make one. The router installs the same credential policy the server uses.
func TestProxyHostBasicAuthDuplicateIsSessionOnly(t *testing.T) {
	t.Parallel()
	assert.Equal(t, middleware.CredentialSessionOnly,
		middleware.CredentialRouteClass(http.MethodPost, "/api/v1/proxy-hosts/:uuid/duplicate"))

	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.ProxyHost{}, &models.Location{}, &models.SecurityHeaderProfile{},
		&models.Notification{}, &models.NotificationProvider{}, &models.Setting{}))
	h := NewProxyHostHandler(db, nil, services.NewNotificationService(db, nil), nil)
	r := gin.New()
	attachCredentialCaller(r, middleware.CredentialAPIKey)
	r.Use(middleware.EnforceCredentialPolicy())
	h.RegisterRoutes(r.Group("/api/v1"))
	host := seedBasicAuthHost(t, db, true, "alice", gateTestPassword)

	w := sendJSON(t, r, http.MethodPost, "/api/v1/proxy-hosts/"+host.UUID+"/duplicate", map[string]any{})

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "session_required")
	assertNoCredentialLeak(t, w.Body.String())
	assert.Equal(t, int64(1), hostCount(t, db), "no copy is made")
}

// TestProxyHostBasicAuthCreateRefusedBeforeWriteWithPassword pins that a create refused for another reason, with a
// password in the same request, stores nothing: the refusal is reached before the password is hashed.
func TestProxyHostBasicAuthCreateRefusedBeforeWriteWithPassword(t *testing.T) {
	t.Parallel()
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialSession)

	w := sendJSON(t, r, http.MethodPost, "/api/v1/proxy-hosts", gateBody(map[string]any{
		"basic_auth_enabled": true, "basic_auth_username": "alice", "basic_auth_password": gateTestPassword,
		"advanced_config": "reverse_proxy app:80",
	}))

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var count int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&count).Error)
	assert.Zero(t, count)
}

// TestProxyHostBasicAuthUpdateRefusedBeforeWriteWithPassword pins that an update refused for another reason, with a new
// password in the same request, keeps the stored hash.
func TestProxyHostBasicAuthUpdateRefusedBeforeWriteWithPassword(t *testing.T) {
	t.Parallel()
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialSession)
	host := seedBasicAuthHost(t, db, true, "alice", gateTestPassword)
	before := storedBasicAuthHost(t, db, host.ID)

	w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{
		"basic_auth_password": "a new password", "advanced_config": "reverse_proxy app:80",
	})

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	after := storedBasicAuthHost(t, db, host.ID)
	assert.Equal(t, before.BasicAuthPasswordHash, after.BasicAuthPasswordHash)
}
