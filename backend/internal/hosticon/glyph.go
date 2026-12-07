package hosticon

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

const (
	// maxLucideNameLen caps a Lucide icon name. The shape regex below does the rest.
	maxLucideNameLen = 64
	// maxEmojiBytes caps an emoji cluster in bytes, not runes. 64 (not 32) because a seven-person ZWJ family
	// sequence can be 35 bytes or more.
	maxEmojiBytes = 64
)

var (
	// lucideNamePattern checks only the shape of a name. The bundled icon list is checked by the browser, which
	// falls back to a letter avatar for an unknown name, so a name renamed in a later lucide-react upgrade is harmless.
	lucideNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	// colorPattern accepts either case; NormalizeLucide stores the lowercase form.
	colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

	// ErrLucideName reports a Lucide icon name outside the accepted shape.
	ErrLucideName = errors.New("invalid Lucide icon name")
	// ErrColor reports a foreground or background colour that is not #rrggbb.
	ErrColor = errors.New("invalid colour")
	// ErrEmoji reports a value that is not exactly one safe emoji grapheme cluster.
	ErrEmoji = errors.New("invalid emoji")
)

// emojiAllowedFormat lists the Unicode format and mark characters that an emoji cluster may contain: zero width
// joiner, variation selector-16, and the tag characters used by subdivision flags. Every other control, format,
// private-use or surrogate rune is refused. Keycap U+20E3 is category Me, so it is not in unicode.C at all.
func emojiAllowedFormat(r rune) bool {
	return r == '\u200d' || r == '\ufe0f' || (r >= '\U000E0020' && r <= '\U000E007F')
}

// NormalizeLucide validates a Lucide glyph reference and returns the name and both colours, with colours lowercased.
// The name is checked for shape only (R16); it is never used outside the browser's own icon lookup.
func NormalizeLucide(name, fg, bg string) (normName, normFg, normBg string, err error) {
	if len(name) > maxLucideNameLen || !lucideNamePattern.MatchString(name) {
		return "", "", "", fmt.Errorf("lucide name must be lowercase letters, digits and single hyphens, at most %d characters: %w",
			maxLucideNameLen, ErrLucideName)
	}
	if !colorPattern.MatchString(fg) {
		return "", "", "", fmt.Errorf("foreground colour must be #rrggbb: %w", ErrColor)
	}
	if !colorPattern.MatchString(bg) {
		return "", "", "", fmt.Errorf("background colour must be #rrggbb: %w", ErrColor)
	}
	return name, strings.ToLower(fg), strings.ToLower(bg), nil
}

// NormalizeEmoji validates that s is exactly one emoji grapheme cluster (R17) and returns it with surrounding
// whitespace removed. It rejects plain text, multiple clusters, bidi and other format characters, control characters,
// and anything over 64 bytes.
func NormalizeEmoji(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > maxEmojiBytes {
		return "", fmt.Errorf("emoji must be 1 to %d bytes: %w", maxEmojiBytes, ErrEmoji)
	}
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("emoji is not valid UTF-8: %w", ErrEmoji)
	}
	if uniseg.GraphemeClusterCount(s) != 1 {
		return "", fmt.Errorf("emoji must be exactly one grapheme cluster: %w", ErrEmoji)
	}
	if !containsEmojiSymbol(s) {
		return "", fmt.Errorf("emoji must contain an emoji or symbol: %w", ErrEmoji)
	}
	for _, r := range s {
		if unicode.Is(unicode.C, r) && !emojiAllowedFormat(r) {
			return "", fmt.Errorf("emoji contains a control, format or bidi character: %w", ErrEmoji)
		}
	}
	return s, nil
}

// containsEmojiSymbol reports whether s has a symbol rune (So, which includes regional indicators and pictographs) or
// ends in a keycap, so a bare letter or digit is never an emoji on its own.
func containsEmojiSymbol(s string) bool {
	if strings.HasSuffix(s, "⃣") {
		return true
	}
	for _, r := range s {
		if unicode.Is(unicode.So, r) {
			return true
		}
	}
	return false
}
