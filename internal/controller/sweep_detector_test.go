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

package controller

import (
	"fmt"
	"testing"
	"time"
)

func TestParseSweepRow(t *testing.T) {
	tests := []struct {
		name      string
		line      string
		hzLow     int64
		binWidth  float64
		power     []float64
		at        time.Time
		expectErr bool
	}{
		{
			name: "hackrf row with fractional seconds",
			// Line shape from a live hackrf_sweep capture.
			line:     "2026-12-22, 09:07:42.867437, 88000000, 93000000, 98039.22, 204, -50.41, -52.78, -51.64",
			hzLow:    88_000_000,
			binWidth: 98039.22,
			power:    []float64{-50.41, -52.78, -51.64},
			at:       time.Date(2026, 12, 22, 9, 7, 42, 867_437_000, time.UTC),
		},
		{
			name:     "rtl_power row without fractional seconds",
			line:     "2026-12-22, 09:07:42, 24000000, 108000000, 100000.0, 200, -30.5, -31",
			hzLow:    24_000_000,
			binWidth: 100_000,
			power:    []float64{-30.5, -31},
			at:       time.Date(2026, 12, 22, 9, 7, 42, 0, time.UTC),
		},
		{
			name:      "status lines are not rows",
			line:      "Exiting...",
			expectErr: true,
		},
		{
			name:      "negative bin width is rejected",
			line:      "2026-12-22, 09:07:42, 88000000, 93000000, -100, 204, -50",
			expectErr: true,
		},
		{
			name:      "malformed power value is rejected",
			line:      "2026-12-22, 09:07:42, 88000000, 93000000, 100, 204, gone",
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row, err := parseSweepRow(tt.line)
			if tt.expectErr {
				if err == nil {
					t.Fatalf("expected an error for line %q", tt.line)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if row.hzLow != tt.hzLow {
				t.Errorf("hzLow = %d, want %d", row.hzLow, tt.hzLow)
			}
			if row.binWidth != tt.binWidth {
				t.Errorf("binWidth = %v, want %v", row.binWidth, tt.binWidth)
			}
			if fmt.Sprint(row.power) != fmt.Sprint(tt.power) {
				t.Errorf("power = %v, want %v", row.power, tt.power)
			}
			if !row.time.Equal(tt.at) {
				t.Errorf("time = %v, want %v", row.time, tt.at)
			}
		})
	}
}

func TestSweepAccumulator(t *testing.T) {
	const threshold = -40.0
	first := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	second := first.Add(time.Second)

	acc := newSweepAccumulator(threshold)
	acc.addRow(sweepRow{hzLow: 88_000_000, binWidth: 100, power: []float64{-60, -30}, time: first})
	acc.addRow(sweepRow{hzLow: 88_000_000, binWidth: 100, power: []float64{-20, -40}, time: second})

	bin := acc.bins[88_000_000]
	if bin.peak != -20 {
		t.Errorf("stronger later sample did not lift the peak: %v", bin.peak)
	}
	if !bin.first.Equal(first) || !bin.last.Equal(second) {
		t.Errorf("first = %v, last = %v, want %v/%v", bin.first, bin.last, first, second)
	}

	weaker := acc.bins[88_000_100]
	if weaker.peak != -30 {
		t.Errorf("weaker later sample changed the peak: %v", weaker.peak)
	}
	if !weaker.last.Equal(second) {
		t.Errorf("last seen was not updated for an unchanged peak: %v", weaker.last)
	}

	if !acc.lastRowTime().Equal(second) {
		t.Errorf("lastRowTime = %v, want %v", acc.lastRowTime(), second)
	}
}

func TestSweepAccumulatorSignals(t *testing.T) {
	// threshold and the fixed signalBinFreshness/duty gates of the
	// accumulator define which bins form signals.
	const threshold = -40.0
	freshness := signalBinFreshness
	at := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	rowAt := func(hzLow int64, power ...float64) sweepRow {
		return sweepRow{hzLow: hzLow, binWidth: 100, power: power, time: at}
	}

	// repeat feeds a row several times so its bins build up enough hits
	// to pass the duty gate, the way real carriers do.
	repeat := func(acc *sweepAccumulator, n int, row sweepRow) {
		for range n {
			acc.addRow(row)
		}
	}

	t.Run("runs of adjacent bins merge into one signal", func(t *testing.T) {
		acc := newSweepAccumulator(threshold)
		// Six adjacent strong bins at 88.0–88.05 MHz and one isolated
		// strong bin at 99 MHz inside otherwise weak bins.
		repeat(acc, 5, rowAt(88_000_000, -30, -30, -30))
		repeat(acc, 5, rowAt(88_000_300, -30, -30, -30))
		repeat(acc, 5, rowAt(98_999_900, -50, -50))
		repeat(acc, 5, rowAt(99_000_000, -10, -90))

		signals := acc.signals(0)
		if len(signals) != 2 {
			t.Fatalf("got %d signals, want 2: %+v", len(signals), signals)
		}

		strong, weak := signals[0], signals[1]

		if strong.peak != -10 || strong.peakFreq != 99_000_000 {
			t.Errorf("strongest first violated: peak %v at %v", strong.peak, strong.peakFreq)
		}
		if strong.center != 99_000_000 || strong.bandwidth != 100 {
			t.Errorf("isolated bin mis-shaped: center %v bandwidth %v", strong.center, strong.bandwidth)
		}

		if weak.center != 88_000_250 {
			t.Errorf("merged center = %v, want 88.00025 MHz", weak.center)
		}
		if weak.bandwidth != 600 {
			t.Errorf("merged bandwidth = %v, want 600 Hz", weak.bandwidth)
		}
	})

	t.Run("gaps wider than a bin split signals", func(t *testing.T) {
		acc := newSweepAccumulator(threshold)
		repeat(acc, 5, rowAt(88_000_000, -30, -30, -30))

		// The rows cover 88.0–88.01 MHz and 88.05–88.06 MHz; the 49.8
		// kHz gap exceeds one bin width and must split the signals.
		repeat(acc, 5, rowAt(88_050_000, -30, -30))

		signals := acc.signals(0)
		if len(signals) != 2 {
			t.Fatalf("got %d signals, want 2: %+v", len(signals), signals)
		}
	})

	t.Run("maxSignals keeps the strongest", func(t *testing.T) {
		acc := newSweepAccumulator(threshold)
		repeat(acc, 5, rowAt(88_000_000, -20))
		repeat(acc, 5, rowAt(88_100_000, -10))
		repeat(acc, 5, rowAt(88_200_000, -30))

		signals := acc.signals(2)
		if len(signals) != 2 {
			t.Fatalf("got %d signals, want 2", len(signals))
		}
		if signals[0].peak != -10 || signals[1].peak != -20 {
			t.Errorf("cap did not keep the strongest: %+v", signals)
		}
	})

	t.Run("quiet accumulators produce no signals", func(t *testing.T) {
		acc := newSweepAccumulator(threshold)
		if got := acc.signals(16); len(got) != 0 {
			t.Errorf("empty accumulator produced %+v", got)
		}

		repeat(acc, 5, rowAt(88_000_000, -60))
		if got := acc.signals(16); len(got) != 0 {
			t.Errorf("all-quiet accumulator produced %+v", got)
		}
	})

	t.Run("bins that rarely beat the threshold do not form signals", func(t *testing.T) {
		acc := newSweepAccumulator(threshold)

		// A steady carrier next to a fluttering bin that only crosses
		// the threshold in 1 of 100 rows, with a higher record peak.
		carrier := rowAt(88_000_000, -20)
		repeat(acc, 480, carrier)
		flutter := rowAt(88_000_100, -60)
		loud := rowAt(88_000_100, -15)
		for i := range 100 {
			acc.addRow(flutter)
			if i == 42 {
				acc.addRow(loud)
			}
		}

		signals := acc.signals(0)
		if len(signals) != 1 {
			t.Fatalf("got %d signals, want 1: %+v", len(signals), signals)
		}
		if signals[0].center != 88_000_000 {
			t.Errorf("flutter bin survived: %+v", signals)
		}
	})

	t.Run("stale hits age out of the signal list", func(t *testing.T) {
		// A transient spike crosses the threshold once, then goes quiet
		// for longer than the freshness window while a neighbouring
		// carrier keeps hitting and other rows keep the accumulator's
		// newest row recent.
		later := at.Add(freshness + time.Second)

		acc := newSweepAccumulator(threshold)
		repeat(acc, 3, rowAt(88_000_000, -20, -20)) // carrier bins 88.0000–88.0001
		repeat(acc, 3, rowAt(88_000_200, -25, -20)) // carrier bins 88.0002–88.0003
		acc.addRow(rowAt(88_000_400, -50, -30))     // bin 88.0005 spikes once
		acc.addRow(sweepRow{hzLow: 88_000_000, binWidth: 100, power: []float64{-25, -25, -25, -25}, time: later})
		acc.addRow(sweepRow{hzLow: 88_000_400, binWidth: 100, power: []float64{-60}, time: later})

		signals := acc.signals(0)
		if len(signals) != 1 {
			t.Fatalf("got %d signals, want 1: %+v", len(signals), signals)
		}
		if signals[0].center != 88_000_150 {
			t.Errorf("stale bins survived: %+v", signals)
		}
		if signals[0].bandwidth != 400 {
			t.Errorf("bandwidth = %v, want 400 Hz", signals[0].bandwidth)
		}
		// The record peak of the surviving bins predates the newest row.
		if signals[0].peak != -20 {
			t.Errorf("peak regressed: %+v", signals[0])
		}
	})
}
