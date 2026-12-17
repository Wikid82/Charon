package caddy

import (
	"github.com/styxworks/charon/backend/internal/models"
)

// filterMode is the request filter state of one proxy host.
type filterMode int

const (
	filterModeOff     filterMode = iota // no filter handler is generated
	filterModeBlock                     // matching requests get 403 Forbidden
	filterModeMonitor                   // matching requests are recorded and continue to the next stage
)

// requestFilterMode maps the two stored flags to a filter state. The monitor flag has no effect while the filter is off.
func requestFilterMode(host *models.ProxyHost) filterMode {
	switch {
	case !host.BlockExploits:
		return filterModeOff
	case host.BlockExploitsMonitor:
		return filterModeMonitor
	default:
		return filterModeBlock
	}
}

// Keys and values written to the access log by the request filter.
const (
	filterRuleLogKey    = "charon_filter_rule"
	filterActionLogKey  = "charon_filter_action"
	filterActionBlock   = "block"
	filterActionMonitor = "monitor"
	// filterMonitorGroup holds the Monitor routes. Caddy runs only the first matching route of a group, so each request
	// records exactly one category. No other generated route uses a group.
	filterMonitorGroup = "charon_request_filter"
	// filterDenyBody is the only text a refused request receives. It names no category and no pattern.
	filterDenyBody = "Forbidden"
)

// Request placeholders the matchers read. Caddy resolves them before the request reaches the filter.
const (
	placeholderURI    = "{http.request.orig_uri}"
	placeholderPath   = "{http.request.orig_uri.path}"
	placeholderQuery  = "{http.request.orig_uri.query}"
	placeholderMethod = "{http.request.method}"
	placeholderUA     = "{http.request.header.User-Agent}"
	placeholderRef    = "{http.request.header.Referer}"
)

// requestFilterSet is one matcher set: a single placeholder and the pattern it must match.
type requestFilterSet struct {
	Placeholder string
	Pattern     string
}

// requestFilterRule is one rule category. Its sets are OR'd, and the first category that matches a request names it.
type requestFilterRule struct {
	Category string
	Sets     []requestFilterSet
}

// ch returns one character as the literal, as a percent-encoded form, or as a double-encoded form.
func ch(lit, hex string) string { return `(?:` + lit + `|%(?:25)?` + hex + `)` }

// Character tokens. Every punctuation character is built one character at a time, so any mix of literal, encoded and
// double-encoded characters matches. Multi-character tokens are concatenations of these.
var (
	tokDot       = `(?:\.|%(?:25)?2e|%c0%ae|%e0%80%ae)`
	tokSlash     = `(?:/|\\|%(?:25)?(?:2f|5c)|%c0%af|%c1%9c)`
	tokSpace     = `(?:\s|\+|%(?:25)?(?:20|09|0a|0d)|/\*\*/|%2f%2a%2a%2f)`
	tokQuote     = `(?:'|"|%(?:25)?(?:27|22))`
	tokSemi      = ch(";", "3b")
	tokPipe      = ch(`\|`, "7c")
	tokAmp       = ch("&", "26")
	tokDollar    = ch(`\$`, "24")
	tokLParen    = ch(`\(`, "28")
	tokRParen    = ch(`\)`, "29")
	tokLBrace    = ch(`\{`, "7b")
	tokBacktick  = ch("`", "60")
	tokLT        = ch("<", "3c")
	tokColon     = ch(":", "3a")
	tokEq        = ch("=", "3d")
	tokSpaces0   = `(?:` + tokSpace + `)*`
	tokSpaces1   = `(?:` + tokSpace + `)+`
	tokCommandSh = `(?:` + tokSlash + `(?:usr` + tokSlash + `)?bin` + tokSlash + `)?(?:cat|wget|curl|bash|sh|zsh|nc|ncat|netcat|id|uname|whoami|ping|nslookup|python[23]?|perl|php|powershell|cmd)`
	// tokLookupHeader matches a lookup expression in a header value, where Caddy does not percent-decode.
	tokLookupHeader = `\$\{\s*(?:jndi|lower|upper|env|sys|java|base64|::-)`
)

// requestFilterRules lists the categories in evaluation order. The first matching category answers the request.
var requestFilterRules = []requestFilterRule{
	{Category: "method", Sets: []requestFilterSet{
		{placeholderMethod, `^(?:TRACE|TRACK|DEBUG)$`},
	}},
	{Category: "null_byte", Sets: []requestFilterSet{
		{placeholderURI, `%(?:25)?00`},
	}},
	{Category: "dot_segments", Sets: []requestFilterSet{
		{placeholderURI, `(?i)` + tokDot + tokDot + tokSlash},
		{placeholderURI, `(?i)` + tokSlash + tokDot + tokDot + `(?:$|\?|#)`},
		{placeholderPath, `\.\.[/\\]|[/\\]\.\.$`},
	}},
	{Category: "sensitive_path", Sets: []requestFilterSet{
		{placeholderPath, `(?i)^(?:/[^/]+){0,2}/\.(?:env(?:\.[a-z0-9_-]+)?|git|svn|hg|bzr|htaccess|htpasswd|ds_store|aws|ssh)(?:/|$)`},
		{placeholderPath, `/etc/(?:passwd|shadow)(?:$|[^a-z])|/proc/self/|/wp-config\.php`},
	}},
	{Category: "scanner_agent", Sets: []requestFilterSet{
		{placeholderUA, `(?i)sqlmap|nikto|nmap|masscan|zgrab|nuclei|wpscan|gobuster|dirbuster|feroxbuster|fuzz faster u fool|acunetix`},
	}},
	{Category: "header_function", Sets: []requestFilterSet{
		{placeholderUA, `\(\)\s*\{`},
		{placeholderRef, `\(\)\s*\{`},
	}},
	{Category: "lookup_pattern", Sets: []requestFilterSet{
		{placeholderURI, `(?i)` + tokDollar + tokLBrace + tokSpaces0 + `(?:jndi|lower|upper|env|sys|java|base64|` + tokColon + tokColon + `-)`},
		{placeholderURI, `(?i)_memberaccess|java` + tokDot + `lang` + tokDot + `runtime`},
		{placeholderUA, `(?i)` + tokLookupHeader},
		{placeholderRef, `(?i)` + tokLookupHeader},
	}},
	{Category: "command_pattern", Sets: []requestFilterSet{
		{placeholderQuery, `(?i)(?:` + tokSemi + `|` + tokPipe + `|` + tokAmp + tokAmp + `)` + tokSpaces0 + tokCommandSh + tokSpaces1},
		{placeholderQuery, `(?i)(?:` + tokDollar + tokLParen + `|` + tokBacktick + `)` + tokSpaces0 + tokCommandSh + `(?:` + tokSpace + `|` + tokRParen + `|` + tokBacktick + `|$)`},
		{placeholderQuery, `(?i)` + tokSlash + `bin` + tokSlash + `(?:ba|z|da)?sh(?:$|[^a-z])|cmd` + tokDot + `exe|` + tokDollar + tokLBrace + `?ifs`},
	}},
	{Category: "sql_pattern", Sets: []requestFilterSet{
		{placeholderQuery, `(?i)union` + tokSpaces1 + `(?:(?:all|distinct)` + tokSpaces1 + `)?select(?:` + tokSpace + `|` + tokLParen + `|$)`},
		{placeholderQuery, `(?i)` + tokQuote + tokSpaces0 + `(?:or|and)` + tokSpaces1 + tokQuote + `?\d+` + tokQuote + `?` + tokSpaces0 + tokEq + tokSpaces0 + tokQuote + `?\d`},
		{placeholderQuery, `(?i)(?:sleep|benchmark|pg_sleep|load_file)` + tokSpaces0 + tokLParen},
		{placeholderQuery, `(?i)waitfor` + tokSpaces1 + `delay|information_schema|into` + tokSpaces1 + `(?:out|dump)file|xp_cmdshell`},
		{placeholderQuery, `(?i)` + tokSemi + tokSpaces0 + `(?:drop|truncate|alter)` + tokSpaces1 + `(?:table|database)`},
	}},
	{Category: "script_pattern", Sets: []requestFilterSet{
		{placeholderURI, `(?i)` + tokLT + tokSpaces0 + tokSlash + `?` + tokSpaces0 + `(?:script|iframe|object|embed|svg|math)`},
		{placeholderQuery, `(?i)(?:java|vb|live)script` + tokSpaces0 + tokColon},
		{placeholderQuery, `(?i)(?:` + tokSpace + `|` + tokSlash + `|` + tokQuote + `)on(?:error|load|mouseover|focus|toggle|animationstart)` + tokSpaces0 + tokEq},
		{placeholderQuery, `(?i)document` + tokDot + `cookie`},
	}},
}

// RequestFilterCategories returns the rule category names in evaluation order. The access log and the security log
// accept only these names.
func RequestFilterCategories() []string {
	names := make([]string, 0, len(requestFilterRules))
	for _, rule := range requestFilterRules {
		names = append(names, rule.Category)
	}
	return names
}

// logAppendHandler records a constant value in the access log entry.
func logAppendHandler(key, value string) map[string]any {
	return map[string]any{"handler": "log_append", "key": key, "value": value}
}

// requestFilterMatch builds the match list of one category: one vars_regexp matcher per set, OR'd by Caddy.
func requestFilterMatch(rule requestFilterRule) []map[string]any {
	match := make([]map[string]any, 0, len(rule.Sets))
	for _, set := range rule.Sets {
		match = append(match, map[string]any{
			"vars_regexp": map[string]any{
				set.Placeholder: map[string]any{"pattern": set.Pattern},
			},
		})
	}
	return match
}

// requestFilterRoute builds the route of one category for the given mode. Block refuses the request and ends the
// route. Monitor records the category and lets the request continue, inside the monitor group.
func requestFilterRoute(rule requestFilterRule, mode filterMode) map[string]any {
	match := requestFilterMatch(rule)
	if mode == filterModeMonitor {
		return map[string]any{
			"group": filterMonitorGroup,
			"match": match,
			"handle": []map[string]any{
				logAppendHandler(filterRuleLogKey, rule.Category),
				logAppendHandler(filterActionLogKey, filterActionMonitor),
			},
		}
	}
	return map[string]any{
		"match": match,
		"handle": []map[string]any{
			logAppendHandler(filterRuleLogKey, rule.Category),
			logAppendHandler(filterActionLogKey, filterActionBlock),
			{
				"handler":     "static_response",
				"status_code": 403,
				"body":        filterDenyBody,
				"headers":     map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}},
			},
		},
		"terminal": true,
	}
}

// requestFilterHandler builds the request filter subroute for filterModeBlock or filterModeMonitor. It returns nil for
// filterModeOff, which emits nothing.
func requestFilterHandler(mode filterMode) Handler {
	if mode != filterModeBlock && mode != filterModeMonitor {
		return nil
	}
	routes := make([]map[string]any, 0, len(requestFilterRules))
	for _, rule := range requestFilterRules {
		routes = append(routes, requestFilterRoute(rule, mode))
	}
	return Handler{
		"handler": "subroute",
		"routes":  routes,
	}
}
