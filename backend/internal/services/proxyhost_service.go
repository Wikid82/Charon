package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Wikid82/charon/backend/internal/caddy"
	"github.com/Wikid82/charon/backend/internal/logger"
	"github.com/Wikid82/charon/backend/internal/security/selfhop"

	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/models"
)

// CertificateCacheInvalidator is the minimal interface ProxyHostService needs
// to keep the certificate list's "in_use" status fresh. Satisfied by
// *CertificateService; kept as an interface (rather than a direct dependency)
// to avoid a hard coupling between the two services.
type CertificateCacheInvalidator interface {
	InvalidateCache()
}

// ProxyHostService encapsulates business logic for proxy host management.
type ProxyHostService struct {
	db          *gorm.DB
	certService CertificateCacheInvalidator
	// forwardAuth enforces the sign-in gateway prerequisites on writes that enable it.
	forwardAuth *ForwardAuthService
}

// NewProxyHostService creates a new proxy host service.
func NewProxyHostService(db *gorm.DB) *ProxyHostService {
	return &ProxyHostService{db: db, forwardAuth: NewForwardAuthService(db)}
}

// SetForwardAuth wires the sign-in gateway service that checks forward-auth eligibility on writes. Until it is set the
// service uses a fail-closed default, so a gateway cannot be enabled without start-up configuration.
func (s *ProxyHostService) SetForwardAuth(fa *ForwardAuthService) {
	s.forwardAuth = fa
}

// gateway returns the sign-in gateway service, or a fail-closed default when the service was built without one.
func (s *ProxyHostService) gateway() *ForwardAuthService {
	if s.forwardAuth == nil {
		return NewForwardAuthService(s.db)
	}
	return s.forwardAuth
}

// SetCertificateService wires an optional certificate cache invalidator.
// When set, creating, updating, or deleting a proxy host invalidates the
// certificate service's cache so the "in_use" flag reflects the change
// immediately instead of waiting out the cache's scan TTL.
func (s *ProxyHostService) SetCertificateService(certService CertificateCacheInvalidator) {
	s.certService = certService
}

// invalidateCertCache notifies the certificate service (if wired) that a
// certificate<->proxy-host association may have changed.
func (s *ProxyHostService) invalidateCertCache() {
	if s.certService != nil {
		s.certService.InvalidateCache()
	}
}

// ValidateHostname checks if the provided string is a valid hostname or IP address.
func (s *ProxyHostService) ValidateHostname(host string) error {
	// Parse as URL to extract hostname if scheme is present
	if strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "https://") {
		if u, err := url.Parse(host); err == nil {
			host = u.Hostname()
		} else {
			// Fallback to simple prefix stripping
			if len(host) > 8 && host[:8] == "https://" {
				host = host[8:]
			} else if len(host) > 7 && host[:7] == "http://" {
				host = host[7:]
			}
		}
	}

	// Remove port if present
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}

	// Remove any path components
	if idx := strings.Index(host, "/"); idx != -1 {
		host = host[:idx]
	}

	// Basic check: is it an IP?
	if net.ParseIP(host) != nil {
		return nil
	}

	// Is it a valid hostname/domain?
	// Regex for hostname validation (RFC 1123 mostly)
	// Simple version: alphanumeric, dots, dashes.
	// Allow underscores? Technically usually not in hostnames, but internal docker ones yes.
	for _, r := range host {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '.' && r != '-' && r != '_' {
			// Allow ":" for IPv6 literals if not parsed by ParseIP? ParseIP handles IPv6.
			return errors.New("invalid hostname format")
		}
	}
	return nil
}

func (s *ProxyHostService) validateProxyHost(host *models.ProxyHost) error {
	host.DomainNames = CanonicalDomainNames(host.DomainNames)
	host.ForwardHost = strings.TrimSpace(host.ForwardHost)

	scheme, err := normalizeForwardScheme(host.ForwardScheme)
	if err != nil {
		return err
	}
	host.ForwardScheme = scheme

	if host.DomainNames == "" {
		return errors.New("domain names is required")
	}

	if host.ForwardHost == "" {
		return errors.New("forward host is required")
	}

	if err := checkForwardHostForm(host.ForwardHost); err != nil {
		return err
	}
	if err := checkForwardHostReserved(host.ForwardHost); err != nil {
		return err
	}

	// Basic hostname/IP validation
	target := forwardTargetHost(host.ForwardHost)
	if target == "" {
		return errors.New("forward host is required")
	}

	// Validate target
	if net.ParseIP(target) == nil {
		// Not a valid IP, check hostname rules
		// Allow: a-z, 0-9, -, ., _ (for docker service names)
		validHostname := true
		for _, r := range target {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '.' && r != '-' && r != '_' {
				validHostname = false
				break
			}
		}
		if !validHostname || !hasLetterOrDigit(target) {
			return errors.New("forward host must be a valid IP address or hostname")
		}
	}

	if host.UseDNSChallenge && host.DNSProviderID == nil {
		return errors.New("dns provider is required when use_dns_challenge is enabled")
	}

	return nil
}

// normalizeAdvancedConfig validates and normalizes a host's advanced_config
// JSON in place. An empty value is left untouched.
func normalizeAdvancedConfig(host *models.ProxyHost) error {
	if host.AdvancedConfig == "" {
		return nil
	}
	norm, err := normalizeAdvancedJSON(host.AdvancedConfig)
	if err != nil {
		return err
	}
	host.AdvancedConfig = norm
	return nil
}

// normalizeAdvancedJSON parses advanced_config JSON and returns its normalized
// encoding.
func normalizeAdvancedJSON(raw string) (string, error) {
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return "", fmt.Errorf("invalid advanced_config JSON: %w", err)
	}
	norm, err := json.Marshal(caddy.NormalizeAdvancedConfig(parsed))
	if err != nil {
		return "", fmt.Errorf("invalid advanced_config after normalization: %w", err)
	}
	return string(norm), nil
}

// checkHostWrite runs the uniqueness and validation checks shared by Create
// and Update. It must run inside the write-locked transaction so the checks
// and the subsequent write are atomic. A non-nil certificate_id must reference
// an existing certificate. When admin is false, the write must not change the
// admin-only fields relative to the stored row.
func (s *ProxyHostService) checkHostWrite(tx *gorm.DB, host *models.ProxyHost, excludeID uint, admin bool, v forwardVerdicts) error {
	if err := checkSameTableDomainConflict(tx, host.DomainNames, &models.ProxyHost{}, excludeID); err != nil {
		return err
	}
	if err := checkCrossTableDomainConflict(tx, host.DomainNames, &models.RedirectionHost{}); err != nil {
		return err
	}
	if err := s.validateProxyHost(host); err != nil {
		return err
	}
	storedLocations, loadErr := loadStoredLocationForwardHosts(tx, excludeID)
	if loadErr != nil {
		return loadErr
	}
	if err := validateLocationTargets(host.Locations, storedLocations); err != nil {
		return err
	}
	if err := refuseListenerHostTargets(tx, host, v, storedLocations); err != nil {
		return err
	}
	if err := s.gateway().CheckHostWrite(tx, host, excludeID); err != nil {
		return err
	}
	if err := ensureCertificateExists(tx, host.CertificateID); err != nil {
		return err
	}
	if err := normalizeAdvancedConfig(host); err != nil {
		return err
	}
	if err := checkAdvancedConfigReserved(host.AdvancedConfig); err != nil {
		return err
	}
	if err := refuseAdvancedConfigTargets(tx, host.AdvancedConfig, v); err != nil {
		return err
	}
	stored, err := storedProxyAdminFields(tx, excludeID)
	if err != nil {
		return err
	}
	if err := checkAdvancedConfigSize(host, excludeID, stored); err != nil {
		return err
	}
	return ensureAdminOnlyFieldsUnchanged(admin, stored, proxyAdminFieldsOf(host))
}

// MaxAdvancedConfigBytes is the size limit of a host advanced configuration after normalisation.
const MaxAdvancedConfigBytes = 256 << 10

// ErrAdvancedConfigTooLarge reports an advanced configuration above MaxAdvancedConfigBytes.
var ErrAdvancedConfigTooLarge = errors.New("advanced config too large")

// checkAdvancedConfigSize refuses an advanced configuration above the limit. A new host is always checked. A stored
// host is checked only when its configuration changes, so a configuration stored before the limit keeps working through
// unrelated edits. stored is the row as it was read in the same transaction (zero for a new host).
func checkAdvancedConfigSize(host *models.ProxyHost, excludeID uint, stored hostAdminFields) error {
	if len(host.AdvancedConfig) <= MaxAdvancedConfigBytes {
		return nil
	}
	if excludeID != 0 && canonicalAdvancedConfig(host.AdvancedConfig) == stored.advancedConfig {
		return nil
	}
	return ErrAdvancedConfigTooLarge
}

// refuseListenerHostTargets rejects a host whose own forward target or any location
// target reaches an agent listener. A stored location that names no host and is
// left as it is stored is skipped here; the generator guard still leaves its host
// out of the active configuration. It runs inside the caller's transaction.
func refuseListenerHostTargets(tx *gorm.DB, host *models.ProxyHost, v forwardVerdicts, stored storedLocationForwardHosts) error {
	if err := refuseForwardTarget(tx, host.ForwardHost, host.ForwardPort, v); err != nil {
		return err
	}
	for i := range host.Locations {
		loc := host.Locations[i]
		if stored.unchanged(loc) && forwardNameMissing(loc.ForwardHost) {
			continue
		}
		if err := refuseForwardTarget(tx, loc.ForwardHost, loc.ForwardPort, v); err != nil {
			return err
		}
	}
	return nil
}

// proxyAdminFieldsOf returns the admin-only fields of an incoming proxy host.
func proxyAdminFieldsOf(host *models.ProxyHost) hostAdminFields {
	return hostAdminFields{
		dnsProviderID:   host.DNSProviderID,
		useDNSChallenge: host.UseDNSChallenge,
		advancedConfig:  host.AdvancedConfig,
		advancedBackup:  host.AdvancedConfigBackup,
	}
}

// ErrInvalidForwardScheme is returned for a forward scheme other than http or https.
var ErrInvalidForwardScheme = errors.New("forward scheme must be http or https")

// normalizeForwardScheme trims and lowercases a forward scheme. An empty value
// means http. Any other value that is not http or https is refused.
func normalizeForwardScheme(raw string) (string, error) {
	scheme := strings.ToLower(strings.TrimSpace(raw))
	switch scheme {
	case "":
		return "http", nil
	case "http", "https":
		return scheme, nil
	default:
		return "", ErrInvalidForwardScheme
	}
}

// errForwardHostForm is returned for a forward host that is not a host, an
// optional port and an optional http:// or https:// prefix.
var errForwardHostForm = errors.New("forward host must be a valid IP address or hostname")

// forwardHostSeparators are the characters a forward host may not contain after
// its optional scheme: path, query, fragment and user-info delimiters. Unix
// socket style values such as "unix//x" are refused through the path separator.
const forwardHostSeparators = "/\\@?#"

// checkForwardHostForm refuses any forward host that carries more than a host and
// an optional port. An optional http:// or https:// prefix is stripped first. The
// empty string passes, because the required-value check runs separately. The
// hostname rules run later; this check stops values that a later truncation would
// quietly shorten to a plausible host.
func checkForwardHostForm(raw string) error {
	if raw == "" {
		return nil
	}
	rest := strings.TrimPrefix(raw, "https://")
	if rest == raw {
		rest = strings.TrimPrefix(raw, "http://")
	}
	if rest == "" || strings.ContainsAny(rest, forwardHostSeparators) || strings.IndexFunc(rest, unicode.IsSpace) >= 0 {
		return errForwardHostForm
	}
	return nil
}

// errForwardHostReserved is returned for a forward host that contains the text
// reserved for internal snapshot markers, in any letter case.
var errForwardHostReserved = errors.New("forward host contains reserved text")

// errAdvancedConfigReserved is returned for an advanced configuration that contains reserved text.
var errAdvancedConfigReserved = errors.New("advanced configuration contains reserved text")

// checkAdvancedConfigReserved refuses an advanced configuration that contains reserved text.
func checkAdvancedConfigReserved(raw string) error {
	if selfhop.ContainsReservedText(raw) {
		return errAdvancedConfigReserved
	}
	return nil
}

// errLocationForwardHostReserved is the location counterpart of errForwardHostReserved.
var errLocationForwardHostReserved = errors.New("location forward host contains reserved text")

// checkForwardHostReserved refuses a forward host that contains reserved text.
func checkForwardHostReserved(raw string) error {
	if selfhop.ContainsReservedText(raw) {
		return errForwardHostReserved
	}
	return nil
}

// errLocationForwardHostRequired is returned for a location whose forward host names no host or address.
var errLocationForwardHostRequired = errors.New("location forward host is required")

// storedLocationForwardHosts maps the uuid of each location stored for a host to
// its forward host. A host being created has none.
type storedLocationForwardHosts map[string]string

// loadStoredLocationForwardHosts reads the stored locations of the host with the
// given id inside the caller's transaction. A zero id yields an empty set.
func loadStoredLocationForwardHosts(tx *gorm.DB, hostID uint) (storedLocationForwardHosts, error) {
	stored := storedLocationForwardHosts{}
	if hostID == 0 {
		return stored, nil
	}
	var rows []models.Location
	if err := tx.Select("uuid", "forward_host").Where("proxy_host_id = ?", hostID).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load stored locations: %w", err)
	}
	for _, row := range rows {
		stored[row.UUID] = row.ForwardHost
	}
	return stored, nil
}

// unchanged reports whether a location of the request keeps the forward host it
// is stored with. Such a location is not checked again for naming, so an edit
// that does not touch it still saves. Rule: a stored nameless row is exempt only
// because the generator guard leaves its host out of the active configuration.
// Any future location upsert must key on this host's own location uuids.
func (s storedLocationForwardHosts) unchanged(loc models.Location) bool {
	prev, ok := s[loc.UUID]
	return ok && prev == loc.ForwardHost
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

// validateLocationTargets applies the forward target rules to each location and
// normalizes its forward scheme in place. A location the request leaves as it is
// stored is exempt from the naming rule.
func validateLocationTargets(locations []models.Location, stored storedLocationForwardHosts) error {
	for i := range locations {
		scheme, err := normalizeForwardScheme(locations[i].ForwardScheme)
		if err != nil {
			return err
		}
		locations[i].ForwardScheme = scheme
		if err := checkForwardHostForm(locations[i].ForwardHost); err != nil {
			return err
		}
		if selfhop.ContainsReservedText(locations[i].ForwardHost) {
			return errLocationForwardHostReserved
		}
		if stored.unchanged(locations[i]) {
			continue
		}
		if err := checkLocationForwardName(locations[i].ForwardHost); err != nil {
			return err
		}
	}
	return nil
}

// Create validates and creates a new proxy host. It is the trusted internal
// entry point (imports and setup) and applies no admin-only field restriction.
// HTTP handlers acting for a user must call CreateAs.
func (s *ProxyHostService) Create(host *models.ProxyHost) error {
	return s.CreateAs(host, true)
}

// CreateAs validates and creates a new proxy host on behalf of a caller. When
// admin is false, the DNS provider binding, the DNS challenge flag and the
// advanced config must stay empty. sentKeys are the JSON keys the client sent:
// the defaulted boolean fields among them are stored as sent (see
// CreateKeepingSent). The uniqueness checks and the insert run in one
// write-locked transaction (see WithWriteLock).
func (s *ProxyHostService) CreateAs(host *models.ProxyHost, admin bool, sentKeys ...string) error {
	_, err := s.CreateAsSnapshot(host, admin, sentKeys...)
	return err
}

// CreateAsSnapshot is CreateAs that also returns the stored state the create left, read in the same write-locked
// transaction, so a later restore compares against exactly what this request wrote.
func (s *ProxyHostService) CreateAsSnapshot(host *models.ProxyHost, admin bool, sentKeys ...string) (ProxyHostSnapshot, error) {
	return s.createChecked(host, admin, preflightHostNames(host), sentKeys...)
}

// createChecked is CreateAs with the name verdicts already collected.
func (s *ProxyHostService) createChecked(host *models.ProxyHost, admin bool, verdicts forwardVerdicts, sentKeys ...string) (ProxyHostSnapshot, error) {
	var written ProxyHostSnapshot
	err := WithWriteLock(s.db, &models.ProxyHost{}, func(tx *gorm.DB) error {
		if err := s.checkHostWrite(tx, host, 0, admin, verdicts); err != nil {
			return err
		}
		sentColumns, err := SentDefaultColumns(tx, &models.ProxyHost{}, sentKeys, reflect.Bool)
		if err != nil {
			return err
		}
		if createErr := CreateKeepingSent(tx, host, sentColumns); createErr != nil {
			return createErr
		}
		var readErr error
		written, readErr = readProxyHostSnapshot(tx, host.ID)
		return readErr
	})
	if err != nil {
		return ProxyHostSnapshot{}, err
	}
	s.invalidateCertCache()
	return written, nil
}

// Update validates and updates an existing proxy host. It is the trusted
// internal entry point and applies no admin-only field restriction. HTTP
// handlers acting for a user must call UpdateAs.
func (s *ProxyHostService) Update(host *models.ProxyHost) error {
	return s.UpdateAs(host, true)
}

// UpdateAs validates and updates an existing proxy host on behalf of a caller.
// When admin is false, the admin-only fields must match the stored row. The
// uniqueness checks and the write run in one write-locked transaction (see
// WithWriteLock).
func (s *ProxyHostService) UpdateAs(host *models.ProxyHost, admin bool) error {
	_, _, err := s.UpdateAsSnapshot(host, admin)
	return err
}

// UpdateAsSnapshot is UpdateAs that also returns the stored state the update replaced (before) and the state it left
// (written). Both are read in the same write-locked transaction as the write, so a concurrent writer cannot slip
// between the read and the update. A row that is gone matches nothing and returns empty snapshots.
func (s *ProxyHostService) UpdateAsSnapshot(host *models.ProxyHost, admin bool) (before, written ProxyHostSnapshot, err error) {
	return s.updateChecked(host, admin, preflightHostNames(host))
}

// updateChecked is UpdateAsSnapshot with the name verdicts already collected.
func (s *ProxyHostService) updateChecked(host *models.ProxyHost, admin bool, verdicts forwardVerdicts) (before, written ProxyHostSnapshot, err error) {
	err = WithWriteLock(s.db, &models.ProxyHost{}, func(tx *gorm.DB) error {
		if checkErr := s.checkHostWrite(tx, host, host.ID, admin, verdicts); checkErr != nil {
			return checkErr
		}
		stored, readErr := readProxyHostSnapshot(tx, host.ID)
		if errors.Is(readErr, gorm.ErrRecordNotFound) {
			return nil // a row that is gone matches nothing, as UpdateAs always did
		}
		if readErr != nil {
			return readErr
		}
		before = stored
		// Use Updates to handle nullable foreign keys properly
		// Must use Select to explicitly allow setting nullable fields to nil
		if updErr := tx.Model(&models.ProxyHost{}).
			Where("id = ?", host.ID).
			Select("*").
			Updates(host).Error; updErr != nil {
			return updErr
		}
		left, leftErr := readProxyHostSnapshot(tx, host.ID)
		if leftErr != nil {
			return leftErr
		}
		written = left
		return nil
	})
	if err != nil {
		return ProxyHostSnapshot{}, ProxyHostSnapshot{}, err
	}
	s.invalidateCertCache()
	return before, written, nil
}

// Delete removes a proxy host and its locations.
func (s *ProxyHostService) Delete(id uint) error {
	_, err := s.DeleteSnapshot(id)
	return err
}

// DeleteSnapshot removes a proxy host and returns the stored state it had. The state is read in the same write-locked
// transaction as the delete, so the snapshot is exactly what the delete removed.
func (s *ProxyHostService) DeleteSnapshot(id uint) (ProxyHostSnapshot, error) {
	var before ProxyHostSnapshot
	err := WithWriteLock(s.db, &models.ProxyHost{}, func(tx *gorm.DB) error {
		snap, err := readProxyHostSnapshot(tx, id)
		if err != nil {
			return err
		}
		// The icon is kept in the snapshot so a refused delete can put it back; it is removed before the host.
		icon, err := readHostIcon(tx, id)
		if err != nil {
			return err
		}
		if err := deleteHostIcon(tx, id); err != nil {
			return err
		}
		if err := tx.Delete(&models.ProxyHost{}, id).Error; err != nil {
			return fmt.Errorf("delete proxy host %d: %w", id, err)
		}
		before = snap
		before.Icon = icon
		return nil
	})
	if err != nil {
		return ProxyHostSnapshot{}, err
	}
	s.invalidateCertCache()
	return before, nil
}

// GetByID retrieves a proxy host by ID.
func (s *ProxyHostService) GetByID(id uint) (*models.ProxyHost, error) {
	var host models.ProxyHost
	if err := s.db.Where("id = ?", id).First(&host).Error; err != nil {
		return nil, err
	}
	return &host, nil
}

// GetByUUID finds a proxy host by UUID.
func (s *ProxyHostService) GetByUUID(uuidStr string) (*models.ProxyHost, error) {
	var host models.ProxyHost
	if err := s.db.Preload("Locations").Preload("Certificate").Preload("AccessList").Preload("SecurityHeaderProfile").Preload("ProxyGroup").Where("uuid = ?", uuidStr).First(&host).Error; err != nil {
		return nil, err
	}
	return &host, nil
}

// List returns all proxy hosts.
func (s *ProxyHostService) List() ([]models.ProxyHost, error) {
	var hosts []models.ProxyHost
	if err := s.db.Preload("Locations").Preload("Certificate").Preload("AccessList").Preload("SecurityHeaderProfile").Preload("ProxyGroup").Order("updated_at desc").Find(&hosts).Error; err != nil {
		return nil, err
	}
	return hosts, nil
}

// TestConnection attempts to connect to the target host and port.
func (s *ProxyHostService) TestConnection(host string, port int) error {
	if host == "" || port <= 0 {
		return errors.New("invalid host or port")
	}
	ctx, cancel := context.WithTimeout(context.Background(), forwardNameBudget)
	defer cancel()
	verdicts := preflightForwardNames(ctx, []string{host})
	if err := refuseForwardTarget(s.db, host, port, verdicts); err != nil {
		return err
	}

	target := net.JoinHostPort(host, strconv.Itoa(port))
	conn, err := NewProbeDialer(s.db, 3*time.Second).DialContext(context.Background(), "tcp", target)
	if err != nil {
		return ErrConnectionTestFailed
	}
	defer func() {
		if err := conn.Close(); err != nil {
			logger.Log().WithError(err).Warn("failed to close tcp connection")
		}
	}()

	return nil
}

// DB returns the underlying database instance for advanced operations.
func (s *ProxyHostService) DB() *gorm.DB {
	return s.db
}
