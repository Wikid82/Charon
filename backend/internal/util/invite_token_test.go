package util

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHashInviteToken_IsHexSHA256(t *testing.T) {
	sum := sha256.Sum256([]byte("invite-token-fixture"))
	assert.Equal(t, hex.EncodeToString(sum[:]), HashInviteToken("invite-token-fixture"))
}

func TestHashInviteToken_DeterministicAndDistinct(t *testing.T) {
	assert.Equal(t, HashInviteToken("a"), HashInviteToken("a"))
	assert.NotEqual(t, HashInviteToken("a"), HashInviteToken("b"))
	assert.NotEqual(t, "a", HashInviteToken("a"))
}
