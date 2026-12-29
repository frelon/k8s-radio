package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestValidateArgs(t *testing.T) {
	if err := validateArgs("martin-m1", 2_000_000, "picture.png", "transmitter.default.svc", 1234); err != nil {
		t.Fatalf("validateArgs() error = %v", err)
	}
	tests := []struct {
		name       string
		mode       string
		sampleRate int
		imagePath  string
		host       string
		port       int
	}{
		{name: "mode", mode: "robot36", sampleRate: 2_000_000, imagePath: "picture.png", host: "host", port: 1234},
		{name: "sample rate", mode: "martin-m1", sampleRate: 1_000_000, imagePath: "picture.png", host: "host", port: 1234},
		{name: "image", mode: "martin-m1", sampleRate: 2_000_000, host: "host", port: 1234},
		{name: "host", mode: "martin-m1", sampleRate: 2_000_000, imagePath: "picture.png", port: 1234},
		{name: "port", mode: "martin-m1", sampleRate: 2_000_000, imagePath: "picture.png", host: "host", port: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := validateArgs(test.mode, test.sampleRate, test.imagePath, test.host, test.port); err == nil {
				t.Fatal("expected validateArgs() to fail")
			}
		})
	}
}

func TestReadImageSupportsJPEGAndPNG(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	for _, format := range []string{"jpeg", "png"} {
		t.Run(format, func(t *testing.T) {
			var data bytes.Buffer
			var err error
			if format == "jpeg" {
				err = jpeg.Encode(&data, img, nil)
			} else {
				err = png.Encode(&data, img)
			}
			if err != nil {
				t.Fatalf("encode fixture: %v", err)
			}
			filePath := filepath.Join(t.TempDir(), "picture."+format)
			if err := os.WriteFile(filePath, data.Bytes(), 0o600); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			decoded, err := readImage(filePath)
			if err != nil {
				t.Fatalf("readImage() error = %v", err)
			}
			if decoded.Bounds().Dx() != 2 || decoded.Bounds().Dy() != 2 {
				t.Fatalf("decoded bounds = %v", decoded.Bounds())
			}
		})
	}
}

func TestReadImageRejectsInvalidInput(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "invalid.png")
	if err := os.WriteFile(filePath, []byte("not an image"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, err := readImage(filePath); err == nil {
		t.Fatal("expected readImage() to fail")
	}
}
