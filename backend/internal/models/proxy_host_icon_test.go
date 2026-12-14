package models

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestIconSourceIsImage(t *testing.T) {
	assert.True(t, IconSourceSelfhst.IsImage())
	assert.True(t, IconSourceUpload.IsImage())
	assert.False(t, IconSourceLucide.IsImage())
	assert.False(t, IconSourceEmoji.IsImage())
	assert.False(t, IconSource("svg").IsImage())
}

func TestProxyHostIconValidate_ImageSources(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G'}
	tests := []struct {
		name    string
		icon    ProxyHostIcon
		wantErr bool
	}{
		{
			name:    "selfhst with data, sha and reference",
			icon:    ProxyHostIcon{Source: IconSourceSelfhst, Data: png, SHA256: testSHA256, SourceRef: "jellyfin"},
			wantErr: false,
		},
		{
			name:    "upload with data and sha",
			icon:    ProxyHostIcon{Source: IconSourceUpload, Data: png, SHA256: testSHA256},
			wantErr: false,
		},
		{
			name:    "selfhst without reference is invalid",
			icon:    ProxyHostIcon{Source: IconSourceSelfhst, Data: png, SHA256: testSHA256},
			wantErr: true,
		},
		{
			name:    "upload carrying a reference is invalid",
			icon:    ProxyHostIcon{Source: IconSourceUpload, Data: png, SHA256: testSHA256, SourceRef: "jellyfin"},
			wantErr: true,
		},
		{
			name:    "image without data is invalid",
			icon:    ProxyHostIcon{Source: IconSourceUpload, SHA256: testSHA256},
			wantErr: true,
		},
		{
			name:    "image with empty sha is invalid",
			icon:    ProxyHostIcon{Source: IconSourceUpload, Data: png},
			wantErr: true,
		},
		{
			name:    "image with short sha is invalid",
			icon:    ProxyHostIcon{Source: IconSourceUpload, Data: png, SHA256: "abc"},
			wantErr: true,
		},
		{
			name:    "image with uppercase sha is invalid",
			icon:    ProxyHostIcon{Source: IconSourceUpload, Data: png, SHA256: strings.ToUpper(testSHA256)},
			wantErr: true,
		},
		{
			name:    "image carrying lucide name is invalid",
			icon:    ProxyHostIcon{Source: IconSourceUpload, Data: png, SHA256: testSHA256, LucideName: "gift"},
			wantErr: true,
		},
		{
			name:    "image carrying colours is invalid",
			icon:    ProxyHostIcon{Source: IconSourceUpload, Data: png, SHA256: testSHA256, FgColor: "#ffffff"},
			wantErr: true,
		},
		{
			name:    "image carrying an emoji is invalid",
			icon:    ProxyHostIcon{Source: IconSourceUpload, Data: png, SHA256: testSHA256, Emoji: "🎁"},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.icon.Validate()
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestProxyHostIconValidate_LucideSource(t *testing.T) {
	valid := ProxyHostIcon{Source: IconSourceLucide, LucideName: "gift", FgColor: "#ffffff", BgColor: "#7c3aed"}
	require.NoError(t, valid.Validate())

	missingName := valid
	missingName.LucideName = ""
	assert.Error(t, missingName.Validate(), "lucide without a name")

	missingFg := valid
	missingFg.FgColor = ""
	assert.Error(t, missingFg.Validate(), "lucide without a foreground colour")

	missingBg := valid
	missingBg.BgColor = ""
	assert.Error(t, missingBg.Validate(), "lucide without a background colour")

	withData := valid
	withData.Data = []byte{1}
	assert.Error(t, withData.Validate(), "lucide carrying image bytes")

	withSHA := valid
	withSHA.SHA256 = testSHA256
	assert.Error(t, withSHA.Validate(), "lucide carrying a sha")

	withRef := valid
	withRef.SourceRef = "jellyfin"
	assert.Error(t, withRef.Validate(), "lucide carrying a selfh.st reference")

	withEmoji := valid
	withEmoji.Emoji = "🎁"
	assert.Error(t, withEmoji.Validate(), "lucide carrying an emoji")
}

func TestProxyHostIconValidate_EmojiSource(t *testing.T) {
	valid := ProxyHostIcon{Source: IconSourceEmoji, Emoji: "🎁"}
	require.NoError(t, valid.Validate())

	missing := ProxyHostIcon{Source: IconSourceEmoji}
	assert.Error(t, missing.Validate(), "emoji without a value")

	withLucide := valid
	withLucide.LucideName = "gift"
	assert.Error(t, withLucide.Validate(), "emoji carrying a lucide name")

	withColour := valid
	withColour.BgColor = "#000000"
	assert.Error(t, withColour.Validate(), "emoji carrying a colour")

	withData := valid
	withData.Data = []byte{1}
	assert.Error(t, withData.Validate(), "emoji carrying image bytes")
}

func TestProxyHostIconValidate_UnknownSource(t *testing.T) {
	icon := ProxyHostIcon{Source: IconSource("svg"), Emoji: "🎁"}
	assert.Error(t, icon.Validate())

	empty := ProxyHostIcon{}
	assert.Error(t, empty.Validate(), "empty source")
}
