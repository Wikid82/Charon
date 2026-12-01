package models

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNotificationProvider_HasStoredToken(t *testing.T) {
	assert.False(t, (&NotificationProvider{}).HasStoredToken())
	assert.True(t, (&NotificationProvider{TokenEnc: "ciphertext", TokenKeyVersion: 1}).HasStoredToken())
	assert.True(t, (&NotificationProvider{LegacyToken: "as-entered"}).HasStoredToken())
}

func TestNotificationProvider_BeforeSaveRejectsUnsealedToken(t *testing.T) {
	p := &NotificationProvider{Token: "credential"}
	err := p.BeforeSave(nil)
	assert.True(t, errors.Is(err, ErrSecretNotSealed))

	p.TokenEnc = "ciphertext"
	assert.NoError(t, p.BeforeSave(nil))

	legacy := &NotificationProvider{Token: "credential", LegacyToken: "credential"}
	assert.NoError(t, legacy.BeforeSave(nil))

	empty := &NotificationProvider{}
	assert.NoError(t, empty.BeforeSave(nil), "no in-memory credential needs no sealed form")
}

func TestNotificationProvider_JSONOmitsCredentialColumns(t *testing.T) {
	p := NotificationProvider{
		ID:              "p1",
		Token:           "credential",
		LegacyToken:     "legacy",
		TokenEnc:        "ciphertext",
		TokenKeyVersion: 2,
	}
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	body := string(raw)
	for _, key := range []string{`"token"`, `"token_enc"`, `"token_key_version"`} {
		assert.False(t, strings.Contains(body, key), "%s must not be serialised", key)
	}
}

func TestWebPushSubscription_BeforeSaveRejectsUnsealedAuth(t *testing.T) {
	s := &WebPushSubscription{Auth: "subscriber-secret"}
	assert.True(t, errors.Is(s.BeforeSave(nil), ErrSecretNotSealed))

	s.AuthEnc = "ciphertext"
	assert.NoError(t, s.BeforeSave(nil))
}

func TestWebPushSubscription_JSONOmitsAuthColumns(t *testing.T) {
	s := WebPushSubscription{ID: "s1", Endpoint: "https://push.example.test/x", Auth: "a", LegacyAuth: "b", AuthEnc: "c", SubscriptionKeyVersion: 1}
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	body := string(raw)
	for _, key := range []string{`"auth"`, `"auth_enc"`, `"auth_key_version"`} {
		assert.False(t, strings.Contains(body, key), "%s must not be serialised", key)
	}
}
