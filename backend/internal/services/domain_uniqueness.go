package services

import (
	"errors"
	"fmt"
	"strings"

	"github.com/styxworks/charon/backend/internal/domainname"
	"github.com/styxworks/charon/backend/internal/models"
	"gorm.io/gorm"
)

// errDomainExists is returned when a domain is already claimed by another
// row of the same resource type.
var errDomainExists = errors.New("domain already exists")

// errRouteExists is returned when another proxy host already serves the same domain and path prefix.
var errRouteExists = errors.New("this domain and path are already used by another proxy host")

// errLocationPathTaken is returned when a path prefix and a custom location of another proxy host on a shared domain
// name the same path. Both would route the same requests.
var errLocationPathTaken = errors.New("this path is already used by a custom location on the same domain")

// errCrossTableDomainTaken is returned when a domain is already claimed by a row of the other host table (a redirection
// host, when checking a proxy host). Its text is part of the API response and must not change.
var errCrossTableDomainTaken = errors.New("domain already in use by another host")

// hostRouteRow is one stored row's claim: its domains and its path prefix ("" for tables without the column).
type hostRouteRow struct {
	ID          uint
	DomainNames string
	PathPrefix  string
}

// loadHostRoutes reads the claims of every row of table except excludeID (when > 0). A table without a path_prefix
// column (RedirectionHost) is read with every PathPrefix "". Enabled and disabled rows are both returned.
func loadHostRoutes(db *gorm.DB, table any, excludeID uint) ([]hostRouteRow, error) {
	columns := []string{"id", "domain_names"}
	if db.Migrator().HasColumn(table, "path_prefix") {
		columns = append(columns, "path_prefix")
	}
	query := db.Model(table).Select(columns)
	if excludeID > 0 {
		query = query.Where("id != ?", excludeID)
	}
	var rows []hostRouteRow
	if err := query.Find(&rows).Error; err != nil {
		return nil, hostStorageError(fmt.Errorf("load route claims: %w", err))
	}
	return rows, nil
}

// checkCrossTableDomainConflict returns an error if any comma-separated domain in
// domainNames is already claimed by a row in the *other* resource table
// (ProxyHost when checking from RedirectionHost, and vice versa). Same-table
// checks are handled by checkSameTableDomainConflict. Comparison is
// per-individual domain (both sides' comma-separated lists are split,
// trimmed and lowercased).
//
// otherTable is the GORM model of the *other* resource, e.g. a
// RedirectionHost service passes &models.ProxyHost{} and vice versa.
//
// If otherTable's underlying table does not exist (e.g. a test DB that only
// migrates one of the two models), no conflict is reported — there is
// nothing to check against.
func checkCrossTableDomainConflict(db *gorm.DB, domainNames string, otherTable any) error {
	if !db.Migrator().HasTable(otherTable) {
		return nil
	}

	conflict, err := domainsOverlap(db, domainNames, otherTable, 0)
	if err != nil {
		return fmt.Errorf("checking cross-table domain conflict: %w", err)
	}
	if conflict {
		return errCrossTableDomainTaken
	}
	return nil
}

// routeClaimFree reports whether domains+prefix+locations collide with no stored proxy or redirection host. Conflict
// sentinels (errDomainExists, errRouteExists, errLocationPathTaken, errCrossTableDomainTaken) mean "not free"; any other
// error is returned.
func routeClaimFree(tx *gorm.DB, domainNames, pathPrefix string, locations []models.Location) (bool, error) {
	err := checkSameTableRouteConflict(tx, domainNames, pathPrefix, 0)
	if err == nil {
		err = checkLocationPathConflict(tx, domainNames, pathPrefix, locations, 0)
	}
	if err == nil {
		err = checkCrossTableDomainConflict(tx, domainNames, &models.RedirectionHost{})
	}
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, errDomainExists), errors.Is(err, errRouteExists),
		errors.Is(err, errLocationPathTaken), errors.Is(err, errCrossTableDomainTaken):
		return false, nil
	default:
		return false, fmt.Errorf("check route claim: %w", err)
	}
}

// checkSameTableDomainConflict returns errDomainExists if any individual
// domain in domainNames is already claimed by another row of table. The row
// whose ID equals excludeID (when > 0) is ignored so updates do not collide
// with themselves. Proxy hosts use checkSameTableRouteConflict instead, which
// also considers the path prefix.
func checkSameTableDomainConflict(db *gorm.DB, domainNames string, table any, excludeID uint) error {
	conflict, err := domainsOverlap(db, domainNames, table, excludeID)
	if err != nil {
		return fmt.Errorf("checking domain uniqueness: %w", err)
	}
	if conflict {
		return errDomainExists
	}
	return nil
}

// checkSameTableRouteConflict refuses a proxy host whose (domain, path prefix) route another proxy host already
// serves. The row whose ID equals excludeID (when > 0) is ignored. A host-only route reports errDomainExists, the
// message that has always been used for a bare domain; a prefixed route reports errRouteExists.
func checkSameTableRouteConflict(db *gorm.DB, domainNames, pathPrefix string, excludeID uint) error {
	conflict, err := routesOverlap(db, domainNames, pathPrefix, &models.ProxyHost{}, excludeID)
	if err != nil {
		return fmt.Errorf("checking route uniqueness: %w", err)
	}
	if !conflict {
		return nil
	}
	if pathPrefix == "" {
		return errDomainExists
	}
	return errRouteExists
}

// checkLocationPathConflict refuses a host whose path prefix or custom location paths collide with another proxy
// host's custom location or path prefix on a shared domain, in either direction (R9). Both sides compare in
// domainname.PathPrefixKey form, as the Caddy generator does. A host with no prefix and no locations has nothing to
// collide and is not read. The row whose ID equals excludeID (when > 0) is ignored. Disabled rows count.
func checkLocationPathConflict(db *gorm.DB, domainNames, pathPrefix string, locations []models.Location, excludeID uint) error {
	if pathPrefix == "" && len(locations) == 0 {
		return nil
	}
	candidates := splitDomains(domainNames)
	if len(candidates) == 0 {
		return nil
	}

	query := db.Model(&models.ProxyHost{}).Preload("Locations").Select("id", "domain_names", "path_prefix")
	if excludeID > 0 {
		query = query.Where("id != ?", excludeID)
	}
	var others []models.ProxyHost
	if err := query.Find(&others).Error; err != nil {
		return hostStorageError(fmt.Errorf("checking location path conflict: %w", err))
	}

	prefixKey := domainname.PathPrefixKey(pathPrefix)
	locationKeys := make(map[string]bool, len(locations))
	for _, loc := range locations {
		locationKeys[domainname.PathPrefixKey(loc.Path)] = true
	}

	for _, other := range others {
		if !sharesDomain(candidates, other.DomainNames) {
			continue
		}
		// This host's prefix against the other host's locations.
		if prefixKey != "" {
			for _, loc := range other.Locations {
				if domainname.PathPrefixKey(loc.Path) == prefixKey {
					return errLocationPathTaken
				}
			}
		}
		// This host's locations against the other host's prefix.
		if other.HasPathPrefix() && locationKeys[domainname.PathPrefixKey(other.PathPrefix)] {
			return errLocationPathTaken
		}
	}
	return nil
}

// domainsOverlap reports whether any domain in domainNames appears in any
// row of table (excluding excludeID when > 0), whatever the row's path prefix.
// Cross-table checks use it, because a redirection host owns its whole domain.
//
// Matching is deliberately limited to exact, case-insensitive host names,
// ignoring whitespace and a single trailing dot. Wildcard-vs-specific overlap
// (e.g. *.example.com vs www.example.com) and IDN/punycode equivalence are
// intentional non-goals: Caddy gives specific hosts precedence over wildcards,
// so those pairs can coexist, and other forms are compared as entered.
func domainsOverlap(db *gorm.DB, domainNames string, table any, excludeID uint) (bool, error) {
	candidates := splitDomains(domainNames)
	if len(candidates) == 0 {
		return false, nil
	}
	rows, err := loadHostRoutes(db, table, excludeID)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if sharesDomain(candidates, row.DomainNames) {
			return true, nil
		}
	}
	return false, nil
}

// routesOverlap reports whether a row of table already serves one of the domains with the same path prefix
// (compared with domainname.PathPrefixKey). Rows with a different prefix do not overlap.
func routesOverlap(db *gorm.DB, domainNames, pathPrefix string, table any, excludeID uint) (bool, error) {
	candidates := splitDomains(domainNames)
	if len(candidates) == 0 {
		return false, nil
	}
	rows, err := loadHostRoutes(db, table, excludeID)
	if err != nil {
		return false, err
	}
	prefixKey := domainname.PathPrefixKey(pathPrefix)
	for _, row := range rows {
		if domainname.PathPrefixKey(row.PathPrefix) != prefixKey {
			continue
		}
		if sharesDomain(candidates, row.DomainNames) {
			return true, nil
		}
	}
	return false, nil
}

// sharesDomain reports whether any domain of the comma-separated list domainNames is in candidates.
func sharesDomain(candidates map[string]bool, domainNames string) bool {
	for existing := range splitDomains(domainNames) {
		if candidates[existing] {
			return true
		}
	}
	return false
}

// splitDomains parses a comma-separated domain list into a normalized set for
// per-domain comparison. Empty entries are dropped.
func splitDomains(domainNames string) map[string]bool {
	parts := strings.Split(domainNames, ",")
	set := make(map[string]bool, len(parts))
	for _, p := range parts {
		if p = domainname.NormalizeDomain(p); p != "" {
			set[p] = true
		}
	}
	return set
}

// CanonicalDomainNames returns domainNames with each element normalized (see domainname.NormalizeDomain), empty elements dropped and duplicates removed (first
// occurrence wins), rejoined with ",".
func CanonicalDomainNames(domainNames string) string {
	parts := strings.Split(domainNames, ",")
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = domainname.NormalizeDomain(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return strings.Join(out, ",")
}

// DomainsShareAny reports whether two comma-separated domain lists have at
// least one domain in common after canonicalization.
func DomainsShareAny(a, b string) bool {
	set := splitDomains(a)
	for d := range splitDomains(b) {
		if set[d] {
			return true
		}
	}
	return false
}
