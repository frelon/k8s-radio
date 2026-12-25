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
	"fmt"
	"math"
)

const (
	// SampleRate12k and SampleRate48k are the supported encoder rates.
	SampleRate12k = 12000
	SampleRate48k = 48000

	symbolCount           = 79
	samplesPerSymbol12k   = 1920
	gaussianFilterBT      = 2.0
	minimumAudioFrequency = 80.0
	maximumAudioFrequency = 4920.0
)

// ToneSequence is the 79-symbol FT8 channel sequence. Each value is an
// eight-FSK tone number in the range 0 through 7.
type ToneSequence [symbolCount]uint8

// Encoder generates real FT8 passband waveforms.
type Encoder struct {
	sampleRate     int
	audioFrequency float64
}

// NewEncoder creates an FT8 encoder. The audio frequency is the offset of the
// FT8 passband from the radio center frequency, in Hz.
func NewEncoder(sampleRate int, audioFrequency float64) (*Encoder, error) {
	if sampleRate != SampleRate12k && sampleRate != SampleRate48k {
		return nil, fmt.Errorf("ft8: unsupported sample rate %d (want 12000 or 48000)", sampleRate)
	}
	if math.IsNaN(audioFrequency) || math.IsInf(audioFrequency, 0) ||
		audioFrequency < minimumAudioFrequency || audioFrequency > maximumAudioFrequency {
		return nil, fmt.Errorf("ft8: audio frequency must be between 80 and 4920 Hz")
	}
	return &Encoder{sampleRate: sampleRate, audioFrequency: audioFrequency}, nil
}

// Encode encodes a standard FT8 message and returns its real passband
// waveform. The returned slice contains float32 samples in the range [-1, 1].
func (e *Encoder) Encode(message string) ([]float32, error) {
	tones, err := encodeTones(message)
	if err != nil {
		return nil, err
	}
	return e.modulate(tones), nil
}

func (e *Encoder) modulate(tones ToneSequence) []float32 {
	nsps := samplesPerSymbol12k
	if e.sampleRate == SampleRate48k {
		nsps *= 4
	}

	// Build the smoothed frequency-deviation waveform. The extra two symbol
	// periods provide the dummy symbols at the beginning and end.
	dphi := make([]float64, (symbolCount+2)*nsps)
	pulse := make([]float64, 3*nsps)
	for i := range pulse {
		t := (float64(i) - 1.5*float64(nsps)) / float64(nsps)
		pulse[i] = gaussianPulse(gaussianFilterBT, t)
	}

	peak := 2 * math.Pi / float64(nsps)
	for symbol, tone := range tones {
		base := symbol * nsps
		for i, value := range pulse {
			dphi[base+i] += peak * value * float64(tone)
		}
	}

	// Extend the first and last tones into the dummy symbol periods.
	for i := nsps; i < 3*nsps; i++ {
		dphi[i-nsps] += peak * pulse[i] * float64(tones[0])
	}
	lastBase := symbolCount * nsps
	for i := 0; i < 2*nsps; i++ {
		dphi[lastBase+i] += peak * pulse[i] * float64(tones[symbolCount-1])
	}

	carrierStep := 2 * math.Pi * e.audioFrequency / float64(e.sampleRate)
	for i := range dphi {
		dphi[i] += carrierStep
	}

	waveform := make([]float32, symbolCount*nsps)
	phase := 0.0
	for i := range waveform {
		waveform[i] = float32(math.Sin(phase))
		phase += dphi[nsps+i]
	}

	// Raised-cosine envelope shaping avoids clicks at the frame boundaries.
	rampLength := nsps / 8
	for i := range rampLength {
		angle := 2 * math.Pi * float64(i) / float64(2*rampLength)
		waveform[i] *= float32((1 - math.Cos(angle)) / 2)
		waveform[len(waveform)-rampLength+i] *= float32((1 + math.Cos(angle)) / 2)
	}
	return waveform
}

func gaussianPulse(bt, t float64) float64 {
	c := math.Pi * math.Sqrt(2/math.Ln2)
	return 0.5 * (math.Erf(c*bt*(t+0.5)) - math.Erf(c*bt*(t-0.5)))
}
