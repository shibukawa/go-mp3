// Copyright 2026 The go-mp3 Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package bits

// A Writer is a bit stream writer. Bits are written MSB first.
type Writer struct {
	buf  []byte
	acc  uint64
	nacc uint // The number of valid bits in acc. This is always less than 8 between calls.
}

// Write writes the lowest n bits of v. n must be in the range of [0, 32].
func (w *Writer) Write(v uint32, n int) {
	if n == 0 {
		return
	}
	w.acc = w.acc<<uint(n) | uint64(v)&(1<<uint(n)-1)
	w.nacc += uint(n)
	for w.nacc >= 8 {
		w.nacc -= 8
		w.buf = append(w.buf, byte(w.acc>>w.nacc))
	}
}

// BitLen returns the number of the written bits.
func (w *Writer) BitLen() int {
	return len(w.buf)*8 + int(w.nacc)
}

// Align pads zero bits until the next byte boundary.
func (w *Writer) Align() {
	if w.nacc > 0 {
		w.Write(0, 8-int(w.nacc))
	}
}

// Bytes returns the written bytes.
// If the stream is not byte-aligned, zero bits are padded.
//
// The returned slice is valid until the next call of w's methods.
func (w *Writer) Bytes() []byte {
	w.Align()
	return w.buf
}

// Reset clears the stream, keeping the allocated buffer.
func (w *Writer) Reset() {
	w.buf = w.buf[:0]
	w.acc = 0
	w.nacc = 0
}
