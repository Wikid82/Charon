package handlers

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/alerts"
	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// enforcementReporter is implemented by the caddy manager. It returns the enforcement report of the last successful
// apply, read from memory.
type enforcementReporter interface {
	EnforcementReport() (caddy.EnforcementReport, bool)
}

// addAppliedState adds the applied-state fields to the WAF and rate-limit status objects. A module's fields are added
// only when the stored report was generated for the same on/off state the status resolved. A report from before a
// change, or from a failed apply, adds nothing, so the status never presents an old result as current.
func (h *SecurityHandler) addAppliedState(wafStatus, rateLimitStatus gin.H, wafOn, rateLimitOn bool) {
	reporter, ok := h.caddyManager.(enforcementReporter)
	if !ok {
		return
	}
	report, reported := reporter.EnforcementReport()
	if !reported {
		return
	}
	if report.WAFOn == wafOn {
		wafStatus["unprotected_hosts"] = report.WAF.Eligible - report.WAF.Protected
		addModuleAppliedState(wafStatus, report.WAF)
	}
	if report.RateLimitOn == rateLimitOn {
		addModuleAppliedState(rateLimitStatus, report.RateLimit)
	}
}

// addModuleAppliedState adds enforced and reason. enforced is omitted when no host is eligible, and reason is omitted
// when there is none to give.
func addModuleAppliedState(status gin.H, module caddy.ModuleEnforcement) {
	if module.Eligible > 0 {
		status["enforced"] = module.Enforced()
	}
	if module.Reason != "" {
		status["reason"] = module.Reason
	}
}

// countryListTypes are the access list types that match on the GeoIP country.
var countryListTypes = []string{"geo_whitelist", "geo_blacklist"}

// appliedReporter is implemented by the caddy manager. It returns the report of the last successful apply.
type appliedReporter interface {
	LastAppliedReport() (caddy.EnforcementReport, bool)
}

// countryListsNotEnforced returns the sorted names of the country lists the proxy is not enforcing because no GeoIP
// database is usable. The alert and the ACL status reason both come from it, so they never disagree.
//
// After a successful apply the last applied report decides, and live database availability is not consulted: the
// report describes the running config until a newer apply succeeds. Before any successful apply there is no report, so
// the same rule the config generator uses is evaluated against the database. aclEnabled is the current ACL state and
// is used only for that fallback.
func (h *SecurityHandler) countryListsNotEnforced(aclEnabled bool) []string {
	if reporter, ok := h.caddyManager.(appliedReporter); ok {
		if report, applied := reporter.LastAppliedReport(); applied {
			if !report.ACLOn {
				return nil
			}
			return report.CountryListsWithoutDatabase
		}
	}
	return h.pendingCountryLists(aclEnabled)
}

// pendingCountryLists evaluates, before any apply, the rule the config generator uses: access control is on, no
// database is available, and an enabled country list is attached to an enabled host with a domain. A failed read
// counts as none, so the status never reports a reason it cannot confirm.
func (h *SecurityHandler) pendingCountryLists(aclEnabled bool) []string {
	if h.db == nil || !aclEnabled || h.geoipSvc.Available() {
		return nil
	}
	var names []string
	err := h.db.Model(&models.ProxyHost{}).
		Joins("JOIN access_lists ON access_lists.id = proxy_hosts.access_list_id").
		Where("proxy_hosts.enabled = ? AND proxy_hosts.domain_names <> ? AND access_lists.enabled = ? AND access_lists.type IN ?",
			true, "", true, countryListTypes).
		Distinct("access_lists.name").
		Order("access_lists.name").
		Pluck("access_lists.name", &names).Error
	if err != nil {
		logger.Log().WithError(err).Warn("Failed to read country access lists for status")
		return nil
	}
	return names
}

// addACLGeoIPReason adds the geoip_unavailable reason to the ACL status when a country list is not being enforced.
func (h *SecurityHandler) addACLGeoIPReason(aclStatus gin.H, aclEnabled bool) {
	if len(h.countryListsNotEnforced(aclEnabled)) > 0 {
		aclStatus["reason"] = caddy.ReasonGeoIPUnavailable
	}
}

// aclEnabledForAlerts reports whether access control is switched on now, from the settings key and the static
// configuration. It is the fallback input of countryListsNotEnforced before any apply has succeeded.
func (h *SecurityHandler) aclEnabledForAlerts() bool {
	res, err := models.ResolveACL(h.db, h.cfg.ACLMode == "enabled")
	logStatusReadError("acl", err)
	return res.Enabled
}

// GeoIPAlertSource returns the notification bell alert for country lists that are not enforced because no GeoIP
// database is usable. It is active while countryListsNotEnforced names a list, so it follows the last applied config
// and goes away once a later apply succeeds with a usable database. DatabaseAvailable tells the bell whether a reload
// can help.
func (h *SecurityHandler) GeoIPAlertSource() alerts.Source {
	return func(context.Context) (alerts.Alert, bool, error) {
		lists := h.countryListsNotEnforced(h.aclEnabledForAlerts())
		if len(lists) == 0 {
			return alerts.Alert{}, false, nil
		}
		available := h.geoipSvc.Available()
		return alerts.Alert{
			Key:                alerts.KeyGeoIPUnavailable,
			Severity:           models.NotificationTypeError,
			AffectedLists:      lists[:min(len(lists), alerts.MaxAffectedLists)],
			AffectedListsTotal: len(lists),
			DatabaseAvailable:  &available,
		}, true, nil
	}
}

// managementCountryListsNotEnforced returns the sorted names of the enabled country lists chosen to protect Charon's
// own interface that are not decided because no GeoIP database is usable. Like the proxy-host list, a country list is
// not enforced then, so the interface admits the caller. It is empty while access control is off.
func (h *SecurityHandler) managementCountryListsNotEnforced(aclEnabled bool) ([]string, error) {
	if h.db == nil || !aclEnabled || h.geoipSvc.Available() {
		return nil, nil
	}
	uuids, err := services.ManagementListUUIDs(h.db)
	if err != nil {
		return nil, err
	}
	accessSvc := services.NewAccessListService(h.db)
	var names []string
	for _, uuid := range uuids {
		acl, err := accessSvc.GetByUUID(uuid)
		if errors.Is(err, services.ErrAccessListNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if acl.Enabled && strings.HasPrefix(acl.Type, "geo_") {
			names = append(names, acl.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// GeoIPManagementAlertSource returns the bell alert for country lists that protect Charon's own interface and are not
// enforced because no GeoIP database is usable. It carries the "management" scope, so it is kept apart from the
// proxy-host alert with the same key.
func (h *SecurityHandler) GeoIPManagementAlertSource() alerts.Source {
	return func(context.Context) (alerts.Alert, bool, error) {
		lists, err := h.managementCountryListsNotEnforced(h.aclEnabledForAlerts())
		if err != nil {
			return alerts.Alert{}, false, err
		}
		if len(lists) == 0 {
			return alerts.Alert{}, false, nil
		}
		available := h.geoipSvc.Available()
		return alerts.Alert{
			Key:                alerts.KeyGeoIPUnavailable,
			Scope:              alerts.ScopeManagement,
			Severity:           models.NotificationTypeError,
			AffectedLists:      lists[:min(len(lists), alerts.MaxAffectedLists)],
			AffectedListsTotal: len(lists),
			DatabaseAvailable:  &available,
		}, true, nil
	}
}

// upstreamNameChecker is implemented by the caddy manager. It reports whether the upstream name answerer is running.
type upstreamNameChecker interface {
	UpstreamNameChecksAvailable() bool
}

// upstreamNameChecksStatus returns the upstream_name_checks status object. ok is false when the manager does not
// report the answerer, so the field is left out.
func (h *SecurityHandler) upstreamNameChecksStatus() (status gin.H, ok bool) {
	checker, isChecker := h.caddyManager.(upstreamNameChecker)
	if !isChecker {
		return nil, false
	}
	return gin.H{"available": checker.UpstreamNameChecksAvailable()}, true
}
