// Package hosticon turns untrusted image bytes into the small PNG icons Charon stores, and fetches selfh.st icons from
// one fixed CDN. Every image that is accepted is decoded and re-encoded here, so the bytes that are stored and served
// are always PNG that this package produced.
package hosticon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // registers the WebP decoder used by image.DecodeConfig and image.Decode
	_ "image/jpeg"              // registers the JPEG decoder
)

const (
	// MaxUploadBytes caps the file bytes of one icon, for uploads and for selfh.st downloads.
	MaxUploadBytes = 512 << 10
	// MaxSourceSide rejects any source with a side longer than this before a full decode.
	MaxSourceSide = 2048
	// MaxSourcePixels rejects any source with more pixels than this before a full decode (about 16 MiB as NRGBA).
	MaxSourcePixels = 2048 * 2048
	// OutputMaxSide is the largest side of the stored PNG. Larger images are scaled down, keeping the aspect ratio.
	OutputMaxSide = 256
	// maxConcurrentDecodes caps full decodes in flight across the process, which bounds peak memory.
	maxConcurrentDecodes = 2
)

var (
	// ErrUnsupportedType reports content that is not PNG, JPEG or WebP by sniffing (SVG, GIF, HTML, anything else).
	ErrUnsupportedType = errors.New("unsupported image type")
	// ErrInvalidImage reports content that claims a supported type but does not decode.
	ErrInvalidImage = errors.New("image could not be decoded")
	// ErrTooLarge reports a file over MaxUploadBytes.
	ErrTooLarge = errors.New("image exceeds size limit")
	// ErrDimensions reports an image over MaxSourceSide or MaxSourcePixels.
	ErrDimensions = errors.New("image dimensions exceed limit")
)

// decodeSlots is a semaphore: a full decode holds one slot while it runs.
var decodeSlots = make(chan struct{}, maxConcurrentDecodes)

// sniffedFormats maps the content types accepted by sniffing to the image package format name.
var sniffedFormats = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpeg",
	"image/webp": "webp",
}

// Normalize validates raw image bytes and returns a PNG that Charon encoded itself, scaled to fit OutputMaxSide.
// The type is decided by sniffing the content, never by file name or client headers. Dimensions are checked from the
// header before the full decode, which waits for a free decode slot. A cancelled ctx returns ctx.Err() without
// decoding.
func Normalize(ctx context.Context, raw []byte) ([]byte, error) {
	if len(raw) > MaxUploadBytes {
		return nil, fmt.Errorf("normalize icon: %d bytes: %w", len(raw), ErrTooLarge)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	sniffLen := min(len(raw), 512)
	format, ok := sniffedFormats[http.DetectContentType(raw[:sniffLen])]
	if !ok {
		return nil, fmt.Errorf("normalize icon: %w: content is not PNG, JPEG or WebP", ErrUnsupportedType)
	}

	cfg, detected, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("normalize icon: read header: %w", errors.Join(ErrInvalidImage, err))
	}
	if detected != format {
		return nil, fmt.Errorf("normalize icon: header says %s, content says %s: %w", detected, format, ErrInvalidImage)
	}
	if dimErr := checkDimensions(cfg.Width, cfg.Height); dimErr != nil {
		return nil, fmt.Errorf("normalize icon: %w", dimErr)
	}

	// Wait for a decode slot, but give up as soon as the caller's context ends.
	select {
	case decodeSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-decodeSlots }()

	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("normalize icon: decode: %w", errors.Join(ErrInvalidImage, err))
	}

	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestCompression}
	if err := encoder.Encode(&buf, scaleToFit(src, OutputMaxSide)); err != nil {
		return nil, fmt.Errorf("normalize icon: encode png: %w", err)
	}
	return buf.Bytes(), nil
}

// checkDimensions applies the header limits. It is separate so the limits can be tested without building images.
func checkDimensions(w, h int) error {
	if w <= 0 || h <= 0 {
		return fmt.Errorf("empty image %dx%d: %w", w, h, ErrInvalidImage)
	}
	if w > MaxSourceSide || h > MaxSourceSide {
		return fmt.Errorf("%dx%d: %w", w, h, ErrDimensions)
	}
	// Both sides are at most MaxSourceSide here, so the product cannot overflow.
	if w*h > MaxSourcePixels {
		return fmt.Errorf("%dx%d pixels: %w", w, h, ErrDimensions)
	}
	return nil
}

// scaleToFit returns src scaled down so that neither side exceeds limit, keeping the aspect ratio. An image that
// already fits is returned as NRGBA without resampling.
func scaleToFit(src image.Image, limit int) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	nw, nh := w, h
	if w > limit || h > limit {
		if w >= h {
			nw = limit
			nh = max(1, h*limit/w)
		} else {
			nh = limit
			nw = max(1, w*limit/h)
		}
	}
	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	return dst
}
