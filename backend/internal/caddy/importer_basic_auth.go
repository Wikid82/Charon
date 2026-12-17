package caddy

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/styxworks/charon/backend/internal/models"
)

// Caddy's basic_auth directive adapts to an "authentication" handler whose only provider is "http_basic".
const (
	basicAuthHandler      = "authentication"
	basicAuthProviderName = "http_basic"
	basicAuthBcrypt       = "bcrypt"

	// The Caddyfile spellings of the directive. basicauth is Caddy's alias for basic_auth.
	caddyfileBasicAuthDirective = "basic_auth"
	caddyfileBasicAuthAlias     = "basicauth"

	// basicAuthRedacted replaces an account password in preview output. It is not a valid hash, so it cannot be used as one.
	basicAuthRedacted = "[redacted]"
)

// User-facing English warnings for a password prompt the importer does not map. They never contain the stored hash.
const (
	basicAuthWarnUnreadable      = "A password prompt in this site could not be read; none was imported."
	basicAuthWarnSeveralPrompts  = "Several password prompts found; none was imported. Set one up on the host after import."
	basicAuthWarnPathScoped      = "A password prompt on only some paths is not supported; it was not imported. The whole site is unprotected until you set one up."
	basicAuthWarnProvider        = "This sign-in method is not supported and was not imported."
	basicAuthWarnAlgorithmFormat = "Passwords hashed with %s are not supported; the password prompt was not imported."
	basicAuthWarnSeveralAccounts = "A password prompt with several accounts was not imported. Charon supports one username per host."
	basicAuthWarnNoAccount       = "A password prompt without an account was not imported."
	basicAuthWarnUsername        = "The password prompt's username is not supported (no spaces, colons or braces, at most 64 characters); it was not imported."
	basicAuthWarnPassword        = "The password prompt's password could not be read; it was not imported."
	basicAuthWarnOpaque          = "Part of this site could not be read, so any password prompt in that part was not imported. Check the host after import."
	basicAuthInfoRealm           = "The password prompt's custom realm name was replaced with the default."

	// hostWarnPromptNotImported is added to a host whose password prompt was found but not imported (D5). It states only
	// the prompt: the import outcome for the host depends on the existing host it replaces, which the parser does not know.
	hostWarnPromptNotImported = "A password prompt in this site could not be imported. Set a password on the host after import."
)

// importedBasicAuth is the gate that a site's single mappable password prompt maps to.
type importedBasicAuth struct {
	Username     string
	PasswordHash string
}

// findBasicAuth maps the site's password prompt. It returns the mapping when there is exactly one prompt and it is
// mappable, and the warnings for anything it could not map. It never returns both. A prompt behind a part of the site
// that was not read is never mapped from partial evidence, and the opaque warning says so.
func findBasicAuth(scan siteScan) (auth *importedBasicAuth, warnings []string) {
	if scan.unreadable {
		return nil, []string{basicAuthWarnUnreadable}
	}
	prompts := scan.basicAuthPrompts()
	switch {
	case len(prompts) == 0:
		if scan.opaque {
			return nil, []string{basicAuthWarnOpaque}
		}
		return nil, nil
	case len(prompts) > 1:
		warnings = []string{basicAuthWarnSeveralPrompts}
	default:
		auth, warnings = mapBasicAuthPrompt(prompts[0])
	}
	if scan.opaque {
		warnings = append(warnings, basicAuthWarnOpaque)
	}
	return auth, warnings
}

// mapBasicAuthPrompt checks one prompt against the mapping rules. The first failing rule is the only warning.
func mapBasicAuthPrompt(candidate siteHandler) (auth *importedBasicAuth, warnings []string) {
	if candidate.scoped {
		return nil, []string{basicAuthWarnPathScoped}
	}

	providers := candidate.handler.Providers
	provider, ok := providers[basicAuthProviderName].(map[string]any)
	if len(providers) != 1 || !ok {
		return nil, []string{basicAuthWarnProvider}
	}

	// An absent algorithm means bcrypt, Caddy's default.
	algorithm := basicAuthBcrypt
	if hashOptions, isMap := provider["hash"].(map[string]any); isMap {
		if name, isString := hashOptions["algorithm"].(string); isString && name != "" {
			algorithm = name
		}
	}
	if algorithm != basicAuthBcrypt {
		return nil, []string{fmt.Sprintf(basicAuthWarnAlgorithmFormat, algorithm)}
	}

	accounts, _ := provider["accounts"].([]any)
	if len(accounts) > 1 {
		return nil, []string{basicAuthWarnSeveralAccounts}
	}
	account, ok := firstAccountMap(accounts)
	if !ok {
		return nil, []string{basicAuthWarnNoAccount}
	}

	username, _ := account["username"].(string)
	if !models.ValidBasicAuthUsername(username) {
		return nil, []string{basicAuthWarnUsername}
	}

	password, _ := account["password"].(string)
	hash, ok := importedBasicAuthHash(password)
	if !ok {
		return nil, []string{basicAuthWarnPassword}
	}

	auth = &importedBasicAuth{Username: username, PasswordHash: hash}
	// The realm is not kept: Charon always uses its own realm. This is informational, so the prompt still imports.
	if realm, _ := provider["realm"].(string); realm != "" && realm != basicAuthRealm {
		warnings = append(warnings, basicAuthInfoRealm)
	}
	return auth, warnings
}

// firstAccountMap returns the single account of a provider when it is an object.
func firstAccountMap(accounts []any) (map[string]any, bool) {
	if len(accounts) != 1 {
		return nil, false
	}
	account, ok := accounts[0].(map[string]any)
	return account, ok
}

// importedBasicAuthHash returns a bcrypt hash that Charon can use, taken from an http_basic account password. A value
// starting with "$" is already a hash. Any other value is Caddy's legacy base64-encoded hash form. The value is never
// hashed again: an imported password is a hash, not a plaintext.
func importedBasicAuthHash(password string) (string, bool) {
	candidate := password
	if !strings.HasPrefix(password, "$") {
		decoded, err := base64.StdEncoding.DecodeString(password)
		if err != nil {
			return "", false
		}
		candidate = string(decoded)
	}
	if !models.ValidBasicAuthPasswordHash(candidate) {
		return "", false
	}
	return candidate, true
}

// ForPreview returns a copy of the result that is safe to show a client: the stored basic-auth hash is blanked on
// every host, and the account passwords inside RawJSON are redacted. The receiver is not modified, because Commit
// reads the hash and the original RawJSON from the stored session.
func (r ImportResult) ForPreview() ImportResult {
	preview := r
	if r.Hosts != nil {
		preview.Hosts = make([]ParsedHost, len(r.Hosts))
		for i, host := range r.Hosts {
			host.BasicAuthPasswordHash = ""
			if redacted, changed := redactRawJSONPasswords(host.RawJSON); changed {
				host.RawJSON = redacted
			}
			preview.Hosts[i] = host
		}
	}
	return preview
}

// RedactCaddyfile returns content with every basic_auth account password blanked, and every stored basic-auth hash of
// the result replaced by basicAuthRedacted in both its bcrypt and legacy base64 forms. It is for the raw Caddyfile echoed
// in preview responses. The textual pass also covers prompts that were never imported, whose hashes no host carries.
// The receiver and the stored session keep the original bytes.
func (r ImportResult) RedactCaddyfile(content string) string {
	content = redactCaddyfileBasicAuth(content)
	for _, host := range r.Hosts {
		if host.BasicAuthPasswordHash != "" {
			content = strings.ReplaceAll(content, host.BasicAuthPasswordHash, basicAuthRedacted)
			legacy := base64.StdEncoding.EncodeToString([]byte(host.BasicAuthPasswordHash))
			content = strings.ReplaceAll(content, legacy, basicAuthRedacted)
		}
	}
	return content
}

// redactCaddyfileBasicAuth blanks the password token of every account line inside a basic_auth block of Caddyfile text.
// Each account line is "username password", so the second token is blanked whatever its form (bcrypt, base64 or any
// other algorithm). It is a line scanner, not a Caddyfile parser: a block opens on a basic_auth directive whose body
// ends in "{" and closes on "}". Lines that do not hold exactly one account pair are left as written, and comments
// are skipped. A rebuilt line keeps its indentation and its tokens, but not the spacing between them.
func redactCaddyfileBasicAuth(content string) string {
	lines := strings.Split(content, "\n")
	inBlock := false
	for i, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		// bodyStart is where the account tokens begin: 0 inside a block opened on an earlier line.
		bodyStart := 0
		if !inBlock {
			open := caddyfileBlockOpen(fields)
			if open < 0 {
				continue
			}
			inBlock = true
			bodyStart = open + 1
		}
		closeAt := len(fields)
		for j := bodyStart; j < len(fields); j++ {
			if fields[j] == "}" {
				closeAt = j
				inBlock = false
				break
			}
		}
		body := fields[bodyStart:closeAt]
		if len(body) != 2 || strings.HasPrefix(body[0], "#") {
			continue
		}
		rebuilt := append(append([]string{}, fields[:bodyStart]...), body[0], basicAuthRedacted)
		rebuilt = append(rebuilt, fields[closeAt:]...)
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		lines[i] = indent + strings.Join(rebuilt, " ")
	}
	return strings.Join(lines, "\n")
}

// caddyfileBlockOpen returns the index of the "{" that opens a basic_auth block on this line, or -1 when the line does
// not open one. The directive, or its basicauth alias, must start the line or follow a "{" (a one-line site block).
// Any directive arguments, such as a hash algorithm or matcher, sit between the directive and the "{".
func caddyfileBlockOpen(fields []string) int {
	for j, field := range fields {
		if field != caddyfileBasicAuthDirective && field != caddyfileBasicAuthAlias {
			continue
		}
		if j > 0 && fields[j-1] != "{" {
			continue
		}
		for k := j + 1; k < len(fields); k++ {
			if fields[k] == "{" {
				return k
			}
		}
		return -1
	}
	return -1
}

// redactRawJSONPasswords returns raw with every basic-auth account password replaced by basicAuthRedacted. The bool
// reports whether raw was changed, so untouched RawJSON keeps its original bytes. RawJSON that cannot be read is
// replaced by an empty string, so a preview never falls back to the unredacted value.
func redactRawJSONPasswords(raw string) (string, bool) {
	if raw == "" {
		return raw, false
	}
	var tree any
	if err := json.Unmarshal([]byte(raw), &tree); err != nil {
		return "", true
	}
	if !redactBasicAuthPasswords(tree) {
		return raw, false
	}
	data, err := json.Marshal(tree)
	if err != nil {
		return "", true
	}
	return string(data), true
}

// redactBasicAuthPasswords walks a decoded JSON tree at any depth, so subroutes are covered, and replaces the account
// password of every http_basic authentication handler in place. It reports whether it changed anything.
func redactBasicAuthPasswords(node any) bool {
	changed := false
	switch value := node.(type) {
	case map[string]any:
		if value["handler"] == basicAuthHandler && redactHTTPBasicAccounts(value["providers"]) {
			changed = true
		}
		for _, child := range value {
			if redactBasicAuthPasswords(child) {
				changed = true
			}
		}
	case []any:
		for _, child := range value {
			if redactBasicAuthPasswords(child) {
				changed = true
			}
		}
	}
	return changed
}

// redactHTTPBasicAccounts replaces the password of each http_basic account in a providers object.
func redactHTTPBasicAccounts(providers any) bool {
	providerMap, ok := providers.(map[string]any)
	if !ok {
		return false
	}
	provider, ok := providerMap[basicAuthProviderName].(map[string]any)
	if !ok {
		return false
	}
	accounts, _ := provider["accounts"].([]any)
	changed := false
	for _, raw := range accounts {
		account, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if password, has := account["password"]; has && password != basicAuthRedacted {
			account["password"] = basicAuthRedacted
			changed = true
		}
	}
	return changed
}
