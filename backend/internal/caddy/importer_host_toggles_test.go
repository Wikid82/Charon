package caddy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func togglesBool(v bool) *bool { return &v }

// TestConvertToProxyHosts_HostToggles pins how the switches an import file carries reach the created host. An absent
// key keeps the column default, so block_exploits lands in Block mode. An exported value is stored as sent, false
// included, and its JSON key is listed in SentKeys.
func TestConvertToProxyHosts_HostToggles(t *testing.T) {
	tests := []struct {
		name     string
		toggles  HostToggles
		check    func(t *testing.T, host ImportedHost)
		wantSent []string
	}{
		{
			name:    "absent block_exploits lands in Block mode",
			toggles: HostToggles{},
			check: func(t *testing.T, host ImportedHost) {
				assert.True(t, host.Host.BlockExploits)
				assert.False(t, host.Host.BlockExploitsMonitor)
			},
			wantSent: nil,
		},
		{
			name:    "block_exploits true lands in Block mode",
			toggles: HostToggles{BlockExploits: togglesBool(true)},
			check: func(t *testing.T, host ImportedHost) {
				assert.True(t, host.Host.BlockExploits)
			},
			wantSent: []string{"block_exploits"},
		},
		{
			name:    "block_exploits false lands Off",
			toggles: HostToggles{BlockExploits: togglesBool(false)},
			check: func(t *testing.T, host ImportedHost) {
				assert.False(t, host.Host.BlockExploits)
			},
			wantSent: []string{"block_exploits"},
		},
		{
			name:    "monitor is carried with block_exploits",
			toggles: HostToggles{BlockExploits: togglesBool(true), BlockExploitsMonitor: togglesBool(true)},
			check: func(t *testing.T, host ImportedHost) {
				assert.True(t, host.Host.BlockExploits)
				assert.True(t, host.Host.BlockExploitsMonitor)
			},
			wantSent: []string{"block_exploits", "block_exploits_monitor"},
		},
		{
			name: "exported false toggles are stored as sent",
			toggles: HostToggles{
				Enabled:        togglesBool(false),
				HTTP2Support:   togglesBool(false),
				HSTSEnabled:    togglesBool(false),
				HSTSSubdomains: togglesBool(false),
				WAFDisabled:    togglesBool(false),
				Application:    "plex",
			},
			check: func(t *testing.T, host ImportedHost) {
				assert.False(t, host.Host.Enabled)
				assert.False(t, host.Host.HTTP2Support)
				assert.False(t, host.Host.HSTSEnabled)
				assert.False(t, host.Host.HSTSSubdomains)
				assert.False(t, host.Host.WAFDisabled)
				assert.Equal(t, "plex", host.Host.Application)
			},
			wantSent: []string{"enabled", "http2_support", "hsts_enabled", "hsts_subdomains", "waf_disabled"},
		},
		{
			name:    "exported true toggles are set",
			toggles: HostToggles{Enabled: togglesBool(true), HTTP2Support: togglesBool(true), WAFDisabled: togglesBool(true)},
			check: func(t *testing.T, host ImportedHost) {
				assert.True(t, host.Host.Enabled)
				assert.True(t, host.Host.HTTP2Support)
				assert.True(t, host.Host.WAFDisabled)
			},
			wantSent: []string{"enabled", "http2_support", "waf_disabled"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hosts := ConvertToProxyHosts([]ParsedHost{{
				DomainNames:   "example.com",
				ForwardScheme: "http",
				ForwardHost:   "127.0.0.1",
				ForwardPort:   8080,
				Toggles:       tt.toggles,
			}})
			require.Len(t, hosts, 1)
			tt.check(t, hosts[0])
			if tt.wantSent == nil {
				assert.Empty(t, hosts[0].SentKeys)
			} else {
				assert.ElementsMatch(t, tt.wantSent, hosts[0].SentKeys)
			}
		})
	}
}

// TestConvertToProxyHosts_UnknownApplicationIsAbsent pins that an application the model does not know is not stored,
// so the column default ("none") applies, and that a known one is kept.
func TestConvertToProxyHosts_UnknownApplicationIsAbsent(t *testing.T) {
	for _, tt := range []struct{ app, want string }{
		{app: "bogus", want: ""},
		{app: "", want: ""},
		{app: "plex", want: "plex"},
		{app: "none", want: "none"},
	} {
		hosts := ConvertToProxyHosts([]ParsedHost{{
			DomainNames: "app.example.com", ForwardHost: "127.0.0.1", ForwardPort: 80,
			Toggles: HostToggles{Application: tt.app},
		}})
		require.Len(t, hosts, 1)
		assert.Equal(t, tt.want, hosts[0].Host.Application, tt.app)
	}
}

// TestHostToggles_Warnings pins the preview warnings. Only an explicit value warns, so an absent key stays quiet.
func TestHostToggles_Warnings(t *testing.T) {
	tests := []struct {
		name    string
		toggles HostToggles
		want    []string
	}{
		{name: "absent keys", toggles: HostToggles{}, want: nil},
		{name: "enabled true", toggles: HostToggles{Enabled: togglesBool(true)}, want: nil},
		{name: "enabled false", toggles: HostToggles{Enabled: togglesBool(false)}, want: []string{"Host is switched off in the file"}},
		{name: "block_exploits false", toggles: HostToggles{BlockExploits: togglesBool(false)}, want: []string{"Request filter is off in the file"}},
		{name: "block_exploits true", toggles: HostToggles{BlockExploits: togglesBool(true)}, want: nil},
		{name: "waf disabled", toggles: HostToggles{WAFDisabled: togglesBool(true)}, want: []string{"WAF is off in the file"}},
		{name: "waf enabled", toggles: HostToggles{WAFDisabled: togglesBool(false)}, want: nil},
		{name: "unknown application", toggles: HostToggles{Application: "bogus"}, want: []string{"Application is not recognised and is not imported"}},
		{name: "known application", toggles: HostToggles{Application: "plex"}, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.toggles.Warnings())
		})
	}
}
