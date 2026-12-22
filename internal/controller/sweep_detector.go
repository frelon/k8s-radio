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
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// sweepRow is one parsed CSV row of hackrf_sweep or rtl_power output:
//
//	date, time, hz_low, hz_high, hz_bin_width, num_samples, dB, dB, ...
type sweepRow struct {
	hzLow    int64
	binWidth float64
	power    []float64
	time     time.Time
}

// parseSweepRow parses one CSV line of sweep output. The geometry of a row
// is defined by its hz_low and hz_bin_width columns: hackrf_sweep prints a
// misleading num_samples column (its FFT size, four times the number of
// values it emits), so the value count is never used to derive frequencies.
func parseSweepRow(line string) (sweepRow, error) {
	fields := strings.Split(strings.TrimSpace(line), ",")
	if len(fields) < 7 {
		return sweepRow{}, fmt.Errorf("sweep row has %d fields, need at least 7", len(fields))
	}

	for i := range fields {
		fields[i] = strings.TrimSpace(fields[i])
	}

	rowTime, err := parseSweepTimestamp(fields[0], fields[1])
	if err != nil {
		return sweepRow{}, err
	}

	hzLow, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return sweepRow{}, fmt.Errorf("invalid sweep hz_low %q: %w", fields[2], err)
	}

	binWidth, err := strconv.ParseFloat(fields[4], 64)
	if err != nil || binWidth <= 0 {
		return sweepRow{}, fmt.Errorf("invalid sweep bin width %q", fields[4])
	}

	power := make([]float64, 0, len(fields)-6)
	for _, value := range fields[6:] {
		db, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return sweepRow{}, fmt.Errorf("invalid sweep power value %q: %w", value, err)
		}
		power = append(power, db)
	}

	return sweepRow{
		hzLow:    hzLow,
		binWidth: binWidth,
		power:    power,
		time:     rowTime,
	}, nil
}

// parseSweepTimestamp parses the date and clock columns of a sweep row.
// hackrf_sweep prints fractional seconds, rtl_power does not.
func parseSweepTimestamp(date, clock string) (time.Time, error) {
	join := date + " " + clock

	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if ts, err := time.Parse(layout, join); err == nil {
			return ts, nil
		}
	}

	return time.Time{}, fmt.Errorf("invalid sweep timestamp %q", join)
}

// sweepBinPeak is the strongest power observed in one sweep bin.
type sweepBinPeak struct {
	peak  float64
	width float64

	first time.Time
	last  time.Time

	// lastHit is the most recent time the bin met the detection
	// threshold. Transient spikes age out through this field while the
	// peak keeps the strongest observation.
	lastHit time.Time

	// observations counts the rows that carried this bin and hits counts
	// the rows where the bin met the detection threshold. Their duty
	// cycle separates carriers, which beat the threshold in nearly every
	// row, from a fluttering noise floor that crosses it in a few.
	observations int64
	hits         int64
}

// sweepAccumulator tracks the strongest power seen for every bin frequency
// across all processed rows. Bins only form signals while they keep
// meeting the threshold within the hit freshness window; this keeps sparse
// transient spikes from bridging distinct signals into one.
type sweepAccumulator struct {
	bins      map[int64]sweepBinPeak
	threshold float64
	freshness time.Duration
	lastRow   time.Time
}

func newSweepAccumulator(threshold float64) *sweepAccumulator {
	return &sweepAccumulator{
		bins:      map[int64]sweepBinPeak{},
		threshold: threshold,
		freshness: signalBinFreshness,
	}
}

// lastRowTime returns the timestamp of the most recently added row.
func (a *sweepAccumulator) lastRowTime() time.Time {
	return a.lastRow
}

func (a *sweepAccumulator) addRow(row sweepRow) {
	a.lastRow = row.time

	for i, db := range row.power {
		freq := row.hzLow + int64(math.Round(float64(i)*row.binWidth))

		bin, seen := a.bins[freq]
		if !seen {
			bin = sweepBinPeak{peak: db, width: row.binWidth}
		} else if db > bin.peak {
			bin.peak = db
		}

		if bin.first.IsZero() || row.time.Before(bin.first) {
			bin.first = row.time
		}
		if row.time.After(bin.last) {
			bin.last = row.time
		}
		bin.observations++
		if db >= a.threshold {
			bin.hits++
			if row.time.After(bin.lastHit) {
				bin.lastHit = row.time
			}
		}

		a.bins[freq] = bin
	}
}

// detectedSignal is a run of adjacent above-threshold bins merged into one
// signal.
type detectedSignal struct {
	center    int64
	bandwidth int64

	peak     float64
	peakFreq int64

	first time.Time
	last  time.Time
}

// Signals only form from bins that behave like carriers: strong enough
// (peak at or above the threshold), recent (hit the threshold within the
// freshness window) and steady (beat the threshold in a duty cycle of
// sweepMinBinDuty of their rows, with at least sweepMinBinHits hits). The
// strongest maxSignals signals are returned, strongest first.
func (a *sweepAccumulator) signals(maxSignals int) []detectedSignal {
	freshUntil := a.lastRow.Add(-a.freshness)

	freqs := make([]int64, 0, len(a.bins))
	for freq, bin := range a.bins {
		if bin.peak < a.threshold || bin.lastHit.Before(freshUntil) {
			continue
		}
		if bin.hits < sweepMinBinHits || float64(bin.hits) < sweepMinBinDuty*float64(bin.observations) {
			continue
		}
		freqs = append(freqs, freq)
	}
	slices.Sort(freqs)

	var (
		signals []detectedSignal
		run     []int64
	)

	appendRun := func() {
		if len(run) == 0 {
			return
		}
		signals = append(signals, a.buildSignal(run))
		run = nil
	}

	for _, freq := range freqs {
		bin := a.bins[freq]
		if bin.peak < a.threshold {
			appendRun()
			continue
		}

		if len(run) > 0 {
			prev := run[len(run)-1]
			gap := freq - prev
			if gap > int64(1.5*a.bins[prev].width) {
				appendRun()
			}
		}

		run = append(run, freq)
	}
	appendRun()

	sort.Slice(signals, func(i, j int) bool { return signals[i].peak > signals[j].peak })
	if maxSignals > 0 && len(signals) > maxSignals {
		signals = signals[:maxSignals]
	}

	return signals
}

func (a *sweepAccumulator) buildSignal(run []int64) detectedSignal {
	signal := detectedSignal{
		center: (run[0] + run[len(run)-1]) / 2,
		// Powers are negative dB values, so the seed peak must never win
		// the maximum over a real bin.
		peak: math.Inf(-1),
	}

	widthSum := 0.0

	for _, freq := range run {
		bin := a.bins[freq]
		widthSum += bin.width

		if bin.peak > signal.peak {
			signal.peak = bin.peak
			signal.peakFreq = freq
		}

		if signal.first.IsZero() || bin.first.Before(signal.first) {
			signal.first = bin.first
		}
		if bin.last.After(signal.last) {
			signal.last = bin.last
		}
	}

	signal.bandwidth = int64(math.Round(widthSum))

	return signal
}
