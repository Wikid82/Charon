package caddy

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Wikid82/charon/backend/internal/models"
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
	basicAuthInfoRealm           = "The password prompt's custom realm name was replaced with the default."
)

// importedBasicAuth is the gate that a site's single mappable password prompt maps to.
type importedBasicAuth struct {
	Username     string
	PasswordHash string
}

// basicAuthCandidate is one authentication handler found in a site. scoped is true when a route match limits the
// handler to some requests, which Charon's whole-host gate cannot represent.
type basicAuthCandidate struct {
	handler *CaddyHandler
	scoped  bool
}

// subrouteRoute is the part of a subroute route the walker reads. Subroute routes arrive as generic values, so the
// match list is kept raw: only its presence matters.
type subrouteRoute struct {
	Match  []json.RawMessage `json:"match"`
	Handle []*CaddyHandler   `json:"handle"`
}

// basicAuthScan collects the authentication handlers of a site across every subroute, nested ones included.
type basicAuthScan struct {
	candidates []basicAuthCandidate
	unreadable bool
}

func (s *basicAuthScan) walk(handles []*CaddyHandler, scoped bool) {
	for _, handler := range handles {
		if handler == nil {
			continue
		}
		switch handler.Handler {
		case basicAuthHandler:
			s.candidates = append(s.candidates, basicAuthCandidate{handler: handler, scoped: scoped})
		case "subroute":
			s.walkSubroute(handler.Routes, scoped)
		}
	}
}

func (s *basicAuthScan) walkSubroute(routes any, scoped bool) {
	list, ok := routes.([]any)
	if !ok {
		return
	}
	for _, raw := range list {
		var route subrouteRoute
		data, err := json.Marshal(raw)
		if err != nil || json.Unmarshal(data, &route) != nil {
			// An unreadable route might hold a prompt, so the site must not be mapped on partial evidence.
			s.unreadable = true
			continue
		}
		s.walk(route.Handle, scoped || len(route.Match) > 0)
	}
}

// findBasicAuth walks the whole handle tree of a site route and looks at every "authentication" handler. It returns
// the mapping when there is exactly one mappable handler, and the warnings for anything it could not map. It never
// returns both.
//
// It deliberately does not reuse extractHandlers, which reads only a subroute's first route (#2261).
func findBasicAuth(handle []*CaddyHandler) (auth *importedBasicAuth, warnings []string) {
	var scan basicAuthScan
	scan.walk(handle, false)

	switch {
	case scan.unreadable:
		return nil, []string{basicAuthWarnUnreadable}
	case len(scan.candidates) == 0:
		return nil, nil
	case len(scan.candidates) > 1:
		return nil, []string{basicAuthWarnSeveralPrompts}
	}
	return mapBasicAuthPrompt(scan.candidates[0])
}

// mapBasicAuthPrompt checks one prompt against the mapping rules. The first failing rule is the only warning.
func mapBasicAuthPrompt(candidate basicAuthCandidate) (auth *importedBasicAuth, warnings []string) {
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
