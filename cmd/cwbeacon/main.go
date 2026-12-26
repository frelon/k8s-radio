// CWBeacon modulates a Morse message and streams HackRF-compatible IQ samples.
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"strconv"
	"time"

	"github.com/frelon/k8s-radio/internal/cw"
)

func main() {
	log.SetFlags(0)
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	message := flag.String("message", "", "Morse message to transmit")
	sampleRate := flag.Int("sample-rate", 2_000_000, "HackRF sample rate in Hz")
	audioFrequency := flag.Int("audio-frequency", cw.DefaultAudioFrequency, "CW tone offset in Hz")
	wordsPerMinute := flag.Int("words-per-minute", cw.DefaultWordsPerMinute, "Morse sending speed")
	host := flag.String("host", "", "HackRF transmitter stream host")
	port := flag.Int("port", 1234, "HackRF transmitter stream port")
	flag.Parse()

	if *sampleRate < 2_000_000 || *sampleRate > 20_000_000 {
		return fmt.Errorf("sample rate must be between 2000000 and 20000000 Hz")
	}
	if !cw.ValidAudioFrequency(int64(*sampleRate), int64(*audioFrequency)) {
		return fmt.Errorf("audio frequency must be non-negative and below half the sample rate")
	}
	if *host == "" {
		return fmt.Errorf("host must not be empty")
	}
	if *port < 1 || *port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	if _, err := cw.Encode(*message, *wordsPerMinute); err != nil {
		return fmt.Errorf("could not encode CW message: %w", err)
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

		// Keep the connection open between messages. The HackRF transmitter
		// exits when its client disconnects, so a failed write triggers a clean
		// reconnect instead of leaving a half-transmitted message on the air.
		if err := cw.WriteMessage(connection, *message, *sampleRate, *audioFrequency, *wordsPerMinute); err != nil {
			log.Printf("Could not stream CW message: %v", err)
			_ = connection.Close()
			connection = nil
			time.Sleep(time.Second)
		}
	}
}
