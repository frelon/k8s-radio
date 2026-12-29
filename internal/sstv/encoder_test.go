package sstv

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"io"
	"math"
	"reflect"
	"testing"
	"time"
)

type toneEvent struct {
	frequency float64
	duration  time.Duration
}

type recordingSink struct {
	events    []toneEvent
	count     int
	syncCount int
	total     time.Duration
}

func (s *recordingSink) tone(frequency float64, duration time.Duration) error {
	s.count++
	s.total += duration
	if frequency == frequencySync {
		s.syncCount++
	}
	// The complete frame has hundreds of thousands of pixel events. Keeping
	// the header and first line is sufficient for structural assertions.
	if len(s.events) < 1000 {
		s.events = append(s.events, toneEvent{frequency: frequency, duration: duration})
	}
	return nil
}

func TestMartinFrameHeaderAndScanlineLayout(t *testing.T) {
	img := solidTestImage(frameWidth, frameHeight, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	sink := &recordingSink{}
	if err := writeMartinFrame(sink, img); err != nil {
		t.Fatalf("writeMartinFrame() error = %v", err)
	}

	wantHeader := []toneEvent{
		{frequency: 1900, duration: 300 * time.Millisecond},
		{frequency: 1200, duration: 10 * time.Millisecond},
		{frequency: 1900, duration: 300 * time.Millisecond},
		{frequency: 1200, duration: 30 * time.Millisecond}, // VIS start
		{frequency: 1300, duration: 30 * time.Millisecond}, // 44 bit 0 = 0
		{frequency: 1300, duration: 30 * time.Millisecond}, // bit 1 = 0
		{frequency: 1100, duration: 30 * time.Millisecond}, // bit 2 = 1
		{frequency: 1100, duration: 30 * time.Millisecond}, // bit 3 = 1
		{frequency: 1300, duration: 30 * time.Millisecond}, // bit 4 = 0
		{frequency: 1100, duration: 30 * time.Millisecond}, // bit 5 = 1
		{frequency: 1300, duration: 30 * time.Millisecond}, // bit 6 = 0
		{frequency: 1100, duration: 30 * time.Millisecond}, // odd data parity
		{frequency: 1200, duration: 30 * time.Millisecond}, // VIS stop
	}
	if len(sink.events) < len(wantHeader) || !reflect.DeepEqual(sink.events[:len(wantHeader)], wantHeader) {
		t.Fatalf("header = %+v, want %+v", sink.events, wantHeader)
	}

	// Header has 13 events. A Martin line has 965 events: sync, four
	// porches, and 3*320 pixels.
	const headerEvents = 13
	const lineEvents = 965
	line := sink.events[headerEvents : headerEvents+lineEvents]
	if line[0] != (toneEvent{frequency: 1200, duration: 4862 * time.Microsecond}) {
		t.Errorf("line sync = %+v", line[0])
	}
	if line[1] != (toneEvent{frequency: 1500, duration: 572 * time.Microsecond}) {
		t.Errorf("first porch = %+v", line[1])
	}
	for x := range frameWidth {
		if got, want := line[2+x], (toneEvent{frequency: pixelFrequency(20), duration: 457600 * time.Nanosecond}); got != want {
			t.Fatalf("green pixel %d = %+v, want %+v", x, got, want)
		}
	}
	if line[322].frequency != frequencyBlack || line[322].duration != porchDuration {
		t.Errorf("green/blue separator = %+v", line[322])
	}
	for x := range frameWidth {
		if got, want := line[323+x], (toneEvent{frequency: pixelFrequency(30), duration: 457600 * time.Nanosecond}); got != want {
			t.Fatalf("blue pixel %d = %+v, want %+v", x, got, want)
		}
	}
	if line[643].frequency != frequencyBlack || line[643].duration != porchDuration {
		t.Errorf("blue/red separator = %+v", line[643])
	}
	for x := range frameWidth {
		if got, want := line[644+x], (toneEvent{frequency: pixelFrequency(10), duration: 457600 * time.Nanosecond}); got != want {
			t.Fatalf("red pixel %d = %+v, want %+v", x, got, want)
		}
	}
	if line[964].frequency != frequencyBlack || line[964].duration != porchDuration {
		t.Errorf("final porch = %+v", line[964])
	}

	if sink.count != headerEvents+frameHeight*lineEvents {
		t.Errorf("tone event count = %d, want %d", sink.count, headerEvents+frameHeight*lineEvents)
	}
	if sink.syncCount != frameHeight+3 { // break, VIS start, VIS stop, and lines
		t.Errorf("1200 Hz event count = %d, want %d", sink.syncCount, frameHeight+3)
	}
	wantDuration := 910*time.Millisecond + frameHeight*(446446*time.Microsecond)
	if sink.total != wantDuration {
		t.Errorf("frame duration = %v, want %v", sink.total, wantDuration)
	}
}

func TestPixelFrequencyMapping(t *testing.T) {
	if got := pixelFrequency(0); got != 1500 {
		t.Errorf("black frequency = %v, want 1500", got)
	}
	if got := pixelFrequency(255); got != 2300 {
		t.Errorf("white frequency = %v, want 2300", got)
	}
	previous := pixelFrequency(0)
	for value := 1; value <= 255; value++ {
		current := pixelFrequency(uint8(value))
		if current <= previous || current < frequencyBlack || current > frequencyWhite {
			t.Fatalf("frequency at component %d = %v, previous %v", value, current, previous)
		}
		previous = current
	}
}

func TestDurationSamplesRoundingAndOverflowSafety(t *testing.T) {
	for _, test := range []struct {
		name       string
		duration   time.Duration
		sampleRate int
		want       int64
	}{
		{name: "zero", duration: 0, sampleRate: 2_000_000, want: 0},
		{name: "negative", duration: -time.Second, sampleRate: 2_000_000, want: 0},
		{name: "half sample rounds up", duration: 250 * time.Nanosecond, sampleRate: 2_000_000, want: 1},
		{name: "one millisecond", duration: time.Millisecond, sampleRate: 2_000_000, want: 2000},
		{name: "high rate", duration: time.Millisecond, sampleRate: 20_000_000, want: 20000},
		{name: "maximum duration", duration: time.Duration(1<<63 - 1), sampleRate: 20_000_000, want: 184467440737095516},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := durationSamples(test.duration, test.sampleRate); got != test.want {
				t.Errorf("durationSamples() = %d, want %d", got, test.want)
			}
		})
	}
}

func TestSampleRowResamplesAndHonorsBounds(t *testing.T) {
	img := image.NewRGBA(image.Rect(10, 20, 12, 22))
	img.SetRGBA(10, 20, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	img.SetRGBA(11, 20, color.RGBA{R: 40, G: 50, B: 60, A: 255})
	img.SetRGBA(10, 21, color.RGBA{R: 70, G: 80, B: 90, A: 255})
	img.SetRGBA(11, 21, color.RGBA{R: 100, G: 110, B: 120, A: 255})

	var row [frameWidth]rgb8
	sampleRow(img, 0, &row)
	if row[0] != (rgb8{r: 10, g: 20, b: 30}) || row[159] != (rgb8{r: 10, g: 20, b: 30}) || row[160] != (rgb8{r: 40, g: 50, b: 60}) || row[319] != (rgb8{r: 40, g: 50, b: 60}) {
		t.Errorf("resampled row endpoints = %+v, %+v, %+v, %+v", row[0], row[159], row[160], row[319])
	}
	sampleRow(img, 128, &row)
	if row[0] != (rgb8{r: 70, g: 80, b: 90}) || row[319] != (rgb8{r: 100, g: 110, b: 120}) {
		t.Errorf("second resampled row = %+v, %+v", row[0], row[319])
	}
}

func TestIQFrameWriterSignedInterleavedIQ(t *testing.T) {
	var output bytes.Buffer
	encoder, err := NewEncoder(2_000_000)
	if err != nil {
		t.Fatal(err)
	}
	writer := newIQFrameWriter(encoder, &output)
	// At 2 MHz, 500 kHz advances phase by pi/2 per sample. Four samples
	// therefore exercise +I, +Q, -I, and -Q without relying on a frequency
	// estimator or a spectral analysis library.
	if err := writer.tone(500_000, 2*time.Microsecond); err != nil {
		t.Fatalf("tone() error = %v", err)
	}
	if err := writer.flush(); err != nil {
		t.Fatalf("flush() error = %v", err)
	}
	want := []byte{100, 0, 0, 100, 156, 0, 0, 156}
	if !bytes.Equal(output.Bytes(), want) {
		t.Fatalf("IQ bytes = %v, want %v", output.Bytes(), want)
	}
}

func TestIQFrameWriterPhaseContinuesAcrossTones(t *testing.T) {
	var output bytes.Buffer
	encoder, err := NewEncoder(2_000_000)
	if err != nil {
		t.Fatal(err)
	}
	writer := newIQFrameWriter(encoder, &output)
	for range 4 {
		if err := writer.tone(500_000, 500*time.Nanosecond); err != nil {
			t.Fatalf("tone() error = %v", err)
		}
	}
	if err := writer.flush(); err != nil {
		t.Fatalf("flush() error = %v", err)
	}
	want := []byte{100, 0, 0, 100, 156, 0, 0, 156}
	if !bytes.Equal(output.Bytes(), want) {
		t.Fatalf("IQ bytes = %v, want continuous-phase %v", output.Bytes(), want)
	}
}

func TestIQFrameWriterUsesAbsoluteSampleBoundaries(t *testing.T) {
	var output bytes.Buffer
	encoder, err := NewEncoder(2_000_000)
	if err != nil {
		t.Fatal(err)
	}
	writer := newIQFrameWriter(encoder, &output)
	wantEmitted := []int64{915, 1830, 2746, 3661}
	for i, want := range wantEmitted {
		if err := writer.tone(frequencyBlack, pixelDuration); err != nil {
			t.Fatalf("tone %d error = %v", i, err)
		}
		if writer.emitted != want {
			t.Errorf("emitted after pixel %d = %d, want %d", i, writer.emitted, want)
		}
	}
	if err := writer.flush(); err != nil {
		t.Fatalf("flush() error = %v", err)
	}
	if got := output.Len() / 2; got != int(wantEmitted[len(wantEmitted)-1]) {
		t.Errorf("output samples = %d, want %d", got, wantEmitted[len(wantEmitted)-1])
	}
}

func TestNewEncoderRejectsInvalidSampleRates(t *testing.T) {
	for _, rate := range []int{-1, 0, 1, minSampleRate - 1, maxSampleRate + 1} {
		if _, err := NewEncoder(rate); err == nil {
			t.Errorf("NewEncoder(%d) expected an error", rate)
		}
	}
	for _, rate := range []int{minSampleRate, maxSampleRate} {
		if _, err := NewEncoder(rate); err != nil {
			t.Errorf("NewEncoder(%d) error = %v", rate, err)
		}
	}
}

func TestWriteFrameRejectsInvalidInputBeforeWriting(t *testing.T) {
	encoder, err := NewEncoder(minSampleRate)
	if err != nil {
		t.Fatal(err)
	}
	img := solidTestImage(1, 1, color.White)
	for _, test := range []struct {
		name    string
		encoder *Encoder
		writer  io.Writer
		image   image.Image
	}{
		{name: "nil encoder", encoder: nil, writer: io.Discard, image: img},
		{name: "nil writer", encoder: encoder, writer: nil, image: img},
		{name: "nil image", encoder: encoder, writer: io.Discard, image: nil},
		{name: "empty image", encoder: encoder, writer: io.Discard, image: image.NewRGBA(image.Rectangle{})},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			writer := test.writer
			if writer == io.Discard {
				writer = &output
			}
			if err := test.encoder.WriteFrame(writer, test.image); err == nil {
				t.Fatal("WriteFrame() expected an error")
			}
			if output.Len() != 0 {
				t.Errorf("WriteFrame() wrote %d bytes for invalid input", output.Len())
			}
		})
	}
}

func TestWriteFramePropagatesWriterError(t *testing.T) {
	encoder, err := NewEncoder(minSampleRate)
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("write failed")
	err = encoder.WriteFrame(errorWriter{err: want}, solidTestImage(1, 1, color.White))
	if !errors.Is(err, want) {
		t.Fatalf("WriteFrame() error = %v, want %v", err, want)
	}
	if encoder.phase != 0 {
		t.Errorf("phase after failed write = %v, want initial phase", encoder.phase)
	}
}

func TestWriteSilence(t *testing.T) {
	var output bytes.Buffer
	writer := &chunkRecordingWriter{writer: &output}
	if err := WriteSilence(writer, minSampleRate, 20*time.Millisecond); err != nil {
		t.Fatalf("WriteSilence() error = %v", err)
	}
	// 20 ms at 2 MHz is 40,000 complex samples, or 80,000 bytes. The writer
	// must stream this through the fixed-size chunk buffer.
	if output.Len() != 80_000 {
		t.Fatalf("silence byte count = %d, want 80000", output.Len())
	}
	if !bytes.Equal(output.Bytes(), make([]byte, output.Len())) {
		t.Fatal("silence contains non-zero bytes")
	}
	if writer.maximum > outputChunkSamples*2 {
		t.Errorf("largest write = %d bytes, want at most %d", writer.maximum, outputChunkSamples*2)
	}
	if writer.writes < 2 {
		t.Errorf("write count = %d, want multiple chunks", writer.writes)
	}
}

func TestIQFrameWriterChunksOutput(t *testing.T) {
	var output bytes.Buffer
	writer := &chunkRecordingWriter{writer: &output}
	encoder, err := NewEncoder(minSampleRate)
	if err != nil {
		t.Fatal(err)
	}
	iqWriter := newIQFrameWriter(encoder, writer)
	if err := iqWriter.tone(frequencyBlack, 20*time.Millisecond); err != nil {
		t.Fatalf("tone() error = %v", err)
	}
	if err := iqWriter.flush(); err != nil {
		t.Fatalf("flush() error = %v", err)
	}
	if output.Len() != 80_000 {
		t.Fatalf("IQ byte count = %d, want 80000", output.Len())
	}
	if writer.maximum > outputChunkSamples*2 || writer.writes < 2 {
		t.Errorf("writes = %d, maximum = %d; want bounded multiple chunks", writer.writes, writer.maximum)
	}
}

func TestWriteSilenceRoundingAndZeroDuration(t *testing.T) {
	for _, test := range []struct {
		name     string
		duration time.Duration
		want     int
	}{
		{name: "zero", duration: 0, want: 0},
		{name: "below half sample", duration: 249 * time.Nanosecond, want: 0},
		{name: "half sample", duration: 250 * time.Nanosecond, want: 2},
		{name: "one millisecond", duration: time.Millisecond, want: 4000},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			if err := WriteSilence(&output, minSampleRate, test.duration); err != nil {
				t.Fatalf("WriteSilence() error = %v", err)
			}
			if output.Len() != test.want {
				t.Errorf("silence byte count = %d, want %d", output.Len(), test.want)
			}
		})
	}
}

func TestWriteSilenceRejectsInvalidInput(t *testing.T) {
	for _, rate := range []int{0, minSampleRate - 1, maxSampleRate + 1} {
		if err := WriteSilence(io.Discard, rate, time.Second); err == nil {
			t.Errorf("WriteSilence() accepted sample rate %d", rate)
		}
	}
	if err := WriteSilence(io.Discard, minSampleRate, -time.Second); err == nil {
		t.Error("WriteSilence() accepted negative duration")
	}
	if err := WriteSilence(nil, minSampleRate, time.Second); err == nil {
		t.Error("WriteSilence() accepted nil writer")
	}
}

func TestWriteSilencePropagatesWriterErrors(t *testing.T) {
	want := errors.New("write failed")
	if err := WriteSilence(errorWriter{err: want}, minSampleRate, time.Millisecond); !errors.Is(err, want) {
		t.Fatalf("WriteSilence() error = %v, want %v", err, want)
	}
	if err := WriteSilence(zeroWriter{}, minSampleRate, time.Millisecond); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("WriteSilence() error = %v, want io.ErrShortWrite", err)
	}
}

func TestWriteAllHandlesShortWrites(t *testing.T) {
	var output bytes.Buffer
	writer := &shortWriter{writer: &output, maximum: 3}
	data := []byte{1, 2, 3, 4, 5, 6, 7}
	if err := writeAll(writer, data); err != nil {
		t.Fatalf("writeAll() error = %v", err)
	}
	if !bytes.Equal(output.Bytes(), data) {
		t.Fatalf("writeAll() output = %v, want %v", output.Bytes(), data)
	}
}

func solidTestImage(width, height int, c color.Color) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, c)
		}
	}
	return img
}

type errorWriter struct {
	err error
}

func (w errorWriter) Write([]byte) (int, error) {
	return 0, w.err
}

type zeroWriter struct{}

func (zeroWriter) Write([]byte) (int, error) {
	return 0, nil
}

type chunkRecordingWriter struct {
	writer  io.Writer
	maximum int
	writes  int
}

func (w *chunkRecordingWriter) Write(p []byte) (int, error) {
	w.writes++
	if len(p) > w.maximum {
		w.maximum = len(p)
	}
	return w.writer.Write(p)
}

type shortWriter struct {
	writer  io.Writer
	maximum int
}

func (w *shortWriter) Write(p []byte) (int, error) {
	if len(p) > w.maximum {
		p = p[:w.maximum]
	}
	return w.writer.Write(p)
}

func TestIQAmplitudeStaysWithinSignedByte(t *testing.T) {
	// This guards the quantization contract if the amplitude constant is
	// changed later: rounding must never overflow int8.
	for phase := 0.0; phase < 2*math.Pi; phase += 0.001 {
		sine, cosine := math.Sincos(phase)
		i := math.Round(iqAmplitude * cosine)
		q := math.Round(iqAmplitude * sine)
		if i < -128 || i > 127 || q < -128 || q > 127 {
			t.Fatalf("IQ component out of int8 range at phase %v: %v, %v", phase, i, q)
		}
	}
}
