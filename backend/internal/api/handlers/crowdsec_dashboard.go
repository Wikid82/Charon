package handlers

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/styxworks/charon/backend/internal/crowdsec"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/network"
	"gorm.io/gorm"
)

// Cache TTL constants for dashboard endpoints.
const (
	dashSummaryTTL   = 30 * time.Second
	dashTimelineTTL  = 60 * time.Second
	dashTopIPsTTL    = 60 * time.Second
	dashScenariosTTL = 60 * time.Second
	dashAlertsTTL    = 30 * time.Second
	exportMaxRows    = 100_000
)

// parseTimeRange converts a range string to a start time. Empty string defaults to 24h.
func parseTimeRange(rangeStr string) (time.Time, error) {
	now := time.Now().UTC()
	switch rangeStr {
	case "1h":
		return now.Add(-1 * time.Hour), nil
	case "6h":
		return now.Add(-6 * time.Hour), nil
	case "24h", "":
		return now.Add(-24 * time.Hour), nil
	case "7d":
		return now.Add(-7 * 24 * time.Hour), nil
	case "30d":
		return now.Add(-30 * 24 * time.Hour), nil
	default:
		return time.Time{}, fmt.Errorf("invalid range: %s (valid: 1h, 6h, 24h, 7d, 30d)", rangeStr)
	}
}

// normalizeRange returns the canonical range string (defaults empty to "24h").
func normalizeRange(r string) string {
	if r == "" {
		return "24h"
	}
	return r
}

// intervalForRange selects the default time-bucket interval for a given range.
func intervalForRange(rangeStr string) string {
	switch rangeStr {
	case "1h":
		return "5m"
	case "6h":
		return "15m"
	case "24h", "":
		return "1h"
	case "7d":
		return "6h"
	case "30d":
		return "1d"
	default:
		return "1h"
	}
}

// intervalToStrftime maps an interval string to the SQLite strftime expression
// used for time bucketing.
func intervalToStrftime(interval string) string {
	switch interval {
	case "5m":
		return "strftime('%Y-%m-%dT%H:', created_at) || printf('%02d:00Z', (CAST(strftime('%M', created_at) AS INTEGER) / 5) * 5)"
	case "15m":
		return "strftime('%Y-%m-%dT%H:', created_at) || printf('%02d:00Z', (CAST(strftime('%M', created_at) AS INTEGER) / 15) * 15)"
	case "1h":
		return "strftime('%Y-%m-%dT%H:00:00Z', created_at)"
	case "6h":
		return "strftime('%Y-%m-%dT', created_at) || printf('%02d:00:00Z', (CAST(strftime('%H', created_at) AS INTEGER) / 6) * 6)"
	case "1d":
		return "strftime('%Y-%m-%dT00:00:00Z', created_at)"
	default:
		return "strftime('%Y-%m-%dT%H:00:00Z', created_at)"
	}
}

// validInterval checks whether the provided interval is one of the known values.
func validInterval(interval string) bool {
	switch interval {
	case "5m", "15m", "1h", "6h", "1d":
		return true
	default:
		return false
	}
}

// sanitizeCSVField prefixes fields starting with formula-trigger characters
// to prevent CSV injection (CWE-1236).
func sanitizeCSVField(field string) string {
	if field == "" {
		return field
	}
	switch field[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + field
	}
	return field
}

// DashboardSummary returns aggregate counts for the dashboard summary cards.
func (h *CrowdsecHandler) DashboardSummary(c *gin.Context) {
	rangeStr := normalizeRange(c.Query("range"))
	cacheKey := "dashboard:summary:" + rangeStr

	if cached, ok := h.dashCache.Get(cacheKey); ok {
		c.JSON(http.StatusOK, cached)
		return
	}

	since, err := parseTimeRange(rangeStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Historical metrics from SQLite
	var totalDecisions int64
	h.DB.Model(&models.SecurityDecision{}).
		Scopes(excludeUnblocks).
		Where("source = ? AND created_at >= ?", "crowdsec", since).
		Count(&totalDecisions)

	var uniqueIPs int64
	h.DB.Model(&models.SecurityDecision{}).
		Scopes(excludeUnblocks).
		Where("source = ? AND created_at >= ?", "crowdsec", since).
		Distinct("ip").Count(&uniqueIPs)

	var topScenario struct {
		Scenario string
		Cnt      int64
	}
	h.DB.Model(&models.SecurityDecision{}).
		Select("scenario, COUNT(*) as cnt").
		Where("source = ? AND created_at >= ? AND scenario != ''", "crowdsec", since).
		Group("scenario").
		Order("cnt DESC").
		Limit(1).
		Scan(&topScenario)

	// Trend calculation: compare current period vs previous equal-length period
	duration := time.Since(since)
	previousSince := since.Add(-duration)
	var previousCount int64
	h.DB.Model(&models.SecurityDecision{}).
		Scopes(excludeUnblocks).
		Where("source = ? AND created_at >= ? AND created_at < ?", "crowdsec", previousSince, since).
		Count(&previousCount)

	// Trend: percentage change vs. the previous equal-length period.
	// Formula: round((current - previous) / previous * 100, 1)
	// Special cases: no previous data → 0; no current data → -100%.
	var trend float64
	switch {
	case previousCount == 0:
		trend = 0.0
	case totalDecisions == 0 && previousCount > 0:
		trend = -100.0
	default:
		trend = math.Round(float64(totalDecisions-previousCount)/float64(previousCount)*1000) / 10
	}

	// Active decisions from LAPI (real-time)
	activeDecisions := h.fetchActiveDecisionCount(c.Request.Context())

	result := gin.H{
		"total_decisions":  totalDecisions,
		"active_decisions": activeDecisions,
		"unique_ips":       uniqueIPs,
		"top_scenario":     topScenario.Scenario,
		"decisions_trend":  trend,
		"range":            rangeStr,
		"cached":           false,
		"generated_at":     time.Now().UTC().Format(time.RFC3339),
	}

	h.dashCache.Set(cacheKey, result, dashSummaryTTL)
	c.JSON(http.StatusOK, result)
}

// fetchActiveDecisionCount queries LAPI for active decisions count.
// Returns -1 when LAPI is unreachable.
func (h *CrowdsecHandler) fetchActiveDecisionCount(ctx context.Context) int64 {
	// The engine address is the local one (crowdsec.LocalLAPIURL); the stored settings value is not read.
	lapiURL := crowdsec.LocalLAPIURL

	baseURL, err := h.resolveLAPIURLValidator(lapiURL)
	if err != nil {
		return -1
	}

	endpoint := baseURL.ResolveReference(&url.URL{Path: "/v1/decisions"})
	reqURL := endpoint.String()

	apiKey := h.lapiKey()

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, http.NoBody)
	if err != nil {
		return -1
	}
	if apiKey != "" {
		req.Header.Set("X-Api-Key", apiKey)
	}
	req.Header.Set("Accept", "application/json")

	client := network.NewInternalServiceHTTPClient(10 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return -1
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return -1
	}

	var decisions []interface{}
	if decErr := json.NewDecoder(resp.Body).Decode(&decisions); decErr != nil {
		return -1
	}
	return int64(len(decisions))
}

// DashboardTimeline returns time-bucketed decision counts for the timeline chart.
func (h *CrowdsecHandler) DashboardTimeline(c *gin.Context) {
	rangeStr := normalizeRange(c.Query("range"))
	interval := c.Query("interval")
	if interval == "" {
		interval = intervalForRange(rangeStr)
	}
	if !validInterval(interval) {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("invalid interval: %s (valid: 5m, 15m, 1h, 6h, 1d)", interval)})
		return
	}

	cacheKey := fmt.Sprintf("dashboard:timeline:%s:%s", rangeStr, interval)
	if cached, ok := h.dashCache.Get(cacheKey); ok {
		c.JSON(http.StatusOK, cached)
		return
	}

	since, err := parseTimeRange(rangeStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	bucketExpr := intervalToStrftime(interval)

	type bucketRow struct {
		Bucket   string
		Bans     int64
		Captchas int64
	}
	var rows []bucketRow

	h.DB.Model(&models.SecurityDecision{}).
		Select(fmt.Sprintf("(%s) as bucket, SUM(CASE WHEN action = 'block' THEN 1 ELSE 0 END) as bans, SUM(CASE WHEN action = 'challenge' THEN 1 ELSE 0 END) as captchas", bucketExpr)).
		Where("source = ? AND created_at >= ?", "crowdsec", since).
		Group("bucket").
		Order("bucket ASC").
		Scan(&rows)

	buckets := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		buckets = append(buckets, gin.H{
			"timestamp": r.Bucket,
			"bans":      r.Bans,
			"captchas":  r.Captchas,
		})
	}

	result := gin.H{
		"buckets":  buckets,
		"range":    rangeStr,
		"interval": interval,
		"cached":   false,
	}

	h.dashCache.Set(cacheKey, result, dashTimelineTTL)
	c.JSON(http.StatusOK, result)
}

// decisionActionUnblock marks the audit row written when an operator lifts a ban by hand.
const decisionActionUnblock = "unblock"

// excludeUnblocks leaves out the audit rows of manual unbans: they record a lifted ban, not an attack, so
// they must not count toward the attack totals, unique addresses, trend or top addresses.
func excludeUnblocks(db *gorm.DB) *gorm.DB {
	return db.Where("action <> ?", decisionActionUnblock)
}

// DashboardTopIPs returns top attacking IPs ranked by decision count.
func (h *CrowdsecHandler) DashboardTopIPs(c *gin.Context) {
	rangeStr := normalizeRange(c.Query("range"))
	limitStr := c.DefaultQuery("limit", "10")
	limit, err := strconv.Atoi(limitStr)
	if err != nil || limit < 1 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	cacheKey := fmt.Sprintf("dashboard:top-ips:%s:%d", rangeStr, limit)
	if cached, ok := h.dashCache.Get(cacheKey); ok {
		c.JSON(http.StatusOK, cached)
		return
	}

	since, err := parseTimeRange(rangeStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// last_seen is scanned as text: SQLite returns an aggregated time column as a string, which cannot be
	// scanned into a time.Time. The newest row is chosen by julian day, not by text order, because stored
	// layouts differ (T or space separator, Z or numeric offset) and text order would mis-rank them.
	type ipRow struct {
		IP       string
		Count    int64
		LastSeen string
		Country  string
	}
	var rows []ipRow

	if err := h.DB.Model(&models.SecurityDecision{}).
		Scopes(excludeUnblocks).
		Select("ip, COUNT(*) as count, COALESCE(strftime('%Y-%m-%dT%H:%M:%SZ', MAX(julianday(created_at))), '') as last_seen, MAX(country) as country").
		Where("source = ? AND created_at >= ?", "crowdsec", since).
		Group("ip").
		Order("count DESC").
		Limit(limit).
		Scan(&rows).Error; err != nil {
		logger.Log().WithError(err).Error("Failed to query the CrowdSec top addresses")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load top addresses"})
		return
	}

	ips := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		ips = append(ips, gin.H{
			"ip":        r.IP,
			"count":     r.Count,
			"last_seen": formatLastSeen(r.LastSeen),
			"country":   r.Country,
		})
	}

	result := gin.H{
		"ips":    ips,
		"range":  rangeStr,
		"cached": false,
	}

	h.dashCache.Set(cacheKey, result, dashTopIPsTTL)
	c.JSON(http.StatusOK, result)
}

// DashboardScenarios returns scenario breakdown with counts and percentages.
func (h *CrowdsecHandler) DashboardScenarios(c *gin.Context) {
	rangeStr := normalizeRange(c.Query("range"))

	cacheKey := "dashboard:scenarios:" + rangeStr
	if cached, ok := h.dashCache.Get(cacheKey); ok {
		c.JSON(http.StatusOK, cached)
		return
	}

	since, err := parseTimeRange(rangeStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	type scenarioRow struct {
		Name  string
		Count int64
	}
	var rows []scenarioRow

	h.DB.Model(&models.SecurityDecision{}).
		Select("scenario as name, COUNT(*) as count").
		Where("source = ? AND created_at >= ? AND scenario != ''", "crowdsec", since).
		Group("scenario").
		Order("count DESC").
		Limit(50).
		Scan(&rows)

	var total int64
	for _, r := range rows {
		total += r.Count
	}

	scenarios := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		pct := 0.0
		if total > 0 {
			pct = math.Round(float64(r.Count)/float64(total)*1000) / 10
		}
		scenarios = append(scenarios, gin.H{
			"name":       r.Name,
			"count":      r.Count,
			"percentage": pct,
		})
	}

	result := gin.H{
		"scenarios": scenarios,
		"total":     total,
		"range":     rangeStr,
		"cached":    false,
	}

	h.dashCache.Set(cacheKey, result, dashScenariosTTL)
	c.JSON(http.StatusOK, result)
}

// ListAlerts lists CrowdSec alerts through cscli (the local API needs a machine login for alerts, not a bouncer key).
func (h *CrowdsecHandler) ListAlerts(c *gin.Context) {
	rangeStr := normalizeRange(c.Query("range"))
	scenario := strings.TrimSpace(c.Query("scenario"))
	limitStr := c.DefaultQuery("limit", "50")
	offsetStr := c.DefaultQuery("offset", "0")

	limit, err := strconv.Atoi(limitStr)
	if err != nil || limit < 1 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset, err := strconv.Atoi(offsetStr)
	if err != nil || offset < 0 {
		offset = 0
	}

	cacheKey := fmt.Sprintf("dashboard:alerts:%s:%s:%d:%d", rangeStr, scenario, limit, offset)
	if cached, ok := h.dashCache.Get(cacheKey); ok {
		c.JSON(http.StatusOK, cached)
		return
	}

	if _, tErr := parseTimeRange(rangeStr); tErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": tErr.Error()})
		return
	}

	ctx := c.Request.Context()
	alerts, total, failure := h.fetchAlertsCscli(ctx, scenario, rangeStr, limit, offset)

	result := gin.H{
		"alerts": alerts,
		"total":  total,
		"source": "cscli",
		"cached": false,
	}
	if failure != nil {
		// a failed listing is not cached, so the next request asks cscli again
		failure.apply(result)
		c.JSON(http.StatusOK, result)
		return
	}

	h.dashCache.Set(cacheKey, result, dashAlertsTTL)
	c.JSON(http.StatusOK, result)
}

// maxAlertsFetch caps how many alerts one request asks cscli for (limit + offset).
const maxAlertsFetch = 1000

// fetchAlertsCscli lists the alerts that started within rangeStr (cscli --since, validated by the caller)
// through cscli and returns the fields the UI reads, at most limit of them after skipping offset.
// cscli has no offset flag, so limit+offset alerts (at most maxAlertsFetch) are fetched and the first offset
// are dropped here; paging is best-effort, and total is the number of alerts fetched, not of all stored ones.
// failure is nil on success; otherwise it tells why the list is empty (cscli failed, timed out or printed too much).
func (h *CrowdsecHandler) fetchAlertsCscli(ctx context.Context, scenario, rangeStr string, limit, offset int) (alerts []alertView, total int, failure *softListError) {
	fetch := min(limit+offset, maxAlertsFetch)
	args := []string{"alerts", "list", "-o", "json", "--since", rangeStr}
	if scenario != "" {
		args = append(args, "-s", scenario)
	}
	args = append(args, "-l", strconv.Itoa(fetch))

	output, err := h.runCSCLI(ctx, cscliListTimeout, args...)
	if err != nil {
		logger.Log().WithError(err).Warn("Failed to list alerts via cscli")
		return []alertView{}, 0, classifySoftListError(ctx, err, msgAlertsTimedOut)
	}

	alerts, err = parseCSCLIAlerts(output, fetch)
	if err != nil {
		logger.Log().WithError(err).Warn("Failed to parse cscli alerts output")
		return []alertView{}, 0, classifySoftListError(ctx, err, msgAlertsTimedOut)
	}
	total = len(alerts)
	alerts = alerts[min(offset, total):]
	return alerts[:min(limit, len(alerts))], total, nil
}

// ExportDecisions exports decisions as downloadable CSV or JSON.
func (h *CrowdsecHandler) ExportDecisions(c *gin.Context) {
	format := strings.ToLower(c.DefaultQuery("format", "csv"))
	rangeStr := normalizeRange(c.Query("range"))
	source := strings.ToLower(c.DefaultQuery("source", "all"))

	if format != "csv" && format != "json" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid format: must be csv or json"})
		return
	}

	validSources := map[string]bool{"crowdsec": true, "waf": true, "ratelimit": true, "manual": true, "all": true}
	if !validSources[source] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid source: must be crowdsec, waf, ratelimit, manual, or all"})
		return
	}

	since, err := parseTimeRange(rangeStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var decisions []models.SecurityDecision
	q := h.DB.Where("created_at >= ?", since)
	if source != "all" {
		q = q.Where("source = ?", source)
	}
	q.Order("created_at DESC").Limit(exportMaxRows).Find(&decisions)

	ts := time.Now().UTC().Format("20060102-150405")

	switch format {
	case "csv":
		filename := fmt.Sprintf("crowdsec-decisions-%s.csv", ts)
		c.Header("Content-Type", "text/csv; charset=utf-8")
		c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%s", filename))

		w := csv.NewWriter(c.Writer)
		_ = w.Write([]string{"uuid", "ip", "action", "source", "scenario", "rule_id", "host", "country", "created_at", "expires_at"})
		for _, d := range decisions {
			_ = w.Write([]string{
				d.UUID,
				sanitizeCSVField(d.IP),
				d.Action,
				d.Source,
				sanitizeCSVField(d.Scenario),
				sanitizeCSVField(d.RuleID),
				sanitizeCSVField(d.Host),
				sanitizeCSVField(d.Country),
				d.CreatedAt.UTC().Format(time.RFC3339),
				func() string {
					if d.ExpiresAt != nil {
						return d.ExpiresAt.UTC().Format(time.RFC3339)
					}
					return ""
				}(),
			})
		}
		w.Flush()
		if err := w.Error(); err != nil {
			logger.Log().WithError(err).Warn("CSV export write error")
		}

	case "json":
		filename := fmt.Sprintf("crowdsec-decisions-%s.json", ts)
		c.Header("Content-Type", "application/json")
		c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%s", filename))
		c.JSON(http.StatusOK, decisions)
	}
}

// sqliteTimeLayouts are the layouts a time column can come back in when it is read as text.
var sqliteTimeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
}

// formatLastSeen turns an aggregated time column read as text into an RFC 3339 UTC string. An unreadable
// value yields an empty string rather than a misleading zero time.
func formatLastSeen(raw string) string {
	raw = strings.TrimSpace(raw)
	for _, layout := range sqliteTimeLayouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}
