package services

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/styxworks/charon/backend/internal/models"
)

const basicAuthTestPassword = "correct horse"

// refusedCode returns the coded refusal carried by err, failing the test when err is not a BasicAuthRefusedError.
func refusedCode(t *testing.T, err error) string {
	t.Helper()
	var refused *BasicAuthRefusedError
	require.True(t, errors.As(err, &refused), "expected a BasicAuthRefusedError, got %v", err)
	return refused.Code
}

func TestApplyBasicAuthInputTrimsAndSetsUsername(t *testing.T) {
	t.Parallel()
	host := models.ProxyHost{}
	username := "  alice  "

	require.NoError(t, ApplyBasicAuthInput(&host, BasicAuthInput{Username: &username}))

	assert.Equal(t, "alice", host.BasicAuthUsername)
	assert.Empty(t, host.BasicAuthPasswordHash, "a username alone never touches the hash")
}

func TestApplyBasicAuthInputRejectsInvalidUsername(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"colon":       "bob:x",
		"placeholder": "{env.X}",
		"space":       "a b",
		"too long":    strings.Repeat("a", 65),
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			host := models.ProxyHost{}
			err := ApplyBasicAuthInput(&host, BasicAuthInput{Username: &raw})
			assert.Equal(t, BasicAuthRefusedUsernameInvalid, refusedCode(t, err))
			assert.Empty(t, host.BasicAuthPasswordHash)
		})
	}
}

func TestApplyBasicAuthInputEmptyUsernameClearsUsernameAndHash(t *testing.T) {
	t.Parallel()
	host := models.ProxyHost{BasicAuthUsername: "alice"}
	require.NoError(t, host.SetBasicAuthPassword(basicAuthTestPassword))
	empty := ""

	require.NoError(t, ApplyBasicAuthInput(&host, BasicAuthInput{Username: &empty}))

	assert.Empty(t, host.BasicAuthUsername)
	assert.Empty(t, host.BasicAuthPasswordHash)
	assert.False(t, host.BasicAuthPasswordSet)
}

func TestApplyBasicAuthInputPasswordWithoutUsernameIsRefusedBeforeHashing(t *testing.T) {
	t.Parallel()
	host := models.ProxyHost{}

	err := ApplyBasicAuthInput(&host, BasicAuthInput{Password: "newpass123"})

	assert.Equal(t, BasicAuthRefusedUsernameRequired, refusedCode(t, err))
	assert.Empty(t, host.BasicAuthPasswordHash, "nothing is hashed when the username is missing")
}

func TestApplyBasicAuthInputEmptyUsernameWithPasswordIsRefused(t *testing.T) {
	t.Parallel()
	host := models.ProxyHost{BasicAuthUsername: "alice"}
	require.NoError(t, host.SetBasicAuthPassword(basicAuthTestPassword))
	before := host.BasicAuthPasswordHash
	empty := ""

	err := ApplyBasicAuthInput(&host, BasicAuthInput{Username: &empty, Password: "newpass123"})

	assert.Equal(t, BasicAuthRefusedUsernameRequired, refusedCode(t, err))
	assert.Equal(t, before, host.BasicAuthPasswordHash, "the stored hash is not replaced")
	assert.Equal(t, "alice", host.BasicAuthUsername, "a refused request leaves the host untouched")
}

func TestApplyBasicAuthInputPasswordLengthBounds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		password string
		code     string
	}{
		{name: "7 ASCII characters is too short", password: "abcdefg", code: BasicAuthRefusedPasswordTooShort},
		{name: "7 accented runes is too short", password: "ééééééé", code: BasicAuthRefusedPasswordTooShort},
		{name: "73 ASCII bytes is too long", password: strings.Repeat("a", 73), code: BasicAuthRefusedPasswordTooLong},
		{name: "8 emoji is accepted (32 bytes)", password: strings.Repeat("😀", 8)},
		{name: "72 ASCII bytes is accepted", password: strings.Repeat("a", 72)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			username := "alice"
			host := models.ProxyHost{}

			err := ApplyBasicAuthInput(&host, BasicAuthInput{Username: &username, Password: tt.password})

			if tt.code != "" {
				assert.Equal(t, tt.code, refusedCode(t, err))
				assert.Empty(t, host.BasicAuthPasswordHash)
				return
			}
			require.NoError(t, err)
			assert.True(t, models.ValidBasicAuthPasswordHash(host.BasicAuthPasswordHash))
			assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(host.BasicAuthPasswordHash), []byte(tt.password)))
		})
	}
}

func TestApplyBasicAuthInputSetsPasswordHashForPresentUsername(t *testing.T) {
	t.Parallel()
	username := "alice"
	host := models.ProxyHost{BasicAuthUsername: "old"}

	require.NoError(t, ApplyBasicAuthInput(&host, BasicAuthInput{Username: &username, Password: basicAuthTestPassword}))

	assert.Equal(t, "alice", host.BasicAuthUsername)
	assert.True(t, host.BasicAuthPasswordSet)
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(host.BasicAuthPasswordHash), []byte(basicAuthTestPassword)))
}

func TestApplyBasicAuthInputNotSentKeepsCredentials(t *testing.T) {
	t.Parallel()
	host := models.ProxyHost{BasicAuthUsername: "alice"}
	require.NoError(t, host.SetBasicAuthPassword(basicAuthTestPassword))
	before := host.BasicAuthPasswordHash

	require.NoError(t, ApplyBasicAuthInput(&host, BasicAuthInput{}))

	assert.Equal(t, "alice", host.BasicAuthUsername)
	assert.Equal(t, before, host.BasicAuthPasswordHash)
}

func TestApplyBasicAuthInputUsernameErrorWinsOverPasswordLength(t *testing.T) {
	t.Parallel()
	invalid := "bob:x"

	err := ApplyBasicAuthInput(&models.ProxyHost{}, BasicAuthInput{Username: &invalid, Password: "short"})

	assert.Equal(t, BasicAuthRefusedUsernameInvalid, refusedCode(t, err), "the username is applied first (R6a order)")
}

// basicAuthTestService returns a proxy host service whose gateway knows whether Charon runs as a single container on
// port 8080, so the self-upstream rule can be exercised either way.
func basicAuthTestService(t *testing.T, singleContainer bool) *ProxyHostService {
	t.Helper()
	s := NewProxyHostService(setupProxyHostTestDB(t))
	gateway := NewForwardAuthService(s.db)
	if singleContainer {
		gateway.SetDeployment(true, "8080")
	}
	s.forwardAuth = gateway
	return s
}

// basicAuthGateHost returns a valid enabled gate on a host with a non-Charon upstream.
func basicAuthGateHost(t *testing.T) models.ProxyHost {
	t.Helper()
	host := models.ProxyHost{
		BasicAuthEnabled: true, BasicAuthUsername: "alice",
		ForwardHost: "10.0.0.5", ForwardPort: 80,
	}
	require.NoError(t, host.SetBasicAuthPassword(basicAuthTestPassword))
	return host
}

func TestCheckBasicAuthAcceptsValidAndInertGates(t *testing.T) {
	t.Parallel()
	s := basicAuthTestService(t, false)

	enabled := basicAuthGateHost(t)
	assert.NoError(t, s.checkBasicAuth(&enabled))

	disabled := models.ProxyHost{}
	assert.NoError(t, s.checkBasicAuth(&disabled))

	// R14: disabling keeps the username and hash, so a disabled gate with stored credentials still passes.
	kept := basicAuthGateHost(t)
	kept.BasicAuthEnabled = false
	assert.NoError(t, s.checkBasicAuth(&kept))
}

func TestCheckBasicAuthRefusesInvalidStoredState(t *testing.T) {
	t.Parallel()
	s := basicAuthTestService(t, false)

	tests := []struct {
		name   string
		mutate func(h *models.ProxyHost)
		code   string
	}{
		{
			name:   "B1 stored username is invalid",
			mutate: func(h *models.ProxyHost) { h.BasicAuthUsername = "bob:x" },
			code:   BasicAuthRefusedUsernameInvalid,
		},
		{
			name: "B2 hash with empty username (R6b)",
			mutate: func(h *models.ProxyHost) {
				h.BasicAuthEnabled = false
				h.BasicAuthUsername = ""
			},
			code: BasicAuthRefusedUsernameRequired,
		},
		{
			name:   "B2 enabled with empty username",
			mutate: func(h *models.ProxyHost) { h.BasicAuthUsername = "" },
			code:   BasicAuthRefusedUsernameRequired,
		},
		{
			name: "B3 stored hash is not usable bcrypt",
			mutate: func(h *models.ProxyHost) {
				h.BasicAuthEnabled = false
				h.BasicAuthPasswordHash = "not-a-bcrypt-hash"
			},
			code: BasicAuthRefusedPasswordRequired,
		},
		{
			name:   "B4 enabled without a hash",
			mutate: func(h *models.ProxyHost) { h.BasicAuthPasswordHash = "" },
			code:   BasicAuthRefusedPasswordRequired,
		},
		{
			name:   "B5 forward auth and password prompt together",
			mutate: func(h *models.ProxyHost) { h.ForwardAuthEnabled = true },
			code:   BasicAuthRefusedForwardAuthConflict,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			host := basicAuthGateHost(t)
			tt.mutate(&host)
			assert.Equal(t, tt.code, refusedCode(t, s.checkBasicAuth(&host)))
		})
	}
}

func TestCheckBasicAuthRefusesCharonAsUpstream(t *testing.T) {
	t.Parallel()
	deployed := basicAuthTestService(t, true)
	notDeployed := basicAuthTestService(t, false)

	host := basicAuthGateHost(t)
	host.ForwardHost, host.ForwardPort = "localhost", 8080
	assert.Equal(t, BasicAuthRefusedSelfUpstream, refusedCode(t, deployed.checkBasicAuth(&host)))
	assert.NoError(t, notDeployed.checkBasicAuth(&host), "without a single-container deployment nothing is Charon")

	located := basicAuthGateHost(t)
	located.Locations = []models.Location{{ForwardHost: "localhost", ForwardPort: 8080}}
	assert.Equal(t, BasicAuthRefusedSelfUpstream, refusedCode(t, deployed.checkBasicAuth(&located)),
		"a custom location that targets Charon is refused too")

	disabled := basicAuthGateHost(t)
	disabled.BasicAuthEnabled = false
	disabled.ForwardHost, disabled.ForwardPort = "localhost", 8080
	assert.NoError(t, deployed.checkBasicAuth(&disabled), "the self-upstream rule applies only to an enabled gate")
}

func TestProxyHostServiceCreateEnforcesBasicAuthGate(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	s := NewProxyHostService(db)

	enabledNoPassword := models.ProxyHost{
		DomainNames: "gate.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.5", ForwardPort: 80,
		BasicAuthEnabled: true, BasicAuthUsername: "alice",
	}
	_, err := s.CreateAsSnapshot(&enabledNoPassword, true)
	assert.Equal(t, BasicAuthRefusedPasswordRequired, refusedCode(t, err))

	var count int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&count).Error)
	assert.Zero(t, count, "a refused write stores nothing")

	valid := models.ProxyHost{
		DomainNames: "gate.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.5", ForwardPort: 80,
		BasicAuthEnabled: true, BasicAuthUsername: "alice",
	}
	require.NoError(t, valid.SetBasicAuthPassword(basicAuthTestPassword))
	valid.BasicAuthPasswordSet = false // a stale client-side flag must be recomputed from the stored hash
	_, err = s.CreateAsSnapshot(&valid, true)
	require.NoError(t, err)
	assert.True(t, valid.BasicAuthPasswordSet)
}

func TestProxyHostServiceUpdateRefreshesPasswordFlag(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	s := NewProxyHostService(db)
	host := models.ProxyHost{
		DomainNames: "flag.example.com", ForwardScheme: "http", ForwardHost: "10.0.0.5", ForwardPort: 80,
		BasicAuthUsername: "alice",
	}
	require.NoError(t, host.SetBasicAuthPassword(basicAuthTestPassword))
	_, err := s.CreateAsSnapshot(&host, true)
	require.NoError(t, err)

	host.ClearBasicAuthCredentials()
	_, _, err = s.updateFullRow(&host, defaultPatchRun(true))
	require.NoError(t, err)
	assert.False(t, host.BasicAuthPasswordSet)
}

// TestCheckBasicAuthInputRefusesLikeApplyWithoutHashing pins that the check runs the same refusals in the same order as
// ApplyBasicAuthInput, and that it never writes the host.
func TestCheckBasicAuthInputRefusesLikeApplyWithoutHashing(t *testing.T) {
	t.Parallel()
	username := func(s string) *string { return &s }
	tests := []struct {
		name string
		host models.ProxyHost
		in   BasicAuthInput
		code string
	}{
		{name: "password without a username", host: models.ProxyHost{}, in: BasicAuthInput{Password: basicAuthTestPassword}, code: BasicAuthRefusedUsernameRequired},
		{name: "cleared username with a password", host: models.ProxyHost{BasicAuthUsername: "alice"}, in: BasicAuthInput{Username: username("  "), Password: basicAuthTestPassword}, code: BasicAuthRefusedUsernameRequired},
		{name: "invalid username", host: models.ProxyHost{}, in: BasicAuthInput{Username: username("bob:x")}, code: BasicAuthRefusedUsernameInvalid},
		{name: "password too short", host: models.ProxyHost{BasicAuthUsername: "alice"}, in: BasicAuthInput{Password: "short"}, code: BasicAuthRefusedPasswordTooShort},
		{name: "password too long", host: models.ProxyHost{BasicAuthUsername: "alice"}, in: BasicAuthInput{Password: strings.Repeat("a", models.BasicAuthPasswordMaxBytes+1)}, code: BasicAuthRefusedPasswordTooLong},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			host := tt.host
			err := CheckBasicAuthInput(&host, tt.in)

			assert.Equal(t, tt.code, refusedCode(t, err))
			assert.Equal(t, tt.host, host, "a refused check leaves the host as it was")
			applyHost := tt.host
			assert.Equal(t, err, ApplyBasicAuthInput(&applyHost, tt.in), "the check and the apply refuse with the same error")
		})
	}
}

func TestCheckBasicAuthInputAcceptsValidInputAndWritesNothing(t *testing.T) {
	t.Parallel()
	username := "  bob  "
	host := models.ProxyHost{}

	require.NoError(t, CheckBasicAuthInput(&host, BasicAuthInput{Username: &username, Password: basicAuthTestPassword}))

	assert.Equal(t, models.ProxyHost{}, host, "the check neither trims the username nor stores a hash")
}
