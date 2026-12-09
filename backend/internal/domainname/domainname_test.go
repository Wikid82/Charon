package domainname

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		domain  string
		wantErr bool
	}{
		{name: "plain domain", domain: "example.com", wantErr: false},
		{name: "single label", domain: "localhost", wantErr: false},
		{name: "wildcard domain", domain: "*.example.com", wantErr: false},
		{name: "hyphenated label", domain: "my-app.example.org", wantErr: false},
		{name: "docker style underscore", domain: "my_service", wantErr: false},
		{name: "punycode internationalized label", domain: "xn--bcher-kva.example", wantErr: false},
		{name: "ipv4 literal", domain: "127.0.0.1", wantErr: false},
		{name: "ipv6 literal", domain: "::1", wantErr: false},
		{name: "unicode label refused", domain: "bücher.example", wantErr: true},
		{name: "https scheme refused", domain: "https://example.com", wantErr: true},
		{name: "http scheme refused", domain: "http://example.com", wantErr: true},
		{name: "scheme with path refused", domain: "https://smftestsite.example.com/deploy", wantErr: true},
		{name: "leading slash path refused", domain: "/some/path", wantErr: true},
		{name: "path suffix refused", domain: "example.com/deploy", wantErr: true},
		{name: "trailing slash refused", domain: "example.com/", wantErr: true},
		{name: "query refused", domain: "example.com?x=1", wantErr: true},
		{name: "fragment refused", domain: "example.com#top", wantErr: true},
		{name: "port refused", domain: "example.com:8443", wantErr: true},
		{name: "userinfo refused", domain: "user@example.com", wantErr: true},
		{name: "whitespace refused", domain: "exa mple.com", wantErr: true},
		{name: "placeholder braces refused", domain: "{env.HOST}.example.com", wantErr: true},
		{name: "wildcard without suffix refused", domain: "*.", wantErr: true},
		{name: "wildcard not leading refused", domain: "www.*.example.com", wantErr: true},
		{name: "bare wildcard prefix refused", domain: "*example.com", wantErr: true},
		{name: "leading hyphen label refused", domain: "-bad.example.com", wantErr: true},
		{name: "trailing hyphen label refused", domain: "bad-.example.com", wantErr: true},
		{name: "empty label refused", domain: "a..example.com", wantErr: true},
		{name: "label too long refused", domain: strings.Repeat("a", 64) + ".example.com", wantErr: true},
		{name: "name too long refused", domain: strings.Repeat("abcdefgh.", 29) + "com", wantErr: true},
		{name: "empty refused", domain: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.domain)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestNormalizeDomain(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "lower-cased", in: "Example.COM", want: "example.com"},
		{name: "whitespace trimmed", in: "  app.example.com \t", want: "app.example.com"},
		{name: "single trailing dot stripped", in: "example.com.", want: "example.com"},
		{name: "only one trailing dot stripped", in: "example.com..", want: "example.com."},
		{name: "blank becomes empty", in: "   ", want: ""},
		{name: "lone dot becomes empty", in: ".", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, NormalizeDomain(tt.in))
		})
	}
}

func TestPathPrefixKey(t *testing.T) {
	assert.Equal(t, "/deploy", PathPrefixKey("/Deploy"), "Caddy path matching is case-insensitive")
	assert.Equal(t, "/deploy/hook", PathPrefixKey("/deploy/hook"))
	assert.Equal(t, "", PathPrefixKey(""), "no prefix keeps no key")
}
