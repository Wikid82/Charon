package services

import (
	"fmt"

	"github.com/Wikid82/charon/backend/internal/crypto"
)

// sealedValue is the stored form of one credential: a ciphertext with the key
// version it was written under, or, without a key service, the value as entered.
type sealedValue struct {
	Cipher  string
	Version int
	Legacy  string
}

// sealValue seals plaintext with cipher. A nil cipher keeps the value as entered
// in Legacy. An empty plaintext stays empty.
func sealValue(cipher crypto.VersionedCipher, plaintext string) (sealedValue, error) {
	if plaintext == "" {
		return sealedValue{}, nil
	}
	if cipher == nil {
		return sealedValue{Legacy: plaintext}, nil
	}
	ciphertext, version, err := encryptSecret(cipher, []byte(plaintext))
	if err != nil {
		return sealedValue{}, fmt.Errorf("seal stored secret: %w", err)
	}
	return sealedValue{Cipher: ciphertext, Version: version}, nil
}

// openValue returns the credential held by v: the ciphertext opened with cipher
// (ErrEncryptionKeyMissing when cipher is nil), otherwise the value as entered,
// otherwise an empty string.
func openValue(cipher crypto.VersionedCipher, v sealedValue) (string, error) {
	if v.Cipher == "" {
		return v.Legacy, nil
	}
	plaintext, err := decryptSecret(cipher, v.Cipher, v.Version)
	if err != nil {
		return "", fmt.Errorf("open stored secret: %w", err)
	}
	return string(plaintext), nil
}
