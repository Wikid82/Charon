package services

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

// stubPingletBaseURLValidator replaces validatePingletBaseURLFunc for one test. It returns the
// URLs the stub was asked to check, so tests can assert what reached the network check.
func stubPingletBaseURLValidator(t *testing.T, result error) *[]string {
	t.Helper()
	var checked []string
	original := validatePingletBaseURLFunc
	validatePingletBaseURLFunc = func(rawURL string, _ bool) error {
		checked = append(checked, rawURL)
		return result
	}
	t.Cleanup(func() { validatePingletBaseURLFunc = original })
	return &checked
}

// requireValidationField asserts err is a ProviderValidationError naming field.
func requireValidationField(t *testing.T, err error, field string) {
	t.Helper()
	var validationErr *ProviderValidationError
	require.ErrorAs(t, err, &validationErr)
	assert.Equal(t, field, validationErr.Field)
}

func validPingletSettings() *models.PingletSettings {
	return &models.PingletSettings{Namespace: "acme", Topic: "charon-alerts"}
}

func TestNormalizePingletSettings_ValidInputIsStoredInCanonicalForm(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)

	cfg, err := normalizePingletSettings(&models.PingletSettings{
		Namespace: "  acme  ", Topic: "alerts", Priority: "URGENT", Level: "Warning",
	}, false)

	require.NoError(t, err)
	assert.Equal(t, pingletServiceConfig{Namespace: "acme", Topic: "alerts", Priority: "urgent", Level: "warning"}, cfg)
}

func TestNormalizePingletSettings_NilSettingsNamesThePinglet(t *testing.T) {
	_, err := normalizePingletSettings(nil, false)
	requireValidationField(t, err, "pinglet")
}

func TestNormalizePingletSettings_NamespaceRules(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)

	tests := []struct {
		name      string
		namespace string
		valid     bool
	}{
		{"simple", "acme", true},
		{"unreserved characters", "a.b_c~d-e", true},
		{"128 characters", strings.Repeat("a", 128), true},
		{"empty", "", false},
		{"single dot", ".", false},
		{"double dot", "..", false},
		{"space", "a b", false},
		{"slash", "ns/x", false},
		{"129 characters", strings.Repeat("a", 129), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := normalizePingletSettings(&models.PingletSettings{Namespace: tt.namespace, Topic: "alerts"}, false)
			if tt.valid {
				require.NoError(t, err)
				return
			}
			requireValidationField(t, err, "pinglet.namespace")
		})
	}
}

func TestNormalizePingletSettings_TopicRules(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)

	tests := []struct {
		name  string
		topic string
		valid bool
	}{
		{"single letter", "a", true},
		{"underscore and dash", "a_b-c", true},
		{"32 characters", "a" + strings.Repeat("b", 30) + "a", true},
		{"leading dash", "-a", false},
		{"upper case", "A", false},
		{"33 characters", "a" + strings.Repeat("b", 31) + "a", false},
		{"punctuation", "a!b", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := normalizePingletSettings(&models.PingletSettings{Namespace: "acme", Topic: tt.topic}, false)
			if tt.valid {
				require.NoError(t, err)
				return
			}
			requireValidationField(t, err, "pinglet.topic")
		})
	}
}

func TestNormalizePingletSettings_PriorityAndLevelAreCaseInsensitive(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)

	cfg, err := normalizePingletSettings(&models.PingletSettings{Namespace: "acme", Topic: "alerts", Priority: "SILENT", Level: "ERROR"}, false)
	require.NoError(t, err)
	assert.Equal(t, "silent", cfg.Priority)
	assert.Equal(t, "error", cfg.Level)

	_, err = normalizePingletSettings(&models.PingletSettings{Namespace: "acme", Topic: "alerts", Priority: "loud"}, false)
	requireValidationField(t, err, "pinglet.priority")

	_, err = normalizePingletSettings(&models.PingletSettings{Namespace: "acme", Topic: "alerts", Level: "debug"}, false)
	requireValidationField(t, err, "pinglet.level")
}

func TestNormalizePingletSettings_ValidationErrorsDoNotEchoTheValue(t *testing.T) {
	_, err := normalizePingletSettings(&models.PingletSettings{Namespace: "acme", Topic: "alerts", Priority: "LoudSecretValue"}, false)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "LoudSecretValue")
}

func TestNormalizePingletSettings_BaseURLStructuralRules(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)

	tests := []struct {
		name      string
		baseURL   string
		allowHTTP bool
		valid     bool
	}{
		{"https host", "https://pinglet.example", false, true},
		{"trailing slash", "https://pinglet.example/", false, true},
		{"http without opt-in", "http://pinglet.example", false, false},
		{"http with opt-in", "http://pinglet.example", true, true},
		{"userinfo", "https://user:pass@pinglet.example", false, false},
		{"query", "https://pinglet.example/?x=1", false, false},
		{"fragment", "https://pinglet.example/#x", false, false},
		{"no host", "https://", false, false},
		{"unparsable", "://bad", false, false},
		{"other scheme", "ftp://pinglet.example", true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := normalizePingletSettings(&models.PingletSettings{Namespace: "acme", Topic: "alerts", BaseURL: tt.baseURL}, tt.allowHTTP)
			if tt.valid {
				require.NoError(t, err)
				return
			}
			requireValidationField(t, err, "pinglet.base_url")
		})
	}
}

func TestNormalizePingletSettings_BaseURLIsCheckedAfterStructure(t *testing.T) {
	checked := stubPingletBaseURLValidator(t, nil)

	cfg, err := normalizePingletSettings(&models.PingletSettings{Namespace: "acme", Topic: "alerts", BaseURL: "  https://pinglet.example/  "}, false)
	require.NoError(t, err)
	assert.Equal(t, "https://pinglet.example", cfg.BaseURL)
	assert.Equal(t, []string{"https://pinglet.example"}, *checked)
}

func TestNormalizePingletSettings_StructurallyInvalidBaseURLNeverReachesTheNetworkCheck(t *testing.T) {
	checked := stubPingletBaseURLValidator(t, nil)

	_, err := normalizePingletSettings(&models.PingletSettings{Namespace: "acme", Topic: "alerts", BaseURL: "https://u@pinglet.example"}, false)
	requireValidationField(t, err, "pinglet.base_url")
	assert.Empty(t, *checked)
}

func TestNormalizePingletSettings_DefaultBaseURLSkipsTheNetworkCheck(t *testing.T) {
	checked := stubPingletBaseURLValidator(t, nil)

	cfg, err := normalizePingletSettings(validPingletSettings(), false)
	require.NoError(t, err)
	assert.Empty(t, cfg.BaseURL)
	assert.Empty(t, *checked)
}

func TestNormalizePingletSettings_NetworkCheckFailureIsAFieldError(t *testing.T) {
	stubPingletBaseURLValidator(t, errors.New("lookup failed"))

	_, err := normalizePingletSettings(&models.PingletSettings{Namespace: "acme", Topic: "alerts", BaseURL: "https://pinglet.example"}, false)
	requireValidationField(t, err, "pinglet.base_url")
	assert.Contains(t, err.Error(), "lookup failed", "the underlying detail is kept for logs")
}

func TestPingletBaseURLValidator_RealCheckBlocksPrivateAddressLiterals(t *testing.T) {
	// Real validator (no stub). IP literals are answered without a DNS query.
	_, err := normalizePingletSettings(&models.PingletSettings{Namespace: "acme", Topic: "alerts", BaseURL: "https://10.0.0.1"}, false)
	requireValidationField(t, err, "pinglet.base_url")

	_, err = normalizePingletSettings(&models.PingletSettings{Namespace: "acme", Topic: "alerts", BaseURL: "https://127.0.0.1"}, false)
	requireValidationField(t, err, "pinglet.base_url")
}

func TestPingletDisplayURL(t *testing.T) {
	assert.Equal(t, "https://pinglet.dev/acme/alerts", pingletDisplayURL(pingletServiceConfig{Namespace: "acme", Topic: "alerts"}))
	assert.Equal(t, "https://pinglet.example/acme/alerts", pingletDisplayURL(pingletServiceConfig{Namespace: "acme", Topic: "alerts", BaseURL: "https://pinglet.example"}))
}

func TestPingletEffectiveHost(t *testing.T) {
	assert.Equal(t, "pinglet.dev", pingletEffectiveHost(pingletServiceConfig{}))
	assert.Equal(t, "pinglet.example:8443", pingletEffectiveHost(pingletServiceConfig{BaseURL: "https://PINGLET.example:8443/x"}))
	assert.NotEqual(t,
		pingletEffectiveHost(pingletServiceConfig{BaseURL: "https://a.example"}),
		pingletEffectiveHost(pingletServiceConfig{BaseURL: "https://b.example"}))
}

func TestParsePingletServiceConfig(t *testing.T) {
	_, err := parsePingletServiceConfig("")
	require.Error(t, err)

	_, err = parsePingletServiceConfig("{not json")
	require.Error(t, err)

	cfg, err := parsePingletServiceConfig(`{"namespace":"acme","topic":"alerts","priority":"urgent"}`)
	require.NoError(t, err)
	assert.Equal(t, pingletServiceConfig{Namespace: "acme", Topic: "alerts", Priority: "urgent"}, cfg)
}

func TestPingletSettingsView(t *testing.T) {
	assert.Nil(t, PingletSettingsView(""))
	assert.Nil(t, PingletSettingsView("{corrupt"))

	view := PingletSettingsView(`{"namespace":"acme","topic":"alerts","base_url":"https://p.example","priority":"urgent","level":"info"}`)
	require.NotNil(t, view)
	assert.Equal(t, models.PingletSettings{Namespace: "acme", Topic: "alerts", BaseURL: "https://p.example", Priority: "urgent", Level: "info"}, *view)
}

func TestValidatePingletAPIKey(t *testing.T) {
	valid := "pinglet_" + strings.Repeat("ab", 32)
	assert.NoError(t, validatePingletAPIKey(valid))
	assert.NoError(t, validatePingletAPIKey(strings.Repeat("k", 256)))

	for name, key := range map[string]string{
		"empty":           "",
		"whitespace only": "   ",
		"257 characters":  strings.Repeat("k", 257),
		"inner space":     "abc def",
		"tab":             "abc\tdef",
		"control":         "abc\x01def",
		"newline":         "abc\ndef",
	} {
		t.Run(name, func(t *testing.T) {
			requireValidationField(t, validatePingletAPIKey(key), "token")
		})
	}
}

func TestValidatePingletAPIKey_ErrorDoesNotEchoTheKey(t *testing.T) {
	err := validatePingletAPIKey("secret-key-value with space")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret-key-value")
}

func TestValidatePingletPayload(t *testing.T) {
	valid := []string{
		`{"message":"hi"}`,
		`{"body":"hi"}`,
		`{"message":"hi","title":"t"}`,
		`{"message":"hi","priority":"urgent"}`,
		`{"message":"hi","level":"warning"}`,
	}
	for _, rendered := range valid {
		assert.NoError(t, validatePingletPayload(rendered), rendered)
	}

	invalid := []string{
		`{"title":"x"}`,
		`{"message":""}`,
		`{"message":5}`,
		`[1,2]`,
		`not json`,
		`{"message":"hi","priority":"Urgent"}`,
		`{"message":"hi","priority":5}`,
		`{"message":"hi","level":"bogus"}`,
		`{"message":"hi","level":true}`,
	}
	for _, rendered := range invalid {
		requireValidationField(t, validatePingletPayload(rendered), "config")
	}
}

func TestValidatePingletPayload_ErrorDoesNotEchoTheValue(t *testing.T) {
	err := validatePingletPayload(`{"message":"hi","priority":"LoudSecretValue"}`)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "LoudSecretValue")
}
