// Copyright 2017 Hajime Hoshi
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

package bits_test

import (
	"testing"

	. "github.com/shibukawa/go-mp3/internal/bits"
)

func TestBits(t *testing.T) {
	b1 := byte(85)  // 01010101
	b2 := byte(170) // 10101010
	b3 := byte(204) // 11001100
	b4 := byte(51)  // 00110011
	b := New([]byte{b1, b2, b3, b4})
	if b.Bits(1) != 0 {
		t.Fail()
	}
	if b.Bits(1) != 1 {
		t.Fail()
	}
	if b.Bits(1) != 0 {
		t.Fail()
	}
	if b.Bits(1) != 1 {
		t.Fail()
	}
	if b.Bits(8) != 90 /* 01011010 */ {
		t.Fail()
	}
	if b.Bits(12) != 2764 /* 101011001100 */ {
		t.Fail()
	}
}

func TestWriter(t *testing.T) {
	w := &Writer{}
	w.Write(0x5, 4)     // 0101
	w.Write(0xffff5, 4) // 0101 (the upper bits must be ignored)
	w.Write(0, 0)
	w.Write(0x2a, 6)        // 101010
	w.Write(0xdeadbeef, 32) // 32 bits across byte boundaries
	w.Write(1, 1)
	if got, want := w.BitLen(), 47; got != want {
		t.Errorf("BitLen() = %d, want %d", got, want)
	}

	b := New(w.Bytes())
	if got, want := w.BitLen(), 48; got != want {
		t.Errorf("BitLen() after Bytes() = %d, want %d", got, want)
	}
	for _, c := range []struct{ n, want int }{{8, 0x55}, {6, 0x2a}, {16, 0xdead}, {16, 0xbeef}, {1, 1}, {1, 0}} {
		if got := b.Bits(c.n); got != c.want {
			t.Errorf("Bits(%d) = %#x, want %#x", c.n, got, c.want)
		}
	}

	w.Reset()
	if got := w.BitLen(); got != 0 {
		t.Errorf("BitLen() after Reset() = %d, want 0", got)
	}
}
