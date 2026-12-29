package sstv

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
)

const (
	jpegFormat = "jpeg"
	pngFormat  = "png"

	// Keep both the compressed input and the decoded pixel buffer bounded.
	// The decoded limit is large enough for useful SSTV source images while
	// still preventing decompression-bomb allocations.
	maxEncodedImageBytes = 16 << 20 // 16 MiB
	maxDecodedWidth      = 4096
	maxDecodedHeight     = 4096
	maxDecodedPixels     = 4 << 20 // 4,194,304 pixels
)

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// DecodeImage decodes a JPEG or PNG image from r. The encoded input is limited
// to 16 MiB. Decoded images may not exceed 4096 pixels in either dimension or
// 4,194,304 pixels in total. The dimension check is performed from the image
// header before the full decoder allocates a pixel buffer.
func DecodeImage(r io.Reader) (image.Image, error) {
	if r == nil {
		return nil, fmt.Errorf("sstv: input reader must not be nil")
	}

	encoded, err := io.ReadAll(io.LimitReader(r, maxEncodedImageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("sstv: read encoded image: %w", err)
	}
	if len(encoded) > maxEncodedImageBytes {
		return nil, fmt.Errorf("sstv: encoded image exceeds %d bytes", maxEncodedImageBytes)
	}

	format := sniffImageFormat(encoded)
	if format == "" {
		return nil, fmt.Errorf("sstv: unsupported image format")
	}
	reader := bytes.NewReader(encoded)
	var config image.Config
	switch format {
	case jpegFormat:
		config, err = jpeg.DecodeConfig(reader)
	case pngFormat:
		config, err = png.DecodeConfig(reader)
	}
	if err != nil {
		return nil, fmt.Errorf("sstv: decode image header: %w", err)
	}
	if err := validateDecodedDimensions(config.Width, config.Height); err != nil {
		return nil, err
	}

	reader = bytes.NewReader(encoded)
	var decoded image.Image
	switch format {
	case jpegFormat:
		decoded, err = jpeg.Decode(reader)
	case pngFormat:
		decoded, err = png.Decode(reader)
	}
	if err != nil {
		return nil, fmt.Errorf("sstv: decode image: %w", err)
	}
	// Keep the check next to the full decode as well as at the header check.
	// This also protects against a decoder returning inconsistent metadata.
	if err := validateDecodedDimensions(decoded.Bounds().Dx(), decoded.Bounds().Dy()); err != nil {
		return nil, err
	}
	return decoded, nil
}

func sniffImageFormat(data []byte) string {
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return jpegFormat
	}
	if len(data) >= len(pngSignature) && bytes.Equal(data[:len(pngSignature)], pngSignature) {
		return pngFormat
	}
	return ""
}

func validateDecodedDimensions(width, height int) error {
	if width <= 0 || height <= 0 {
		return fmt.Errorf("sstv: image dimensions must be positive, got %dx%d", width, height)
	}
	if width > maxDecodedWidth || height > maxDecodedHeight {
		return fmt.Errorf("sstv: image dimensions %dx%d exceed %dx%d limit", width, height, maxDecodedWidth, maxDecodedHeight)
	}
	if int64(width)*int64(height) > maxDecodedPixels {
		return fmt.Errorf("sstv: image dimensions %dx%d exceed %d pixel limit", width, height, maxDecodedPixels)
	}
	return nil
}
