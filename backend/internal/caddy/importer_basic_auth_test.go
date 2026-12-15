package caddy

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goldenBasicAuthFixture is `caddy adapt --adapter caddyfile --pretty` output from the pinned Caddy v2.11.9 binary for:
//
//	ba-import.example.test {
//		basic_auth {
//			alice <bcrypt hash of a throwaway test password>
//		}
//		reverse_proxy upstream-headers:8080
//	}
const goldenBasicAuthFixture = "testdata/import_basic_auth_adapted.json"

// goldenBasicAuthHash is the bcrypt hash inside the golden fixture. It is a throwaway test value.
const goldenBasicAuthHash = "$2a$14$j0UDwcWKb7l.DmsfznmtieLYDqEfJlH3xx8PcGqARZKeJ22sz9qYa" // nosemgrep: generic.secrets.security.detected-bcrypt-hash.detected-bcrypt-hash -- throwaway hash from the golden fixture, not a real credential

// at walks a decoded JSON value by object keys (string) and array indexes (int).
func at(t *testing.T, v any, keys ...any) any {
	t.Helper()
	for _, k := range keys {
		switch key := k.(type) {
		case string:
			m, ok := v.(map[string]any)
			require.True(t, ok, "expected object before key %q", key)
			v = m[key]
		case int:
			s, ok := v.([]any)
			require.True(t, ok, "expected array before index %d", key)
			require.Less(t, key, len(s))
			v = s[key]
		}
	}
	return v
}

// loadGoldenConfig decodes the golden fixture into a generic tree so tests can mutate one shape at a time.
func loadGoldenConfig(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(goldenBasicAuthFixture)
	require.NoError(t, err)
	var cfg map[string]any
	require.NoError(t, json.Unmarshal(raw, &cfg))
	return cfg
}

// goldenAuthHandler returns the authentication handler and the route that holds it in the golden fixture.
// Layout (as captured): route.handle[0] is a subroute; its routes[0] holds [authentication, reverse_proxy].
func goldenAuthHandler(t *testing.T, cfg map[string]any) (auth, route map[string]any) {
	t.Helper()
	route = at(t, cfg, "apps", "http", "servers", "srv0", "routes", 0, "handle", 0, "routes", 0).(map[string]any)
	auth = at(t, route, "handle", 0).(map[string]any)
	return auth, route
}

// extractGoldenVariant mutates the golden fixture's authentication handler and route, then runs ExtractHosts.
func extractGoldenVariant(t *testing.T, mutate func(auth, route map[string]any)) *ImportResult {
	t.Helper()
	cfg := loadGoldenConfig(t)
	auth, route := goldenAuthHandler(t, cfg)
	if mutate != nil {
		mutate(auth, route)
	}
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	res, err := (&Importer{}).ExtractHosts(raw)
	require.NoError(t, err)
	require.Len(t, res.Hosts, 1)
	return res
}

// firstAccount returns the single account map of an http_basic provider.
func firstAccount(t *testing.T, auth map[string]any) map[string]any {
	t.Helper()
	return at(t, auth, "providers", "http_basic", "accounts", 0).(map[string]any)
}

func TestImportedBasicAuthHash(t *testing.T) {
	legacy := base64.StdEncoding.EncodeToString([]byte(goldenBasicAuthHash))
	tests := []struct {
		name     string
		password string
		want     string
		wantOK   bool
	}{
		{name: "bcrypt MCF verbatim", password: goldenBasicAuthHash, want: goldenBasicAuthHash, wantOK: true},
		{name: "legacy base64 of a bcrypt hash", password: legacy, want: goldenBasicAuthHash, wantOK: true},
		{name: "legacy base64 of a hash with a trailing newline", password: base64.StdEncoding.EncodeToString([]byte(goldenBasicAuthHash + "\n")), wantOK: false},
		{name: "plain text is not a hash", password: "notahash", wantOK: false},
		{name: "base64 of plain text is not a hash", password: base64.StdEncoding.EncodeToString([]byte("notahash")), wantOK: false},
		{name: "invalid base64", password: "!!!not-base64!!!", wantOK: false},
		{name: "empty", password: "", wantOK: false},
		{name: "argon2id hash is refused", password: "$argon2id$v=19$m=47104,t=1,p=1$cqTdhFGkQkE1A7+ue0WELw$OjznnTHhUmBBQNCP2XX/cjt5LDP70aGOOtjXFJE2Rr4", wantOK: false}, // #nosec G101 -- throwaway argon2id test vector, not a credential
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := importedBasicAuthHash(tt.password)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFindBasicAuth_GoldenFixtureMaps(t *testing.T) {
	cfg := loadGoldenConfig(t)
	route := at(t, cfg, "apps", "http", "servers", "srv0", "routes", 0).(map[string]any)
	raw, err := json.Marshal(route)
	require.NoError(t, err)
	var parsed CaddyRoute
	require.NoError(t, json.Unmarshal(raw, &parsed))

	auth, warnings := findBasicAuth(scanSite(parsed.Handle))
	require.NotNil(t, auth)
	assert.Empty(t, warnings)
	assert.Equal(t, "alice", auth.Username)
	assert.Equal(t, goldenBasicAuthHash, auth.PasswordHash)
}

func TestExtractHosts_BasicAuthMapsGatedHost(t *testing.T) {
	res := extractGoldenVariant(t, nil)
	host := res.Hosts[0]
	assert.Equal(t, "ba-import.example.test", host.DomainNames)
	assert.True(t, host.BasicAuthEnabled)
	assert.Equal(t, "alice", host.BasicAuthUsername)
	assert.Equal(t, goldenBasicAuthHash, host.BasicAuthPasswordHash)
	assert.Equal(t, "upstream-headers", host.ForwardHost)
	assert.Equal(t, 8080, host.ForwardPort)
	assert.Empty(t, host.Warnings)
}

func TestExtractHosts_BasicAuthLegacyBase64HashIsDecoded(t *testing.T) {
	res := extractGoldenVariant(t, func(auth, _ map[string]any) {
		firstAccount(t, auth)["password"] = base64.StdEncoding.EncodeToString([]byte(goldenBasicAuthHash))
	})
	host := res.Hosts[0]
	assert.True(t, host.BasicAuthEnabled)
	assert.Equal(t, goldenBasicAuthHash, host.BasicAuthPasswordHash)
	assert.Empty(t, host.Warnings)
}

func TestExtractHosts_BasicAuthCustomRealmStillImports(t *testing.T) {
	res := extractGoldenVariant(t, func(auth, _ map[string]any) {
		auth["providers"].(map[string]any)["http_basic"].(map[string]any)["realm"] = "My realm"
	})
	host := res.Hosts[0]
	assert.True(t, host.BasicAuthEnabled)
	assert.Equal(t, goldenBasicAuthHash, host.BasicAuthPasswordHash)
	assert.Equal(t, []string{"The password prompt's custom realm name was replaced with the default."}, host.Warnings)
}

func TestExtractHosts_BasicAuthDefaultRealmNameIsNotWarned(t *testing.T) {
	res := extractGoldenVariant(t, func(auth, _ map[string]any) {
		auth["providers"].(map[string]any)["http_basic"].(map[string]any)["realm"] = "Restricted"
	})
	assert.True(t, res.Hosts[0].BasicAuthEnabled)
	assert.Empty(t, res.Hosts[0].Warnings)
}

// TestExtractHosts_BasicAuthUnmappableShapesWarnAndDoNotGate covers every shape the importer refuses. Each one adds
// exactly its warning, sets no gate field, and never echoes the hash into a warning.
func TestExtractHosts_BasicAuthUnmappableShapesWarnAndDoNotGate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(auth, route map[string]any)
		leading []string // warnings the route shape adds before the prompt warning
		warning string
	}{
		{
			name: "path scoped",
			mutate: func(_, route map[string]any) {
				route["match"] = []any{map[string]any{"path": []any{"/admin/*"}}}
			},
			leading: []string{upstreamWarnOnlyScoped},
			warning: "A password prompt on only some paths is not supported; it was not imported. The whole site is unprotected until you set one up.",
		},
		{
			name: "several accounts",
			mutate: func(auth, _ map[string]any) {
				accounts := at(t, auth, "providers", "http_basic", "accounts").([]any)
				second := map[string]any{"username": "bob", "password": goldenBasicAuthHash}
				auth["providers"].(map[string]any)["http_basic"].(map[string]any)["accounts"] = append(accounts, second)
			},
			warning: "A password prompt with several accounts was not imported. Charon supports one username per host.",
		},
		{
			name: "no account",
			mutate: func(auth, _ map[string]any) {
				auth["providers"].(map[string]any)["http_basic"].(map[string]any)["accounts"] = []any{}
			},
			warning: "A password prompt without an account was not imported.",
		},
		{
			name: "argon2id algorithm",
			mutate: func(auth, _ map[string]any) {
				auth["providers"].(map[string]any)["http_basic"].(map[string]any)["hash"] = map[string]any{"algorithm": "argon2id"}
			},
			warning: "Passwords hashed with argon2id are not supported; the password prompt was not imported.",
		},
		{
			name: "other provider",
			mutate: func(auth, _ map[string]any) {
				auth["providers"].(map[string]any)["ldap"] = map[string]any{}
			},
			warning: "This sign-in method is not supported and was not imported.",
		},
		{
			name: "several prompts in one site",
			mutate: func(_, route map[string]any) {
				handles := route["handle"].([]any)
				route["handle"] = append(handles, map[string]any{"handler": "authentication", "providers": map[string]any{}})
			},
			warning: "Several password prompts found; none was imported. Set one up on the host after import.",
		},
		{
			name: "username with a space",
			mutate: func(auth, _ map[string]any) {
				firstAccount(t, auth)["username"] = "bob smith"
			},
			warning: "The password prompt's username is not supported (no spaces, colons or braces, at most 64 characters); it was not imported.",
		},
		{
			name: "undecodable password",
			mutate: func(auth, _ map[string]any) {
				firstAccount(t, auth)["password"] = "notahash"
			},
			warning: "The password prompt's password could not be read; it was not imported.",
		},
		{
			name: "bcrypt cost above the cap",
			mutate: func(auth, _ map[string]any) {
				firstAccount(t, auth)["password"] = strings.Replace(goldenBasicAuthHash, "$2a$14$", "$2a$15$", 1)
			},
			warning: "The password prompt's password could not be read; it was not imported.",
		},
		{
			name: "hash body one character too long",
			mutate: func(auth, _ map[string]any) {
				firstAccount(t, auth)["password"] = goldenBasicAuthHash + "x"
			},
			warning: "The password prompt's password could not be read; it was not imported.",
		},
		{
			name: "legacy base64 of a hash body one character too short",
			mutate: func(auth, _ map[string]any) {
				firstAccount(t, auth)["password"] = base64.StdEncoding.EncodeToString([]byte(goldenBasicAuthHash[:len(goldenBasicAuthHash)-1]))
			},
			warning: "The password prompt's password could not be read; it was not imported.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := extractGoldenVariant(t, tt.mutate)
			host := res.Hosts[0]
			assert.False(t, host.BasicAuthEnabled)
			assert.Empty(t, host.BasicAuthUsername)
			assert.Empty(t, host.BasicAuthPasswordHash)
			want := append(append([]string{}, tt.leading...), tt.warning, hostWarnPromptNotImported)
			assert.Equal(t, want, host.Warnings)
			for _, w := range host.Warnings {
				assert.NotContains(t, w, goldenBasicAuthHash)
			}
		})
	}
}

func TestExtractHosts_SiteWithoutBasicAuthHasNoGateOrWarning(t *testing.T) {
	res := extractGoldenVariant(t, func(_, route map[string]any) {
		route["handle"] = route["handle"].([]any)[1:] // drop the authentication handler
	})
	host := res.Hosts[0]
	assert.False(t, host.BasicAuthEnabled)
	assert.Empty(t, host.BasicAuthPasswordHash)
	assert.Empty(t, host.Warnings)
}

// TestFindBasicAuth_WalksEverySubroute pins that the basic-auth walker does not inherit the first-route-only limit of
// The walker reads every route of a subroute (#2261): an unscoped authentication handler in a later route is still found.
func TestFindBasicAuth_WalksEverySubroute(t *testing.T) {
	raw := `[{"handler":"subroute","routes":[
		{"handle":[{"handler":"reverse_proxy","upstreams":[{"dial":"a:80"}]}]},
		{"handle":[{"handler":"subroute","routes":[{"handle":[
			{"handler":"authentication","providers":{"http_basic":{"accounts":[{"username":"alice","password":"` + goldenBasicAuthHash + `"}],"hash":{"algorithm":"bcrypt"}}}}
		]}]}]}
	]}]`
	var handles []*CaddyHandler
	require.NoError(t, json.Unmarshal([]byte(raw), &handles))

	auth, warnings := findBasicAuth(scanSite(handles))
	require.NotNil(t, auth)
	assert.Empty(t, warnings)
	assert.Equal(t, "alice", auth.Username)
	assert.Equal(t, goldenBasicAuthHash, auth.PasswordHash)
}

func TestFindBasicAuth_NoAuthenticationHandler(t *testing.T) {
	auth, warnings := findBasicAuth(scanSite([]*CaddyHandler{{Handler: "reverse_proxy"}}))
	assert.Nil(t, auth)
	assert.Empty(t, warnings)
}

func TestImportResult_ForPreviewBlanksOnlyTheHash(t *testing.T) {
	res := ImportResult{
		Hosts: []ParsedHost{
			{DomainNames: "a.example.com", BasicAuthEnabled: true, BasicAuthUsername: "alice", BasicAuthPasswordHash: goldenBasicAuthHash},
			{DomainNames: "b.example.com"},
		},
		Conflicts: []string{"c.example.com"},
		Errors:    []string{"boom"},
	}

	preview := res.ForPreview()

	require.Len(t, preview.Hosts, 2)
	assert.Empty(t, preview.Hosts[0].BasicAuthPasswordHash)
	assert.True(t, preview.Hosts[0].BasicAuthEnabled)
	assert.Equal(t, "alice", preview.Hosts[0].BasicAuthUsername)
	assert.Equal(t, []string{"c.example.com"}, preview.Conflicts)
	assert.Equal(t, []string{"boom"}, preview.Errors)

	// The stored result keeps the hash: Commit needs it.
	assert.Equal(t, goldenBasicAuthHash, res.Hosts[0].BasicAuthPasswordHash)
}

func TestConvertToProxyHosts_CopiesBasicAuthGate(t *testing.T) {
	hosts := ConvertToProxyHosts([]ParsedHost{{
		DomainNames:           "ba.example.com",
		ForwardScheme:         "http",
		ForwardHost:           "upstream",
		ForwardPort:           8080,
		BasicAuthEnabled:      true,
		BasicAuthUsername:     "alice",
		BasicAuthPasswordHash: goldenBasicAuthHash,
	}})
	require.Len(t, hosts, 1)
	assert.True(t, hosts[0].Host.BasicAuthEnabled)
	assert.Equal(t, "alice", hosts[0].Host.BasicAuthUsername)
	assert.Equal(t, goldenBasicAuthHash, hosts[0].Host.BasicAuthPasswordHash)
	assert.False(t, hosts[0].Host.BasicAuthPasswordSet, "the computed flag is refreshed by the service, not by the importer")
}

// TestFindBasicAuth_NonAuthenticationAndUnreadableShapes covers walker inputs that never carry a prompt, and the one
// that might: a subroute route the walker cannot read must block mapping rather than be skipped silently.
func TestFindBasicAuth_NonAuthenticationAndUnreadableShapes(t *testing.T) {
	tests := []struct {
		name    string
		handles []*CaddyHandler
		want    []string
	}{
		{
			name:    "unreadable subroute route",
			handles: []*CaddyHandler{{Handler: "subroute", Routes: []any{"not-a-route"}}},
			want:    []string{basicAuthWarnUnreadable},
		},
		{
			name:    "subroute routes of an unexpected type",
			handles: []*CaddyHandler{{Handler: "subroute", Routes: "nope"}},
			want:    []string{basicAuthWarnUnreadable},
		},
		{
			name:    "nil handler is skipped",
			handles: []*CaddyHandler{nil},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auth, warnings := findBasicAuth(scanSite(tt.handles))
			assert.Nil(t, auth)
			assert.Equal(t, tt.want, warnings)
		})
	}
}

// TestFindBasicAuth_ProviderAndAccountEdgeShapes covers provider and account shapes the mapping rules refuse or accept
// without going through the golden fixture.
func TestFindBasicAuth_ProviderAndAccountEdgeShapes(t *testing.T) {
	account := func(username string, password any) []any {
		return []any{map[string]any{"username": username, "password": password}}
	}
	tests := []struct {
		name      string
		providers map[string]any
		wantAuth  bool
		want      []string
	}{
		{
			name:      "no http_basic provider",
			providers: map[string]any{"ldap": map[string]any{}},
			want:      []string{"This sign-in method is not supported and was not imported."},
		},
		{
			name:      "account is not an object",
			providers: map[string]any{"http_basic": map[string]any{"accounts": []any{"alice"}}},
			want:      []string{"A password prompt without an account was not imported."},
		},
		{
			name:      "empty username",
			providers: map[string]any{"http_basic": map[string]any{"accounts": account("", goldenBasicAuthHash)}},
			want:      []string{"The password prompt's username is not supported (no spaces, colons or braces, at most 64 characters); it was not imported."},
		},
		{
			name: "empty algorithm name means bcrypt",
			providers: map[string]any{"http_basic": map[string]any{
				"accounts": account("alice", goldenBasicAuthHash),
				"hash":     map[string]any{"algorithm": ""},
			}},
			wantAuth: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auth, warnings := findBasicAuth(scanSite([]*CaddyHandler{{Handler: "authentication", Providers: tt.providers}}))
			if tt.wantAuth {
				require.NotNil(t, auth)
				assert.Equal(t, "alice", auth.Username)
				assert.Equal(t, goldenBasicAuthHash, auth.PasswordHash)
				assert.Empty(t, warnings)
				return
			}
			assert.Nil(t, auth)
			assert.Equal(t, tt.want, warnings)
		})
	}
}

func TestImportResult_ForPreviewKeepsNilHosts(t *testing.T) {
	preview := ImportResult{}.ForPreview()
	assert.Nil(t, preview.Hosts)
}

func TestImportResult_ForPreviewRedactsHashFromRawJSON(t *testing.T) {
	res := extractGoldenVariant(t, nil)
	require.Contains(t, res.Hosts[0].RawJSON, goldenBasicAuthHash, "fixture must carry the hash in RawJSON")

	preview := res.ForPreview()

	require.Len(t, preview.Hosts, 1)
	previewRaw := preview.Hosts[0].RawJSON
	assert.NotContains(t, previewRaw, goldenBasicAuthHash)
	assert.NotContains(t, previewRaw, base64.StdEncoding.EncodeToString([]byte(goldenBasicAuthHash)))
	assert.Contains(t, previewRaw, basicAuthRedacted)
	assert.Empty(t, preview.Hosts[0].BasicAuthPasswordHash)

	// The redacted RawJSON stays valid JSON and keeps the rest of the route.
	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(previewRaw), &parsed))
	assert.Contains(t, previewRaw, "upstream-headers")
	assert.Contains(t, previewRaw, "reverse_proxy")
	assert.Equal(t, "alice", firstAccountOfRaw(t, parsed)["username"])
	assert.Equal(t, basicAuthRedacted, firstAccountOfRaw(t, parsed)["password"])

	// The stored result keeps the real hash in RawJSON: Commit reads from it.
	assert.Contains(t, res.Hosts[0].RawJSON, goldenBasicAuthHash)
	assert.Contains(t, res.Hosts[0].RawJSON, "upstream-headers")
}

func TestImportResult_ForPreviewRedactsLegacyBase64Password(t *testing.T) {
	legacy := base64.StdEncoding.EncodeToString([]byte(goldenBasicAuthHash))
	res := extractGoldenVariant(t, func(auth, _ map[string]any) {
		firstAccount(t, auth)["password"] = legacy
	})
	require.Contains(t, res.Hosts[0].RawJSON, legacy)

	previewRaw := res.ForPreview().Hosts[0].RawJSON

	assert.NotContains(t, previewRaw, legacy)
	assert.NotContains(t, previewRaw, goldenBasicAuthHash)
	assert.Contains(t, previewRaw, basicAuthRedacted)
}

func TestImportResult_ForPreviewLeavesRawJSONWithoutPasswordUntouched(t *testing.T) {
	raw := `{"server":"srv0","route":0,"data":{"handle":[{"handler":"reverse_proxy"}]}}`
	res := ImportResult{Hosts: []ParsedHost{{RawJSON: raw}}}

	preview := res.ForPreview()

	assert.Equal(t, raw, preview.Hosts[0].RawJSON)
}

func TestImportResult_ForPreviewFailsClosedOnUnreadableRawJSON(t *testing.T) {
	res := ImportResult{Hosts: []ParsedHost{{RawJSON: "{not json " + goldenBasicAuthHash}}}

	preview := res.ForPreview()

	assert.Empty(t, preview.Hosts[0].RawJSON)
	assert.Equal(t, "{not json "+goldenBasicAuthHash, res.Hosts[0].RawJSON)
}

// firstAccountOfRaw returns the first account of the authentication handler inside a decoded RawJSON envelope.
func firstAccountOfRaw(t *testing.T, envelope map[string]any) map[string]any {
	t.Helper()
	var account map[string]any
	var found bool
	var walk func(node any)
	walk = func(node any) {
		switch value := node.(type) {
		case map[string]any:
			if value["handler"] == basicAuthHandler && !found {
				account = at(t, value, "providers", "http_basic", "accounts", 0).(map[string]any)
				found = true
			}
			for _, child := range value {
				walk(child)
			}
		case []any:
			for _, child := range value {
				walk(child)
			}
		}
	}
	walk(envelope)
	require.True(t, found, "no authentication handler in RawJSON")
	return account
}

func TestImportResult_RedactCaddyfileReplacesEveryHash(t *testing.T) {
	res := ImportResult{Hosts: []ParsedHost{
		{BasicAuthPasswordHash: "$2a$10$aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, // nosemgrep: generic.secrets.security.detected-bcrypt-hash.detected-bcrypt-hash -- throwaway placeholder hash, not a real credential
		{BasicAuthPasswordHash: ""},
		{BasicAuthPasswordHash: "$2a$10$bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}, // nosemgrep: generic.secrets.security.detected-bcrypt-hash.detected-bcrypt-hash -- throwaway placeholder hash, not a real credential
	}}
	content := "a.example.com { basic_auth { u $2a$10$aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa } }\n" + // nosemgrep: generic.secrets.security.detected-bcrypt-hash.detected-bcrypt-hash -- throwaway placeholder hash, not a real credential
		"b.example.com { basic_auth { v $2a$10$bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb } }" // nosemgrep: generic.secrets.security.detected-bcrypt-hash.detected-bcrypt-hash -- throwaway placeholder hash, not a real credential
	redacted := res.RedactCaddyfile(content)
	assert.NotContains(t, redacted, "$2a$10$aaaa")
	assert.NotContains(t, redacted, "$2a$10$bbbb")
	assert.Equal(t, 2, strings.Count(redacted, basicAuthRedacted))
}

func TestImportResult_RedactCaddyfileWithoutHashesIsUnchanged(t *testing.T) {
	content := "a.example.com { reverse_proxy 127.0.0.1:8080 }"
	assert.Equal(t, content, ImportResult{Hosts: []ParsedHost{{}}}.RedactCaddyfile(content))
}

// TestImportResult_RedactCaddyfileRedactsLegacyBase64Hash covers a Caddyfile that writes the hash in Caddy's legacy
// base64 form. The stored hash is the decoded bcrypt value, so only the base64 text reaches the Caddyfile.
func TestImportResult_RedactCaddyfileRedactsLegacyBase64Hash(t *testing.T) {
	legacy := base64.StdEncoding.EncodeToString([]byte(goldenBasicAuthHash))
	res := ImportResult{Hosts: []ParsedHost{{BasicAuthPasswordHash: goldenBasicAuthHash}}}
	content := "ba-import.example.test {\n\tbasic_auth {\n\t\talice " + legacy + "\n\t}\n\treverse_proxy upstream:8080\n}\n"

	redacted := res.RedactCaddyfile(content)

	assert.NotContains(t, redacted, legacy)
	assert.NotContains(t, redacted, goldenBasicAuthHash)
	assert.Contains(t, redacted, "\t\talice "+basicAuthRedacted+"\n")
	assert.Contains(t, redacted, "reverse_proxy upstream:8080")
}

// TestImportResult_RedactCaddyfileBlanksUnimportedBasicAuth covers prompts that never became a host: no hash is known,
// so the password tokens must be blanked from the Caddyfile text itself.
func TestImportResult_RedactCaddyfileBlanksUnimportedBasicAuth(t *testing.T) {
	argon := "$argon2id$v=19$m=47104,t=1,p=1$cqTdhFGkQkE1A7+ue0WELw$OjznnTHhUmBBQNCP2XX/cjt5LDP70aGOOtjXFJE2Rr4" // #nosec G101 -- throwaway argon2id test vector, not a credential
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "several accounts under one prompt",
			content: "a.example.test {\n\tbasic_auth {\n\t\talice " + goldenBasicAuthHash + "\n\t\tbob " + goldenBasicAuthHash + "\n\t}\n}\n",
			want:    "a.example.test {\n\tbasic_auth {\n\t\talice " + basicAuthRedacted + "\n\t\tbob " + basicAuthRedacted + "\n\t}\n}\n",
		},
		{
			name:    "argon2id algorithm keeps its name and blanks the account",
			content: "a.example.test {\n\tbasic_auth argon2id {\n\t\talice " + argon + "\n\t}\n}\n",
			want:    "a.example.test {\n\tbasic_auth argon2id {\n\t\talice " + basicAuthRedacted + "\n\t}\n}\n",
		},
		{
			name:    "path scoped prompt",
			content: "a.example.test {\n\tbasic_auth /admin/* {\n\t\talice " + goldenBasicAuthHash + "\n\t}\n}\n",
			want:    "a.example.test {\n\tbasic_auth /admin/* {\n\t\talice " + basicAuthRedacted + "\n\t}\n}\n",
		},
		{
			name:    "single line block",
			content: "a.example.test { basic_auth { alice " + goldenBasicAuthHash + " } }\n",
			want:    "a.example.test { basic_auth { alice " + basicAuthRedacted + " } }\n",
		},
		{
			name:    "basicauth alias",
			content: "a.example.test {\n\tbasicauth {\n\t\talice " + goldenBasicAuthHash + "\n\t}\n}\n",
			want:    "a.example.test {\n\tbasicauth {\n\t\talice " + basicAuthRedacted + "\n\t}\n}\n",
		},
		{
			name:    "comment inside the block is left alone",
			content: "a.example.test {\n\tbasic_auth {\n\t\t# two words\n\t\talice " + goldenBasicAuthHash + "\n\t}\n}\n",
			want:    "a.example.test {\n\tbasic_auth {\n\t\t# two words\n\t\talice " + basicAuthRedacted + "\n\t}\n}\n",
		},
		{
			name:    "block opener without accounts is unchanged",
			content: "a.example.test {\n\tbasic_auth {\n\t}\n}\n",
			want:    "a.example.test {\n\tbasic_auth {\n\t}\n}\n",
		},
		{
			name:    "non basic_auth lines are unchanged",
			content: "a.example.test {\n\treverse_proxy 127.0.0.1:8080\n\tlog {\n\t\toutput stdout\n\t}\n}\n",
			want:    "a.example.test {\n\treverse_proxy 127.0.0.1:8080\n\tlog {\n\t\toutput stdout\n\t}\n}\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// No host carries a hash, so only the textual pass can redact these.
			res := ImportResult{Hosts: []ParsedHost{{DomainNames: "a.example.test"}}}
			redacted := res.RedactCaddyfile(tt.content)
			assert.Equal(t, tt.want, redacted)
			assert.NotContains(t, redacted, goldenBasicAuthHash)
			assert.NotContains(t, redacted, argon)
		})
	}
}
