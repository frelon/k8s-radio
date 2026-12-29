package sstv

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"testing"
)

func TestDecodeImagePNG(t *testing.T) {
	original := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	original.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
	original.SetNRGBA(1, 0, color.NRGBA{R: 0, G: 255, B: 0, A: 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, original); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}

	decoded, err := DecodeImage(&encoded)
	if err != nil {
		t.Fatalf("DecodeImage() error = %v", err)
	}
	if got := decoded.Bounds().Size(); got.X != 2 || got.Y != 1 {
		t.Fatalf("decoded bounds = %v, want 2x1", got)
	}
	assertRGBNear(t, decoded.At(0, 0), 255, 0, 0, 0)
	assertRGBNear(t, decoded.At(1, 0), 0, 255, 0, 0)
}

func TestDecodeImageJPEG(t *testing.T) {
	original := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			original.SetRGBA(x, y, color.RGBA{R: 200, G: 100, B: 50, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, original, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode() error = %v", err)
	}

	decoded, err := DecodeImage(&encoded)
	if err != nil {
		t.Fatalf("DecodeImage() error = %v", err)
	}
	if got := decoded.Bounds().Size(); got.X != 8 || got.Y != 8 {
		t.Fatalf("decoded bounds = %v, want 8x8", got)
	}
	assertRGBNear(t, decoded.At(4, 4), 200, 100, 50, 12)
}

func TestDecodeImageRejectsUnsupportedAndCorruptInput(t *testing.T) {
	var gifData bytes.Buffer
	if err := gif.Encode(&gifData, image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.Black}), nil); err != nil {
		t.Fatalf("gif.Encode() error = %v", err)
	}

	tests := []struct {
		name string
		data []byte
	}{
		{name: "empty", data: nil},
		{name: "not an image", data: []byte("not an image")},
		{name: "gif", data: gifData.Bytes()},
		{name: "truncated png", data: []byte("\x89PNG\r\n\x1a\n")},
		{name: "truncated jpeg", data: []byte{0xff, 0xd8, 0xff}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := DecodeImage(bytes.NewReader(test.data)); err == nil {
				t.Fatal("DecodeImage() expected an error")
			}
		})
	}

	if _, err := DecodeImage(nil); err == nil {
		t.Fatal("DecodeImage(nil) expected an error")
	}
}

func TestDecodeImageRejectsOversizedEncodedInput(t *testing.T) {
	// A zero reader would otherwise provide an unbounded stream. LimitReader in
	// DecodeImage must stop it at the encoded-input bound.
	_, err := DecodeImage(zeroReader{})
	if err == nil || !strings.Contains(err.Error(), "encoded image exceeds") {
		t.Fatalf("DecodeImage() error = %v, want encoded-input limit error", err)
	}
}

func TestDecodeImageRejectsOversizedDimensionsBeforeDecoding(t *testing.T) {
	for _, test := range []struct {
		name   string
		width  uint32
		height uint32
	}{
		{name: "width", width: maxDecodedWidth + 1, height: 1},
		{name: "height", width: 1, height: maxDecodedHeight + 1},
		{name: "pixel count", width: maxDecodedWidth, height: maxDecodedHeight},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := pngHeaderWithDimensions(t, test.width, test.height)
			_, err := DecodeImage(bytes.NewReader(data))
			if err == nil || !strings.Contains(err.Error(), "dimensions") {
				t.Fatalf("DecodeImage() error = %v, want dimension limit error", err)
			}
		})
	}
}

func TestValidateDecodedDimensions(t *testing.T) {
	for _, test := range []struct {
		name   string
		width  int
		height int
		valid  bool
	}{
		{name: "one pixel", width: 1, height: 1, valid: true},
		{name: "maximum area", width: 2048, height: 2048, valid: true},
		{name: "wide within pixel limit", width: 4096, height: 1024, valid: true},
		{name: "zero", width: 0, height: 1},
		{name: "negative", width: -1, height: 1},
		{name: "too wide", width: 4097, height: 1},
		{name: "too tall", width: 1, height: 4097},
		{name: "too many pixels", width: 4096, height: 4096},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateDecodedDimensions(test.width, test.height)
			if test.valid && err != nil {
				t.Fatalf("validateDecodedDimensions() error = %v", err)
			}
			if !test.valid && err == nil {
				t.Fatal("validateDecodedDimensions() expected an error")
			}
		})
	}
}

func TestDecodeImagePropagatesReaderError(t *testing.T) {
	want := io.ErrUnexpectedEOF
	_, err := DecodeImage(errorReader{err: want})
	if err == nil || !strings.Contains(err.Error(), want.Error()) {
		t.Fatalf("DecodeImage() error = %v, want reader error", err)
	}
}

func pngHeaderWithDimensions(t *testing.T, width, height uint32) []byte {
	t.Helper()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}
	data := append([]byte(nil), encoded.Bytes()...)
	if len(data) < 33 || string(data[12:16]) != "IHDR" {
		t.Fatal("encoded PNG does not have an IHDR header")
	}
	binary.BigEndian.PutUint32(data[16:20], width)
	binary.BigEndian.PutUint32(data[20:24], height)
	checksum := crc32.ChecksumIEEE(data[12:29])
	binary.BigEndian.PutUint32(data[29:33], checksum)
	return data
}

func assertRGBNear(t *testing.T, c color.Color, wantR, wantG, wantB, tolerance int) {
	t.Helper()
	r, g, b, _ := c.RGBA()
	gotR, gotG, gotB := int(r>>8), int(g>>8), int(b>>8)
	if abs(gotR-wantR) > tolerance || abs(gotG-wantG) > tolerance || abs(gotB-wantB) > tolerance {
		t.Errorf("RGB = (%d, %d, %d), want near (%d, %d, %d) +/- %d", gotR, gotG, gotB, wantR, wantG, wantB, tolerance)
	}
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

type errorReader struct {
	err error
}

func (r errorReader) Read([]byte) (int, error) {
	return 0, r.err
}
