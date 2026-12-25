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
	"strconv"
	"strings"
)

const (
	maxGrid4   = 32400
	tokenCount = 2063592
	max22      = 4194304
)

// EncodedMessage contains the protocol artifacts for one FT8 message.
type EncodedMessage struct {
	Bits77   [77]uint8
	Codeword [174]uint8
	Tones    ToneSequence
}

type callSuffix int

const (
	callNoSuffix callSuffix = iota
	callRover
	callPortable
)

// EncodeMessage packs a standard FT8 message and computes its CRC, LDPC
// codeword, and channel tones. The currently supported message family is the
// standard two-callsign format used by FT8Beacon, including CQ, directed
// reports, RR73, and 73.
func EncodeMessage(message string) (EncodedMessage, error) {
	bits, err := packStandardMessage(message)
	if err != nil {
		return EncodedMessage{}, err
	}
	codeword := encode17491(bits)
	return EncodedMessage{
		Bits77:   bits,
		Codeword: codeword,
		Tones:    tonesFromCodeword(codeword),
	}, nil
}

func encodeTones(message string) (ToneSequence, error) {
	encoded, err := EncodeMessage(message)
	if err != nil {
		return ToneSequence{}, err
	}
	return encoded.Tones, nil
}

func packStandardMessage(message string) ([77]uint8, error) {
	var out [77]uint8
	fields := strings.Fields(strings.ToUpper(message))
	if len(fields) < 2 || len(fields) > 4 {
		return out, fmt.Errorf("ft8: expected a standard message with two to four fields")
	}

	// CQ with an explicit callsign is normalized to the CQ_<call> form used
	// by the 28-bit call field.
	if len(fields) >= 3 && fields[0] == "CQ" {
		if _, _, _, ok := pack28WithSuffix(fields[2]); ok {
			normalized := make([]string, 0, 2+len(fields)-3)
			normalized = append(normalized, "CQ_"+fields[1], fields[2])
			normalized = append(normalized, fields[3:]...)
			fields = normalized
		}
	}

	n28a, flagA, suffixA, ok := pack28WithSuffix(fields[0])
	if !ok {
		return out, fmt.Errorf("ft8: invalid first callsign %q", fields[0])
	}
	n28b, flagB, suffixB, ok := pack28WithSuffix(fields[1])
	if !ok {
		return out, fmt.Errorf("ft8: invalid second callsign %q", fields[1])
	}

	i3 := 1
	hasPortable := suffixA == callPortable || suffixB == callPortable
	hasRover := suffixA == callRover || suffixB == callRover
	if hasPortable && hasRover {
		return out, fmt.Errorf("ft8: /P and /R suffixes cannot be combined")
	}
	if hasPortable {
		i3 = 2
	}

	ir := 0
	igrid4 := maxGrid4 + 1
	if len(fields) >= 3 {
		last := fields[len(fields)-1]
		// Current FT8 grammar gives report tokens precedence over grid-like
		// strings. In particular, RR73 is report value 32403, not grid 32373.
		if irpt, response, ok := packReportToken(last); ok {
			if response {
				ir = 1
			}
			igrid4 = maxGrid4 + irpt
		} else if grid, ok := grid4Index(last); ok {
			igrid4 = grid
			if len(fields) == 4 && fields[2] == "R" {
				ir = 1
			}
		} else {
			return out, fmt.Errorf("ft8: invalid grid locator or report %q", last)
		}
	}

	writeBits(out[0:28], n28a)
	out[28] = uint8(flagA)
	writeBits(out[29:57], n28b)
	out[57] = uint8(flagB)
	out[58] = uint8(ir)
	writeBits(out[59:74], igrid4)
	writeBits(out[74:77], i3)
	return out, nil
}

func pack28WithSuffix(call string) (int, int, callSuffix, bool) {
	call = strings.ToUpper(strings.TrimSpace(call))
	suffix := callNoSuffix
	flag := 0
	switch {
	case strings.HasSuffix(call, "/P"):
		suffix = callPortable
		flag = 1
		call = strings.TrimSuffix(call, "/P")
		if !callOK(call) {
			return 0, 0, callNoSuffix, false
		}
	case strings.HasSuffix(call, "/R"):
		suffix = callRover
		flag = 1
		call = strings.TrimSuffix(call, "/R")
		if !callOK(call) {
			return 0, 0, callNoSuffix, false
		}
	}
	n28, ok := pack28(call)
	if !ok {
		return 0, 0, callNoSuffix, false
	}
	return n28, flag, suffix, true
}

func pack28(call string) (int, bool) {
	call = strings.ToUpper(strings.TrimSpace(call))
	switch call {
	case "DE":
		return 0, true
	case "QRZ":
		return 1, true
	case "CQ":
		return 2, true
	}

	if strings.HasPrefix(call, "CQ_") {
		suffix := call[3:]
		if len(suffix) == 3 && allDigits(suffix) {
			n, err := strconv.Atoi(suffix)
			if err == nil && n >= 0 && n <= 999 {
				return 3 + n, true
			}
		}
		if len(suffix) >= 1 && len(suffix) <= 4 && allLetters(suffix) {
			padded := strings.Repeat(" ", 4-len(suffix)) + suffix
			const alphabet = " ABCDEFGHIJKLMNOPQRSTUVWXYZ"
			value := 0
			for i := range 4 {
				index := strings.IndexByte(alphabet, padded[i])
				if index < 0 {
					return 0, false
				}
				value = 27*value + index
			}
			return 1003 + value, true
		}
		return 0, false
	}

	if !callOK(call) {
		return 0, false
	}
	area := -1
	for i := len(call) - 1; i >= 1; i-- {
		if isDigit(call[i]) {
			area = i
			break
		}
	}
	if area != 1 && area != 2 {
		return 0, false
	}

	base := call
	if area == 1 {
		base = " " + call
	}
	if len(base) > 6 {
		return 0, false
	}
	base += strings.Repeat(" ", 6-len(base))

	const first = " 0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	const second = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	const third = "0123456789"
	const letters = " ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	i1 := strings.IndexByte(first, base[0])
	i2 := strings.IndexByte(second, base[1])
	i3 := strings.IndexByte(third, base[2])
	i4 := strings.IndexByte(letters, base[3])
	i5 := strings.IndexByte(letters, base[4])
	i6 := strings.IndexByte(letters, base[5])
	if i1 < 0 || i2 < 0 || i3 < 0 || i4 < 0 || i5 < 0 || i6 < 0 {
		return 0, false
	}

	value := int64(36*10*27*27*27)*int64(i1) +
		int64(10*27*27*27)*int64(i2) +
		int64(27*27*27)*int64(i3) +
		int64(27*27)*int64(i4) + int64(27*i5) + int64(i6)
	return int(value) + tokenCount + max22, true
}

func packReportToken(token string) (int, bool, bool) {
	switch token {
	case "RRR":
		return 2, false, true
	case "RR73":
		return 3, false, true
	case "73":
		return 4, false, true
	}

	response := false
	report := token
	if strings.HasPrefix(token, "R+") || strings.HasPrefix(token, "R-") {
		response = true
		report = token[1:]
	}
	if len(report) != 3 || (report[0] != '+' && report[0] != '-') || !allDigits(report[1:]) {
		return 0, false, false
	}
	snr, err := strconv.Atoi(report)
	if err != nil || snr < -50 || snr > 50 {
		return 0, false, false
	}
	if snr >= -50 && snr <= -31 {
		snr += 101
	}
	return snr + 35, response, true
}

func grid4Index(grid string) (int, bool) {
	grid = strings.ToUpper(grid)
	if len(grid) != 4 || grid[0] < 'A' || grid[0] > 'R' || grid[1] < 'A' || grid[1] > 'R' ||
		!isDigit(grid[2]) || !isDigit(grid[3]) {
		return 0, false
	}
	return int(grid[0]-'A')*18*10*10 + int(grid[1]-'A')*10*10 +
		int(grid[2]-'0')*10 + int(grid[3]-'0'), true
}

func callOK(call string) bool {
	if len(call) < 3 || call[0] == 'Q' {
		return false
	}
	digit := -1
	for i := len(call) - 1; i >= 0; i-- {
		if isDigit(call[i]) {
			digit = i
			break
		}
	}
	if digit != 1 && digit != 2 {
		return false
	}
	prefix := call[:digit]
	suffix := call[digit+1:]
	letters := 0
	for i := range prefix {
		if isLetter(prefix[i]) {
			letters++
		}
	}
	if letters == 0 {
		return false
	}
	for i := range suffix {
		if !isLetter(suffix[i]) {
			return false
		}
	}
	return true
}

func writeBits(destination []uint8, value int) {
	for i := range destination {
		shift := uint(len(destination) - 1 - i)
		destination[i] = uint8((value >> shift) & 1)
	}
}

func tonesFromCodeword(codeword [174]uint8) ToneSequence {
	const (
		sync0 = 0
		sync1 = 36
		sync2 = 72
	)
	sync := [7]uint8{3, 1, 4, 0, 6, 5, 2}
	gray := [8]uint8{0, 1, 3, 2, 5, 6, 4, 7}
	var tones ToneSequence
	for i := range 7 {
		tones[sync0+i] = sync[i]
		tones[sync1+i] = sync[i]
		tones[sync2+i] = sync[i]
	}

	bit := 0
	position := 7
	for group := range 58 {
		if group == 29 {
			position += 7
		}
		index := int(codeword[bit])<<2 | int(codeword[bit+1])<<1 | int(codeword[bit+2])
		tones[position] = gray[index]
		position++
		bit += 3
	}
	return tones
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for i := range value {
		if !isDigit(value[i]) {
			return false
		}
	}
	return true
}

func allLetters(value string) bool {
	if value == "" {
		return false
	}
	for i := range value {
		if !isLetter(value[i]) {
			return false
		}
	}
	return true
}

func isDigit(value byte) bool {
	return value >= '0' && value <= '9'
}

func isLetter(value byte) bool {
	return value >= 'A' && value <= 'Z' || value >= 'a' && value <= 'z'
}
