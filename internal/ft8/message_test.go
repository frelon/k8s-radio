/*
Copyright 2024.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package ft8

import (
	"crypto/sha256"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestEncodeMessageGoldenVectors(t *testing.T) {
	tests := []struct {
		message string
		bits    string
		code    string
		tones   string
	}{
		{
			message: "CQ K1ABC FN42",
			bits:    "759d1e88aa83efe2edfd4b5d31c88654908b48c1603bbd418748b2b5d8f594a0",
			code:    "8b948f73a6fb1a13303e582429ce0425ea663ac864ffe097c594601c41d6c96d",
			tones:   "0d4fd052eea83e14267044f40821a28e9d3ebef86a7dafe9abb7f27d8cc14213",
		},
		{
			message: "K1ABC W9XYZ -10",
			bits:    "b05f347062a1a5f9844a911f60a0df18e229e120a8eefc5c1c66bd48c3e285c4",
			code:    "2c6d75f9c83c616498d56c8574fbc3a4453d39b3e6435d400484f09e115d365b",
			tones:   "b287de59a95178be8128af8c7d8e6e2711847ff46353fbb44471017c57741194",
		},
		{
			message: "W1AW K1ABC RR73",
			bits:    "d77be428f83a269809969c3bd018cac40fd24ded4a38256abb008077ec42a8d2",
			code:    "3a173091b6e3995a82b9a29abfa5649247aad75c01357b67082ecb24c61f5b31",
			tones:   "1e34f852ec937e636805d0b95381743680dc0baa8e2180a6997d65d3d63f427a",
		},
		{
			message: "W9XYZ K1ABC 73",
			bits:    "3b10987310c5a3fc1bac46e94ff04c7ccdae79ebd1dd388577635961e7a4ebf7",
			code:    "9b76487b73c40cf6b319e50dbf5b9ad399244295ab5bb39ff5e5ced8d836fe7b",
			tones:   "b9e70f6e56b03ad2e99fc664de9f0829cc335f0b17264061095e492849a8b7d4",
		},
	}

	for _, test := range tests {
		t.Run(test.message, func(t *testing.T) {
			encoded, err := EncodeMessage(test.message)
			if err != nil {
				t.Fatalf("EncodeMessage() error = %v", err)
			}
			if got := fmt.Sprintf("%x", sha256.Sum256(encoded.Bits77[:])); got != test.bits {
				t.Errorf("Bits77 hash = %s, want %s", got, test.bits)
			}
			if got := fmt.Sprintf("%x", sha256.Sum256(encoded.Codeword[:])); got != test.code {
				t.Errorf("Codeword hash = %s, want %s", got, test.code)
			}
			if got := fmt.Sprintf("%x", sha256.Sum256(encoded.Tones[:])); got != test.tones {
				t.Errorf("Tones hash = %s, want %s", got, test.tones)
			}
		})
	}
}

func TestCurrentRR73Vector(t *testing.T) {
	encoded, err := EncodeMessage("W1AW K1ABC RR73")
	if err != nil {
		t.Fatal(err)
	}
	if got := bitString(encoded.Bits77[:]); got != "00001011111111101010110100010000010011011110111100011010100111111010010011001" {
		t.Errorf("Bits77 = %s", got)
	}
	if got := bitString(encoded.Codeword[77:91]); got != "11101100001101" {
		t.Errorf("CRC = %s", got)
	}
	if got := bitString(encoded.Codeword[91:]); got != "00100110010111000001101100100011100110001001000011001011110001110001101000110101000" {
		t.Errorf("parity = %s", got)
	}
}

func bitString(bits []uint8) string {
	var result strings.Builder
	for _, bit := range bits {
		result.WriteByte('0' + bit)
	}
	return result.String()
}

func TestEncoderWaveform(t *testing.T) {
	encoder, err := NewEncoder(SampleRate48k, 1500)
	if err != nil {
		t.Fatal(err)
	}
	waveform, err := encoder.Encode("CQ K1ABC FN42")
	if err != nil {
		t.Fatal(err)
	}
	if len(waveform) != 606720 {
		t.Fatalf("waveform length = %d, want 606720", len(waveform))
	}
	var energy float64
	for _, sample := range waveform {
		energy += float64(sample * sample)
	}
	if energy == 0 {
		t.Fatal("waveform is silent")
	}
	if waveform[0] != 0 {
		t.Fatalf("first sample = %v, want zero envelope", waveform[0])
	}
	if math.Abs(float64(waveform[1])-5.287584e-7) > 1e-9 {
		t.Fatalf("second sample = %v, want approximately 5.287584e-7", waveform[1])
	}
}

func TestEncoderWaveform12k(t *testing.T) {
	encoder, err := NewEncoder(SampleRate12k, 1500)
	if err != nil {
		t.Fatal(err)
	}
	waveform, err := encoder.Encode("CQ K1ABC FN42")
	if err != nil {
		t.Fatal(err)
	}
	if len(waveform) != 151680 {
		t.Fatalf("waveform length = %d, want 151680", len(waveform))
	}
}

func TestEncodeMessageRejectsInvalidInput(t *testing.T) {
	for _, message := range []string{"", "K1ABC", "Q1ABC W9XYZ FN42", "K1ABC W9XYZ invalid"} {
		t.Run(message, func(t *testing.T) {
			if _, err := EncodeMessage(message); err == nil {
				t.Fatalf("EncodeMessage(%q) succeeded, want error", message)
			}
		})
	}
}

func TestNewEncoderRejectsInvalidConfiguration(t *testing.T) {
	if _, err := NewEncoder(12345, 1500); err == nil {
		t.Fatal("expected unsupported sample rate to fail")
	}
	if _, err := NewEncoder(SampleRate48k, 10); err == nil {
		t.Fatal("expected unsupported audio frequency to fail")
	}
	if _, err := NewEncoder(SampleRate48k, math.NaN()); err == nil {
		t.Fatal("expected NaN audio frequency to fail")
	}
}
