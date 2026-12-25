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

// crc14ForMessage performs the FT8 CRC-14 division over the 77-bit message
// padded with 19 zero bits. The polynomial is 0x6757, with no reflection or
// final XOR. The returned bits are appended MSB-first to the message.
func crc14ForMessage(message [77]uint8) [14]uint8 {
	polynomial := [15]uint8{1, 1, 0, 0, 1, 1, 1, 0, 1, 0, 1, 0, 1, 1, 1}
	var padded [96]uint8
	copy(padded[:77], message[:])

	var remainder [15]uint8
	copy(remainder[:], padded[:15])
	for i := 0; i <= 81; i++ {
		remainder[14] = padded[i+14]
		first := remainder[0]
		if first != 0 {
			for j := range len(remainder) {
				remainder[j] = (remainder[j] + polynomial[j]) & 1
			}
		}
		copy(remainder[:14], remainder[1:])
		remainder[14] = first
	}

	var crc [14]uint8
	copy(crc[:], remainder[:14])
	return crc
}
