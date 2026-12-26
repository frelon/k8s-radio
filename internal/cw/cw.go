// Package cw implements Morse code timing and signed 8-bit IQ modulation for
// continuous-wave beacons. It deliberately uses only the Go standard library.
package cw

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"
)

const (
	// DefaultWordsPerMinute is the conventional Morse sending speed used by the
	// CWBeacon API when wordsPerMinute is omitted.
	DefaultWordsPerMinute = 20
	// DefaultAudioFrequency is the default CW tone offset in Hz.
	DefaultAudioFrequency = 700

	iqChunkSamples = 32768
	iqAmplitude    = 0.5
)

// Element is one keyed or unkeyed portion of a Morse transmission. Mark
// elements transmit the tone; other elements transmit silence.
type Element struct {
	Mark     bool
	Duration time.Duration
}

var morseCode = map[rune]string{
	'A': ".-", 'B': "-...", 'C': "-.-.", 'D': "-..", 'E': ".", 'F': "..-.",
	'G': "--.", 'H': "....", 'I': "..", 'J': ".---", 'K': "-.-", 'L': ".-..",
	'M': "--", 'N': "-.", 'O': "---", 'P': ".--.", 'Q': "--.-", 'R': ".-.",
	'S': "...", 'T': "-", 'U': "..-", 'V': "...-", 'W': ".--", 'X': "-..-",
	'Y': "-.--", 'Z': "--..",
	'0': "-----", '1': ".----", '2': "..---", '3': "...--", '4': "....-",
	'5': ".....", '6': "-....", '7': "--...", '8': "---..", '9': "----.",
	'.': ".-.-.-", ',': "--..--", '?': "..--..", '\'': ".----.", '!': "-.-.--",
	'/': "-..-.", '(': "-.--.", ')': "-.--.-", '&': ".-...", ':': "---...",
	';': "-.-.-.", '=': "-....-", '+': ".-.-.", '-': "-....-", '_': "..--.-",
	'"': ".-..-.", '$': "...-..-", '@': ".--.-.",
}

// Encode converts message to Morse elements using the standard PARIS timing
// convention: a dot is one unit, a dash is three, and a word is approximately
// 50 units including its inter-character spaces. Words are separated by seven
// units. The returned sequence does not include a trailing gap; WriteMessage
// adds one when the message is repeated.
func Encode(message string, wordsPerMinute int) ([]Element, error) {
	unit, err := unitDuration(wordsPerMinute)
	if err != nil {
		return nil, err
	}

	words := strings.Fields(message)
	if len(words) == 0 {
		return nil, fmt.Errorf("cw: message must not be empty")
	}

	var elements []Element
	for wordIndex, word := range words {
		characters := []rune(strings.ToUpper(word))
		for characterIndex, character := range characters {
			code, ok := morseCode[character]
			if !ok {
				return nil, fmt.Errorf("cw: unsupported character %q", character)
			}
			for symbolIndex, symbol := range code {
				if symbolIndex > 0 {
					elements = append(elements, Element{Duration: unit})
				}
				duration := unit
				if symbol == '-' {
					duration = 3 * unit
				}
				elements = append(elements, Element{Mark: true, Duration: duration})
			}
			if characterIndex+1 < len(characters) {
				elements = append(elements, Element{Duration: 3 * unit})
			}
		}
		if wordIndex+1 < len(words) {
			elements = append(elements, Element{Duration: 7 * unit})
		}
	}
	return elements, nil
}

// WriteMessage writes one complete Morse message and a seven-unit trailing
// space to writer. The trailing space keeps repeated transmissions from
// running together. IQ samples are interleaved signed 8-bit I and Q values.
func WriteMessage(writer io.Writer, message string, sampleRate, audioFrequency, wordsPerMinute int) error {
	elements, err := Encode(message, wordsPerMinute)
	if err != nil {
		return err
	}
	if err := WriteIQ(writer, elements, sampleRate, audioFrequency); err != nil {
		return err
	}
	unit, err := unitDuration(wordsPerMinute)
	if err != nil {
		return err
	}
	return WriteSilence(writer, sampleRate, 7*unit)
}

// ValidAudioFrequency reports whether a tone offset is non-negative and below
// the Nyquist frequency for sampleRate.
func ValidAudioFrequency(sampleRate, audioFrequency int64) bool {
	if sampleRate < 2 || audioFrequency < 0 {
		return false
	}
	halfRate := sampleRate / 2
	return audioFrequency < halfRate || (sampleRate%2 != 0 && audioFrequency == halfRate)
}

// WriteIQ modulates elements as a complex tone during marks and writes zero
// IQ samples during spaces. The phase continues through spaces, so each mark
// starts coherently. A zero audio frequency produces an on-off keyed carrier
// at the HackRF center frequency.
func WriteIQ(writer io.Writer, elements []Element, sampleRate, audioFrequency int) error {
	if writer == nil {
		return fmt.Errorf("cw: writer must not be nil")
	}
	if len(elements) == 0 {
		return fmt.Errorf("cw: elements must not be empty")
	}
	if sampleRate < 2 {
		return fmt.Errorf("cw: sample rate must be at least 2 Hz")
	}
	if !ValidAudioFrequency(int64(sampleRate), int64(audioFrequency)) {
		return fmt.Errorf("cw: audio frequency must be non-negative and below half the sample rate")
	}

	buffer := make([]byte, iqChunkSamples*2)
	phase := 0.0
	phaseStep := 2 * math.Pi * float64(audioFrequency) / float64(sampleRate)
	for _, element := range elements {
		if element.Duration < 0 {
			return fmt.Errorf("cw: element duration must not be negative")
		}
		if element.Duration == 0 {
			continue
		}
		sampleCount := uint64(element.Duration) * uint64(sampleRate) / uint64(time.Second)
		for first := uint64(0); first < sampleCount; {
			count := uint64(iqChunkSamples)
			if remaining := sampleCount - first; remaining < count {
				count = remaining
			}
			for offset := uint64(0); offset < count; offset++ {
				bufferIndex := offset * 2
				if element.Mark {
					buffer[bufferIndex] = byte(int8(math.Round(math.Cos(phase) * iqAmplitude * 127)))
					buffer[bufferIndex+1] = byte(int8(math.Round(math.Sin(phase) * iqAmplitude * 127)))
				} else {
					buffer[bufferIndex] = 0
					buffer[bufferIndex+1] = 0
				}
				phase += phaseStep
				if phase >= 2*math.Pi {
					phase -= 2 * math.Pi
				}
			}
			if err := writeAll(writer, buffer[:count*2]); err != nil {
				return err
			}
			first += count
		}
	}
	return nil
}

// WriteSilence writes duration worth of zero IQ samples at sampleRate.
func WriteSilence(writer io.Writer, sampleRate int, duration time.Duration) error {
	if writer == nil {
		return fmt.Errorf("cw: writer must not be nil")
	}
	if sampleRate <= 0 {
		return fmt.Errorf("cw: sample rate must be greater than zero")
	}
	if duration < 0 {
		return fmt.Errorf("cw: duration must not be negative")
	}
	if duration == 0 {
		return nil
	}

	totalSamples := uint64(duration) * uint64(sampleRate) / uint64(time.Second)
	buffer := make([]byte, iqChunkSamples*2)
	for remaining := totalSamples; remaining > 0; {
		count := min(remaining, uint64(iqChunkSamples))
		if err := writeAll(writer, buffer[:count*2]); err != nil {
			return err
		}
		remaining -= count
	}
	return nil
}

func unitDuration(wordsPerMinute int) (time.Duration, error) {
	if wordsPerMinute <= 0 {
		return 0, fmt.Errorf("cw: words per minute must be greater than zero")
	}
	// PARIS timing defines one dot as 1.2 / WPM seconds.
	unit := time.Duration(1_200_000_000 / int64(wordsPerMinute))
	if unit <= 0 {
		return 0, fmt.Errorf("cw: words per minute is too high")
	}
	return unit, nil
}

func writeAll(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		written, err := writer.Write(data)
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		data = data[written:]
	}
	return nil
}
