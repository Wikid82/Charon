package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestProxyHostFirstDomain(t *testing.T) {
	tests := []struct {
		name    string
		domains string
		want    string
	}{
		{"single domain", "app.example.com", "app.example.com"},
		{"multiple domains keeps the first", "a.example.com,b.example.com", "a.example.com"},
		{"first is trimmed", "  a.example.com , b.example.com", "a.example.com"},
		{"wildcard first is returned as is", "*.example.com,app.example.com", "*.example.com"},
		{"blank list", "", ""},
		{"blank first entry", " ,app.example.com", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &ProxyHost{DomainNames: tt.domains}
			assert.Equal(t, tt.want, h.FirstDomain())
		})
	}
}

func TestProxyHostLaunchDomain(t *testing.T) {
	tests := []struct {
		name    string
		domains string
		want    string
	}{
		{"single domain", "app.example.com", "app.example.com"},
		{"wildcard first is skipped", "*.example.com,app.example.com", "app.example.com"},
		{"all wildcards", "*.example.com,*.other.test", ""},
		{"blank entries are skipped", " ,, app.example.com ", "app.example.com"},
		{"blank list", "", ""},
		{"first non-wildcard wins over later ones", "a.example.com,b.example.com", "a.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &ProxyHost{DomainNames: tt.domains}
			assert.Equal(t, tt.want, h.LaunchDomain())
		})
	}
}

func TestProxyHostPublicURL(t *testing.T) {
	plain := &ProxyHost{SSLForced: false}
	assert.Equal(t, "http://app.example.com", plain.PublicURL("app.example.com"))

	forced := &ProxyHost{SSLForced: true}
	assert.Equal(t, "https://app.example.com", forced.PublicURL("app.example.com"))

	// A disabled host still has a URL: callers decide whether to list it.
	disabled := &ProxyHost{Enabled: false, SSLForced: true}
	assert.Equal(t, "https://app.example.com", disabled.PublicURL("app.example.com"))
}

func TestProxyHostDisplayName(t *testing.T) {
	named := &ProxyHost{Name: "Audiobooks", DomainNames: "audio.example.com"}
	assert.Equal(t, "Audiobooks", named.DisplayName(named.FirstDomain()))

	blank := &ProxyHost{Name: "", DomainNames: "*.example.com,app.example.com"}
	assert.Equal(t, "*.example.com", blank.DisplayName(blank.FirstDomain()), "uptime falls back to the first domain")
	assert.Equal(t, "app.example.com", blank.DisplayName(blank.LaunchDomain()), "launcher falls back to the launch domain")

	empty := &ProxyHost{Name: "", DomainNames: ""}
	assert.Equal(t, "", empty.DisplayName(empty.FirstDomain()))
}

func TestProxyHostHasPathPrefix(t *testing.T) {
	assert.False(t, (&ProxyHost{}).HasPathPrefix(), "empty prefix means every path")
	assert.True(t, (&ProxyHost{PathPrefix: "/deploy"}).HasPathPrefix())
}

func TestProxyHostPublicURLWithPathPrefix(t *testing.T) {
	plain := &ProxyHost{PathPrefix: "/deploy"}
	assert.Equal(t, "http://app.example.com/deploy", plain.PublicURL("app.example.com"))

	forced := &ProxyHost{SSLForced: true, PathPrefix: "/deploy"}
	assert.Equal(t, "https://app.example.com/deploy", forced.PublicURL("app.example.com"))
}

func TestProxyHostDisplayNameWithPathPrefix(t *testing.T) {
	unnamed := &ProxyHost{DomainNames: "app.example.com", PathPrefix: "/deploy"}
	assert.Equal(t, "app.example.com/deploy", unnamed.DisplayName(unnamed.FirstDomain()), "uptime tells two hosts on one domain apart")

	named := &ProxyHost{Name: "Deploy hook", DomainNames: "app.example.com", PathPrefix: "/deploy"}
	assert.Equal(t, "Deploy hook", named.DisplayName(named.FirstDomain()), "an explicit name wins over the prefix")
}
