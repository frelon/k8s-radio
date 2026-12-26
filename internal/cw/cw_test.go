package cw

import (
	"bytes"
	"testing"
	"time"
)

func TestEncodeMorseTiming(t *testing.T) {
	elements, err := Encode("A", 20)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	if len(elements) != 3 {
		t.Fatalf("element count = %d, want 3", len(elements))
	}
	if !elements[0].Mark || elements[0].Duration != 60*time.Millisecond {
		t.Errorf("dot = %+v, want one 60ms mark", elements[0])
	}
	if elements[1].Mark || elements[1].Duration != 60*time.Millisecond {
		t.Errorf("intra-character gap = %+v, want one 60ms space", elements[1])
	}
	if !elements[2].Mark || elements[2].Duration != 180*time.Millisecond {
		t.Errorf("dash = %+v, want one 180ms mark", elements[2])
	}
}

func TestEncodeWordGap(t *testing.T) {
	elements, err := Encode("E E", 20)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	if len(elements) != 3 {
		t.Fatalf("element count = %d, want 3", len(elements))
	}
	if elements[1].Mark || elements[1].Duration != 420*time.Millisecond {
		t.Errorf("word gap = %+v, want one 420ms space", elements[1])
	}
}

func TestEncodeRejectsInvalidInput(t *testing.T) {
	for _, test := range []struct {
		name    string
		message string
		wpm     int
	}{
		{name: "empty", message: " ", wpm: 20},
		{name: "unsupported", message: "A☃", wpm: 20},
		{name: "speed", message: "A", wpm: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := Encode(test.message, test.wpm); err == nil {
				t.Fatal("expected Encode() to fail")
			}
		})
	}
}

func TestWriteIQ(t *testing.T) {
	var output bytes.Buffer
	elements := []Element{
		{Mark: true, Duration: time.Second},
		{Duration: time.Second},
	}
	if err := WriteIQ(&output, elements, 4, 0); err != nil {
		t.Fatalf("WriteIQ() error = %v", err)
	}
	if output.Len() != 16 {
		t.Fatalf("IQ byte count = %d, want 16", output.Len())
	}
	for index := 0; index < 8; index += 2 {
		if output.Bytes()[index] == 0 || output.Bytes()[index+1] != 0 {
			t.Errorf("marked IQ sample %d = %v, want a carrier with zero Q", index/2, output.Bytes()[index:index+2])
		}
	}
	if !bytes.Equal(output.Bytes()[8:], make([]byte, 8)) {
		t.Fatal("space contains non-zero IQ samples")
	}
}

func TestWriteMessageIncludesRepeatGap(t *testing.T) {
	var output bytes.Buffer
	if err := WriteMessage(&output, "E", 100, 0, 20); err != nil {
		t.Fatalf("WriteMessage() error = %v", err)
	}
	// E is 60ms and the trailing word gap is 420ms.
	if output.Len() != 96 {
		t.Fatalf("IQ byte count = %d, want 96", output.Len())
	}
}

func TestWriteSilence(t *testing.T) {
	var output bytes.Buffer
	if err := WriteSilence(&output, 4, 2*time.Second); err != nil {
		t.Fatalf("WriteSilence() error = %v", err)
	}
	if output.Len() != 16 || !bytes.Equal(output.Bytes(), make([]byte, 16)) {
		t.Fatalf("silence = %v, want 16 zero bytes", output.Bytes())
	}
}

func TestValidAudioFrequency(t *testing.T) {
	for _, test := range []struct {
		sampleRate int64
		tone       int64
		want       bool
	}{
		{sampleRate: 4, tone: 1, want: true},
		{sampleRate: 4, tone: 2, want: false},
		{sampleRate: 3, tone: 1, want: true},
		{sampleRate: 3, tone: 2, want: false},
		{sampleRate: 4, tone: -1, want: false},
	} {
		if got := ValidAudioFrequency(test.sampleRate, test.tone); got != test.want {
			t.Errorf("ValidAudioFrequency(%d, %d) = %t, want %t", test.sampleRate, test.tone, got, test.want)
		}
	}
}
