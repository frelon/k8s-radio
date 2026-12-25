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

// FT8Beacon modulates an FT8 message and streams HackRF-compatible IQ samples.
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"strconv"
	"time"

	"github.com/frelon/k8s-radio/internal/ft8"
)

const (
	encoderSampleRate = 48000
	ft8SlotDuration   = 15 * time.Second
	iqChunkSamples    = 32768
	iqAmplitude       = 0.5
)

func main() {
	log.SetFlags(0)
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	message := flag.String("message", "", "FT8 message to transmit")
	sampleRate := flag.Int("sample-rate", 2_000_000, "HackRF sample rate in Hz")
	audioFrequency := flag.Float64("audio-frequency", 1500, "FT8 audio offset in Hz")
	host := flag.String("host", "", "HackRF transmitter stream host")
	port := flag.Int("port", 1234, "HackRF transmitter stream port")
	flag.Parse()

	if *message == "" {
		return fmt.Errorf("message must not be empty")
	}
	if *sampleRate < 2_000_000 || *sampleRate > 20_000_000 {
		return fmt.Errorf("sample rate must be between 2000000 and 20000000 Hz")
	}
	if *audioFrequency < 80 || *audioFrequency > 4920 {
		return fmt.Errorf("audio frequency must be between 80 and 4920 Hz")
	}
	if *host == "" {
		return fmt.Errorf("host must not be empty")
	}
	if *port < 1 || *port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}

	waveform, err := encodeWaveform(*message, *audioFrequency)
	if err != nil {
		return fmt.Errorf("could not encode FT8 message: %w", err)
	}

	address := net.JoinHostPort(*host, strconv.Itoa(*port))
	var connection net.Conn
	for {
		if connection == nil {
			var err error
			connection, err = net.DialTimeout("tcp", address, 5*time.Second)
			if err != nil {
				log.Printf("Could not connect to transmitter: %v", err)
				time.Sleep(time.Second)
				continue
			}
		}

		if err := connection.SetDeadline(time.Now().Add(120 * time.Second)); err != nil {
			_ = connection.Close()
			connection = nil
			continue
		}

		// Keep the TCP connection open between frames. The HackRF transmitter
		// exits when its client disconnects, so fill the remainder of the FT8
		// slot with zero IQ samples instead of closing the connection.
		if delay := nextFT8SlotDelay(time.Now()); delay > 0 {
			if err := writeSilence(connection, *sampleRate, delay); err != nil {
				log.Printf("Could not write FT8 slot gap: %v", err)
				_ = connection.Close()
				connection = nil
				continue
			}
		}

		if err := writeIQ(connection, waveform, encoderSampleRate, *sampleRate); err != nil {
			log.Printf("Could not stream FT8 frame: %v", err)
			_ = connection.Close()
			connection = nil
		}
	}
}

func encodeWaveform(message string, audioFrequency float64) ([]float32, error) {
	encoder, err := ft8.NewEncoder(encoderSampleRate, audioFrequency)
	if err != nil {
		return nil, err
	}
	return encoder.Encode(message)
}

func nextFT8SlotDelay(now time.Time) time.Duration {
	secondsPerSlot := int64(ft8SlotDuration / time.Second)
	currentSlot := time.Unix((now.Unix()/secondsPerSlot)*secondsPerSlot, 0)
	if currentSlot.Before(now) {
		currentSlot = currentSlot.Add(ft8SlotDuration)
	}
	return currentSlot.Sub(now)
}

func writeSilence(writer io.Writer, sampleRate int, duration time.Duration) error {
	if sampleRate <= 0 {
		return fmt.Errorf("sample rate must be greater than zero")
	}
	if duration <= 0 {
		return nil
	}

	totalBytes := uint64(duration.Nanoseconds()) * uint64(sampleRate) * 2 / uint64(time.Second)
	buffer := make([]byte, iqChunkSamples*2)
	for totalBytes > 0 {
		count := min(totalBytes, uint64(len(buffer)))
		if err := writeAll(writer, buffer[:count]); err != nil {
			return err
		}
		totalBytes -= count
	}
	return nil
}

// writeIQ resamples the real FT8 passband waveform and writes interleaved
// signed 8-bit I/Q samples. A real passband signal is represented by I with Q
// set to zero; hackrf_transfer consumes this native signed 8-bit format.
func writeIQ(writer io.Writer, waveform []float32, sourceRate, targetRate int) error {
	if len(waveform) == 0 {
		return fmt.Errorf("waveform must not be empty")
	}
	if sourceRate <= 0 || targetRate <= 0 {
		return fmt.Errorf("sample rates must be greater than zero")
	}

	totalSamples := uint64(len(waveform)) * uint64(targetRate) / uint64(sourceRate)
	if totalSamples == 0 {
		return fmt.Errorf("resampled waveform is empty")
	}

	buffer := make([]byte, iqChunkSamples*2)
	for first := uint64(0); first < totalSamples; {
		count := uint64(iqChunkSamples)
		if remaining := totalSamples - first; remaining < count {
			count = remaining
		}

		for offset := uint64(0); offset < count; offset++ {
			outputIndex := first + offset
			sourcePosition := outputIndex * uint64(sourceRate)
			left := sourcePosition / uint64(targetRate)
			fraction := float64(sourcePosition%uint64(targetRate)) / float64(targetRate)

			value := float64(waveform[left])
			if left+1 < uint64(len(waveform)) {
				value = value*(1-fraction) + float64(waveform[left+1])*fraction
			}
			sample := int8(math.Round(value * iqAmplitude * 127))
			buffer[offset*2] = byte(sample)
			buffer[offset*2+1] = 0
		}

		if err := writeAll(writer, buffer[:count*2]); err != nil {
			return err
		}
		first += count
	}
	return nil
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
