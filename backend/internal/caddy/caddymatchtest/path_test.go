package caddymatchtest

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPathMatches(t *testing.T) {
	tests := []struct {
		name    string
		paths   []any
		request string
		matches bool
	}{
		{name: "exact path matches itself", paths: []any{"/deploy"}, request: "/deploy", matches: true},
		{name: "exact path does not match a child", paths: []any{"/deploy"}, request: "/deploy/hook", matches: false},
		{name: "exact path does not match a longer name", paths: []any{"/deploy"}, request: "/deployment", matches: false},
		{name: "wildcard matches the prefix's children", paths: []any{"/deploy/*"}, request: "/deploy/hook", matches: true},
		{name: "wildcard matches a deeper child", paths: []any{"/deploy/*"}, request: "/deploy/a/b", matches: true},
		{name: "wildcard does not match the bare prefix", paths: []any{"/deploy/*"}, request: "/deploy", matches: false},
		{name: "wildcard does not match a sibling name", paths: []any{"/deploy/*"}, request: "/deployment/x", matches: false},
		{name: "pair matches the prefix and its children", paths: []any{"/deploy", "/deploy/*"}, request: "/deploy", matches: true},
		{name: "matching is case-insensitive", paths: []any{"/deploy", "/deploy/*"}, request: "/DEPLOY/Hook", matches: true},
		{name: "root is not under a prefix", paths: []any{"/deploy", "/deploy/*"}, request: "/", matches: false},
		{name: "absent path matcher matches everything", paths: nil, request: "/anything", matches: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			match := []any{map[string]any{"host": []any{"app.example.com"}}}
			if tt.paths != nil {
				match[0] = map[string]any{"host": []any{"app.example.com"}, "path": tt.paths}
			}
			assert.Equal(t, tt.matches, PathMatches(t, match, tt.request))
		})
	}
}

func TestPathMatchesRejectsUnmodelledPattern(t *testing.T) {
	match := []any{map[string]any{"path": []any{"/a*/b"}}}
	msg := expectFatal(t, func(tb testing.TB) { PathMatches(tb, match, "/a1/b") })
	assert.Contains(t, msg, "not classified")
}

// routeConfig builds a one-server configuration from routes.
func routeConfig(t *testing.T, routes ...map[string]any) []byte {
	t.Helper()
	cfg := map[string]any{
		"apps": map[string]any{
			"http": map[string]any{
				"servers": map[string]any{"srv": map[string]any{"routes": anyList(routes)}},
			},
		},
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	return b
}

func proxyRoute(match map[string]any, dials ...string) map[string]any {
	upstreams := make([]any, 0, len(dials))
	for _, d := range dials {
		upstreams = append(upstreams, map[string]any{"dial": d})
	}
	return map[string]any{
		"match":    []any{match},
		"handle":   []any{map[string]any{"handler": "reverse_proxy", "upstreams": upstreams}},
		"terminal": true,
	}
}

func TestSelectRoute(t *testing.T) {
	cfg := routeConfig(t,
		proxyRoute(map[string]any{"host": []any{"app.example.com"}, "path": []any{"/deploy", "/deploy/*"}}, "deploy:80"),
		proxyRoute(map[string]any{"host": []any{"app.example.com"}}, "main:80"),
		proxyRoute(map[string]any{"host": []any{"*.example.com"}}, "wild:80"),
	)
	tests := []struct {
		name string
		host string
		path string
		want string
	}{
		{name: "prefix route wins over the main route", host: "app.example.com", path: "/deploy/hook", want: "deploy:80"},
		{name: "bare prefix reaches the prefix route", host: "app.example.com", path: "/deploy", want: "deploy:80"},
		{name: "sibling name falls to the main route", host: "app.example.com", path: "/deployment", want: "main:80"},
		{name: "root falls to the main route", host: "app.example.com", path: "/", want: "main:80"},
		{name: "host matching is case-insensitive", host: "APP.example.com", path: "/", want: "main:80"},
		{name: "wildcard covers one label", host: "other.example.com", path: "/x", want: "wild:80"},
		{name: "wildcard does not cover the apex", host: "example.com", path: "/x", want: ""},
		{name: "wildcard does not cover two labels", host: "a.b.example.com", path: "/x", want: ""},
		{name: "unknown host reaches no route", host: "elsewhere.test", path: "/", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, SelectRoute(t, cfg, tt.host, tt.path))
		})
	}
}

func TestSelectRouteNonTerminalFallsThrough(t *testing.T) {
	cfg := routeConfig(t,
		map[string]any{
			"match":  []any{map[string]any{"host": []any{"app.example.com"}}},
			"handle": []any{map[string]any{"handler": "headers"}},
		},
		proxyRoute(map[string]any{"host": []any{"app.example.com"}}, "main:80"),
	)
	assert.Equal(t, "main:80", SelectRoute(t, cfg, "app.example.com", "/"))
}

func TestSelectRouteSubrouteAndStaticResponse(t *testing.T) {
	nested := map[string]any{
		"match": []any{map[string]any{"host": []any{"app.example.com"}, "path": []any{"/admin/*"}}},
		"handle": []any{map[string]any{
			"handler": "static_response", "status_code": 403,
		}},
		"terminal": true,
	}
	cfg := routeConfig(t,
		map[string]any{
			"match":    []any{map[string]any{"host": []any{"app.example.com"}}},
			"handle":   []any{map[string]any{"handler": "subroute", "routes": []any{nested}}},
			"terminal": true,
		},
	)
	assert.Equal(t, "static 403", SelectRoute(t, cfg, "app.example.com", "/admin/x"))
	assert.Equal(t, "", SelectRoute(t, cfg, "app.example.com", "/public"), "a terminal route with no upstream ends the request")
}

func TestSelectRouteRejectsUnmodelledInput(t *testing.T) {
	remote := routeConfig(t, map[string]any{
		"match":  []any{map[string]any{"remote_ip": map[string]any{"ranges": []any{"10.0.0.0/8"}}}},
		"handle": []any{map[string]any{"handler": "reverse_proxy", "upstreams": []any{map[string]any{"dial": "x:1"}}}},
	})
	msg := expectFatal(t, func(tb testing.TB) { SelectRoute(tb, remote, "app.example.com", "/") })
	assert.Contains(t, msg, "not classified")

	unknownHandler := routeConfig(t, map[string]any{
		"handle": []any{map[string]any{"handler": "file_server"}},
	})
	msg = expectFatal(t, func(tb testing.TB) { SelectRoute(tb, unknownHandler, "app.example.com", "/") })
	assert.Contains(t, msg, "not classified")

	twoServers := []byte(`{"apps":{"http":{"servers":{"a":{"routes":[]},"b":{"routes":[]}}}}}`)
	msg = expectFatal(t, func(tb testing.TB) { SelectRoute(tb, twoServers, "app.example.com", "/") })
	assert.Contains(t, msg, "exactly one server")
}
