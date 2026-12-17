package services

import (
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/domainname"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
)

// validateDomainNames checks every entry of a comma-separated domain_names
// list, after canonicalization, and returns the first invalid entry's error.
// The per-entry rules live in the domainname package, which the Caddy config
// generator also uses.
func validateDomainNames(domainNames string) error {
	for _, domain := range strings.Split(CanonicalDomainNames(domainNames), ",") {
		if err := domainname.Validate(domain); err != nil {
			return err
		}
	}
	return nil
}

// storedDomainRow is the subset of a stored host that the startup scan reads.
type storedDomainRow struct {
	ID          uint
	UUID        string
	DomainNames string
}

// WarnInvalidStoredDomainNames logs one warning per stored domain_names entry
// on a proxy or redirection host that the current validation refuses, such as
// a scheme or path saved before the check existed. The rows are left as they
// are: an automatic rewrite would silently change user data. The warning names
// the row (id and uuid) and the offending value. It returns the number of
// entries flagged, or the entries flagged before a read failed.
func WarnInvalidStoredDomainNames(db *gorm.DB) int {
	flagged := 0
	for _, source := range []struct {
		resource string
		model    any
	}{
		{resource: "proxy_host", model: &models.ProxyHost{}},
		{resource: "redirection_host", model: &models.RedirectionHost{}},
	} {
		count, err := warnInvalidDomainNamesIn(db, source.resource, source.model)
		flagged += count
		if err != nil {
			logger.Log().WithError(err).WithField("resource", source.resource).Warn("Failed to check stored domain names")
		}
	}
	return flagged
}

// warnInvalidDomainNamesIn scans one host table for invalid domain_names
// entries and logs a warning for each. It returns the number flagged and the
// read error, if any.
func warnInvalidDomainNamesIn(db *gorm.DB, resource string, model any) (int, error) {
	var rows []storedDomainRow
	if err := db.Model(model).Select("id", "uuid", "domain_names").Find(&rows).Error; err != nil {
		return 0, fmt.Errorf("read stored %s domain names: %w", resource, err)
	}

	flagged := 0
	for _, row := range rows {
		for _, raw := range strings.Split(row.DomainNames, ",") {
			domain := domainname.NormalizeDomain(raw)
			if domain == "" {
				continue
			}
			if err := domainname.Validate(domain); err != nil {
				flagged++
				logger.Log().
					WithField("resource", resource).
					WithField("id", row.ID).
					WithField("uuid", row.UUID).
					WithField("domain", domain).
					Warn("Stored domain name is not a bare hostname and is no longer accepted by validation. The host keeps its stored value; edit the domain to remove the scheme, port or path." + domainname.PathWarnHint(domain))
			}
		}
	}
	return flagged, nil
}
