package models

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestValidBasicAuthUsername(t *testing.T) {
	tests := []struct {
		name     string
		username string
		want     bool
	}{
		{"plain name", "alice", true},
		{"symbols allowed", "ops-team_1.@!", true},
		{"single character", "a", true},
		{"64 characters", strings.Repeat("a", 64), true},
		{"65 characters", strings.Repeat("a", 65), false},
		{"empty", "", false},
		{"colon refused", "bob:x", false},
		{"open brace refused", "{env.U}", false},
		{"close brace refused", "bob}", false},
		{"space refused", "bob smith", false},
		{"tab refused", "bob\t", false},
		{"non-ASCII refused", "bücher", false},
		{"DEL refused", "bob\x7f", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ValidBasicAuthUsername(tt.username))
		})
	}
}

func TestValidBasicAuthPasswordHash(t *testing.T) {
	bcryptHash := func(t *testing.T, cost int, prefix string) string {
		t.Helper()
		hash, err := bcrypt.GenerateFromPassword([]byte("correct horse"), cost)
		require.NoError(t, err)
		return prefix + string(hash)[len("$2a$"):]
	}
	// withCost rewrites the two-digit cost of a $2x$NN$ hash, keeping the body.
	withCost := func(hash, cost string) string {
		return hash[:4] + cost + hash[6:]
	}
	valid := bcryptHash(t, bcrypt.MinCost, "$2a$")
	// A body character replaced by a brace, the Caddy placeholder syntax.
	bodyBrace := []byte(valid)
	bodyBrace[10] = '{'
	tests := []struct {
		name string
		hash string
		want bool
	}{
		{"valid $2a$", bcryptHash(t, bcrypt.MinCost, "$2a$"), true},
		{"valid $2b$", bcryptHash(t, bcrypt.MinCost, "$2b$"), true},
		{"valid $2y$", bcryptHash(t, bcrypt.MinCost, "$2y$"), true},
		{"cost at the minimum", withCost(valid, "04"), true},
		{"cost at the cap", bcryptHash(t, BasicAuthMaxHashCost, "$2a$"), true},
		{"cost above the cap", bcryptHash(t, BasicAuthMaxHashCost+1, "$2a$"), false},
		{"cost 15 refused", withCost(valid, "15"), false},
		{"cost 31 refused", withCost(valid, "31"), false},
		{"cost 03 below the minimum refused", withCost(valid, "03"), false},
		{"body one character too long refused", valid + "x", false},
		{"body one character too short refused", valid[:len(valid)-1], false},
		{"brace inside the body refused", string(bodyBrace), false},
		{"trailing newline refused", valid + "\n", false},
		{"unknown version marker refused", "$2x$" + valid[4:], false},
		{"argon2id refused", "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA", false},
		{"garbage refused", "not-a-hash", false},
		{"empty refused", "", false},
		{"bare prefix refused", "$2a$", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ValidBasicAuthPasswordHash(tt.hash))
		})
	}
}

func TestProxyHostSetBasicAuthPasswordStoresBcryptHash(t *testing.T) {
	host := ProxyHost{}
	require.NoError(t, host.SetBasicAuthPassword("s3cret-pass"))

	assert.NotEqual(t, "s3cret-pass", host.BasicAuthPasswordHash)
	assert.True(t, ValidBasicAuthPasswordHash(host.BasicAuthPasswordHash))
	assert.NoError(t, bcrypt.CompareHashAndPassword([]byte(host.BasicAuthPasswordHash), []byte("s3cret-pass")))
	assert.True(t, host.BasicAuthPasswordSet, "setting a password refreshes the computed flag")
}

func TestProxyHostClearBasicAuthCredentials(t *testing.T) {
	host := ProxyHost{BasicAuthUsername: "alice", BasicAuthPasswordHash: "$2a$10$abc", BasicAuthPasswordSet: true}
	host.ClearBasicAuthCredentials()

	assert.Empty(t, host.BasicAuthUsername)
	assert.Empty(t, host.BasicAuthPasswordHash)
	assert.False(t, host.BasicAuthPasswordSet)
}

func TestProxyHostBasicAuthCredentialsUsable(t *testing.T) {
	hash, err := HashPasswordCost("correct horse", bcrypt.MinCost)
	require.NoError(t, err)
	tests := []struct {
		name     string
		username string
		hash     string
		want     bool
	}{
		{"valid pair", "alice", hash, true},
		{"empty username", "", hash, false},
		{"invalid username", "bob:x", hash, false},
		{"empty hash", "alice", "", false},
		{"unusable hash", "alice", "not-a-hash", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := ProxyHost{BasicAuthUsername: tt.username, BasicAuthPasswordHash: tt.hash}
			assert.Equal(t, tt.want, host.BasicAuthCredentialsUsable())
		})
	}
}

func TestProxyHostRefreshBasicAuthStateFollowsHash(t *testing.T) {
	host := ProxyHost{BasicAuthPasswordSet: true}
	host.RefreshBasicAuthState()
	assert.False(t, host.BasicAuthPasswordSet, "no stored hash means no password is set, whatever the flag said")

	host.BasicAuthPasswordHash = "$2a$10$abc"
	host.RefreshBasicAuthState()
	assert.True(t, host.BasicAuthPasswordSet)
}

func TestProxyHostJSONNeverExposesHash(t *testing.T) {
	host := ProxyHost{
		UUID:                  "6c0b-test",
		BasicAuthEnabled:      true,
		BasicAuthUsername:     "alice",
		BasicAuthPasswordHash: "$2a$10$SECRETHASHVALUEXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX", // nosemgrep: generic.secrets.security.detected-bcrypt-hash.detected-bcrypt-hash -- placeholder fixture string, not a real bcrypt hash; used only to prove JSON serialization never includes it
		BasicAuthPasswordSet:  true,
	}
	raw, err := json.Marshal(host)
	require.NoError(t, err)

	var fields map[string]any
	require.NoError(t, json.Unmarshal(raw, &fields))
	assert.Equal(t, true, fields["basic_auth_enabled"])
	assert.Equal(t, "alice", fields["basic_auth_username"])
	assert.Equal(t, true, fields["basic_auth_password_set"])
	assert.NotContains(t, fields, "basic_auth_password_hash")
	assert.NotContains(t, fields, "basic_auth_password")
	assert.NotContains(t, string(raw), "SECRETHASHVALUE")
}

func TestProxyHostAfterFindDerivesPasswordSetFromStoredHash(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "ba.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&ProxyHost{}))

	hash, err := HashPasswordCost("correct horse", bcrypt.MinCost)
	require.NoError(t, err)
	withPassword := ProxyHost{UUID: "with", DomainNames: "a.example.com", ForwardHost: "up", ForwardPort: 80,
		BasicAuthEnabled: true, BasicAuthUsername: "alice", BasicAuthPasswordHash: hash}
	without := ProxyHost{UUID: "without", DomainNames: "b.example.com", ForwardHost: "up", ForwardPort: 80}
	require.NoError(t, db.Create(&withPassword).Error)
	require.NoError(t, db.Create(&without).Error)

	var got ProxyHost
	require.NoError(t, db.Where("uuid = ?", "with").First(&got).Error)
	assert.True(t, got.BasicAuthPasswordSet)
	assert.True(t, got.BasicAuthEnabled)
	assert.Equal(t, "alice", got.BasicAuthUsername)
	assert.Equal(t, hash, got.BasicAuthPasswordHash)

	var list []ProxyHost
	require.NoError(t, db.Order("uuid").Find(&list).Error)
	require.Len(t, list, 2)
	assert.Equal(t, "with", list[0].UUID)
	assert.True(t, list[0].BasicAuthPasswordSet, "the list read derives the flag for each row")
	assert.Equal(t, "without", list[1].UUID)
	assert.False(t, list[1].BasicAuthPasswordSet, "a row without a hash reports no password")
}
