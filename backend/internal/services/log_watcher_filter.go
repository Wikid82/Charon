package services

import (
	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
)

// filterRuleDetailKey and filterActionDetailKey name the request filter fields in an entry's Details map.
const (
	filterRuleDetailKey   = "filter_rule"
	filterActionDetailKey = "filter_action"
	filterActionMonitor   = "monitor"
	filterActionBlock     = "block"
	filterRuleUnknown     = "unknown"
	filterSourceName      = "filter"
)

// knownFilterRules is the set of request filter categories, built once at package load.
var knownFilterRules = func() map[string]struct{} {
	categories := caddy.RequestFilterCategories()
	known := make(map[string]struct{}, len(categories))
	for _, category := range categories {
		known[category] = struct{}{}
	}
	return known
}()

// filterRuleKnown reports whether a log value names a request filter category.
func filterRuleKnown(rule string) bool {
	_, ok := knownFilterRules[rule]
	return ok
}

// blockFilterDetails records the request filter fields of a refused request. A category outside the known list is
// recorded as unknown, so the log never carries a free-form value.
func blockFilterDetails(entry *models.SecurityLogEntry, caddyLog *models.CaddyAccessLog) {
	rule := caddyLog.CharonFilterRule
	if !filterRuleKnown(rule) {
		rule = filterRuleUnknown
	}
	entry.Details[filterRuleDetailKey] = rule
	entry.Details[filterActionDetailKey] = filterActionBlock
}

// markWouldBlock records a Monitor match on a request that was not refused. The classification has already set the
// source and level for the request. Only the source of ordinary traffic changes, so an authentication failure keeps
// its auth source and a server error keeps its error level. An unknown action or category is ignored.
func markWouldBlock(entry *models.SecurityLogEntry, caddyLog *models.CaddyAccessLog) {
	if entry.Blocked || caddyLog.CharonFilterAction != filterActionMonitor || !filterRuleKnown(caddyLog.CharonFilterRule) {
		return
	}
	entry.WouldBlock = true
	entry.Details[filterRuleDetailKey] = caddyLog.CharonFilterRule
	entry.Details[filterActionDetailKey] = filterActionMonitor
	if entry.Level == "info" {
		entry.Level = "warn"
	}
	if entry.Source == "normal" {
		entry.Source = filterSourceName
	}
}
