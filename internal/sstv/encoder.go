package sstv

import (
	"fmt"
	"image"
	"io"
	"math"
	"time"
)

const (
	minSampleRate = 2_000_000
	maxSampleRate = 20_000_000

	frameWidth  = 320
	frameHeight = 256

	frequencyLeader  = 1900.0
	frequencySync    = 1200.0
	frequencyBlack   = 1500.0
	frequencyWhite   = 2300.0
	frequencyVISOne  = 1100.0
	frequencyVISZero = 1300.0

	martinVISCode = 44

	leaderDuration    = 300 * time.Millisecond
	breakDuration     = 10 * time.Millisecond
	visBitDuration    = 30 * time.Millisecond
	syncDuration      = 4862 * time.Microsecond
	porchDuration     = 572 * time.Microsecond
	colorScanDuration = 146432 * time.Microsecond
	pixelDuration     = colorScanDuration / frameWidth

	outputChunkSamples = 16 * 1024
	iqAmplitude        = 100.0
)

const (
	channelRed = iota
	channelGreen
	channelBlue
)

// Encoder generates Martin M1 frames at a fixed HackRF sample rate. An Encoder
// is not safe for concurrent use.
type Encoder struct {
	sampleRate int
	phase      float64
}

// NewEncoder returns an Encoder for sampleRate, which must be between 2 MHz
// and 20 MHz inclusive.
func NewEncoder(sampleRate int) (*Encoder, error) {
	if err := validateSampleRate(sampleRate); err != nil {
		return nil, err
	}
	return &Encoder{sampleRate: sampleRate}, nil
}

// WriteFrame writes one complete Martin M1 frame to writer. The input image is
// nearest-neighbor resampled to 320x256, with alpha composited against black,
// and is sent as 256 green, blue, red scanlines after the leader and VIS
// header. Output is interleaved signed 8-bit I/Q bytes: I first, then Q, with
// two bytes per complex sample. Positive SSTV frequencies rotate from +I
// toward +Q, and each component has a peak amplitude of 100.
//
// Phase is continuous across tone boundaries and across successful WriteFrame
// calls. Output is streamed in bounded chunks. If a write fails, the output may
// be partial and the Encoder must not be reused.
func (e *Encoder) WriteFrame(writer io.Writer, img image.Image) error {
	if e == nil {
		return fmt.Errorf("sstv: encoder must not be nil")
	}
	if writer == nil {
		return fmt.Errorf("sstv: writer must not be nil")
	}
	if err := validateImage(img); err != nil {
		return err
	}

	initialPhase := e.phase
	frameWriter := newIQFrameWriter(e, writer)
	if err := writeMartinFrame(frameWriter, img); err != nil {
		e.phase = initialPhase
		return err
	}
	if err := frameWriter.flush(); err != nil {
		e.phase = initialPhase
		return err
	}
	return nil
}

// WriteSilence writes duration worth of zero signed 8-bit interleaved I/Q
// samples at sampleRate. The sample rate must be between 2 MHz and 20 MHz
// inclusive. The duration is rounded to the nearest complex sample; a zero
// duration writes nothing.
func WriteSilence(writer io.Writer, sampleRate int, duration time.Duration) error {
	if writer == nil {
		return fmt.Errorf("sstv: writer must not be nil")
	}
	if err := validateSampleRate(sampleRate); err != nil {
		return err
	}
	if duration < 0 {
		return fmt.Errorf("sstv: duration must not be negative")
	}
	if duration == 0 {
		return nil
	}

	remaining := durationSamples(duration, sampleRate)
	buffer := make([]byte, outputChunkSamples*2)
	for remaining > 0 {
		count := min(remaining, int64(outputChunkSamples))
		if err := writeAll(writer, buffer[:int(count)*2]); err != nil {
			return err
		}
		remaining -= count
	}
	return nil
}

func validateSampleRate(sampleRate int) error {
	if sampleRate < minSampleRate || sampleRate > maxSampleRate {
		return fmt.Errorf("sstv: sample rate %d must be between %d and %d Hz", sampleRate, minSampleRate, maxSampleRate)
	}
	return nil
}

// durationSamples converts a duration to a complex sample count, rounded to
// the nearest sample. Splitting seconds from the remainder avoids overflow for
// even the largest time.Duration.
func durationSamples(duration time.Duration, sampleRate int) int64 {
	if duration <= 0 {
		return 0
	}
	rate := int64(sampleRate)
	seconds := int64(duration / time.Second)
	remainder := int64(duration % time.Second)
	return seconds*rate + (remainder*rate+500_000_000)/1_000_000_000
}

type rgb8 struct {
	r uint8
	g uint8
	b uint8
}

func (c rgb8) component(channel int) uint8 {
	switch channel {
	case channelRed:
		return c.r
	case channelGreen:
		return c.g
	default:
		return c.b
	}
}

type frameSink interface {
	tone(frequency float64, duration time.Duration) error
}

// writeMartinFrame emits the standardized leader, VIS 44 header, and all 256
// Martin M1 scanlines. Each line is sync, porch, green, porch, blue, porch,
// red, porch. The sink receives individual pixels so its sample boundaries can
// be calculated from the absolute timeline rather than rounded independently.
func writeMartinFrame(sink frameSink, img image.Image) error {
	if sink == nil {
		return fmt.Errorf("sstv: frame sink must not be nil")
	}
	if err := validateImage(img); err != nil {
		return err
	}

	if err := writeHeader(sink); err != nil {
		return err
	}

	var row [frameWidth]rgb8
	for y := range frameHeight {
		sampleRow(img, y, &row)
		if err := sink.tone(frequencySync, syncDuration); err != nil {
			return err
		}
		for _, channel := range [...]int{channelGreen, channelBlue, channelRed} {
			if err := sink.tone(frequencyBlack, porchDuration); err != nil {
				return err
			}
			for x := range frameWidth {
				if err := sink.tone(pixelFrequency(row[x].component(channel)), pixelDuration); err != nil {
					return err
				}
			}
		}
		if err := sink.tone(frequencyBlack, porchDuration); err != nil {
			return err
		}
	}
	return nil
}

func writeHeader(sink frameSink) error {
	if err := sink.tone(frequencyLeader, leaderDuration); err != nil {
		return err
	}
	if err := sink.tone(frequencySync, breakDuration); err != nil {
		return err
	}
	if err := sink.tone(frequencyLeader, leaderDuration); err != nil {
		return err
	}
	if err := sink.tone(frequencySync, visBitDuration); err != nil { // start bit
		return err
	}

	parity := 0
	for bit := range 7 {
		frequency := frequencyVISZero
		if (martinVISCode>>bit)&1 != 0 {
			frequency = frequencyVISOne
			parity++
		}
		if err := sink.tone(frequency, visBitDuration); err != nil {
			return err
		}
	}
	// Even parity makes the total number of one bits, including this bit, even.
	if parity&1 != 0 {
		if err := sink.tone(frequencyVISOne, visBitDuration); err != nil {
			return err
		}
	} else if err := sink.tone(frequencyVISZero, visBitDuration); err != nil {
		return err
	}
	return sink.tone(frequencySync, visBitDuration) // stop bit
}

func pixelFrequency(component uint8) float64 {
	return frequencyBlack + float64(component)*(frequencyWhite-frequencyBlack)/255.0
}

func validateImage(img image.Image) error {
	if img == nil {
		return fmt.Errorf("sstv: image must not be nil")
	}
	bounds := img.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return fmt.Errorf("sstv: image must not be empty")
	}
	return nil
}

// sampleRow samples one source row directly into the fixed-size Martin M1 row.
// The coordinate calculation avoids multiplying a large source dimension by a
// pixel index, which could overflow for a pathological custom image.
func sampleRow(img image.Image, y int, row *[frameWidth]rgb8) {
	bounds := img.Bounds()
	sourceWidth := int64(bounds.Dx())
	sourceHeight := int64(bounds.Dy())
	sourceY := int64(bounds.Min.Y) + scaledOffset(y, sourceHeight, frameHeight)
	for x := range frameWidth {
		sourceX := int64(bounds.Min.X) + scaledOffset(x, sourceWidth, frameWidth)
		r, g, b, _ := img.At(int(sourceX), int(sourceY)).RGBA()
		// color.Color.RGBA returns alpha-premultiplied components, so this
		// also composites transparency against black.
		row[x] = rgb8{r: uint8(r >> 8), g: uint8(g >> 8), b: uint8(b >> 8)}
	}
}

func scaledOffset(index int, sourceSize int64, targetSize int) int64 {
	i := int64(index)
	size := sourceSize
	target := int64(targetSize)
	// i < target, so both products are bounded by sourceSize or target^2.
	return i*(size/target) + i*(size%target)/target
}

type iqFrameWriter struct {
	encoder  *Encoder
	writer   io.Writer
	buffer   []byte
	buffered int
	elapsed  time.Duration
	emitted  int64
}

func newIQFrameWriter(encoder *Encoder, writer io.Writer) *iqFrameWriter {
	return &iqFrameWriter{
		encoder: encoder,
		writer:  writer,
		buffer:  make([]byte, outputChunkSamples*2),
	}
}

func (w *iqFrameWriter) tone(frequency float64, duration time.Duration) error {
	if frequency <= 0 || math.IsNaN(frequency) || math.IsInf(frequency, 0) ||
		frequency >= float64(w.encoder.sampleRate)/2 {
		return fmt.Errorf("sstv: invalid tone frequency %v", frequency)
	}
	if duration <= 0 {
		return fmt.Errorf("sstv: tone duration must be positive")
	}
	end := w.elapsed + duration
	if end < w.elapsed {
		return fmt.Errorf("sstv: tone timeline overflow")
	}
	target := durationSamples(end, w.encoder.sampleRate)
	remaining := target - w.emitted
	if remaining < 0 {
		return fmt.Errorf("sstv: sample timeline moved backwards")
	}

	for remaining > 0 {
		if w.buffered == len(w.buffer) {
			if err := w.flush(); err != nil {
				return err
			}
		}
		available := int64((len(w.buffer) - w.buffered) / 2)
		count := min(remaining, available)
		w.writeSamples(frequency, count)
		w.buffered += int(count) * 2
		w.emitted += count
		remaining -= count
	}
	w.elapsed = end
	w.emitted = target
	return nil
}

func (w *iqFrameWriter) writeSamples(frequency float64, count int64) {
	step := 2 * math.Pi * frequency / float64(w.encoder.sampleRate)
	for i := range count {
		sine, cosine := math.Sincos(w.encoder.phase)
		bufferIndex := w.buffered + int(i)*2
		w.buffer[bufferIndex] = byte(int8(math.Round(iqAmplitude * cosine)))
		w.buffer[bufferIndex+1] = byte(int8(math.Round(iqAmplitude * sine)))
		w.encoder.phase += step
		if w.encoder.phase >= 2*math.Pi {
			w.encoder.phase -= 2 * math.Pi
		}
	}
}

func (w *iqFrameWriter) flush() error {
	if w.buffered == 0 {
		return nil
	}
	if err := writeAll(w.writer, w.buffer[:w.buffered]); err != nil {
		return err
	}
	w.buffered = 0
	return nil
}

func writeAll(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		written, err := writer.Write(data)
		if written < 0 || written > len(data) {
			return fmt.Errorf("sstv: invalid write count %d", written)
		}
		if written > 0 {
			data = data[written:]
		}
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}
