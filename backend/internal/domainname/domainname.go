// Package domainname holds the rules for a host's route identity, shared by the services layer (uniqueness, input
// validation) and the Caddy config generator (route keys, TLS subjects). The services and caddy packages must agree on
// these rules without importing each other, so the rules live here. The package has no internal dependencies.
//
// It covers three things: Validate refuses a domain_names entry that is not a bare hostname or IP; NormalizeDomain
// gives the one comparison form of a domain; PathPrefixKey gives the comparison form of a path_prefix.
package domainname

import (
	"errors"
	"fmt"
	"net"
	"strings"
)

// maxNameLength is the longest DNS name in presentation form (RFC 1035).
const maxNameLength = 253

// maxLabelLength is the longest single DNS label (RFC 1035).
const maxLabelLength = 63

// wildcardPrefix is the only wildcard form a domain entry may take.
const wildcardPrefix = "*."

// Validate checks that one domain_names entry is a bare hostname or IP address.
// A scheme, port, path, query, fragment, userinfo or whitespace is refused,
// because Caddy would take the whole string as a literal TLS subject and ACME
// would reject it. A single leading "*." wildcard label is allowed.
//
// Internationalized names must already be in punycode (xn--...) form. Unicode
// labels are refused. Underscores are allowed inside labels, as they are for
// forward hosts, so docker service names keep working.
func Validate(domain string) error {
	if domain == "" {
		return errors.New("domain name is required")
	}
	if net.ParseIP(domain) != nil {
		return nil
	}

	name := strings.TrimPrefix(domain, wildcardPrefix)
	if len(domain) > maxNameLength || !validLabels(name) {
		hint := ""
		if strings.Contains(domain, "/") {
			hint = " " + pathFieldHint
		}
		return fmt.Errorf("invalid domain name %q: use a bare hostname or IP address without a scheme, port or path%s", domain, hint)
	}
	return nil
}

// validLabels reports whether every dot-separated label of name is a valid DNS
// label. An empty name has no labels and is invalid.
func validLabels(name string) bool {
	if name == "" {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !validLabel(label) {
			return false
		}
	}
	return true
}

// validLabel reports whether label is 1 to 63 ASCII letters, digits, hyphens or
// underscores, without a leading or trailing hyphen.
func validLabel(label string) bool {
	if label == "" || len(label) > maxLabelLength {
		return false
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for _, r := range label {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// NormalizeDomain trims whitespace, lowercases and strips a single trailing dot so that "example.com." and
// "example.com" compare as the same host. An empty result means the entry carries no domain and should be dropped.
func NormalizeDomain(d string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
}

// PathPrefixKey returns the comparison form of a stored path prefix. Caddy's path matcher is case-insensitive, so two
// prefixes that differ only in case route the same requests and must count as the same route.
func PathPrefixKey(prefix string) string {
	return strings.ToLower(prefix)
}

// pathFieldHint is appended to the Validate error for an entry that carries a path, so the user learns where the path
// belongs.
const pathFieldHint = "To send only part of a site to this host, put the domain here and the path (such as /deploy) in the Path field."

// pathWarnHint is the short form of pathFieldHint for log lines.
const pathWarnHint = "Move the path into the host's Path field."

// PathWarnHint returns the log-line hint for a stored domain entry: a leading space and the Path field pointer when
// the entry contains "/", and "" otherwise.
func PathWarnHint(domain string) string {
	if strings.Contains(domain, "/") {
		return " " + pathWarnHint
	}
	return ""
}
