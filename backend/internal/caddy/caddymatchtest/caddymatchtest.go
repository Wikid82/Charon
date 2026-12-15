// Package caddymatchtest is a test-only model of Caddy's matcher and subroute semantics. Import only from _test.go files.
//
// Rules modelled (Caddy docs, http.handlers.subroute and http.matchers.not):
//   - A route's match list is OR'd: the route matches when any matcher set matches. An absent or empty match list
//     matches every request.
//   - Matchers inside one set are AND'd. An empty set matches every request.
//   - not takes a list of matcher sets and is true when none of them matches.
//   - Routes in a subroute run in order. A matching route runs its handlers in order. A matching terminal route replaces
//     the rest of the chain with an empty handler (modules/caddyhttp/routes.go, Caddy v2.11), so the request ends there:
//     neither the later routes nor the outer chain run.
//   - static_response ends the request whether or not its route is terminal. It refuses the request when its status
//     is 403.
//   - reverse_proxy ends the request without refusing it.
//   - A route may carry a group. Within one walk, Caddy runs only the first matching route of each group; the matchers
//     of later routes in a group that already ran are not evaluated.
//   - vars_regexp matches one request placeholder against a pattern. The value is matched as given, with no placeholder
//     expansion, which is the behavior of Caddy v2.11.2 and later.
//
// The package does not import caddy (that would be an import cycle for caddy's internal tests). Every entry point takes
// the JSON that json.Marshal produces for a *caddy.Config or a caddy.Handler, which is also what Caddy receives.
//
// The model is strict: any matcher, expression, handler, route key or vars_regexp field it does not know fails the test,
// so a new Caddy shape must be classified on purpose before the tests accept it.
package caddymatchtest

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
)

// Probe describes one request as Caddy sees it: the connection address, the visitor address Caddy decided on, the
// country the geoip2 handler found for the visitor, and the HTTP request. Client is the zero value when the visitor is
// the connection address. Country "" means the lookup found nothing (not found or lookup error). Request is nil when a
// test checks only address and country rules; every request placeholder then resolves to "".
type Probe struct {
	Addr    netip.Addr
	Client  netip.Addr
	Country string
	Request *ProbeRequest
}

// ProbeRequest is the part of the HTTP request that vars_regexp matchers read. RequestURI is the raw request target as
// sent on the wire, query included.
type ProbeRequest struct {
	Method     string
	RequestURI string
	Header     http.Header
}

// visitor returns the address client_ip matchers judge: Client when set, otherwise the connection address.
func (p Probe) visitor() netip.Addr {
	if p.Client.IsValid() {
		return p.Client
	}
	return p.Addr
}

// countryExpression is the only expression form the charon configuration emits.
var countryExpression = regexp.MustCompile(`^\{geoip2\.country_code\} in \[\s*(?:"[A-Z]{2}"(?:\s*,\s*"[A-Z]{2}")*)?\s*\]$`)

// countryCode extracts each quoted code from a country expression.
var countryCode = regexp.MustCompile(`"([A-Z]{2})"`)

// passThroughHandlers do not decide a request on their own; the walk continues past them.
var passThroughHandlers = map[string]bool{
	"headers":    true,
	"waf":        true,
	"crowdsec":   true,
	"rate_limit": true,
	"geoip2":     true,
	"vars":       true,
	"log_append": true,
}

// chain is the per-request state of a walk through one handler chain. Caddy keeps route groups per request, so one chain
// is shared by every subroute the walk enters.
type chain struct {
	// ordered is set for a full host chain. The geoip2 ordering and X-Forwarded-For rules are checked only then.
	ordered     bool
	geoipPassed bool
	// visitorHeader is set once a headers handler has pointed X-Forwarded-For at the visitor address.
	visitorHeader bool
	// groups holds each route group whose first matching route has already run.
	groups map[string]bool
}

// newChain returns the state for one walk. ordered selects the full host chain rules.
func newChain(ordered bool) *chain {
	return &chain{ordered: ordered, groups: map[string]bool{}}
}

// HostRefuses finds the host's catch-all route (a route whose only match is {host: [...domain...]} with no path) in
// every server, walks its handlers in order, and reports whether the request is answered 403 before reverse_proxy.
// It is fatal when no such route exists or more than one does, and when the walk meets an expression matcher before the
// geoip2 handler that fills its placeholder.
func HostRefuses(t testing.TB, configJSON []byte, domain string, p Probe) bool {
	t.Helper()
	route := hostCatchAllRoute(t, decodeJSON(t, configJSON), domain)
	_, refused := runHandlers(t, listOf(t, route["handle"], "handle"), p, newChain(true))
	return refused
}

// HandlerRefuses evaluates one handler (normally an ACL or decisions subroute) on its own and reports whether it answers
// 403. The geoip2 ordering rule is not checked here; HostRefuses covers it.
func HandlerRefuses(t testing.TB, handlerJSON []byte, p Probe) bool {
	t.Helper()
	_, refused := runHandlers(t, []any{decodeJSON(t, handlerJSON)}, p, newChain(false))
	return refused
}

// MatchesAny reports whether a route's match list matches the probe. An absent or empty list matches everything.
func MatchesAny(t testing.TB, match []any, p Probe) bool {
	t.Helper()
	return matchesAny(t, match, p, newChain(false))
}

// runHandlers walks handlers in order. ended reports that a static_response or reverse_proxy finished the request;
// refused reports that the finishing response was a 403.
func runHandlers(t testing.TB, handlers []any, p Probe, c *chain) (ended, refused bool) {
	t.Helper()
	for _, raw := range handlers {
		h := asMap(t, raw, "handler")
		name, _ := h["handler"].(string)
		switch {
		case name == "static_response":
			return true, statusCode(t, h) == 403
		case name == "reverse_proxy":
			return true, false
		case name == "subroute":
			if subEnded, subRefused := runSubroute(t, h, p, c); subEnded {
				return true, subRefused
			}
		case name == "headers":
			if c.ordered && setsVisitorForwardedFor(t, h) {
				c.visitorHeader = true
			}
		case name == "geoip2":
			if enable, _ := h["enable"].(string); c.ordered && enable == "trusted_proxies" && !c.visitorHeader {
				t.Fatalf("caddymatchtest: geoip2 trusted_proxies reads X-Forwarded-For, but no headers handler set it before the lookup")
			}
			c.geoipPassed = true
		case passThroughHandlers[name]:
			// Does not decide the request.
		default:
			t.Fatalf("caddymatchtest: handler %q is not classified; add it to the model on purpose", name)
		}
	}
	return false, false
}

// runSubroute runs the routes of one subroute in order. A matching terminal route ends the request, as in Caddy. A route
// in a group that already ran a matching route is skipped without evaluating its matchers.
func runSubroute(t testing.TB, h map[string]any, p Probe, c *chain) (ended, refused bool) {
	t.Helper()
	for _, raw := range listOf(t, h["routes"], "routes") {
		r := asMap(t, raw, "route")
		checkRouteKeys(t, r)
		group := routeGroup(t, r)
		if group != "" && c.groups[group] {
			continue
		}
		if !matchesAny(t, listOf(t, r["match"], "match"), p, c) {
			continue
		}
		if group != "" {
			c.groups[group] = true
		}
		if subEnded, subRefused := runHandlers(t, listOf(t, r["handle"], "handle"), p, c); subEnded {
			return true, subRefused
		}
		if terminal, _ := r["terminal"].(bool); terminal {
			return true, false
		}
	}
	return false, false
}

// routeKeys are the route fields the model understands. Any other key fails the test.
var routeKeys = map[string]bool{"match": true, "handle": true, "terminal": true, "group": true}

// checkRouteKeys fails the test on a route field the model does not classify. Keys are checked in sorted order so the
// message is stable.
func checkRouteKeys(t testing.TB, r map[string]any) {
	t.Helper()
	keys := make([]string, 0, len(r))
	for key := range r {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !routeKeys[key] {
			t.Fatalf("caddymatchtest: route key %q is not classified; add it to the model on purpose", key)
		}
	}
}

// routeGroup returns the route's group, or "" when it has none. An empty group name means no group, as in Caddy.
func routeGroup(t testing.TB, r map[string]any) string {
	t.Helper()
	raw, present := r["group"]
	if !present {
		return ""
	}
	group, ok := raw.(string)
	if !ok {
		t.Fatalf("caddymatchtest: route group is %T, want a string", raw)
	}
	return group
}

// matchesAny reports whether a route's match list matches. An empty list means the route has no match and matches
// everything.
func matchesAny(t testing.TB, match []any, p Probe, c *chain) bool {
	t.Helper()
	if len(match) == 0 {
		return true
	}
	return anySetMatches(t, match, p, c)
}

// anySetMatches reports whether at least one set matches. An empty list matches nothing; this is what "not" needs.
func anySetMatches(t testing.TB, sets []any, p Probe, c *chain) bool {
	t.Helper()
	for _, raw := range sets {
		if matchSet(t, asMap(t, raw, "matcher set"), p, c) {
			return true
		}
	}
	return false
}

// matchSet reports whether every matcher in the set matches. Keys are validated first, in sorted order, so an unknown
// matcher fails the test whatever the other matchers return.
func matchSet(t testing.TB, set map[string]any, p Probe, c *chain) bool {
	t.Helper()
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		switch key {
		case "remote_ip", "client_ip", "not", "expression", "vars_regexp":
		default:
			t.Fatalf("caddymatchtest: matcher %q is not classified; add it to the model on purpose", key)
		}
	}
	matched := true
	for _, key := range keys {
		switch key {
		case "remote_ip":
			matched = ipRangesMatch(t, set[key], p.Addr, "remote_ip") && matched
		case "client_ip":
			matched = ipRangesMatch(t, set[key], p.visitor(), "client_ip") && matched
		case "not":
			matched = !anySetMatches(t, listOf(t, set[key], "not"), p, c) && matched
		case "expression":
			matched = expressionMatches(t, set[key], p, c) && matched
		case "vars_regexp":
			matched = varsRegexpMatches(t, set[key], p) && matched
		}
	}
	return matched
}

// ipRangesMatch reports whether addr is inside one of the ranges of a remote_ip or client_ip matcher. Only the ranges key
// is supported.
func ipRangesMatch(t testing.TB, raw any, addr netip.Addr, matcher string) bool {
	t.Helper()
	m := asMap(t, raw, matcher)
	if len(m) != 1 {
		t.Fatalf("caddymatchtest: %s supports only the ranges key, got %d keys", matcher, len(m))
	}
	addr = addr.Unmap()
	for _, rawRange := range listOf(t, m["ranges"], matcher+" ranges") {
		if parsePrefix(t, rawRange).Contains(addr) {
			return true
		}
	}
	return false
}

// expressionMatches evaluates the only supported expression form: {geoip2.country_code} in ["XX", ...]. The probe
// country is compared with each listed code; an empty list never matches.
func expressionMatches(t testing.TB, raw any, p Probe, c *chain) bool {
	t.Helper()
	expr, ok := raw.(string)
	if !ok || !countryExpression.MatchString(expr) {
		t.Fatalf("caddymatchtest: expression %v is not classified; only the country list form is modelled", raw)
	}
	if c.ordered && !c.geoipPassed {
		t.Fatalf("caddymatchtest: expression %q reached before the geoip2 handler; the placeholder would be empty", expr)
	}
	if p.Country == "" {
		return false
	}
	for _, m := range countryCode.FindAllStringSubmatch(expr, -1) {
		if m[1] == p.Country {
			return true
		}
	}
	return false
}

// varsRegexpPlaceholders are the fixed request placeholders vars_regexp may match. Header placeholders are handled by
// headerName.
var varsRegexpPlaceholders = map[string]bool{
	"{http.request.orig_uri}":       true,
	"{http.request.orig_uri.path}":  true,
	"{http.request.orig_uri.query}": true,
	"{http.request.method}":         true,
}

// varsRegexpFields are the only fields a vars_regexp matcher may carry.
var varsRegexpFields = map[string]bool{"pattern": true, "name": true}

// varsRegexpMatches reports whether the placeholder named by the single key of a vars_regexp matcher matches its pattern.
// The value is matched as given. Caddy does not expand placeholders in it (v2.11.2 and later), so neither does the model.
func varsRegexpMatches(t testing.TB, raw any, p Probe) bool {
	t.Helper()
	matchers := asMap(t, raw, "vars_regexp")
	if len(matchers) != 1 {
		t.Fatalf("caddymatchtest: vars_regexp takes one placeholder key per matcher, got %d", len(matchers))
	}
	var placeholder string
	var matcher any
	for key, value := range matchers {
		placeholder, matcher = key, value
	}
	fields := asMap(t, matcher, "vars_regexp "+placeholder)
	for field := range fields {
		if !varsRegexpFields[field] {
			t.Fatalf("caddymatchtest: vars_regexp field %q is not classified; add it to the model on purpose", field)
		}
	}
	if name, present := fields["name"]; present {
		if _, ok := name.(string); !ok {
			t.Fatalf("caddymatchtest: vars_regexp name is %T, want a string", name)
		}
	}
	pattern, ok := fields["pattern"].(string)
	if !ok {
		t.Fatalf("caddymatchtest: vars_regexp %s needs a string pattern, got %v", placeholder, fields["pattern"])
	}
	return compiledPattern(t, pattern).MatchString(requestPlaceholderValue(t, placeholder, p.Request))
}

// patternCache holds compiled vars_regexp patterns by their text.
var patternCache sync.Map

// compiledPattern returns the compiled form of a vars_regexp pattern, compiling it once per distinct text.
func compiledPattern(t testing.TB, pattern string) *regexp.Regexp {
	t.Helper()
	if cached, ok := patternCache.Load(pattern); ok {
		return cached.(*regexp.Regexp)
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatalf("caddymatchtest: vars_regexp pattern %q: %v", pattern, err)
	}
	patternCache.Store(pattern, re)
	return re
}

// requestPlaceholderValue resolves a request placeholder the way Caddy does: orig_uri is the raw request target,
// orig_uri.path the decoded path (not cleaned), orig_uri.query the raw query, and header values are joined with commas.
// A nil request resolves every placeholder to "".
func requestPlaceholderValue(t testing.TB, placeholder string, req *ProbeRequest) string {
	t.Helper()
	name, isHeader := headerName(placeholder)
	if !isHeader && !varsRegexpPlaceholders[placeholder] {
		t.Fatalf("caddymatchtest: vars_regexp placeholder %q is not classified; add it to the model on purpose", placeholder)
	}
	if req == nil {
		return ""
	}
	if isHeader {
		return strings.Join(req.Header.Values(name), ",")
	}
	switch placeholder {
	case "{http.request.method}":
		return req.Method
	case "{http.request.orig_uri}":
		return req.RequestURI
	}
	u, err := url.ParseRequestURI(req.RequestURI)
	if err != nil {
		t.Fatalf("caddymatchtest: probe request target %q: %v", req.RequestURI, err)
	}
	if placeholder == "{http.request.orig_uri.path}" {
		return u.Path
	}
	return u.RawQuery
}

// headerPlaceholderPrefix starts a {http.request.header.<Name>} placeholder.
const headerPlaceholderPrefix = "{http.request.header."

// headerName returns the header name of a {http.request.header.<Name>} placeholder. The name must be non-empty and free
// of braces and spaces.
func headerName(placeholder string) (string, bool) {
	rest, hasPrefix := strings.CutPrefix(placeholder, headerPlaceholderPrefix)
	name, closed := strings.CutSuffix(rest, "}")
	return name, hasPrefix && closed && name != "" && !strings.ContainsAny(name, "{} ")
}

// hostCatchAllRoute returns the single route whose match is exactly {host: [...domain...]} with no path.
func hostCatchAllRoute(t testing.TB, cfg any, domain string) map[string]any {
	t.Helper()
	httpApp := asMap(t, asMap(t, cfg, "config")["apps"], "apps")
	httpConf := asMap(t, httpApp["http"], "apps.http")
	servers := asMap(t, httpConf["servers"], "servers")
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)

	var found []map[string]any
	for _, name := range names {
		server := asMap(t, servers[name], "server")
		for _, raw := range listOf(t, server["routes"], "routes") {
			route := asMap(t, raw, "route")
			if isHostCatchAll(t, route, domain) {
				found = append(found, route)
			}
		}
	}
	if len(found) != 1 {
		t.Fatalf("caddymatchtest: want exactly one catch-all route for %q, found %d", domain, len(found))
	}
	return found[0]
}

// isHostCatchAll reports whether the route's only match is a host matcher naming domain, with no path matcher.
func isHostCatchAll(t testing.TB, route map[string]any, domain string) bool {
	t.Helper()
	checkRouteKeys(t, route)
	match := listOf(t, route["match"], "match")
	if len(match) != 1 {
		return false
	}
	item := asMap(t, match[0], "match item")
	if _, hasPath := item["path"]; hasPath {
		return false
	}
	for _, host := range listOf(t, item["host"], "host") {
		if s, _ := host.(string); s == domain {
			return true
		}
	}
	return false
}

// parsePrefix accepts a CIDR or a bare address (as a host-length prefix).
func parsePrefix(t testing.TB, raw any) netip.Prefix {
	t.Helper()
	s, ok := raw.(string)
	if !ok {
		t.Fatalf("caddymatchtest: range %v is not a string", raw)
	}
	if strings.Contains(s, "/") {
		prefix, err := netip.ParsePrefix(s)
		if err != nil {
			t.Fatalf("caddymatchtest: range %q: %v", s, err)
		}
		return prefix
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		t.Fatalf("caddymatchtest: range %q: %v", s, err)
	}
	return netip.PrefixFrom(addr, addr.BitLen())
}

func statusCode(t testing.TB, h map[string]any) float64 {
	t.Helper()
	code, ok := h["status_code"].(float64)
	if !ok {
		t.Fatalf("caddymatchtest: static_response without a numeric status_code: %v", h["status_code"])
	}
	return code
}

func decodeJSON(t testing.TB, data []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("caddymatchtest: decode config JSON: %v", err)
	}
	return v
}

func asMap(t testing.TB, v any, what string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("caddymatchtest: %s is %T, want an object", what, v)
	}
	return m
}

func listOf(t testing.TB, v any, what string) []any {
	t.Helper()
	if v == nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("caddymatchtest: %s is %T, want an array", what, v)
	}
	return list
}

// setsVisitorForwardedFor reports whether a headers handler sets X-Forwarded-For to the visitor address placeholder.
func setsVisitorForwardedFor(t testing.TB, h map[string]any) bool {
	t.Helper()
	request, ok := h["request"].(map[string]any)
	if !ok {
		return false
	}
	set, ok := request["set"].(map[string]any)
	if !ok {
		return false
	}
	values := listOf(t, set["X-Forwarded-For"], "X-Forwarded-For")
	return len(values) == 1 && values[0] == "{http.vars.client_ip}"
}
