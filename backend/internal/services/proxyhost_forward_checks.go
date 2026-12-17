package services

import (
	"errors"
	"net"
	"strings"
	"unicode"

	"github.com/styxworks/charon/backend/internal/domainname"
	"github.com/styxworks/charon/backend/internal/models"
)

// MaxLocationsPerHost is the most locations one proxy host may have. A save that grows the set above it is refused;
// a stored set above it keeps saving while it does not grow.
const MaxLocationsPerHost = 100

// ErrLocationForwardPortRange reports a location forward port outside 1..65535.
var ErrLocationForwardPortRange = errors.New("invalid location forward_port: must be between 1 and 65535")

// errForwardHostBare is returned for a new or changed forward host that carries a port or a scheme, or that names
// no host or address.
var errForwardHostBare = errors.New("forward host must be a host name or IP address without a scheme or port; use the scheme and port fields")

// ErrTooManyLocations is returned when a save grows a host above MaxLocationsPerHost locations.
var ErrTooManyLocations = errors.New("a proxy host can have at most 100 locations")

// errLocationPathDuplicate is returned when two locations of one host share a normalized path and one of them is new
// or changed.
var errLocationPathDuplicate = errors.New("two locations of this host use the same path")

// Location path texts. They never echo the input.
var (
	errLocationPathForm     = errors.New("location path must start with / and name a sub-path, such as /api, using only letters, digits and - . _ ~ ! $ & ' ( ) + , ; = : @ /")
	errLocationPathSegments = errors.New(`location path cannot contain empty, "." or ".." segments`)
	errLocationPathTooLong  = errors.New("location path must be 256 characters or fewer")
	errLocationPathReserved = errors.New("location path contains reserved text")
	errLocationPathRecovery = errors.New("this location path is reserved for Charon's emergency reset")
)

// hostBaseline holds the stored values a write may keep without the stricter save rules: the host's forward host and
// port, and its locations by uuid. A nil baseline means every value is new (a create).
type hostBaseline struct {
	forwardHost   string
	forwardPort   int
	locations     map[string]models.Location
	locationCount int               // rows stored for the host; the cap counts growth from this
	storedRow     *models.ProxyHost // the row read in the write lock; set only by baselineOf
}

// hostWrite describes one host write for checkHostWrite.
type hostWrite struct {
	excludeID uint // stored row being updated; 0 for a create or a copy
	admin     bool
	verdicts  forwardVerdicts
	baseline  *hostBaseline // nil: every value is new
}

// baselineOf returns the baseline of an update or an import overwrite: the stored row and its locations as they were
// read in the write lock.
func baselineOf(before ProxyHostSnapshot) *hostBaseline {
	base := &hostBaseline{
		forwardHost:   before.Host.ForwardHost,
		forwardPort:   before.Host.ForwardPort,
		locationCount: len(before.Locations),
		locations:     make(map[string]models.Location, len(before.Locations)),
		storedRow:     &before.Host,
	}
	for _, loc := range before.Locations {
		base.locations[loc.UUID] = loc
	}
	return base
}

// duplicateBaseline returns the baseline of a copy. cloneLocationsForDuplicate keeps the order of the source locations,
// so copy i is keyed by its new uuid to source row i. A copy has no stored row of its own.
func duplicateBaseline(src *models.ProxyHost, copies []models.Location) *hostBaseline {
	base := &hostBaseline{
		forwardHost:   src.ForwardHost,
		forwardPort:   src.ForwardPort,
		locationCount: len(src.Locations),
		locations:     make(map[string]models.Location, len(copies)),
	}
	for i := range copies {
		if i < len(src.Locations) {
			base.locations[copies[i].UUID] = src.Locations[i]
		}
	}
	return base
}

// locationUnchanged reports whether loc equals the baseline row with the same uuid in path, forward scheme, forward host
// and forward port, each compared after normalisation. A nil baseline has no unchanged row.
func locationUnchanged(base *hostBaseline, loc models.Location) bool {
	if base == nil || loc.UUID == "" {
		return false
	}
	old, ok := base.locations[loc.UUID]
	return ok && sameLocationForward(old, loc)
}

// sameLocationForward reports whether two rows hold the same path, forward scheme, forward host and forward port, each
// compared after normalisation: a path with surrounding spaces or a trailing slash is the path without them, an empty
// scheme is http, and a host has no surrounding spaces.
func sameLocationForward(a, b models.Location) bool {
	return normalizedLocationPath(a.Path) == normalizedLocationPath(b.Path) &&
		normalizedLocationScheme(a.ForwardScheme) == normalizedLocationScheme(b.ForwardScheme) &&
		strings.TrimSpace(a.ForwardHost) == strings.TrimSpace(b.ForwardHost) &&
		a.ForwardPort == b.ForwardPort
}

// normalizedLocationPath trims surrounding spaces and trailing slashes from a location path. A path of only slashes
// is "/".
func normalizedLocationPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	stripped := strings.TrimRight(trimmed, "/")
	if stripped == "" && trimmed != "" {
		return "/"
	}
	return stripped
}

// normalizedLocationScheme returns the normalized forward scheme; a value that is not a scheme is compared as written.
func normalizedLocationScheme(raw string) string {
	scheme, err := normalizeForwardScheme(raw)
	if err != nil {
		return raw
	}
	return scheme
}

// normalizeNewLocationPaths applies the path rules to every location that is new or changed, and writes the normalized
// path back into the row. Paths are unique within the host: the normalized key of every unchanged row is taken first,
// then each new or changed row must find its key free. Two unchanged rows that share a key keep saving.
func normalizeNewLocationPaths(host *models.ProxyHost, base *hostBaseline) error {
	taken := make(map[string]bool, len(host.Locations))
	for i := range host.Locations {
		if locationUnchanged(base, host.Locations[i]) {
			taken[domainname.PathPrefixKey(normalizedLocationPath(host.Locations[i].Path))] = true
		}
	}
	for i := range host.Locations {
		loc := &host.Locations[i]
		if locationUnchanged(base, *loc) {
			continue
		}
		path, err := NormalizePathPrefix(loc.Path)
		if err != nil {
			return locationPathError(err)
		}
		if path == "" {
			return errLocationPathForm
		}
		loc.Path = path
		key := domainname.PathPrefixKey(path)
		if taken[key] {
			return errLocationPathDuplicate
		}
		taken[key] = true
	}
	return nil
}

// locationPathError maps a NormalizePathPrefix error to the location text of its rule.
func locationPathError(err error) error {
	switch {
	case errors.Is(err, ErrPathPrefixSegments):
		return errLocationPathSegments
	case errors.Is(err, ErrPathPrefixTooLong):
		return errLocationPathTooLong
	case errors.Is(err, ErrPathPrefixReserved):
		return errLocationPathReserved
	case errors.Is(err, ErrPathPrefixRecovery):
		return errLocationPathRecovery
	default:
		return errLocationPathForm
	}
}

// checkNewOrChangedForwardValues applies the port, forward host and location count rules. A value that equals the
// baseline is not checked again; a nil baseline checks every value. It runs after the forward target checks, so a
// refused target always answers with the shared target text.
func checkNewOrChangedForwardValues(host *models.ProxyHost, base *hostBaseline) error {
	baseCount := 0
	if base != nil {
		baseCount = base.locationCount
	}
	if len(host.Locations) > MaxLocationsPerHost && len(host.Locations) > baseCount {
		return ErrTooManyLocations
	}
	if base == nil || host.ForwardPort != base.forwardPort {
		if err := checkForwardPortRange(host.ForwardPort, ErrForwardPortRange); err != nil {
			return err
		}
	}
	if base == nil || strings.TrimSpace(host.ForwardHost) != strings.TrimSpace(base.forwardHost) {
		if err := checkForwardHostBare(host.ForwardHost); err != nil {
			return err
		}
	}
	for i := range host.Locations {
		loc := host.Locations[i]
		if locationUnchanged(base, loc) {
			continue
		}
		if err := checkForwardPortRange(loc.ForwardPort, ErrLocationForwardPortRange); err != nil {
			return err
		}
		if err := checkForwardHostBare(loc.ForwardHost); err != nil {
			return err
		}
	}
	return nil
}

// checkForwardPortRange returns refusal for a port outside 1..65535.
func checkForwardPortRange(port int, refusal error) error {
	if port < 1 || port > 65535 {
		return refusal
	}
	return nil
}

// checkForwardHostBare refuses a forward host that is not a bare host name or IP address.
func checkForwardHostBare(raw string) error {
	if !forwardHostIsBare(strings.TrimSpace(raw)) {
		return errForwardHostBare
	}
	return nil
}

// forwardHostIsBare reports whether s is an IP address (a bracketed IPv6 literal included) or a host name. Any port
// or scheme makes it not bare.
func forwardHostIsBare(s string) bool {
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		ip := net.ParseIP(s[1 : len(s)-1])
		return ip != nil && ip.To4() == nil
	}
	return net.ParseIP(s) != nil || isForwardHostName(s)
}

// isForwardHostName reports whether s is a host name: letters, digits, '-', '.' and '_' only, with at least one letter
// or digit. The underscore is allowed for container service names.
func isForwardHostName(s string) bool {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '.' && r != '-' && r != '_' {
			return false
		}
	}
	return hasLetterOrDigit(s)
}

// forwardNameMissing reports whether a forward host names no host or address
// once normalized.
func forwardNameMissing(raw string) bool {
	return forwardTargetName(raw) == ""
}

// checkLocationForwardName applies the naming rule to a location's forward host.
func checkLocationForwardName(raw string) error {
	name := forwardTargetName(raw)
	if name == "" {
		return errLocationForwardHostRequired
	}
	if !hasLetterOrDigit(name) {
		return errForwardHostForm
	}
	return nil
}

// hasLetterOrDigit reports whether s contains a letter or a digit.
func hasLetterOrDigit(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	})
}
