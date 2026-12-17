package services

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/forwardauth"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
	"github.com/styxworks/charon/backend/internal/utils"
)

// ForwardAuthCookieDomainKey is the settings row that holds the domain the sign-in gateway cookie is scoped to.
// Empty means the gateway is not configured.
const ForwardAuthCookieDomainKey = "security.forward_auth.cookie_domain"

// Readiness problem codes (ForwardAuthProblem.Code). The UI and the E2E suite match on these strings.
const (
	ForwardAuthCodeCookieDomainMissing          = "cookie_domain_missing"
	ForwardAuthCodeCookieDomainInvalid          = "cookie_domain_invalid"
	ForwardAuthCodePublicURLMissing             = "public_url_missing"
	ForwardAuthCodePublicURLOutsideCookieDomain = "public_url_outside_cookie_domain"
	ForwardAuthCodeSplitDeployment              = "split_deployment_unsupported"
)

// Per-host refusal codes (ForwardAuthRefusedError.Code), returned as error_code on a proxy host write.
const (
	ForwardAuthRefusedNotReady      = "forward_auth_not_ready"
	ForwardAuthRefusedIPDomain      = "forward_auth_ip_domain"
	ForwardAuthRefusedDomainOutside = "forward_auth_domain_outside_cookie_domain"
	ForwardAuthRefusedSelfUpstream  = "forward_auth_self_upstream"
)

// ErrInvalidCookieDomain reports a cookie domain that is not a registrable domain or a subdomain of one. Errors
// wrap it with the reason.
var ErrInvalidCookieDomain = errors.New("invalid cookie domain")

// ErrForwardAuthHostsEnabled reports an attempt to clear the cookie domain while a proxy host still has the gateway on.
var ErrForwardAuthHostsEnabled = errors.New("forward auth is enabled on proxy hosts")

// ErrForwardAuthDomainMismatch reports a cookie domain that does not cover the domains of enabled gateway hosts.
// Errors are *ForwardAuthDomainMismatchError and list the hosts.
var ErrForwardAuthDomainMismatch = errors.New("proxy host domains are outside the cookie domain")

// forwardAuthSettingCategory is the Category of the gateway settings rows.
const forwardAuthSettingCategory = "security"

// ForwardAuthStatus is the gateway state the Security page and the proxy host form read.
type ForwardAuthStatus struct {
	CookieDomain   string               `json:"cookie_domain"`
	PublicURL      string               `json:"public_url"`
	Ready          bool                 `json:"ready"`
	Problems       []ForwardAuthProblem `json:"problems"`
	ProtectedHosts int                  `json:"protected_hosts"`
}

// ForwardAuthProblem is one unmet prerequisite of the gateway.
type ForwardAuthProblem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ForwardAuthHostRef names a proxy host in a refusal.
type ForwardAuthHostRef struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

// ForwardAuthDomainMismatchError is ErrForwardAuthDomainMismatch with the enabled hosts that fall outside the domain.
type ForwardAuthDomainMismatchError struct {
	Hosts []ForwardAuthHostRef
}

// Error returns the sentinel message.
func (e *ForwardAuthDomainMismatchError) Error() string { return ErrForwardAuthDomainMismatch.Error() }

// Is matches the ErrForwardAuthDomainMismatch sentinel.
func (e *ForwardAuthDomainMismatchError) Is(target error) bool {
	return target == ErrForwardAuthDomainMismatch
}

// ForwardAuthRefusedError refuses a proxy host write that would enable the gateway on an ineligible host. Message is
// the English text for the caller; Code is the stable identifier.
type ForwardAuthRefusedError struct {
	Code    string
	Message string
}

// Error returns the message.
func (e *ForwardAuthRefusedError) Error() string { return e.Message }

// cookieDomainLabel matches one ASCII DNS label: letters, digits and inner hyphens, 1 to 63 characters.
var cookieDomainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// maxDomainNameLength is the longest DNS name in presentation form (RFC 1035).
const maxDomainNameLength = 253

// ForwardAuthService owns the sign-in gateway settings: the cookie domain, the readiness report, and the per-host
// eligibility that proxy host writes enforce.
type ForwardAuthService struct {
	db *gorm.DB
	// singleContainer is true when Caddy and the API share one container, so the self-hop can verify requests.
	singleContainer bool
	// httpPort is the port the API listens on. A forward target on this port at a local address is Charon itself.
	httpPort string
}

// NewForwardAuthService creates the service. Until SetDeployment is called the deployment counts as split, so the
// gateway stays refused (fail closed).
func NewForwardAuthService(db *gorm.DB) *ForwardAuthService {
	return &ForwardAuthService{db: db}
}

// SetDeployment records whether Caddy and the API share a container and the API's listen port. Call it once at
// start-up, before any request is served.
func (s *ForwardAuthService) SetDeployment(singleContainer bool, httpPort string) {
	s.singleContainer = singleContainer
	s.httpPort = httpPort
}

// Status reports the gateway settings and whether every prerequisite is met.
func (s *ForwardAuthService) Status() (ForwardAuthStatus, error) {
	return s.statusIn(s.db)
}

// statusIn is Status on the given handle. Write paths pass their transaction.
func (s *ForwardAuthService) statusIn(db *gorm.DB) (ForwardAuthStatus, error) {
	domain, err := readSettingValue(db, ForwardAuthCookieDomainKey)
	if err != nil {
		return ForwardAuthStatus{}, err
	}
	publicURL, _ := utils.GetConfiguredPublicURL(db)

	problems := []ForwardAuthProblem{}
	domainValid := false
	switch domain {
	case "":
		problems = append(problems, ForwardAuthProblem{Code: ForwardAuthCodeCookieDomainMissing,
			Message: "Set the cookie domain in the Sign-in gateway card on the Security page."})
	default:
		if _, normErr := normalizeCookieDomain(domain); normErr != nil {
			problems = append(problems, ForwardAuthProblem{Code: ForwardAuthCodeCookieDomainInvalid,
				Message: "The saved cookie domain is not valid. Set it again on the Security page."})
		} else {
			domainValid = true
		}
	}
	switch {
	case publicURL == "":
		problems = append(problems, ForwardAuthProblem{Code: ForwardAuthCodePublicURLMissing,
			Message: "Set the public URL in System Settings."})
	case domainValid && !forwardauth.HostWithinCookieDomain(originHost(publicURL), domain):
		problems = append(problems, ForwardAuthProblem{Code: ForwardAuthCodePublicURLOutsideCookieDomain,
			Message: "The public URL must be on the cookie domain."})
	}
	if !s.singleContainer {
		problems = append(problems, ForwardAuthProblem{Code: ForwardAuthCodeSplitDeployment,
			Message: "The sign-in gateway needs Charon and Caddy in the same container."})
	}

	var protected int64
	if err := db.Model(&models.ProxyHost{}).Where("forward_auth_enabled = ?", true).Count(&protected).Error; err != nil {
		return ForwardAuthStatus{}, hostStorageError(fmt.Errorf("count gateway hosts: %w", err))
	}
	return ForwardAuthStatus{
		CookieDomain:   domain,
		PublicURL:      publicURL,
		Ready:          len(problems) == 0,
		Problems:       problems,
		ProtectedHosts: int(protected),
	}, nil
}

// SetCookieDomain saves the cookie domain. An empty value clears it, which is refused while any host has the gateway
// on. A domain must cover every enabled host and the public URL host. The check and the write run in one write-locked
// transaction.
func (s *ForwardAuthService) SetCookieDomain(raw string) (ForwardAuthStatus, error) {
	domain, err := normalizeCookieDomain(raw)
	if err != nil {
		return ForwardAuthStatus{}, err
	}
	var status ForwardAuthStatus
	err = WithWriteLock(s.db, &models.Setting{}, func(tx *gorm.DB) error {
		if domain == "" {
			enabled, countErr := countGatewayHosts(tx)
			if countErr != nil {
				return countErr
			}
			if enabled > 0 {
				return ErrForwardAuthHostsEnabled
			}
		} else if validateErr := validateDomainAgainstState(tx, domain); validateErr != nil {
			return validateErr
		}
		if writeErr := writeSettingRow(tx, ForwardAuthCookieDomainKey, domain, forwardAuthSettingCategory); writeErr != nil {
			return writeErr
		}
		var statusErr error
		status, statusErr = s.statusIn(tx)
		return statusErr
	})
	if err != nil {
		return ForwardAuthStatus{}, err
	}
	return status, nil
}

// validateDomainAgainstState checks a non-empty cookie domain against the enabled hosts and the public URL. It runs
// inside the write transaction.
func validateDomainAgainstState(tx *gorm.DB, domain string) error {
	var hosts []models.ProxyHost
	if err := tx.Select("uuid", "name", "domain_names").Where("forward_auth_enabled = ?", true).Find(&hosts).Error; err != nil {
		return hostStorageError(fmt.Errorf("load gateway hosts: %w", err))
	}
	var outside []ForwardAuthHostRef
	for _, h := range hosts {
		if !allNamesWithin(h.DomainNames, domain) {
			outside = append(outside, ForwardAuthHostRef{UUID: h.UUID, Name: h.Name})
		}
	}
	if len(outside) > 0 {
		return &ForwardAuthDomainMismatchError{Hosts: outside}
	}
	publicURL, _ := utils.GetConfiguredPublicURL(tx)
	if publicURL != "" && !forwardauth.HostWithinCookieDomain(originHost(publicURL), domain) {
		return fmt.Errorf("%w: the public URL host must be on the cookie domain", ErrInvalidCookieDomain)
	}
	return nil
}

// CheckHostWrite enforces the gateway prerequisites on a proxy host write. A host with the gateway off passes. A host
// that turns the gateway on needs every prerequisite (readiness). A host that already has it on is checked for its
// own domains and upstreams only, so an unrelated edit is not blocked by a later change in the settings. excludeID is
// the stored row being updated, or 0 for a new host. tx must be the write transaction.
func (s *ForwardAuthService) CheckHostWrite(tx *gorm.DB, host *models.ProxyHost, excludeID uint) error {
	return s.checkHostWriteStored(tx, host, excludeID, nil)
}

// checkHostWriteStored is CheckHostWrite with the stored row the caller has already read in tx. A nil stored row is
// read from tx.
func (s *ForwardAuthService) checkHostWriteStored(tx *gorm.DB, host *models.ProxyHost, excludeID uint, stored *models.ProxyHost) error {
	if !host.ForwardAuthEnabled {
		return nil
	}
	storedEnabled, err := storedGatewayEnabled(tx, excludeID, stored)
	if err != nil {
		return err
	}
	status, err := s.statusIn(tx)
	if err != nil {
		return err
	}
	if !status.Ready && !storedEnabled {
		return &ForwardAuthRefusedError{Code: ForwardAuthRefusedNotReady, Message: status.Problems[0].Message}
	}
	// A stored host whose settings have since stopped meeting the prerequisites keeps its other edits: its route answers
	// 503 instead (R1.7). Its domains are then not matched against an unusable cookie domain.
	domainUsable := cookieDomainUsable(status)
	for _, name := range splitDomainNames(host.DomainNames) {
		bare := strings.TrimSuffix(strings.TrimPrefix(name, "*."), ".")
		if net.ParseIP(strings.Trim(bare, "[]")) != nil {
			return &ForwardAuthRefusedError{Code: ForwardAuthRefusedIPDomain,
				Message: "The sign-in gateway cannot protect an IP address. Use a domain name."}
		}
		if domainUsable && !forwardauth.HostWithinCookieDomain(bare, status.CookieDomain) {
			return &ForwardAuthRefusedError{Code: ForwardAuthRefusedDomainOutside,
				Message: "This domain is outside the cookie domain set on the Security page."}
		}
	}
	if s.targetsSelf(host) {
		return selfUpstreamRefusal()
	}
	return nil
}

// targetsSelf reports whether the host's main upstream or any custom location's upstream is Charon itself. Every
// gate that refuses Charon as an upstream shares this check.
func (s *ForwardAuthService) targetsSelf(host *models.ProxyHost) bool {
	if s.isSelfUpstream(host.ForwardHost, host.ForwardPort) {
		return true
	}
	for _, loc := range host.Locations {
		if s.isSelfUpstream(loc.ForwardHost, loc.ForwardPort) {
			return true
		}
	}
	return false
}

func selfUpstreamRefusal() error {
	return &ForwardAuthRefusedError{Code: ForwardAuthRefusedSelfUpstream,
		Message: "The sign-in gateway cannot protect Charon itself. Choose another upstream."}
}

// isSelfUpstream reports whether a forward target names this process's own API: a local address on the API's port.
func (s *ForwardAuthService) isSelfUpstream(forwardHost string, port int) bool {
	if s.httpPort == "" || strconv.Itoa(port) != s.httpPort {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(forwardHost), "[]"), "."))
	return selfhop.NewLocalAddrs().IsLocalHost(host)
}

// ValidateReturnURL accepts a post-sign-in return URL only when its host is an enabled forward-auth proxy host and
// its scheme is https (or http for a host without a certificate and without forced SSL). The returned URL is rebuilt
// from the parsed parts, with a lower-case punycode host and no fragment or userinfo. ok is false for every other
// input, including lookup failures.
func (s *ForwardAuthService) ValidateReturnURL(raw string) (string, bool) {
	// A backslash is read differently by browsers and URL parsers, so the URL is refused outright.
	if strings.Contains(raw, `\`) {
		return "", false
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Host == "" {
		return "", false
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", false
	}
	host, err := idna.Lookup.ToASCII(strings.TrimSuffix(strings.ToLower(u.Hostname()), "."))
	if err != nil || host == "" {
		return "", false
	}
	matches, err := s.gatewayHostsFor(host)
	if err != nil || len(matches) == 0 {
		return "", false
	}
	if u.Scheme == "http" && !allPlainHTTPAllowed(matches) {
		return "", false
	}
	out := url.URL{Scheme: u.Scheme, Host: host, Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery}
	if port := u.Port(); port != "" {
		out.Host = host + ":" + port
	}
	return out.String(), true
}

// gatewayHostsFor returns the enabled proxy hosts with the gateway on whose domains cover host.
func (s *ForwardAuthService) gatewayHostsFor(host string) ([]models.ProxyHost, error) {
	var hosts []models.ProxyHost
	err := s.db.Select("id", "domain_names", "forward_auth_enabled", "enabled", "certificate_id", "ssl_forced").
		Where("forward_auth_enabled = ? AND enabled = ?", true, true).
		Find(&hosts).Error
	if err != nil {
		return nil, hostStorageError(fmt.Errorf("load gateway hosts: %w", err))
	}
	return MatchProxyHosts(hosts, host)
}

// allPlainHTTPAllowed reports whether every matched host may be reached over http: no certificate and no forced SSL.
func allPlainHTTPAllowed(hosts []models.ProxyHost) bool {
	for _, h := range hosts {
		if h.CertificateID != nil || h.SSLForced {
			return false
		}
	}
	return true
}

// normalizeCookieDomain returns the canonical form of a cookie domain: lower case, punycode, no trailing dot. An empty
// input returns "" with no error (the clear request). Anything that is not a registrable domain or a subdomain of one
// is refused: IP literals, single labels, and public suffixes such as co.uk or github.io.
func normalizeCookieDomain(raw string) (string, error) {
	domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if domain == "" {
		return "", nil
	}
	ascii, err := idna.Lookup.ToASCII(domain)
	if err != nil {
		return "", fmt.Errorf("%w: not a valid domain name", ErrInvalidCookieDomain)
	}
	if len(ascii) > maxDomainNameLength {
		return "", fmt.Errorf("%w: the name is too long", ErrInvalidCookieDomain)
	}
	if net.ParseIP(ascii) != nil {
		return "", fmt.Errorf("%w: an IP address cannot be a cookie domain", ErrInvalidCookieDomain)
	}
	for _, label := range strings.Split(ascii, ".") {
		if !cookieDomainLabel.MatchString(label) {
			return "", fmt.Errorf("%w: not a valid domain name", ErrInvalidCookieDomain)
		}
	}
	if suffix, _ := publicsuffix.PublicSuffix(ascii); suffix == ascii {
		return "", fmt.Errorf("%w: a public suffix or top-level domain cannot be a cookie domain", ErrInvalidCookieDomain)
	}
	return ascii, nil
}

// allNamesWithin reports whether every name in a comma-separated domain list is within domain.
func allNamesWithin(domainNames, domain string) bool {
	for _, name := range splitDomainNames(domainNames) {
		if !forwardauth.HostWithinCookieDomain(name, domain) {
			return false
		}
	}
	return true
}

// splitDomainNames splits a stored comma-separated domain list, dropping empty entries.
func splitDomainNames(domainNames string) []string {
	var names []string
	for _, part := range strings.Split(domainNames, ",") {
		if name := strings.TrimSpace(part); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// originHost returns the host part of a canonical origin, or "" when it does not parse.
func originHost(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// cookieDomainUsable reports whether the stored cookie domain is set and valid.
func cookieDomainUsable(status ForwardAuthStatus) bool {
	if status.CookieDomain == "" {
		return false
	}
	for _, p := range status.Problems {
		if p.Code == ForwardAuthCodeCookieDomainInvalid {
			return false
		}
	}
	return true
}

// storedGatewayEnabled reports whether the stored row excludeID has the gateway on. excludeID 0 is a new host. A
// non-nil stored row is the row excludeID as the caller read it, and no query runs.
func storedGatewayEnabled(tx *gorm.DB, excludeID uint, stored *models.ProxyHost) (bool, error) {
	if excludeID == 0 {
		return false, nil
	}
	if stored != nil {
		return stored.ForwardAuthEnabled, nil
	}
	var rows []models.ProxyHost
	if err := tx.Select("id", "forward_auth_enabled").Where("id = ?", excludeID).Limit(1).Find(&rows).Error; err != nil {
		return false, hostStorageError(fmt.Errorf("read stored proxy host: %w", err))
	}
	return len(rows) == 1 && rows[0].ForwardAuthEnabled, nil
}

// countGatewayHosts counts the proxy hosts with the gateway on.
func countGatewayHosts(tx *gorm.DB) (int64, error) {
	var n int64
	if err := tx.Model(&models.ProxyHost{}).Where("forward_auth_enabled = ?", true).Count(&n).Error; err != nil {
		return 0, hostStorageError(fmt.Errorf("count gateway hosts: %w", err))
	}
	return n, nil
}

// readSettingValue returns the value of a settings row, or "" when the row is absent.
func readSettingValue(db *gorm.DB, key string) (string, error) {
	var rows []models.Setting
	if err := db.Where("key = ?", key).Limit(1).Find(&rows).Error; err != nil {
		return "", fmt.Errorf("read setting %s: %w", key, err)
	}
	if len(rows) == 0 {
		return "", nil
	}
	return rows[0].Value, nil
}

// writeSettingRow inserts or replaces a settings row by key.
func writeSettingRow(tx *gorm.DB, key, value, category string) error {
	row := models.Setting{Key: key, Value: value, Type: "string", Category: category}
	err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("write setting %s: %w", key, err)
	}
	return nil
}

// CookieDomain returns the stored sign-in gateway cookie domain, or an empty string when none is set. Verify reads it
// to refuse tokens issued under an earlier domain. It reads one setting row, unlike Status.
func (s *ForwardAuthService) CookieDomain() (string, error) {
	return readSettingValue(s.db, ForwardAuthCookieDomainKey)
}
