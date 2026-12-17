package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// proxyHostLister is the subset of the proxy host service needed for import
// conflict detection.
type proxyHostLister interface {
	List() ([]models.ProxyHost, error)
}

// listExistingHostsForImport loads the current proxy hosts for conflict
// detection. On failure it logs the error server-side, writes a generic 500
// response and returns ok=false so callers fail closed instead of treating the
// result as "no conflicts".
func listExistingHostsForImport(c *gin.Context, svc proxyHostLister) ([]models.ProxyHost, bool) {
	hosts, err := svc.List()
	if err != nil {
		middleware.GetRequestLogger(c).WithError(err).Error("Import: failed to load existing hosts for conflict detection")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to check for existing hosts"})
		return nil, false
	}
	return hosts, true
}

// findOverlappingHost returns the first existing host without a path prefix that shares at
// least one (canonicalized) domain with domainNames. Only host-only hosts are candidates: imported hosts never carry a
// prefix, so an overwrite must target the domain's main host. A prefixed host is skipped, because overwriting it would
// reset its prefix to "" and collide with the main host.
func findOverlappingHost(existing []models.ProxyHost, domainNames string) (models.ProxyHost, bool) {
	for _, eh := range existing {
		if eh.HasPathPrefix() {
			continue
		}
		if services.DomainsShareAny(eh.DomainNames, domainNames) {
			return eh, true
		}
	}
	return models.ProxyHost{}, false
}

// detectImportConflicts returns the imported domain strings that overlap an existing host, plus per-domain
// existing/imported comparison details. Each detail names the protection changes a Replace would make (the codes of
// services.MergeImportedHost with no name entered). When other imported domains overlap the same existing host, their
// names are listed under shared_with.
func detectImportConflicts(existing []models.ProxyHost, imported []caddy.ParsedHost) (conflicts []string, details map[string]gin.H) {
	conflicts = []string{}
	details = make(map[string]gin.H)
	matched := make(map[uint][]string) // existing host id → imported domains that overlap it
	for _, ph := range imported {
		if eh, found := findOverlappingHost(existing, ph.DomainNames); found {
			conflicts = append(conflicts, ph.DomainNames)
			matched[eh.ID] = append(matched[eh.ID], ph.DomainNames)
		}
	}
	for _, ph := range imported {
		eh, found := findOverlappingHost(existing, ph.DomainNames)
		if !found {
			continue
		}
		_, codes := services.MergeImportedHost(eh, importedUpdateForConflict(ph))
		if codes == nil {
			codes = []string{}
		}
		detail := gin.H{
			"existing": gin.H{
				"name":                 eh.Name,
				"forward_scheme":       eh.ForwardScheme,
				"forward_host":         eh.ForwardHost,
				"forward_port":         eh.ForwardPort,
				"ssl_forced":           eh.SSLForced,
				"websocket":            eh.WebsocketSupport,
				"enabled":              eh.Enabled,
				"basic_auth_enabled":   eh.BasicAuthEnabled,
				"access_list_enabled":  eh.AccessListID != nil,
				"forward_auth_enabled": eh.ForwardAuthEnabled,
			},
			"imported": gin.H{
				"forward_scheme":     ph.ForwardScheme,
				"forward_host":       ph.ForwardHost,
				"forward_port":       ph.ForwardPort,
				"ssl_forced":         ph.SSLForced,
				"websocket":          ph.WebsocketSupport,
				"basic_auth_enabled": ph.BasicAuthEnabled,
			},
			"protection_changes": codes,
		}
		if shared := otherDomains(matched[eh.ID], ph.DomainNames); len(shared) > 0 {
			detail["shared_with"] = shared
		}
		details[ph.DomainNames] = detail
	}
	return conflicts, details
}

// importedUpdateForConflict is the update a Replace of an existing host would carry, with no name entered.
func importedUpdateForConflict(ph caddy.ParsedHost) services.ImportedHostUpdate {
	return services.ImportedHostUpdate{
		BasicAuth:         importedBasicAuth(ph.BasicAuthEnabled, ph.BasicAuthUsername, ph.BasicAuthPasswordHash),
		PromptNotImported: ph.PromptNotImported,
	}
}

// otherDomains returns the domains of all that differ from domain, in order.
func otherDomains(all []string, domain string) []string {
	var others []string
	for _, d := range all {
		if d != domain {
			others = append(others, d)
		}
	}
	return others
}
