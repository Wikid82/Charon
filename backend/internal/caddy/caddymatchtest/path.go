package caddymatchtest

import (
	"fmt"
	"strings"
	"testing"
)

// PathMatches reports whether a route's match list matches the request path. Only the path matcher is evaluated here;
// a host matcher in a set is ignored, and SelectRoute checks the host. Sets are OR'd and an absent or empty list matches
// everything. Within a set, a path matcher is satisfied when any of its patterns matches.
//
// Patterns are modelled as Caddy evaluates them: "/x" is an exact match and "/x/*" matches "/x/" and everything below
// it, at a segment boundary ("/x/*" does not match "/x" or "/xy"). Matching is case-insensitive. Any other pattern fails
// the test.
func PathMatches(t testing.TB, match []any, path string) bool {
	t.Helper()
	if len(match) == 0 {
		return true
	}
	for _, raw := range match {
		set := asMap(t, raw, "match set")
		if pathSetMatches(t, set, path) {
			return true
		}
	}
	return false
}

// pathSetMatches reports whether one matcher set accepts the path. Keys other than host and path fail the test, so a
// route with a matcher the model does not know is never silently accepted.
func pathSetMatches(t testing.TB, set map[string]any, path string) bool {
	t.Helper()
	for key := range set {
		switch key {
		case "host", "path":
		default:
			t.Fatalf("caddymatchtest: matcher %q is not classified for path matching; add it to the model on purpose", key)
		}
	}
	raw, hasPath := set["path"]
	if !hasPath {
		return true
	}
	for _, pattern := range listOf(t, raw, "path") {
		if pathPatternMatches(t, pattern, path) {
			return true
		}
	}
	return false
}

// pathPatternMatches evaluates one Caddy path pattern against the request path, case-insensitively.
func pathPatternMatches(t testing.TB, raw any, path string) bool {
	t.Helper()
	pattern, ok := raw.(string)
	if !ok {
		t.Fatalf("caddymatchtest: path pattern %v is not a string", raw)
	}
	pattern = strings.ToLower(pattern)
	path = strings.ToLower(path)
	if base, wildcard := strings.CutSuffix(pattern, "/*"); wildcard {
		if strings.Contains(base, "*") {
			t.Fatalf("caddymatchtest: path pattern %q is not classified; only exact and /x/* forms are modelled", pattern)
		}
		return strings.HasPrefix(path, base+"/")
	}
	if strings.Contains(pattern, "*") {
		t.Fatalf("caddymatchtest: path pattern %q is not classified; only exact and /x/* forms are modelled", pattern)
	}
	return path == pattern
}

// SelectRoute returns the upstream a request for host+path reaches, by walking the single server's routes in order as
// Caddy does: the first matching route whose handlers answer the request wins. It returns the dial addresses of the
// reverse_proxy (joined with ","), "static <code>" for a static_response, or "" when no route answers (Caddy's 404).
//
// The config must contain exactly one server. Host matchers accept an exact name or a "*.suffix" wildcard that covers a
// single label, compared case-insensitively. Any matcher other than host or path fails the test, as does a handler the
// model does not know.
func SelectRoute(t testing.TB, configJSON []byte, host, path string) string {
	t.Helper()
	cfg := asMap(t, decodeJSON(t, configJSON), "config")
	httpApp := asMap(t, asMap(t, cfg["apps"], "apps")["http"], "apps.http")
	servers := asMap(t, httpApp["servers"], "servers")
	if len(servers) != 1 {
		t.Fatalf("caddymatchtest: SelectRoute needs exactly one server, got %d", len(servers))
	}
	for _, server := range servers {
		target, _ := walkRoutes(t, listOf(t, asMap(t, server, "server")["routes"], "routes"), host, path)
		return target
	}
	return ""
}

// walkRoutes applies the routes in order to one request. It returns the target of the first route that answers, and
// whether the request ended without a target (a terminal route that matched but produced no upstream).
func walkRoutes(t testing.TB, routes []any, host, path string) (target string, ended bool) {
	t.Helper()
	for _, raw := range routes {
		route := asMap(t, raw, "route")
		if !requestMatches(t, listOf(t, route["match"], "match"), host, path) {
			continue
		}
		target, ended = walkHandlers(t, listOf(t, route["handle"], "handle"), host, path)
		if target != "" || ended {
			return target, ended
		}
		if terminal, _ := route["terminal"].(bool); terminal {
			return "", true
		}
	}
	return "", false
}

// walkHandlers runs one route's handlers in order until one answers the request.
func walkHandlers(t testing.TB, handlers []any, host, path string) (target string, ended bool) {
	t.Helper()
	for _, raw := range handlers {
		h := asMap(t, raw, "handler")
		name, _ := h["handler"].(string)
		switch {
		case name == "reverse_proxy":
			return dialList(t, h), true
		case name == "static_response":
			return fmt.Sprintf("static %v", statusCode(t, h)), true
		case name == "subroute":
			if target, ended := walkRoutes(t, listOf(t, h["routes"], "routes"), host, path); target != "" || ended {
				return target, ended
			}
		case passThroughHandlers[name]:
		default:
			t.Fatalf("caddymatchtest: handler %q is not classified; add it to the model on purpose", name)
		}
	}
	return "", false
}

// requestMatches reports whether a route's match list accepts the request: sets are OR'd, and within a set the host and
// path matchers must both accept. An absent or empty list matches everything.
func requestMatches(t testing.TB, match []any, host, path string) bool {
	t.Helper()
	if len(match) == 0 {
		return true
	}
	for _, raw := range match {
		set := asMap(t, raw, "match set")
		if !hostSetMatches(t, set, host) {
			continue
		}
		if pathSetMatches(t, set, path) {
			return true
		}
	}
	return false
}

// hostSetMatches reports whether the set's host matcher, when present, accepts host.
func hostSetMatches(t testing.TB, set map[string]any, host string) bool {
	t.Helper()
	raw, ok := set["host"]
	if !ok {
		return true
	}
	for _, pattern := range listOf(t, raw, "host") {
		name, isString := pattern.(string)
		if !isString {
			t.Fatalf("caddymatchtest: host pattern %v is not a string", pattern)
		}
		if hostPatternMatches(name, host) {
			return true
		}
	}
	return false
}

// hostPatternMatches compares a host matcher entry with the request host. A "*.suffix" entry covers exactly one label.
func hostPatternMatches(pattern, host string) bool {
	pattern, host = strings.ToLower(pattern), strings.ToLower(host)
	if suffix, wildcard := strings.CutPrefix(pattern, "*"); wildcard {
		label, found := strings.CutSuffix(host, suffix)
		return found && label != "" && !strings.Contains(label, ".")
	}
	return pattern == host
}

// dialList returns the dial addresses of a reverse_proxy handler, joined with ",".
func dialList(t testing.TB, h map[string]any) string {
	t.Helper()
	var dials []string
	for _, raw := range listOf(t, h["upstreams"], "upstreams") {
		upstream := asMap(t, raw, "upstream")
		dial, ok := upstream["dial"].(string)
		if !ok {
			t.Fatalf("caddymatchtest: upstream without a string dial: %v", upstream["dial"])
		}
		dials = append(dials, dial)
	}
	return strings.Join(dials, ",")
}
