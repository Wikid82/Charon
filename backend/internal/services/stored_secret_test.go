package services

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Wikid82/charon/backend/internal/crypto"
	"github.com/Wikid82/charon/backend/internal/crypto/cryptotest"
)

// storedSecretCipher returns a single-key cipher for the stored-credential tests.
func storedSecretCipher(t *testing.T) crypto.VersionedCipher {
	t.Helper()
	svc, err := crypto.NewEncryptionService("ZmVkY2JhOTg3NjU0MzIxMGZlZGNiYTk4NzY1NDMyMTA=") // "fedcba9876543210fedcba9876543210"
	require.NoError(t, err)
	return cryptotest.SingleKey(svc)
}

// failingCipher fails every operation, to check that errors are wrapped and returned.
type failingCipher struct{}

func (failingCipher) EncryptWithCurrentKey([]byte) (ciphertext string, version int, err error) {
	return "", 0, errors.New("cipher unavailable")
}

func (failingCipher) DecryptWithVersion(string, int) ([]byte, error) {
	return nil, errors.New("cipher unavailable")
}

func TestSealValue_WithoutCipherKeepsValueAsEntered(t *testing.T) {
	v, err := sealValue(nil, "smtp-secret")
	require.NoError(t, err)
	assert.Equal(t, sealedValue{Legacy: "smtp-secret"}, v)
}

func TestSealValue_WithCipherStoresCiphertextOnly(t *testing.T) {
	cipher := storedSecretCipher(t)
	v, err := sealValue(cipher, "smtp-secret")
	require.NoError(t, err)
	assert.NotEmpty(t, v.Cipher)
	assert.Empty(t, v.Legacy)
	assert.NotContains(t, v.Cipher, "smtp-secret")

	plain, err := openValue(cipher, v)
	require.NoError(t, err)
	assert.Equal(t, "smtp-secret", plain)
}

func TestSealValue_EmptyStaysEmpty(t *testing.T) {
	v, err := sealValue(storedSecretCipher(t), "")
	require.NoError(t, err)
	assert.Equal(t, sealedValue{}, v)

	v, err = sealValue(nil, "")
	require.NoError(t, err)
	assert.Equal(t, sealedValue{}, v)
}

func TestSealValue_CipherFailureIsWrapped(t *testing.T) {
	_, err := sealValue(failingCipher{}, "smtp-secret")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrEncryptionFailed)
}

func TestOpenValue_LegacyValueWithoutCipher(t *testing.T) {
	plain, err := openValue(nil, sealedValue{Legacy: "as-entered"})
	require.NoError(t, err)
	assert.Equal(t, "as-entered", plain)
}

func TestOpenValue_EmptyValueIsEmpty(t *testing.T) {
	plain, err := openValue(storedSecretCipher(t), sealedValue{})
	require.NoError(t, err)
	assert.Empty(t, plain)
}

func TestOpenValue_CiphertextWithoutKeyReportsMissingKey(t *testing.T) {
	cipher := storedSecretCipher(t)
	v, err := sealValue(cipher, "smtp-secret")
	require.NoError(t, err)

	_, err = openValue(nil, v)
	assert.ErrorIs(t, err, ErrEncryptionKeyMissing)
}

func TestOpenValue_CiphertextWithWrongKeyFails(t *testing.T) {
	v, err := sealValue(storedSecretCipher(t), "smtp-secret")
	require.NoError(t, err)

	otherKey, err := crypto.GenerateNewKey()
	require.NoError(t, err)
	other, err := crypto.NewEncryptionService(otherKey)
	require.NoError(t, err)
	_, err = openValue(cryptotest.SingleKey(other), v)
	assert.Error(t, err)
}

func TestSecretCipherOptions_StoreTheCipher(t *testing.T) {
	cipher := storedSecretCipher(t)

	notifications := NewNotificationService(nil, nil, WithSecretCipher(cipher))
	assert.Equal(t, cipher, notifications.secrets)
	assert.Nil(t, NewNotificationService(nil, nil).secrets, "no option keeps no cipher")

	mail := NewMailService(nil, WithMailSecretCipher(cipher))
	assert.Equal(t, cipher, mail.secrets)
	assert.Nil(t, NewMailService(nil).secrets, "no option keeps no cipher")

	enhanced := NewEnhancedSecurityNotificationService(nil)
	assert.Nil(t, enhanced.secrets)
	enhanced.SetSecretCipher(cipher)
	assert.Equal(t, cipher, enhanced.secrets)
}
