// Package domainname validates the entries of a host's domain_names list. It
// has no internal dependencies so the services layer and the Caddy config
// generator can share one definition of an acceptable domain.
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
		return fmt.Errorf("invalid domain name %q: use a bare hostname or IP address without a scheme, port or path", domain)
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
