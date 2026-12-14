package hosticon

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
)

// decodePNG decodes out and fails the test unless it is a PNG.
func decodePNG(t *testing.T, out []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("output is not a valid PNG: %v", err)
	}
	return img
}

func TestNormalize_RejectsUnsupportedTypes(t *testing.T) {
	tests := map[string][]byte{
		"svg with script": []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"svg without script": []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" width="1" height="1">` +
			`<rect width="1" height="1"/></svg>`),
		"plain html":   []byte("<!DOCTYPE html><html><body><script>alert(1)</script></body></html>"),
		"gif":          mustEncodeGIF(t),
		"plain text":   []byte("just some text, not an image"),
		"empty":        {},
		"zip archive":  []byte("PK\x03\x04\x14\x00\x00\x00\x08\x00"),
		"bmp header":   []byte("BM\x36\x00\x00\x00\x00\x00\x00\x00\x36\x00\x00\x00"),
		"html in png":  append(mustEncodePNG(t, 1, 1)[:8], []byte("<html><script>x</script></html>")...),
		"gif89a magic": []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"),
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Normalize(context.Background(), raw)
			if !errors.Is(err, ErrUnsupportedType) && !errors.Is(err, ErrInvalidImage) {
				t.Fatalf("Normalize() error = %v, want ErrUnsupportedType or ErrInvalidImage", err)
			}
		})
	}
}

func TestNormalize_SVGIsNeverAccepted(t *testing.T) {
	raw := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><image href="data:image/png;base64,AAAA"/></svg>`)
	_, err := Normalize(context.Background(), raw)
	if !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("Normalize(svg) error = %v, want ErrUnsupportedType", err)
	}
}

func TestNormalize_PolyglotTrailingPayloadIsStripped(t *testing.T) {
	payload := []byte("<html><body><script>alert('stored')</script></body></html>")
	raw := append(mustEncodePNG(t, 8, 8), payload...)

	out, err := Normalize(context.Background(), raw)
	if err != nil {
		t.Fatalf("Normalize(polyglot png) error = %v", err)
	}
	if bytes.Contains(out, []byte("<script")) || bytes.Contains(out, []byte("alert(")) {
		t.Fatal("re-encoded output still contains the appended payload")
	}
	decodePNG(t, out)
}

func TestNormalize_TruncatedPNGIsInvalid(t *testing.T) {
	full := mustEncodePNG(t, 64, 64)
	_, err := Normalize(context.Background(), full[:len(full)/2])
	if !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("Normalize(truncated png) error = %v, want ErrInvalidImage", err)
	}
}

func TestNormalize_CorruptPNGHeaderIsInvalid(t *testing.T) {
	raw := mustEncodePNG(t, 4, 4)
	copy(raw[12:16], "XXXX") // break the IHDR chunk type
	_, err := Normalize(context.Background(), raw)
	if !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("Normalize(corrupt png) error = %v, want ErrInvalidImage", err)
	}
}

func TestNormalize_AcceptsValidFormatsAndReencodesPNG(t *testing.T) {
	tests := map[string][]byte{
		"png":  mustEncodePNG(t, 32, 16),
		"jpeg": mustEncodeJPEG(t, 32, 16),
		"webp": mustWebP(t),
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			out, err := Normalize(context.Background(), raw)
			if err != nil {
				t.Fatalf("Normalize(%s) error = %v", name, err)
			}
			img := decodePNG(t, out)
			if img.Bounds().Dx() == 0 || img.Bounds().Dy() == 0 {
				t.Fatal("output has no pixels")
			}
		})
	}
}

func TestNormalize_ResizesLargeImagesKeepingAspect(t *testing.T) {
	out, err := Normalize(context.Background(), mustEncodePNG(t, 512, 128))
	if err != nil {
		t.Fatalf("Normalize() error = %v", err)
	}
	b := decodePNG(t, out).Bounds()
	if b.Dx() != OutputMaxSide || b.Dy() != 64 {
		t.Fatalf("output = %dx%d, want %dx64", b.Dx(), b.Dy(), OutputMaxSide)
	}
}

func TestNormalize_ResizesTallImagesKeepingAspect(t *testing.T) {
	out, err := Normalize(context.Background(), mustEncodePNG(t, 128, 512))
	if err != nil {
		t.Fatalf("Normalize() error = %v", err)
	}
	b := decodePNG(t, out).Bounds()
	if b.Dx() != 64 || b.Dy() != OutputMaxSide {
		t.Fatalf("output = %dx%d, want 64x%d", b.Dx(), b.Dy(), OutputMaxSide)
	}
}

func TestNormalize_LeavesSmallImagesAtOriginalSize(t *testing.T) {
	out, err := Normalize(context.Background(), mustEncodePNG(t, 40, 30))
	if err != nil {
		t.Fatalf("Normalize() error = %v", err)
	}
	b := decodePNG(t, out).Bounds()
	if b.Dx() != 40 || b.Dy() != 30 {
		t.Fatalf("output = %dx%d, want 40x30", b.Dx(), b.Dy())
	}
}

func TestNormalize_DimensionLimitsRejectedBeforeDecode(t *testing.T) {
	base := mustEncodePNG(t, 1, 1)
	tests := map[string][]byte{
		"10000x10000 in a tiny file": patchPNGSize(t, base, 10000, 10000),
		"2049x1 over side limit":     patchPNGSize(t, base, 2049, 1),
		"2048x2049 over side limit":  patchPNGSize(t, base, 2048, 2049),
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Normalize(context.Background(), raw)
			if !errors.Is(err, ErrDimensions) {
				t.Fatalf("Normalize() error = %v, want ErrDimensions", err)
			}
		})
	}
}

func TestCheckDimensions(t *testing.T) {
	if err := checkDimensions(2048, 2048); err != nil {
		t.Fatalf("checkDimensions(2048, 2048) = %v, want nil", err)
	}
	if err := checkDimensions(2048, 2049); !errors.Is(err, ErrDimensions) {
		t.Fatalf("checkDimensions(2048, 2049) = %v, want ErrDimensions", err)
	}
	if err := checkDimensions(0, 10); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("checkDimensions(0, 10) = %v, want ErrInvalidImage", err)
	}
}

func TestNormalize_RejectsOversizedFile(t *testing.T) {
	raw := padPNG(t, mustEncodePNG(t, 2, 2), MaxUploadBytes+1)
	_, err := Normalize(context.Background(), raw)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Normalize(512 KiB + 1) error = %v, want ErrTooLarge", err)
	}
}

func TestNormalize_AcceptsExactlyMaxUploadBytes(t *testing.T) {
	raw := padPNG(t, mustEncodePNG(t, 2, 2), MaxUploadBytes)
	if len(raw) != MaxUploadBytes {
		t.Fatalf("fixture is %d bytes, want %d", len(raw), MaxUploadBytes)
	}
	if _, err := Normalize(context.Background(), raw); err != nil {
		t.Fatalf("Normalize(exactly 512 KiB) error = %v", err)
	}
}

func TestNormalize_CancelledWaiterReturnsContextError(t *testing.T) {
	// Occupy every decode slot so the next call must wait.
	for range maxConcurrentDecodes {
		decodeSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for range maxConcurrentDecodes {
			<-decodeSlots
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := Normalize(ctx, mustEncodePNG(t, 4, 4))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Normalize() with no free slot error = %v, want context.DeadlineExceeded", err)
	}
}

func TestNormalize_ThirdConcurrentCallWaitsForSlot(t *testing.T) {
	for range maxConcurrentDecodes {
		decodeSlots <- struct{}{}
	}
	done := make(chan error, 1)
	go func() {
		_, err := Normalize(context.Background(), mustEncodePNG(t, 4, 4))
		done <- err
	}()

	select {
	case err := <-done:
		t.Fatalf("Normalize() returned %v while both slots were held; it must wait", err)
	case <-time.After(30 * time.Millisecond):
	}

	<-decodeSlots // free one slot for the waiting call
	if err := <-done; err != nil {
		t.Fatalf("waiting Normalize() error = %v", err)
	}
	<-decodeSlots // release the slot this test still holds
}

func TestNormalize_CancelledContextDoesNotDecode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Normalize(ctx, mustEncodePNG(t, 4, 4))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Normalize(cancelled) error = %v, want context.Canceled", err)
	}
}

func TestNormalize_ErrorsAreWrapped(t *testing.T) {
	_, err := Normalize(context.Background(), []byte("<svg></svg>"))
	if err == nil || !strings.Contains(err.Error(), "normalize icon") {
		t.Fatalf("error %q does not carry the normalize context", err)
	}
}
