package util

import (
	"crypto/sha256"
	"encoding/hex"
)

// HashInviteToken returns the stored form of an invite token: its hex-encoded SHA-256. Invite tokens are 256-bit random
// values, so an unsalted digest is enough to keep the stored value useless on its own. Only the hash is kept at rest;
// the plain token exists in the invitation email and in the request that presents it.
func HashInviteToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
