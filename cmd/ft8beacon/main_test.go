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

package main

import (
	"bytes"
	"testing"
	"time"
)

func TestEncodeWaveform(t *testing.T) {
	waveform, err := encodeWaveform("CQ K1ABC FN42", 1500)
	if err != nil {
		t.Fatalf("encodeWaveform() error = %v", err)
	}
	if len(waveform) != 151680*4 {
		t.Fatalf("waveform length = %d, want %d", len(waveform), 151680*4)
	}
	var energy float64
	for _, sample := range waveform {
		energy += float64(sample * sample)
	}
	if energy == 0 {
		t.Fatal("encoded waveform is silent")
	}
}

func TestEncodeAdditionalBeaconMessages(t *testing.T) {
	for _, message := range []string{
		"K1ABC W9XYZ -10",
		"W9XYZ K1ABC RR73",
		"W9XYZ K1ABC 73",
	} {
		t.Run(message, func(t *testing.T) {
			if _, err := encodeWaveform(message, 1500); err != nil {
				t.Fatalf("encodeWaveform(%q) error = %v", message, err)
			}
		})
	}
}

func TestWriteIQ(t *testing.T) {
	var output bytes.Buffer
	waveform := []float32{1, -1, 0.5}
	if err := writeIQ(&output, waveform, 4, 8); err != nil {
		t.Fatalf("writeIQ() error = %v", err)
	}
	if output.Len() != 12 {
		t.Fatalf("IQ byte count = %d, want 12", output.Len())
	}
	for index := 1; index < output.Len(); index += 2 {
		if output.Bytes()[index] != 0 {
			t.Fatalf("Q sample at byte %d = %d, want zero", index, output.Bytes()[index])
		}
	}
}

func TestWriteSilence(t *testing.T) {
	var output bytes.Buffer
	if err := writeSilence(&output, 4, 2*time.Second); err != nil {
		t.Fatalf("writeSilence() error = %v", err)
	}
	if output.Len() != 16 {
		t.Fatalf("silence byte count = %d, want 16", output.Len())
	}
	if !bytes.Equal(output.Bytes(), make([]byte, 16)) {
		t.Fatal("silence contains non-zero IQ samples")
	}
}

func TestWriteIQRejectsEmptyWaveform(t *testing.T) {
	if err := writeIQ(&bytes.Buffer{}, nil, 48000, 2000000); err == nil {
		t.Fatal("expected an empty waveform to fail")
	}
}

func TestNextFT8SlotDelay(t *testing.T) {
	tests := []struct {
		now  time.Time
		want time.Duration
	}{
		{now: time.Unix(100, 0), want: 5 * time.Second},
		{now: time.Unix(105, 0), want: 0},
		{now: time.Unix(106, 0), want: 14 * time.Second},
	}
	for _, test := range tests {
		if got := nextFT8SlotDelay(test.now); got != test.want {
			t.Errorf("nextFT8SlotDelay(%v) = %v, want %v", test.now, got, test.want)
		}
	}
}
