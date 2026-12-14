package hosticon

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// mustEncodePNG returns a w x h solid PNG.
func mustEncodePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// mustEncodeJPEG returns a w x h solid JPEG.
func mustEncodeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

// mustEncodeGIF returns a 1x1 GIF.
func mustEncodeGIF(t *testing.T) []byte {
	t.Helper()
	pal := color.Palette{color.Black, color.White}
	img := image.NewPaletted(image.Rect(0, 0, 1, 1), pal)
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	return buf.Bytes()
}

// mustWebP returns a real lossless WebP (testdata/sample.webp, a copy of the project favicon). The standard library and
// golang.org/x/image decode WebP but cannot encode it, so the sample is a fixed file.
func mustWebP(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "sample.webp"))
	if err != nil {
		t.Fatalf("read webp fixture: %v", err)
	}
	return data
}

// patchPNGSize rewrites the IHDR width and height of a PNG and fixes the IHDR CRC. The pixel data is not changed, so
// the file stays tiny while its header claims a huge image.
func patchPNGSize(t *testing.T, data []byte, w, h uint32) []byte {
	t.Helper()
	out := bytes.Clone(data)
	// PNG signature (8) + IHDR length (4) + "IHDR" (4): width at 16, height at 20, CRC over type+data at 29.
	binary.BigEndian.PutUint32(out[16:], w)
	binary.BigEndian.PutUint32(out[20:], h)
	binary.BigEndian.PutUint32(out[29:], crc32.ChecksumIEEE(out[12:29]))
	return out
}

// padPNG inserts a tEXt chunk before IEND so the file has exactly total bytes.
func padPNG(t *testing.T, data []byte, total int) []byte {
	t.Helper()
	iend := len(data) - 12
	dataLen := total - len(data) - 12
	if dataLen < len("pad\x00") {
		t.Fatalf("cannot pad %d-byte png to %d bytes", len(data), total)
	}
	payload := append([]byte("pad\x00"), bytes.Repeat([]byte{'a'}, dataLen-len("pad\x00"))...)

	// Chunk layout: length (4), type (4), data, CRC over type and data (4). The length is far below 2^32 because the
	// fixture is at most a few hundred kilobytes.
	chunk := make([]byte, 8, 12+len(payload))
	binary.BigEndian.PutUint32(chunk[0:4], uint32(len(payload))) //nolint:gosec // G115: fixture length, always below 2^32
	copy(chunk[4:8], "tEXt")
	chunk = append(chunk, payload...)
	crc := make([]byte, 4)
	binary.BigEndian.PutUint32(crc, crc32.ChecksumIEEE(chunk[4:]))
	chunk = append(chunk, crc...)

	out := append(bytes.Clone(data[:iend]), chunk...)
	return append(out, data[iend:]...)
}
