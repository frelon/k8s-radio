// SSTVBeacon decodes an image and continuously streams Martin M1 SSTV I/Q samples.
package main

import (
	"flag"
	"fmt"
	"image"
	"log"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/frelon/k8s-radio/internal/sstv"
)

const (
	defaultSampleRate = 2_000_000
	frameGap          = time.Second
	streamDeadline    = 5 * time.Minute
)

func main() {
	log.SetFlags(0)
	//nolint:staticcheck // run returns only errors; it never returns nil.
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

//nolint:staticcheck // run only returns errors; it never returns nil.
func run() error {
	mode := flag.String("mode", "martin-m1", "SSTV mode to transmit")
	sampleRate := flag.Int("sample-rate", defaultSampleRate, "HackRF sample rate in Hz")
	imagePath := flag.String("image", "", "JPEG or PNG image to transmit")
	host := flag.String("host", "", "HackRF transmitter stream host")
	port := flag.Int("port", 1234, "HackRF transmitter stream port")
	flag.Parse()

	if err := validateArgs(*mode, *sampleRate, *imagePath, *host, *port); err != nil {
		return err
	}
	encoder, err := sstv.NewEncoder(*sampleRate)
	if err != nil {
		return fmt.Errorf("could not create SSTV encoder: %w", err)
	}
	address := net.JoinHostPort(*host, strconv.Itoa(*port))

	var connection net.Conn
	for {
		log.Printf("Transmitting image %s", *imagePath)

		// Decode before every frame so an image replaced in the mounted volume is
		// used by the next frame. Invalid images fail the Pod instead of being
		// transmitted as a partially decoded picture.
		img, err := readImage(*imagePath)
		if err != nil {
			if connection != nil {
				_ = connection.Close()
			}
			return err
		}

		if connection == nil {
			connection, err = net.DialTimeout("tcp", address, 5*time.Second)
			if err != nil {
				log.Printf("Could not connect to transmitter: %v", err)
				time.Sleep(time.Second)
				continue
			}
		}
		if err := connection.SetDeadline(time.Now().Add(streamDeadline)); err != nil {
			_ = connection.Close()
			connection = nil
			continue
		}

		// A failed write can leave a partial frame on the wire. Closing the
		// connection makes the HackRF transmitter exit; the next connection starts
		// with a complete frame from the beginning.
		if err := encoder.WriteFrame(connection, img); err != nil {
			log.Printf("Could not stream SSTV frame: %v", err)
			_ = connection.Close()
			connection = nil
			encoder, err = sstv.NewEncoder(*sampleRate)
			if err != nil {
				return fmt.Errorf("could not reset SSTV encoder: %w", err)
			}
			time.Sleep(time.Second)
			continue
		}
		if err := sstv.WriteSilence(connection, *sampleRate, frameGap); err != nil {
			log.Printf("Could not stream SSTV frame gap: %v", err)
			_ = connection.Close()
			connection = nil
			encoder, err = sstv.NewEncoder(*sampleRate)
			if err != nil {
				return fmt.Errorf("could not reset SSTV encoder: %w", err)
			}
			time.Sleep(time.Second)
		}
	}
}

func validateArgs(mode string, sampleRate int, imagePath, host string, port int) error {
	if mode != "martin-m1" {
		return fmt.Errorf("unsupported SSTV mode %q (want martin-m1)", mode)
	}
	if sampleRate < 2_000_000 || sampleRate > 20_000_000 {
		return fmt.Errorf("sample rate must be between 2000000 and 20000000 Hz")
	}
	if imagePath == "" {
		return fmt.Errorf("image must not be empty")
	}
	if host == "" {
		return fmt.Errorf("host must not be empty")
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	return nil
}

func readImage(filePath string) (image.Image, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("could not open image: %w", err)
	}
	defer func() { _ = file.Close() }()

	img, err := sstv.DecodeImage(file)
	if err != nil {
		return nil, fmt.Errorf("could not decode image: %w", err)
	}
	return img, nil
}
