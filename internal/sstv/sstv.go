// Package sstv implements Martin M1 slow-scan television encoding and
// signed 8-bit interleaved I/Q output. It uses only the Go standard library.
//
// The Martin M1 timing constants follow the current SSTV handbook and the
// libsstv Martin descriptor: a 320 by 256 RGB image, VIS code 44, 4.862 ms sync
// pulses, 0.572 ms porches, and 146.432 ms color scans. Each color scan contains
// 320 pixels of 457.600 microseconds each. Older QEX notes describe a 256-column
// variant; this implementation intentionally uses the current 320-column layout.
package sstv
