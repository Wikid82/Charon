package hosticon

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeLucide_Glyph(t *testing.T) {
	tests := []struct {
		name     string
		iconName string
		fg, bg   string
		wantName string
		wantFg   string
		wantBg   string
		wantErr  error
	}{
		{name: "valid lowercase", iconName: "gift", fg: "#ffffff", bg: "#7c3aed", wantName: "gift", wantFg: "#ffffff", wantBg: "#7c3aed"},
		{name: "hyphenated and digits", iconName: "arrow-up-2", fg: "#000000", bg: "#abcdef", wantName: "arrow-up-2", wantFg: "#000000", wantBg: "#abcdef"},
		{name: "uppercase hex lowercased", iconName: "gift", fg: "#FFFFFF", bg: "#7C3AED", wantName: "gift", wantFg: "#ffffff", wantBg: "#7c3aed"},
		{name: "name at 64 characters", iconName: strings.Repeat("a", 64), fg: "#ffffff", bg: "#000000", wantName: strings.Repeat("a", 64), wantFg: "#ffffff", wantBg: "#000000"},
		{name: "empty name", iconName: "", fg: "#ffffff", bg: "#000000", wantErr: ErrLucideName},
		{name: "uppercase name", iconName: "Gift", fg: "#ffffff", bg: "#000000", wantErr: ErrLucideName},
		{name: "leading hyphen", iconName: "-gift", fg: "#ffffff", bg: "#000000", wantErr: ErrLucideName},
		{name: "trailing hyphen", iconName: "gift-", fg: "#ffffff", bg: "#000000", wantErr: ErrLucideName},
		{name: "double hyphen", iconName: "gift--box", fg: "#ffffff", bg: "#000000", wantErr: ErrLucideName},
		{name: "path traversal", iconName: "../x", fg: "#ffffff", bg: "#000000", wantErr: ErrLucideName},
		{name: "space", iconName: "gift box", fg: "#ffffff", bg: "#000000", wantErr: ErrLucideName},
		{name: "name over 64 characters", iconName: strings.Repeat("a", 65), fg: "#ffffff", bg: "#000000", wantErr: ErrLucideName},
		{name: "short colour", iconName: "gift", fg: "#fff", bg: "#000000", wantErr: ErrColor},
		{name: "colour without hash", iconName: "gift", fg: "ffffff", bg: "#000000", wantErr: ErrColor},
		{name: "non hex colour", iconName: "gift", fg: "#gggggg", bg: "#000000", wantErr: ErrColor},
		{name: "css injection colour", iconName: "gift", fg: "red;background:url(x)", bg: "#000000", wantErr: ErrColor},
		{name: "empty background", iconName: "gift", fg: "#ffffff", bg: "", wantErr: ErrColor},
		{name: "bad background colour", iconName: "gift", fg: "#ffffff", bg: "#12345g", wantErr: ErrColor},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotName, gotFg, gotBg, err := NormalizeLucide(tt.iconName, tt.fg, tt.bg)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("NormalizeLucide(%q, %q, %q) error = %v, want %v", tt.iconName, tt.fg, tt.bg, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeLucide(%q, %q, %q) unexpected error: %v", tt.iconName, tt.fg, tt.bg, err)
			}
			if gotName != tt.wantName || gotFg != tt.wantFg || gotBg != tt.wantBg {
				t.Fatalf("NormalizeLucide = (%q, %q, %q), want (%q, %q, %q)", gotName, gotFg, gotBg, tt.wantName, tt.wantFg, tt.wantBg)
			}
		})
	}
}

func TestNormalizeEmoji_Glyph(t *testing.T) {
	const (
		zwj       = "\u200d"
		person    = "🧑"
		family    = "👨\u200d👩\u200d👧\u200d👦"
		keycap    = "1️⃣"
		englandTg = "\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F"
	)
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "single emoji", in: "🎁", want: "🎁"},
		{name: "ZWJ family", in: family, want: family},
		{name: "skin tone modifier", in: "👍🏽", want: "👍🏽"},
		{name: "flag pair", in: "🇩🇪", want: "🇩🇪"},
		{name: "tag sequence", in: englandTg, want: englandTg},
		{name: "keycap sequence", in: keycap, want: keycap},
		{name: "seven person ZWJ sequence over 32 bytes", in: strings.Repeat(person+zwj, 6) + person, want: strings.Repeat(person+zwj, 6) + person},
		{name: "leading and trailing whitespace trimmed", in: "  🎁\n", want: "🎁"},
		{name: "empty", in: "", wantErr: true},
		{name: "whitespace only", in: "   ", wantErr: true},
		{name: "plain letter", in: "a", wantErr: true},
		{name: "plain digit", in: "1", wantErr: true},
		{name: "two emoji", in: "🎁🎁", wantErr: true},
		{name: "two emoji with space", in: "🎁 🎁", wantErr: true},
		{name: "rtl override before emoji", in: "\u202e🎁", wantErr: true},
		{name: "control character after emoji", in: "🎁\u0000", wantErr: true},
		{name: "bidi isolate around emoji", in: "\u2066🎁\u2069", wantErr: true},
		{name: "zero width space before emoji", in: "\u200b🎁", wantErr: true},
		{name: "arabic letter mark before emoji", in: "\u061c🎁", wantErr: true},
		{name: "left-to-right mark after emoji", in: "🎁\u200e", wantErr: true},
		{name: "66-byte single cluster rejected", in: "🎁" + strings.Repeat("️", 20) + "́", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeEmoji(tt.in)
			if tt.wantErr {
				if !errors.Is(err, ErrEmoji) {
					t.Fatalf("NormalizeEmoji(%q) error = %v, want ErrEmoji", tt.in, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeEmoji(%q) unexpected error: %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("NormalizeEmoji(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestNormalizeEmoji_ByteLimit(t *testing.T) {
	// One cluster: U+1F381 (4 bytes) followed by 20 U+FE0F selectors (3 bytes each) is exactly 64 bytes.
	atLimit := "🎁" + strings.Repeat("️", 20)
	if len(atLimit) != 64 {
		t.Fatalf("fixture is %d bytes, want 64", len(atLimit))
	}
	if got, err := NormalizeEmoji(atLimit); err != nil || got != atLimit {
		t.Fatalf("64-byte cluster: got %q, err %v; want accepted", got, err)
	}

	// Adding one more selector makes it 67 bytes, still one cluster, so only the byte limit can reject it.
	overLimit := atLimit + "️"
	if _, err := NormalizeEmoji(overLimit); !errors.Is(err, ErrEmoji) {
		t.Fatalf("67-byte cluster: err = %v, want ErrEmoji", err)
	}
}
