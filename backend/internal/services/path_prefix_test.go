package services

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizePathPrefix(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr error
	}{
		{name: "empty means every path", raw: "", want: ""},
		{name: "whitespace only means every path", raw: "   ", want: ""},
		{name: "slash alone means every path", raw: "/", want: ""},
		{name: "double slash means every path", raw: "//", want: ""},
		{name: "simple prefix", raw: "/deploy", want: "/deploy"},
		{name: "surrounding whitespace is trimmed", raw: "  /deploy  ", want: "/deploy"},
		{name: "trailing slash is stripped", raw: "/deploy/", want: "/deploy"},
		{name: "nested prefix", raw: "/apps/deploy", want: "/apps/deploy"},
		{name: "letter case is kept", raw: "/Deploy", want: "/Deploy"},
		{name: "allowed punctuation", raw: "/a-b_c.d~e!f$g&h'i(j)k+l,m;n=o:p@q", want: "/a-b_c.d~e!f$g&h'i(j)k+l,m;n=o:p@q"},
		{name: "exactly 256 bytes is accepted", raw: "/" + strings.Repeat("a", 255), want: "/" + strings.Repeat("a", 255)},
		{name: "257 bytes is too long", raw: "/" + strings.Repeat("a", 256), wantErr: ErrPathPrefixTooLong},
		{name: "missing leading slash", raw: "deploy", wantErr: ErrPathPrefixForm},
		{name: "host and path is refused", raw: "site.example.com/deploy", wantErr: ErrPathPrefixForm},
		{name: "scheme is refused", raw: "https://example.com/deploy", wantErr: ErrPathPrefixForm},
		{name: "query is refused", raw: "/deploy?x=1", wantErr: ErrPathPrefixForm},
		{name: "fragment is refused", raw: "/deploy#top", wantErr: ErrPathPrefixForm},
		{name: "percent encoding is refused", raw: "/de%70loy", wantErr: ErrPathPrefixForm},
		{name: "wildcard is refused", raw: "/deploy*", wantErr: ErrPathPrefixForm},
		{name: "braces are refused", raw: "/{deploy}", wantErr: ErrPathPrefixForm},
		{name: "backslash is refused", raw: `/deploy\x`, wantErr: ErrPathPrefixForm},
		{name: "inner whitespace is refused", raw: "/de ploy", wantErr: ErrPathPrefixForm},
		{name: "control character is refused", raw: "/de\x01ploy", wantErr: ErrPathPrefixForm},
		{name: "non-ascii is refused", raw: "/dépl", wantErr: ErrPathPrefixForm},
		{name: "empty inner segment is refused", raw: "/a//b", wantErr: ErrPathPrefixSegments},
		{name: "dot segment is refused", raw: "/a/./b", wantErr: ErrPathPrefixSegments},
		{name: "dot-dot segment is refused", raw: "/a/../b", wantErr: ErrPathPrefixSegments},
		{name: "leading dot-dot is refused", raw: "/../b", wantErr: ErrPathPrefixSegments},
		{name: "reserved placeholder text is refused", raw: "/CHARON_SELF_HOP_SECRET_REDACTED", wantErr: ErrPathPrefixReserved},
		{name: "reserved placeholder text in lower case is refused", raw: "/charon_self_hop_secret_redacted", wantErr: ErrPathPrefixReserved},
		{name: "recovery path is refused", raw: "/emergency/security-reset", wantErr: ErrPathPrefixRecovery},
		{name: "recovery path with trailing slash is refused", raw: "/emergency/security-reset/", wantErr: ErrPathPrefixRecovery},
		{name: "recovery path in any case is refused", raw: "/EMERGENCY/Security-Reset", wantErr: ErrPathPrefixRecovery},
		{name: "path under recovery path is refused", raw: "/emergency/security-reset/more", wantErr: ErrPathPrefixRecovery},
		{name: "api recovery path is refused", raw: "/api/v1/emergency/security-reset", wantErr: ErrPathPrefixRecovery},
		{name: "prefix above recovery path is allowed", raw: "/emergency", want: "/emergency"},
		{name: "api prefix above recovery path is allowed", raw: "/api/v1/emergency", want: "/api/v1/emergency"},
		{name: "sibling of recovery path is allowed", raw: "/emergency/security-resetx", want: "/emergency/security-resetx"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizePathPrefix(tt.raw)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestPathPrefixErrorMessagesAreFixed(t *testing.T) {
	assert.EqualError(t, ErrPathPrefixForm, "path must start with / and contain only letters, digits and - . _ ~ ! $ & ' ( ) + , ; = : @ /")
	assert.EqualError(t, ErrPathPrefixSegments, `path cannot contain empty, "." or ".." segments`)
	assert.EqualError(t, ErrPathPrefixTooLong, "path must be 256 characters or fewer")
	assert.EqualError(t, ErrPathPrefixReserved, "path contains reserved text")
	assert.EqualError(t, ErrPathPrefixRecovery, "this path is reserved for Charon's emergency reset")
}
