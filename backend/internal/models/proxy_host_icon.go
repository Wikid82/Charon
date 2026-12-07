package models

import (
	"fmt"
	"time"
)

// IconSource says which kind of icon a ProxyHostIcon row holds and which columns are filled.
type IconSource string

const (
	// IconSourceSelfhst is a selfh.st library icon: image bytes plus the library reference.
	IconSourceSelfhst IconSource = "selfhst"
	// IconSourceUpload is an uploaded image: image bytes only.
	IconSourceUpload IconSource = "upload"
	// IconSourceLucide is a Lucide symbol drawn by the browser from its own bundle: name and two colours.
	IconSourceLucide IconSource = "lucide"
	// IconSourceEmoji is a single emoji drawn as text: the emoji only.
	IconSourceEmoji IconSource = "emoji"
)

// IsImage reports whether the source stores PNG bytes that Charon encoded itself (see internal/hosticon).
func (s IconSource) IsImage() bool {
	return s == IconSourceSelfhst || s == IconSourceUpload
}

// ProxyHostIcon is the launcher icon for one proxy host. Image sources hold a PNG that Charon encoded itself; the
// original upload or download is never stored. Glyph sources hold only text that the browser draws.
type ProxyHostIcon struct {
	ID          uint       `json:"-" gorm:"primaryKey"`
	UUID        string     `json:"-" gorm:"uniqueIndex;not null"` // server-side identity only; never sent to clients
	ProxyHostID uint       `json:"-" gorm:"uniqueIndex;not null"`
	ProxyHost   *ProxyHost `json:"-" gorm:"foreignKey:ProxyHostID;constraint:OnDelete:CASCADE"`
	Source      IconSource `json:"-" gorm:"size:16;not null"`
	Data        []byte     `json:"-" gorm:"type:blob"`             // image sources only; NULL otherwise
	SHA256      string     `json:"-" gorm:"column:sha256;size:64"` // hex of Data; ETag and cache-busting version; "" for glyphs
	SourceRef   string     `json:"-" gorm:"size:64"`               // selfh.st reference; "" otherwise
	LucideName  string     `json:"-" gorm:"size:64"`               // lucide only
	FgColor     string     `json:"-" gorm:"size:7"`                // lucide only, "#rrggbb" lowercase
	BgColor     string     `json:"-" gorm:"size:7"`                // lucide only, "#rrggbb" lowercase
	Emoji       string     `json:"-" gorm:"size:64"`               // emoji only, one grapheme cluster
	CreatedAt   time.Time  `json:"-"`
	UpdatedAt   time.Time  `json:"-"`
}

// Validate checks that exactly the columns of Source are filled (shape only; content rules live in internal/hosticon).
func (i *ProxyHostIcon) Validate() error {
	switch i.Source {
	case IconSourceSelfhst:
		if err := i.requireImage(); err != nil {
			return err
		}
		if i.SourceRef == "" {
			return fmt.Errorf("selfhst icon needs a source reference")
		}
		return i.requireNoGlyph()
	case IconSourceUpload:
		if err := i.requireImage(); err != nil {
			return err
		}
		if i.SourceRef != "" {
			return fmt.Errorf("upload icon must not carry a source reference")
		}
		return i.requireNoGlyph()
	case IconSourceLucide:
		if i.LucideName == "" || i.FgColor == "" || i.BgColor == "" {
			return fmt.Errorf("lucide icon needs a name and two colours")
		}
		if len(i.Data) != 0 || i.SHA256 != "" || i.SourceRef != "" || i.Emoji != "" {
			return fmt.Errorf("lucide icon must not carry image or emoji columns")
		}
		return nil
	case IconSourceEmoji:
		if i.Emoji == "" {
			return fmt.Errorf("emoji icon needs an emoji")
		}
		if len(i.Data) != 0 || i.SHA256 != "" || i.SourceRef != "" || i.LucideName != "" || i.FgColor != "" || i.BgColor != "" {
			return fmt.Errorf("emoji icon must not carry image or lucide columns")
		}
		return nil
	default:
		return fmt.Errorf("unknown icon source %q", i.Source)
	}
}

// requireImage checks the columns every image source needs: the bytes and their 64-character hex SHA256.
func (i *ProxyHostIcon) requireImage() error {
	if len(i.Data) == 0 {
		return fmt.Errorf("%s icon needs image data", i.Source)
	}
	if !isLowerHex64(i.SHA256) {
		return fmt.Errorf("%s icon needs a 64-character lowercase hex sha256", i.Source)
	}
	return nil
}

// requireNoGlyph checks that an image source carries no lucide or emoji columns.
func (i *ProxyHostIcon) requireNoGlyph() error {
	if i.LucideName != "" || i.FgColor != "" || i.BgColor != "" || i.Emoji != "" {
		return fmt.Errorf("%s icon must not carry lucide or emoji columns", i.Source)
	}
	return nil
}

// isLowerHex64 reports whether s is exactly 64 lowercase hexadecimal characters.
func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
