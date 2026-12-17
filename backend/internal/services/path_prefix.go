package services

import (
	"errors"
	"strings"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/domainname"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// MaxPathPrefixLen is the longest accepted path_prefix, in bytes.
const MaxPathPrefixLen = 256

// The messages are fixed text: they never echo the rejected input.
var (
	ErrPathPrefixForm     = errors.New("path must start with / and contain only letters, digits and - . _ ~ ! $ & ' ( ) + , ; = : @ /")
	ErrPathPrefixSegments = errors.New(`path cannot contain empty, "." or ".." segments`)
	ErrPathPrefixTooLong  = errors.New("path must be 256 characters or fewer")
	ErrPathPrefixReserved = errors.New("path contains reserved text")
	ErrPathPrefixRecovery = errors.New("this path is reserved for Charon's emergency reset")
)

// pathPrefixAllowedPunctuation are the non-alphanumeric bytes a path prefix may contain. Percent-encoding is out of
// scope for v1, so "%" is not on the list.
const pathPrefixAllowedPunctuation = "-._~!$&'()+,;=:@/"

// NormalizePathPrefix trims a path prefix and returns its stored form. "" and "/" return "" (every path). The stored
// value keeps the user's letter case; comparisons use domainname.PathPrefixKey. Rules, applied in order:
//  1. surrounding whitespace is trimmed; an empty result is "";
//  2. more than MaxPathPrefixLen bytes is ErrPathPrefixTooLong;
//  3. the first byte must be "/", else ErrPathPrefixForm;
//  4. every byte must be a letter, a digit or an allowed punctuation mark, else ErrPathPrefixForm;
//  5. trailing "/" characters are stripped; an empty result is "";
//  6. an empty, "." or ".." segment is ErrPathPrefixSegments;
//  7. text that the security layer reserves is ErrPathPrefixReserved;
//  8. a value equal to, or under, a reset recovery path is ErrPathPrefixRecovery. Prefixes above one (such as
//     "/emergency") stay allowed, because the recovery route always sorts first.
func NormalizePathPrefix(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}
	if len(p) > MaxPathPrefixLen {
		return "", ErrPathPrefixTooLong
	}
	if p[0] != '/' {
		return "", ErrPathPrefixForm
	}
	for i := 0; i < len(p); i++ {
		if !isPathPrefixByte(p[i]) {
			return "", ErrPathPrefixForm
		}
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "", nil
	}
	for _, segment := range strings.Split(p[1:], "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", ErrPathPrefixSegments
		}
	}
	if selfhop.ContainsReservedText(p) {
		return "", ErrPathPrefixReserved
	}
	key := domainname.PathPrefixKey(p)
	for _, recovery := range caddy.ResetRecoveryPaths() {
		recoveryKey := domainname.PathPrefixKey(recovery)
		if key == recoveryKey || strings.HasPrefix(key, recoveryKey+"/") {
			return "", ErrPathPrefixRecovery
		}
	}
	return p, nil
}

// isPathPrefixByte reports whether b may appear in a path prefix.
func isPathPrefixByte(b byte) bool {
	switch {
	case 'a' <= b && b <= 'z', 'A' <= b && b <= 'Z', '0' <= b && b <= '9':
		return true
	default:
		return strings.IndexByte(pathPrefixAllowedPunctuation, b) >= 0
	}
}
