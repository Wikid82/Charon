package services

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/domainname"
	"github.com/styxworks/charon/backend/internal/models"
)

// maxDuplicateAttempts bounds the copy-label search (copy, copy-2, ... copy-50).
const maxDuplicateAttempts = 50

// ErrDuplicateNameUnavailable is returned when no copy label gives a free, valid route claim.
var ErrDuplicateNameUnavailable = errors.New("no free name for the copy")

// ErrDuplicateSourceDomainInvalid is returned when a source domain entry is not valid, or is too long to take a copy
// label. Renaming earlier copies cannot help; the source must be fixed.
var ErrDuplicateSourceDomainInvalid = errors.New("source domain names cannot be copied")

// ErrDuplicateSourceChanged is returned when the source's forward names changed between the pre-lock DNS preflight
// and the locked read.
var ErrDuplicateSourceChanged = errors.New("proxy host changed while it was being copied")

// errPlaceholderTooLong is placeholderDomains' signal that a labelled entry exceeds the name length limit.
var errPlaceholderTooLong = errors.New("placeholder domain too long")

// DuplicateOptions are the caller's optional overrides.
type DuplicateOptions struct {
	// Name replaces the default "<source name> (copy)" when non-nil and non-blank after trimming.
	Name *string
}

// duplicatePreflightHook runs between the preflight and the locked read. nil in production; tests set it.
var duplicatePreflightHook func()

// duplicateLabel returns "copy" for attempt 1 and "copy-<n>" for attempt n >= 2.
func duplicateLabel(attempt int) string {
	if attempt <= 1 {
		return "copy"
	}
	return fmt.Sprintf("copy-%d", attempt)
}

// duplicateName returns the copy's name from the source name and the optional override.
func duplicateName(sourceName string, override *string) string {
	if override != nil {
		if name := strings.TrimSpace(*override); name != "" {
			return name
		}
	}
	if sourceName == "" {
		return ""
	}
	return sourceName + " (copy)"
}

// validateDuplicateSource returns ErrDuplicateSourceDomainInvalid (naming no domain) when any stored entry of
// domainNames fails domainname.Validate. It runs once, before the attempt loop.
func validateDuplicateSource(domainNames string) error {
	for _, entry := range strings.Split(domainNames, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if err := domainname.Validate(entry); err != nil {
			return fmt.Errorf("source domain entry: %w", ErrDuplicateSourceDomainInvalid)
		}
	}
	return nil
}

// placeholderDomains returns the canonical domain list of a copy for the given attempt. Each entry gets the attempt's
// label in front of it; an IP literal cannot take a label, so it becomes a name under the reserved .invalid TLD. It
// returns errPlaceholderTooLong when a labelled entry fails domainname.Validate.
func placeholderDomains(domainNames string, attempt int) (string, error) {
	label := duplicateLabel(attempt)
	var placed []string
	for _, entry := range strings.Split(domainNames, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		var name string
		switch {
		case net.ParseIP(entry) != nil:
			name = label + ".invalid"
		case strings.HasPrefix(entry, "*."):
			name = "*." + label + "." + strings.TrimPrefix(entry, "*.")
		default:
			name = label + "." + entry
		}
		if err := domainname.Validate(name); err != nil {
			return "", errPlaceholderTooLong
		}
		placed = append(placed, name)
	}
	return CanonicalDomainNames(strings.Join(placed, ",")), nil
}

// cloneForDuplicate applies the host disposition of the duplicate design (pure; no database). Identity, ownership
// and state are reset. Every other field is copied by the value copy, so a field added later is copied by default.
// The reflection guard in proxyhost_duplicate_guard_test.go forces a recorded decision for each field.
func cloneForDuplicate(src *models.ProxyHost, name, domainNames string) models.ProxyHost {
	dup := *src
	dup.ID = 0
	dup.UUID = uuid.NewString()
	dup.CreatedAt, dup.UpdatedAt = time.Time{}, time.Time{}
	dup.Name = name
	dup.DomainNames = domainNames
	dup.Enabled = false
	// The basic auth gate (switch, username and hash) is configuration and is copied, so a copy never loses its prompt.
	// The computed flag is re-derived from the copied hash.
	dup.RefreshBasicAuthState()
	// The backup is the source's edit history, not configuration.
	dup.AdvancedConfigBackup = ""
	dup.Locations = cloneLocationsForDuplicate(src.Locations)
	// Association pointers are cleared so GORM never upserts the referenced rows. The foreign keys are kept.
	dup.Certificate = nil
	dup.AccessList = nil
	dup.SecurityHeaderProfile = nil
	dup.DNSProvider = nil
	dup.ProxyGroup = nil
	return dup
}

// cloneLocationsForDuplicate value-copies each location with a new identity and no owner. The owner is set when the
// copy is inserted. The order is kept.
func cloneLocationsForDuplicate(src []models.Location) []models.Location {
	if src == nil {
		return nil
	}
	out := make([]models.Location, len(src))
	for i := range src {
		loc := src[i]
		loc.ID = 0
		loc.UUID = uuid.NewString()
		loc.ProxyHostID = 0
		loc.CreatedAt, loc.UpdatedAt = time.Time{}, time.Time{}
		out[i] = loc
	}
	return out
}

// cloneIconForDuplicate value-copies an icon with a new identity, owned by hostID. The image bytes are copied too.
func cloneIconForDuplicate(src *models.ProxyHostIcon, hostID uint) models.ProxyHostIcon {
	icon := *src
	icon.ID = 0
	icon.UUID = uuid.NewString()
	icon.ProxyHostID = hostID
	icon.ProxyHost = nil
	icon.CreatedAt, icon.UpdatedAt = time.Time{}, time.Time{}
	return icon
}

// copyHostPermissions copies every user_permitted_hosts row of host from to host to, through the model so the gateway
// decision cache hook fires. It does nothing when the source has no rows: GORM's Create returns gorm.ErrEmptySlice
// for an empty slice, and a source without permission rows is the common case.
func copyHostPermissions(tx *gorm.DB, from, to uint) error {
	if !tx.Migrator().HasTable(&models.UserPermittedHost{}) {
		return nil
	}
	var rows []models.UserPermittedHost
	if err := tx.Where("proxy_host_id = ?", from).Find(&rows).Error; err != nil {
		return fmt.Errorf("read permissions of proxy host %d: %w", from, err)
	}
	if len(rows) == 0 {
		return nil
	}
	for i := range rows {
		rows[i].ProxyHostID = to
	}
	if err := tx.Create(&rows).Error; err != nil {
		return fmt.Errorf("copy permissions to proxy host %d: %w", to, err)
	}
	return nil
}

// chooseDuplicateDomains runs the copy-label search inside the write lock and returns the first free placeholder list.
// Each attempt checks the route claim with routeClaimFree. The search runs before any insert, so a failure writes
// nothing.
func chooseDuplicateDomains(tx *gorm.DB, src *models.ProxyHost) (string, error) {
	if err := validateDuplicateSource(src.DomainNames); err != nil {
		return "", err
	}
	for attempt := 1; attempt <= maxDuplicateAttempts; attempt++ {
		domains, err := placeholderDomains(src.DomainNames, attempt)
		if errors.Is(err, errPlaceholderTooLong) {
			// Attempt 1 failing means the source name itself is too long for any label. A later attempt is longer
			// still, so the remaining attempts cannot fit either.
			if attempt == 1 {
				return "", ErrDuplicateSourceDomainInvalid
			}
			return "", ErrDuplicateNameUnavailable
		}
		free, err := routeClaimFree(tx, domains, src.PathPrefix, src.Locations)
		if err != nil {
			return "", err
		}
		if free {
			return domains, nil
		}
	}
	return "", ErrDuplicateNameUnavailable
}

// readDuplicateSource reads a source host by UUID with its locations, through db.
func readDuplicateSource(db *gorm.DB, sourceUUID string) (*models.ProxyHost, error) {
	var src models.ProxyHost
	if err := db.Preload("Locations").Where("uuid = ?", sourceUUID).First(&src).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("read source proxy host: %w", err)
		}
		return nil, hostStorageError(fmt.Errorf("read source proxy host: %w", err))
	}
	return &src, nil
}

// DuplicateAsSnapshot copies the proxy host with sourceUUID into a new, disabled host on behalf of a caller and returns
// the stored state it wrote (for RemoveCreated). admin has the same meaning as in CreateAs. It returns
// gorm.ErrRecordNotFound (wrapped) for an unknown source.
//
// The copy runs in one write-locked transaction and passes the same checkHostWrite gate as Create. It inserts the host
// alone, then each location, the icon and the user_permitted_hosts rows, so every copied row points at the new host.
func (s *ProxyHostService) DuplicateAsSnapshot(sourceUUID string, admin bool, opts DuplicateOptions) (ProxyHostSnapshot, error) {
	// The first read happens outside the lock, for the DNS preflight only; the locked read below is the one that counts.
	src0, err := readDuplicateSource(s.db, sourceUUID)
	if err != nil {
		return ProxyHostSnapshot{}, err
	}
	probe := cloneForDuplicate(src0, "", src0.DomainNames)
	verdicts := preflightHostNames(&probe)
	if duplicatePreflightHook != nil {
		duplicatePreflightHook()
	}

	var written ProxyHostSnapshot
	err = s.withHostWriteLock(func(tx *gorm.DB) error {
		src, readErr := readDuplicateSource(tx, sourceUUID)
		if readErr != nil {
			return readErr
		}
		// The preflight verdicts cover only the names read before the lock. Any change to them now is refused.
		if !slices.Equal(forwardNamesOf(src), forwardNamesOf(src0)) {
			return ErrDuplicateSourceChanged
		}
		domains, chooseErr := chooseDuplicateDomains(tx, src)
		if chooseErr != nil {
			return duplicateStorageError(chooseErr)
		}

		dup := cloneForDuplicate(src, duplicateName(src.Name, opts.Name), domains)
		write := hostWrite{admin: admin, verdicts: verdicts, baseline: duplicateBaseline(src, dup.Locations)}
		if writeErr := s.checkHostWrite(tx, &dup, write); writeErr != nil {
			return writeErr
		}

		// The host is inserted alone; its locations are inserted after it, each keeping its sent values.
		locations := dup.Locations
		dup.Locations = nil
		hostColumns, colErr := AllDefaultColumns(tx, &models.ProxyHost{})
		if colErr != nil {
			return hostStorageError(colErr)
		}
		if createErr := CreateKeepingSent(tx, &dup, hostColumns); createErr != nil {
			return hostStorageError(createErr)
		}
		if locErr := insertLocationRows(tx, dup.ID, locations); locErr != nil {
			return locErr
		}

		icon, iconErr := readHostIcon(tx, src.ID)
		if iconErr != nil {
			return hostStorageError(iconErr)
		}
		if icon != nil {
			copyIcon := cloneIconForDuplicate(icon, dup.ID)
			iconColumns, iconColErr := AllDefaultColumns(tx, &models.ProxyHostIcon{})
			if iconColErr != nil {
				return hostStorageError(iconColErr)
			}
			if iconCreateErr := CreateKeepingSent(tx, &copyIcon, iconColumns); iconCreateErr != nil {
				return hostStorageError(iconCreateErr)
			}
		}

		if permErr := copyHostPermissions(tx, src.ID, dup.ID); permErr != nil {
			return hostStorageError(permErr)
		}

		snapshot, snapErr := readProxyHostSnapshot(tx, dup.ID)
		if snapErr != nil {
			return hostStorageError(snapErr)
		}
		written = snapshot
		return nil
	})
	if err != nil {
		return ProxyHostSnapshot{}, err
	}
	s.invalidateCertCache()
	return written, nil
}

// duplicateStorageError passes the copy's own refusals through and wraps any other failure of the label search as a
// storage error, so the handler answers it without driver text.
func duplicateStorageError(err error) error {
	if errors.Is(err, ErrDuplicateSourceDomainInvalid) || errors.Is(err, ErrDuplicateNameUnavailable) {
		return err
	}
	return hostStorageError(err)
}
