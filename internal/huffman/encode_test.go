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

package huffman_test

import (
	"testing"

	"github.com/shibukawa/go-mp3/internal/bits"
	. "github.com/shibukawa/go-mp3/internal/huffman"
)

func TestEncodePair(t *testing.T) {
	for table := 1; table < 32; table++ {
		et := EncodeTables[table]
		if et == nil {
			continue
		}
		max := et.MaxValue
		if et.Linbits > 0 {
			max += 1<<uint(et.Linbits) - 1
		}
		// Test all the values around the boundaries.
		var values []int
		for v := 0; v <= max; v++ {
			if v <= 17 || v >= max-2 {
				values = append(values, v, -v)
			}
		}

		type pair struct{ x, y int }
		var pairs []pair
		w := &bits.Writer{}
		for _, x := range values {
			for _, y := range values {
				pairs = append(pairs, pair{x, y})
				EncodePair(w, table, x, y)
			}
		}

		n := w.BitLen()
		r := bits.New(w.Bytes())
		for _, p := range pairs {
			x, y, _, _, err := Decode(r, table)
			if err != nil {
				t.Fatalf("table %d: Decode failed: %v", table, err)
			}
			if x != p.x || y != p.y {
				t.Fatalf("table %d: got (%d, %d), want (%d, %d)", table, x, y, p.x, p.y)
			}
		}
		if got := r.BitPos(); got != n {
			t.Errorf("table %d: read %d bits, want %d", table, got, n)
		}
	}
}

func TestEncodeQuad(t *testing.T) {
	for table := 32; table <= 33; table++ {
		type quad struct{ v, w, x, y int }
		var quads []quad
		w := &bits.Writer{}
		for i := 0; i < 81; i++ {
			q := quad{i%3 - 1, i/3%3 - 1, i/9%3 - 1, i/27%3 - 1}
			quads = append(quads, q)
			EncodeQuad(w, table, q.v, q.w, q.x, q.y)
		}

		n := w.BitLen()
		r := bits.New(w.Bytes())
		for _, q := range quads {
			x, y, v, w, err := Decode(r, table)
			if err != nil {
				t.Fatalf("table %d: Decode failed: %v", table, err)
			}
			if got := (quad{v, w, x, y}); got != q {
				t.Fatalf("table %d: got %v, want %v", table, got, q)
			}
		}
		if got := r.BitPos(); got != n {
			t.Errorf("table %d: read %d bits, want %d", table, got, n)
		}
	}
}

func TestEncodeTableMaxValue(t *testing.T) {
	want := map[int]int{
		1: 1, 2: 2, 3: 2, 5: 3, 6: 3, 7: 5, 8: 5, 9: 5, 10: 7, 11: 7, 12: 7, 13: 15, 15: 15,
		16: 15, 24: 15, 31: 15,
	}
	for table, max := range want {
		if got := EncodeTables[table].MaxValue; got != max {
			t.Errorf("table %d: MaxValue = %d, want %d", table, got, max)
		}
	}
	for _, table := range []int{0, 4, 14} {
		if EncodeTables[table] != nil {
			t.Errorf("table %d must be nil", table)
		}
	}
}
