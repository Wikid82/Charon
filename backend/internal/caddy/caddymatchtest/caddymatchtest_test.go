package caddymatchtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// fakeTB records a fatal failure instead of stopping the test. Fatalf ends the goroutine it runs on (as testing.T
// does), so expectFatal runs the evaluator on its own goroutine. Only Helper and Fatalf are ever called.
type fakeTB struct {
	testing.TB
	failed bool
	msg    string
}

func (f *fakeTB) Helper() {}

func (f *fakeTB) Fatalf(format string, args ...any) {
	f.failed = true
	f.msg = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// expectFatal runs fn against a fake TB and returns the fatal message. It fails the test when fn does not fail.
func expectFatal(t *testing.T, fn func(tb testing.TB)) string {
	t.Helper()
	fake := &fakeTB{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(fake)
	}()
	<-done
	if !fake.failed {
		t.Fatalf("expected the model to reject the input, it accepted it")
	}
	return fake.msg
}

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }

// hostConfig builds a configuration JSON with one host route for app.example.com whose handlers are given.
func hostConfig(t *testing.T, handlers ...map[string]any) []byte {
	t.Helper()
	cfg := map[string]any{
		"apps": map[string]any{
			"http": map[string]any{
				"servers": map[string]any{
					"srv": map[string]any{
						"routes": []any{
							map[string]any{
								"match":    []any{map[string]any{"host": []any{"app.example.com"}}},
								"handle":   anyList(handlers),
								"terminal": true,
							},
						},
					},
				},
			},
		},
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	return b
}

func anyList(maps []map[string]any) []any {
	out := make([]any, 0, len(maps))
	for _, m := range maps {
		out = append(out, m)
	}
	return out
}

func handlerJSON(t *testing.T, h map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatalf("marshal handler: %v", err)
	}
	return b
}

// deny403 is a static 403 response.
func deny403() map[string]any {
	return map[string]any{"handler": "static_response", "status_code": 403, "body": "denied"}
}

// denySubroute is a subroute with one terminal route that answers 403 when its match list matches.
func denySubroute(match []any) map[string]any {
	return map[string]any{
		"handler": "subroute",
		"routes": []any{
			map[string]any{
				"match":    match,
				"handle":   []any{deny403()},
				"terminal": true,
			},
		},
	}
}

func remoteIP(ranges ...string) map[string]any {
	list := make([]any, 0, len(ranges))
	for _, r := range ranges {
		list = append(list, r)
	}
	return map[string]any{"remote_ip": map[string]any{"ranges": list}}
}

func TestMatchesAny(t *testing.T) {
	tests := []struct {
		name    string
		match   []any
		probe   Probe
		matches bool
	}{
		{name: "absent match list matches everything", match: nil, probe: Probe{Addr: addr("203.0.113.9")}, matches: true},
		{name: "empty set matches everything", match: []any{map[string]any{}}, probe: Probe{Addr: addr("203.0.113.9")}, matches: true},
		{name: "remote_ip in range", match: []any{remoteIP("203.0.113.0/24")}, probe: Probe{Addr: addr("203.0.113.9")}, matches: true},
		{name: "remote_ip outside range", match: []any{remoteIP("203.0.113.0/24")}, probe: Probe{Addr: addr("198.51.100.1")}, matches: false},
		{name: "bare address is a host prefix", match: []any{remoteIP("198.51.100.7")}, probe: Probe{Addr: addr("198.51.100.7")}, matches: true},
		{name: "bare address does not match its neighbour", match: []any{remoteIP("198.51.100.7")}, probe: Probe{Addr: addr("198.51.100.8")}, matches: false},
		{name: "IPv6 range", match: []any{remoteIP("2001:db8::/32")}, probe: Probe{Addr: addr("2001:db8::1")}, matches: true},
		{name: "IPv4-mapped address matches IPv4 range", match: []any{remoteIP("10.0.0.0/8")}, probe: Probe{Addr: addr("::ffff:10.1.1.1")}, matches: true},
		{name: "IPv4 range does not match IPv6 address", match: []any{remoteIP("10.0.0.0/8")}, probe: Probe{Addr: addr("2001:db8::1")}, matches: false},
		{name: "invalid probe address matches no range", match: []any{remoteIP("0.0.0.0/0")}, probe: Probe{}, matches: false},
		{
			name:    "sets are OR'd",
			match:   []any{remoteIP("1.2.3.4"), remoteIP("203.0.113.0/24")},
			probe:   Probe{Addr: addr("203.0.113.9")},
			matches: true,
		},
		{
			name:    "matchers inside a set are AND'd",
			match:   []any{map[string]any{"remote_ip": map[string]any{"ranges": []any{"203.0.113.0/24"}}, "not": []any{remoteIP("203.0.113.9")}}},
			probe:   Probe{Addr: addr("203.0.113.9")},
			matches: false,
		},
		{
			name:    "not is true when none of its sets matches",
			match:   []any{map[string]any{"not": []any{remoteIP("10.0.0.0/8"), remoteIP("192.168.0.0/16")}}},
			probe:   Probe{Addr: addr("203.0.113.9")},
			matches: true,
		},
		{
			name:    "not is false when one of its sets matches",
			match:   []any{map[string]any{"not": []any{remoteIP("10.0.0.0/8"), remoteIP("203.0.113.0/24")}}},
			probe:   Probe{Addr: addr("203.0.113.9")},
			matches: false,
		},
		{
			name:    "empty not is true",
			match:   []any{map[string]any{"not": []any{}}},
			probe:   Probe{Addr: addr("203.0.113.9")},
			matches: true,
		},
		{
			name:    "country in list",
			match:   []any{map[string]any{"expression": `{geoip2.country_code} in ["DE", "US"]`}},
			probe:   Probe{Addr: addr("198.51.100.7"), Country: "US"},
			matches: true,
		},
		{
			name:    "country not in list",
			match:   []any{map[string]any{"expression": `{geoip2.country_code} in ["DE"]`}},
			probe:   Probe{Addr: addr("198.51.100.7"), Country: "US"},
			matches: false,
		},
		{
			name:    "empty country never matches a list",
			match:   []any{map[string]any{"expression": `{geoip2.country_code} in ["DE"]`}},
			probe:   Probe{Addr: addr("198.51.100.7")},
			matches: false,
		},
		{
			name:    "in [] never matches",
			match:   []any{map[string]any{"expression": `{geoip2.country_code} in []`}},
			probe:   Probe{Addr: addr("198.51.100.7"), Country: "US"},
			matches: false,
		},
		{
			name:    "negated in [] matches everything",
			match:   []any{map[string]any{"not": []any{map[string]any{"expression": `{geoip2.country_code} in []`}}}},
			probe:   Probe{Addr: addr("198.51.100.7"), Country: "US"},
			matches: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MatchesAny(t, tt.match, tt.probe); got != tt.matches {
				t.Fatalf("MatchesAny = %v, want %v", got, tt.matches)
			}
		})
	}
}

func TestHostRefuses(t *testing.T) {
	allowed := map[string]any{"handler": "reverse_proxy"}
	tests := []struct {
		name     string
		handlers []map[string]any
		probe    Probe
		refused  bool
	}{
		{
			name:     "pass-through handlers then reverse_proxy allow",
			handlers: []map[string]any{{"handler": "headers"}, {"handler": "crowdsec"}, {"handler": "waf"}, {"handler": "rate_limit"}, {"handler": "vars"}, allowed},
			probe:    Probe{Addr: addr("203.0.113.9")},
			refused:  false,
		},
		{
			name:     "subroute that refuses this address",
			handlers: []map[string]any{denySubroute([]any{remoteIP("203.0.113.0/24")}), allowed},
			probe:    Probe{Addr: addr("203.0.113.9")},
			refused:  true,
		},
		{
			name:     "subroute that does not match lets the chain continue",
			handlers: []map[string]any{denySubroute([]any{remoteIP("203.0.113.0/24")}), allowed},
			probe:    Probe{Addr: addr("198.51.100.1")},
			refused:  false,
		},
		{
			name: "non-terminal 403 route still refuses",
			handlers: []map[string]any{{
				"handler": "subroute",
				"routes": []any{map[string]any{
					"match":  []any{remoteIP("203.0.113.0/24")},
					"handle": []any{deny403()},
				}},
			}, allowed},
			probe:   Probe{Addr: addr("203.0.113.9")},
			refused: true,
		},
		{
			name: "static_response with a non-403 status ends the chain without refusing",
			handlers: []map[string]any{
				{"handler": "static_response", "status_code": 200},
				allowed,
			},
			probe:   Probe{Addr: addr("203.0.113.9")},
			refused: false,
		},
		{
			name: "matching terminal route stops only its subroute",
			handlers: []map[string]any{
				{
					"handler": "subroute",
					"routes": []any{
						map[string]any{"match": []any{remoteIP("203.0.113.0/24")}, "handle": []any{map[string]any{"handler": "vars"}}, "terminal": true},
						map[string]any{"handle": []any{deny403()}},
					},
				},
				allowed,
			},
			probe:   Probe{Addr: addr("203.0.113.9")},
			refused: false,
		},
		{
			name: "geoip2 precedes the country list; a listed country is refused",
			handlers: []map[string]any{
				{"handler": "geoip2", "enable": "strict"},
				denySubroute([]any{map[string]any{"expression": `{geoip2.country_code} in ["RU"]`}}),
				allowed,
			},
			probe:   Probe{Addr: addr("198.51.100.7"), Country: "RU"},
			refused: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := HostRefuses(t, hostConfig(t, tt.handlers...), "app.example.com", tt.probe)
			if got != tt.refused {
				t.Fatalf("HostRefuses = %v, want %v", got, tt.refused)
			}
		})
	}
}

func TestHandlerRefuses(t *testing.T) {
	block := denySubroute([]any{remoteIP("1.2.3.4")})
	if !HandlerRefuses(t, handlerJSON(t, block), Probe{Addr: addr("1.2.3.4")}) {
		t.Fatalf("listed address must be refused")
	}
	if HandlerRefuses(t, handlerJSON(t, block), Probe{Addr: addr("203.0.113.9")}) {
		t.Fatalf("unlisted address must not be refused")
	}
}

// oldTwoSetBlockList is the shape that refused every non-admin visitor (F9): the block set and the admin exclusion are
// two sets, which Caddy ORs.
func oldTwoSetBlockList() map[string]any {
	return denySubroute([]any{
		remoteIP("1.2.3.0/24"),
		map[string]any{"not": []any{remoteIP("10.0.0.0/8")}},
	})
}

// newOneSetBlockList is the shape after the fix: one set, the admin exclusion inside its not.
func newOneSetBlockList() map[string]any {
	return denySubroute([]any{
		map[string]any{
			"remote_ip": map[string]any{"ranges": []any{"1.2.3.0/24"}},
			"not":       []any{remoteIP("10.0.0.0/8")},
		},
	})
}

// TestOldTwoSetShapeIsCaught proves the model would fail a semantic table on the F9 shape: the unlisted address is
// refused by the old shape, so a table that expects it to be allowed fails.
func TestOldTwoSetShapeIsCaught(t *testing.T) {
	unlisted := Probe{Addr: addr("203.0.113.9")}
	if !HandlerRefuses(t, handlerJSON(t, oldTwoSetBlockList()), unlisted) {
		t.Fatalf("old two-set shape must refuse an unlisted address; the self-test would not catch it")
	}
	if HandlerRefuses(t, handlerJSON(t, newOneSetBlockList()), unlisted) {
		t.Fatalf("one-set shape must allow an unlisted address")
	}
	if HandlerRefuses(t, handlerJSON(t, newOneSetBlockList()), Probe{Addr: addr("10.1.1.1")}) {
		t.Fatalf("one-set shape must allow an admin address")
	}
	if !HandlerRefuses(t, handlerJSON(t, newOneSetBlockList()), Probe{Addr: addr("1.2.3.4")}) {
		t.Fatalf("one-set shape must refuse a listed non-admin address")
	}
	// The same unlisted probe must also be caught through a whole host chain.
	host := hostConfig(t, oldTwoSetBlockList(), map[string]any{"handler": "reverse_proxy"})
	if !HostRefuses(t, host, "app.example.com", unlisted) {
		t.Fatalf("old two-set shape must refuse through HostRefuses as well")
	}
}

func TestHostRefusesFailsOnUnknownShapes(t *testing.T) {
	tests := []struct {
		name    string
		config  []byte
		domain  string
		probe   Probe
		message string
	}{
		{
			name:    "unknown matcher",
			config:  hostConfig(t, denySubroute([]any{map[string]any{"path": []any{"/x"}}}), map[string]any{"handler": "reverse_proxy"}),
			domain:  "app.example.com",
			message: "matcher \"path\"",
		},
		{
			name:    "unknown expression",
			config:  hostConfig(t, denySubroute([]any{map[string]any{"expression": `{http.request.uri} == "/"`}}), map[string]any{"handler": "reverse_proxy"}),
			domain:  "app.example.com",
			message: "not classified",
		},
		{
			name:    "unknown handler",
			config:  hostConfig(t, map[string]any{"handler": "encode"}, map[string]any{"handler": "reverse_proxy"}),
			domain:  "app.example.com",
			message: "handler \"encode\"",
		},
		{
			name:    "unknown key on remote_ip",
			config:  hostConfig(t, denySubroute([]any{map[string]any{"remote_ip": map[string]any{"ranges": []any{"1.2.3.4"}, "forwarded": true}}}), map[string]any{"handler": "reverse_proxy"}),
			domain:  "app.example.com",
			message: "ranges key",
		},
		{
			name:    "no catch-all route for the domain",
			config:  hostConfig(t, map[string]any{"handler": "reverse_proxy"}),
			domain:  "other.example.com",
			message: "exactly one catch-all route",
		},
		{
			name: "two catch-all routes for the domain",
			config: func() []byte {
				route := map[string]any{
					"match":  []any{map[string]any{"host": []any{"app.example.com"}}},
					"handle": []any{map[string]any{"handler": "reverse_proxy"}},
				}
				cfg := map[string]any{"apps": map[string]any{"http": map[string]any{"servers": map[string]any{
					"a": map[string]any{"routes": []any{route}},
					"b": map[string]any{"routes": []any{route}},
				}}}}
				b, _ := json.Marshal(cfg)
				return b
			}(),
			domain:  "app.example.com",
			message: "found 2",
		},
		{
			name: "expression reached before geoip2",
			config: hostConfig(t,
				denySubroute([]any{map[string]any{"expression": `{geoip2.country_code} in ["RU"]`}}),
				map[string]any{"handler": "geoip2", "enable": "strict"},
				map[string]any{"handler": "reverse_proxy"},
			),
			domain:  "app.example.com",
			message: "before the geoip2 handler",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := expectFatal(t, func(tb testing.TB) {
				HostRefuses(tb, tt.config, tt.domain, Probe{Addr: addr("198.51.100.7"), Country: "RU"})
			})
			if !strings.Contains(msg, tt.message) {
				t.Fatalf("fatal message %q does not contain %q", msg, tt.message)
			}
		})
	}
}

func TestHandlerRefusesFailsOnUnknownHandler(t *testing.T) {
	msg := expectFatal(t, func(tb testing.TB) {
		HandlerRefuses(tb, []byte(`{"handler":"rewrite"}`), Probe{Addr: addr("1.2.3.4")})
	})
	if !strings.Contains(msg, "handler \"rewrite\"") {
		t.Fatalf("unexpected fatal message %q", msg)
	}
}

// TestHelperGuardsFailOnMalformedInput checks that each helper stops the test on input it cannot model and accepts
// the shapes Caddy emits.
func TestHelperGuardsFailOnMalformedInput(t *testing.T) {
	const wantFatal = "caddymatchtest"
	fatalCases := map[string]func(tb testing.TB){
		"isHostCatchAll: match item is not an object": func(tb testing.TB) {
			isHostCatchAll(tb, map[string]any{"match": []any{"bad"}}, "app.example.com")
		},
		"isHostCatchAll: host list is not an array": func(tb testing.TB) {
			isHostCatchAll(tb, map[string]any{"match": []any{map[string]any{"host": "app.example.com"}}}, "app.example.com")
		},
		"parsePrefix: non-string range": func(tb testing.TB) {
			parsePrefix(tb, 42)
		},
		"parsePrefix: malformed CIDR": func(tb testing.TB) {
			parsePrefix(tb, "192.0.2.0/99")
		},
		"parsePrefix: malformed bare address": func(tb testing.TB) {
			parsePrefix(tb, "not-an-address")
		},
		"statusCode: missing status": func(tb testing.TB) {
			statusCode(tb, map[string]any{})
		},
		"decodeJSON: invalid JSON": func(tb testing.TB) {
			decodeJSON(tb, []byte("{"))
		},
		"asMap: not an object": func(tb testing.TB) {
			asMap(tb, []any{}, "value")
		},
		"listOf: not an array": func(tb testing.TB) {
			listOf(tb, "text", "value")
		},
	}
	for name, fn := range fatalCases {
		t.Run(name, func(t *testing.T) {
			msg := expectFatal(t, fn)
			assert.Contains(t, msg, wantFatal)
		})
	}

	t.Run("accepts well-formed shapes", func(t *testing.T) {
		assert.True(t, isHostCatchAll(t, map[string]any{"match": []any{map[string]any{"host": []any{"app.example.com"}}}}, "app.example.com"))
		assert.False(t, isHostCatchAll(t, map[string]any{"match": []any{map[string]any{"host": []any{42}}}}, "app.example.com"))
		assert.False(t, isHostCatchAll(t, map[string]any{"match": []any{map[string]any{"host": []any{"app.example.com"}}, map[string]any{}}}, "app.example.com"))
		assert.False(t, isHostCatchAll(t, map[string]any{"match": []any{map[string]any{"host": []any{"app.example.com"}, "path": []any{"/x"}}}}, "app.example.com"))
		assert.Equal(t, netip.MustParsePrefix("192.0.2.0/24"), parsePrefix(t, "192.0.2.0/24"))
		assert.Equal(t, netip.MustParsePrefix("192.0.2.1/32"), parsePrefix(t, "192.0.2.1"))
		assert.Equal(t, float64(403), statusCode(t, map[string]any{"status_code": float64(403)}))
		assert.Equal(t, map[string]any{"a": "b"}, decodeJSON(t, []byte(`{"a":"b"}`)))
		assert.Equal(t, map[string]any{}, asMap(t, map[string]any{}, "value"))
		assert.Nil(t, listOf(t, nil, "value"))
		assert.Equal(t, []any{"x"}, listOf(t, []any{"x"}, "value"))
	})
}

// varsRegexpMatch builds a match set with one vars_regexp matcher for placeholder and pattern.
func varsRegexpMatch(placeholder, pattern string) map[string]any {
	return map[string]any{"vars_regexp": map[string]any{placeholder: map[string]any{"pattern": pattern}}}
}

// subroute builds a subroute handler from its routes.
func subroute(routes ...map[string]any) map[string]any {
	return map[string]any{"handler": "subroute", "routes": anyList(routes)}
}

func TestVarsRegexpMatchesRequestPlaceholders(t *testing.T) {
	req := &ProbeRequest{
		Method:     "POST",
		RequestURI: "/a%2Fb/../x?id=1+union&q=%27",
		Header:     http.Header{"X-Test": {"alpha", "beta"}},
	}
	tests := []struct {
		name        string
		placeholder string
		pattern     string
		request     *ProbeRequest
		matches     bool
	}{
		{name: "orig_uri includes the raw query", placeholder: "{http.request.orig_uri}", pattern: `\?id=1\+union`, request: req, matches: true},
		{name: "orig_uri keeps percent-encoding", placeholder: "{http.request.orig_uri}", pattern: `%2F`, request: req, matches: true},
		{name: "orig_uri does not decode", placeholder: "{http.request.orig_uri}", pattern: `a/b`, request: req, matches: false},
		{name: "path is decoded once and not cleaned", placeholder: "{http.request.orig_uri.path}", pattern: `^/a/b/\.\./x$`, request: req, matches: true},
		{name: "path excludes the query", placeholder: "{http.request.orig_uri.path}", pattern: `\?`, request: req, matches: false},
		{name: "query is raw", placeholder: "{http.request.orig_uri.query}", pattern: `q=%27$`, request: req, matches: true},
		{name: "query is not decoded", placeholder: "{http.request.orig_uri.query}", pattern: `q='`, request: req, matches: false},
		{name: "method", placeholder: "{http.request.method}", pattern: `^POST$`, request: req, matches: true},
		{name: "header values are joined with commas", placeholder: "{http.request.header.X-Test}", pattern: `^alpha,beta$`, request: req, matches: true},
		{name: "header name is case-insensitive", placeholder: "{http.request.header.x-TEST}", pattern: `^alpha`, request: req, matches: true},
		{name: "missing header is empty", placeholder: "{http.request.header.X-Missing}", pattern: `^$`, request: req, matches: true},
		{name: "empty value never matches a non-empty pattern", placeholder: "{http.request.header.X-Missing}", pattern: `.`, request: req, matches: false},
		{name: "nil request resolves to empty", placeholder: "{http.request.orig_uri}", pattern: `^$`, request: nil, matches: true},
		{name: "nil request has no content to match", placeholder: "{http.request.method}", pattern: `.`, request: nil, matches: false},
		{name: "nil request resolves headers to empty", placeholder: "{http.request.header.X-Test}", pattern: `^$`, request: nil, matches: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			match := []any{varsRegexpMatch(tt.placeholder, tt.pattern)}
			got := MatchesAny(t, match, Probe{Addr: addr("203.0.113.9"), Request: tt.request})
			if got != tt.matches {
				t.Fatalf("MatchesAny = %v, want %v", got, tt.matches)
			}
		})
	}
}

func TestVarsRegexpValueIsNotExpanded(t *testing.T) {
	// A request target that contains a placeholder-shaped sequence is matched literally. Expansion would turn it into GET.
	req := &ProbeRequest{Method: "GET", RequestURI: "/{http.request.method}"}
	literal := []any{varsRegexpMatch("{http.request.orig_uri}", `/\{http\.request\.method\}$`)}
	assert.True(t, MatchesAny(t, literal, Probe{Addr: addr("203.0.113.9"), Request: req}))
	expanded := []any{varsRegexpMatch("{http.request.orig_uri}", `/GET$`)}
	assert.False(t, MatchesAny(t, expanded, Probe{Addr: addr("203.0.113.9"), Request: req}))
}

func TestVarsRegexpAcceptsNameField(t *testing.T) {
	match := []any{map[string]any{"vars_regexp": map[string]any{
		"{http.request.orig_uri.path}": map[string]any{"pattern": "^/x", "name": "path_check"},
	}}}
	req := &ProbeRequest{Method: "GET", RequestURI: "/x"}
	assert.True(t, MatchesAny(t, match, Probe{Addr: addr("203.0.113.9"), Request: req}))
}

func TestVarsRegexpFailsOnUnmodelledShapes(t *testing.T) {
	req := &ProbeRequest{Method: "GET", RequestURI: "/x"}
	tests := []struct {
		name    string
		raw     any
		probe   Probe
		message string
	}{
		{
			name:    "unknown placeholder",
			raw:     map[string]any{"{http.vars.client_ip}": map[string]any{"pattern": "."}},
			probe:   Probe{Request: req},
			message: "placeholder \"{http.vars.client_ip}\" is not classified",
		},
		{
			name:    "two placeholder keys in one matcher",
			raw:     map[string]any{"{http.request.method}": map[string]any{"pattern": "."}, "{http.request.orig_uri}": map[string]any{"pattern": "."}},
			probe:   Probe{Request: req},
			message: "takes one placeholder key per matcher, got 2",
		},
		{
			name:    "field other than pattern and name",
			raw:     map[string]any{"{http.request.method}": map[string]any{"pattern": "GET", "ignore_case": true}},
			probe:   Probe{Request: req},
			message: "field \"ignore_case\" is not classified",
		},
		{
			name:    "missing pattern",
			raw:     map[string]any{"{http.request.method}": map[string]any{"name": "method"}},
			probe:   Probe{Request: req},
			message: "needs a string pattern",
		},
		{
			name:    "non-string pattern",
			raw:     map[string]any{"{http.request.method}": map[string]any{"pattern": 3}},
			probe:   Probe{Request: req},
			message: "needs a string pattern",
		},
		{
			name:    "non-string name",
			raw:     map[string]any{"{http.request.method}": map[string]any{"pattern": "GET", "name": 3}},
			probe:   Probe{Request: req},
			message: "name is int",
		},
		{
			name:    "pattern does not compile",
			raw:     map[string]any{"{http.request.method}": map[string]any{"pattern": "("}},
			probe:   Probe{Request: req},
			message: "vars_regexp pattern \"(\"",
		},
		{
			name:    "header placeholder with an empty name",
			raw:     map[string]any{"{http.request.header.}": map[string]any{"pattern": "."}},
			probe:   Probe{Request: req},
			message: "placeholder \"{http.request.header.}\" is not classified",
		},
		{
			name:    "header placeholder with a space in the name",
			raw:     map[string]any{"{http.request.header.X Y}": map[string]any{"pattern": "."}},
			probe:   Probe{Request: req},
			message: "is not classified",
		},
		{
			name:    "header placeholder without a closing brace",
			raw:     map[string]any{"{http.request.header.X-Test": map[string]any{"pattern": "."}},
			probe:   Probe{Request: req},
			message: "is not classified",
		},
		{
			name:    "matcher is not an object",
			raw:     "{http.request.method}",
			probe:   Probe{Request: req},
			message: "vars_regexp is string",
		},
		{
			name:    "placeholder value is not an object",
			raw:     map[string]any{"{http.request.method}": []any{}},
			probe:   Probe{Request: req},
			message: "vars_regexp {http.request.method} is []interface {}",
		},
		{
			name:    "request target is not a valid URI",
			raw:     map[string]any{"{http.request.orig_uri.path}": map[string]any{"pattern": "."}},
			probe:   Probe{Request: &ProbeRequest{RequestURI: "no-leading-slash"}},
			message: "probe request target \"no-leading-slash\"",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			match := []any{map[string]any{"vars_regexp": tt.raw}}
			msg := expectFatal(t, func(tb testing.TB) {
				MatchesAny(tb, match, tt.probe)
			})
			assert.Contains(t, msg, tt.message)
		})
	}
}

func TestHeaderNameParsesOnlyNamedHeaderPlaceholders(t *testing.T) {
	name, ok := headerName("{http.request.header.X-Forwarded-For}")
	assert.True(t, ok)
	assert.Equal(t, "X-Forwarded-For", name)

	for _, placeholder := range []string{
		"{http.request.header.}",
		"{http.request.header.a b}",
		"{http.request.header.a{b}",
		"{http.request.header.a",
		"{http.request.orig_uri}",
		"{http.request.header}",
	} {
		_, ok := headerName(placeholder)
		assert.False(t, ok, "placeholder %q must not parse as a header", placeholder)
	}
}

func TestCompiledPatternIsCachedByText(t *testing.T) {
	first := compiledPattern(t, `^/cache-check$`)
	second := compiledPattern(t, `^/cache-check$`)
	assert.Same(t, first, second)
}

func TestSubrouteGroupFirstMatchWins(t *testing.T) {
	probe := Probe{Addr: addr("203.0.113.9"), Request: &ProbeRequest{Method: "GET", RequestURI: "/a"}}
	// The second route would refuse if it ran. Its path matcher is not a modelled matcher, so a fatal would also show it
	// was evaluated; the walk must skip it without evaluating anything.
	grouped := subroute(
		map[string]any{
			"group":  "charon_test",
			"match":  []any{varsRegexpMatch("{http.request.orig_uri}", "^/a")},
			"handle": []any{map[string]any{"handler": "vars"}},
		},
		map[string]any{
			"group":    "charon_test",
			"match":    []any{map[string]any{"path": []any{"/never-evaluated"}}},
			"handle":   []any{deny403()},
			"terminal": true,
		},
	)
	assert.False(t, HandlerRefuses(t, handlerJSON(t, grouped), probe))
}

func TestSubrouteGroupRunsLaterRouteWhenEarlierDidNotMatch(t *testing.T) {
	grouped := subroute(
		map[string]any{
			"group":  "charon_test",
			"match":  []any{varsRegexpMatch("{http.request.orig_uri}", "^/b")},
			"handle": []any{map[string]any{"handler": "vars"}},
		},
		map[string]any{
			"group":    "charon_test",
			"match":    []any{varsRegexpMatch("{http.request.orig_uri}", "^/a")},
			"handle":   []any{deny403()},
			"terminal": true,
		},
	)
	probe := Probe{Addr: addr("203.0.113.9"), Request: &ProbeRequest{Method: "GET", RequestURI: "/a"}}
	assert.True(t, HandlerRefuses(t, handlerJSON(t, grouped), probe))
}

func TestSubrouteUngroupedRoutesAllRun(t *testing.T) {
	ungrouped := subroute(
		map[string]any{
			"match":  []any{varsRegexpMatch("{http.request.orig_uri}", "^/a")},
			"handle": []any{map[string]any{"handler": "vars"}},
		},
		map[string]any{
			"match":    []any{varsRegexpMatch("{http.request.orig_uri}", "^/a")},
			"handle":   []any{deny403()},
			"terminal": true,
		},
	)
	probe := Probe{Addr: addr("203.0.113.9"), Request: &ProbeRequest{Method: "GET", RequestURI: "/a"}}
	assert.True(t, HandlerRefuses(t, handlerJSON(t, ungrouped), probe))
}

func TestHostGroupStateSpansSubroutes(t *testing.T) {
	// The first subroute runs a grouped route that matches and does not end the request. The second subroute's grouped
	// route belongs to the same group, so it is skipped for this request.
	firstSub := subroute(map[string]any{
		"group":  "charon_test",
		"handle": []any{map[string]any{"handler": "vars"}},
	})
	secondSub := func(group string) map[string]any {
		route := map[string]any{
			"match":    []any{map[string]any{"path": []any{"/never-evaluated"}}},
			"handle":   []any{deny403()},
			"terminal": true,
		}
		if group != "" {
			route["group"] = group
		}
		return subroute(route)
	}
	probe := Probe{Addr: addr("203.0.113.9")}

	grouped := hostConfig(t, firstSub, secondSub("charon_test"), map[string]any{"handler": "reverse_proxy"})
	assert.False(t, HostRefuses(t, grouped, "app.example.com", probe))

	ungrouped := hostConfig(t, firstSub, secondSub(""), map[string]any{"handler": "reverse_proxy"})
	msg := expectFatal(t, func(tb testing.TB) {
		HostRefuses(tb, ungrouped, "app.example.com", probe)
	})
	assert.Contains(t, msg, "matcher \"path\"")
}

func TestRouteKeysAndGroupShapesFailWhenUnmodelled(t *testing.T) {
	probe := Probe{Addr: addr("203.0.113.9")}
	tests := []struct {
		name    string
		route   map[string]any
		message string
	}{
		{
			name:    "unknown route key",
			route:   map[string]any{"priority": 1, "handle": []any{map[string]any{"handler": "vars"}}},
			message: "route key \"priority\" is not classified",
		},
		{
			name:    "group is not a string",
			route:   map[string]any{"group": 7, "handle": []any{map[string]any{"handler": "vars"}}},
			message: "route group is float64, want a string",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := subroute(tt.route)
			msg := expectFatal(t, func(tb testing.TB) {
				HandlerRefuses(tb, handlerJSON(t, handler), probe)
			})
			assert.Contains(t, msg, tt.message)
		})
	}
}

func TestHostCatchAllRouteRejectsUnknownRouteKey(t *testing.T) {
	cfg := []byte(`{"apps":{"http":{"servers":{"srv":{"routes":[{` +
		`"match":[{"host":["app.example.com"]}],` +
		`"handle":[{"handler":"reverse_proxy"}],` +
		`"@id":"app"}]}}}}}`)
	msg := expectFatal(t, func(tb testing.TB) {
		HostRefuses(tb, cfg, "app.example.com", Probe{Addr: addr("203.0.113.9")})
	})
	assert.Contains(t, msg, "route key \"@id\" is not classified")
}
