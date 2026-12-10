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

package huffman

import (
	"github.com/shibukawa/go-mp3/internal/bits"
)

// MaxLinbitsValue is the maximum absolute value that can be encoded in the
// big-values region. This is 15 + (the maximum value of 13 linbits).
const MaxLinbitsValue = 15 + 8191

// An EncodeTable is a Huffman table for encoding.
//
// For the tables of the big-values region (1 to 31), the index of Code and
// Len is x<<4|y. For the tables of the count1 region (32 and 33), the index
// is v<<3|w<<2|x<<1|y.
type EncodeTable struct {
	// Linbits is the number of the bits to represent the part of a value
	// exceeding 15.
	Linbits int

	// MaxValue is the maximum value that has its own code word.
	MaxValue int

	Code [256]uint32
	Len  [256]uint8
}

// EncodeTables are the encoding counterparts of the decoding tables.
// The tables that are not defined in the spec (0, 4 and 14) are nil.
//
// The tables are derived from the decoding trees, so both always agree.
var EncodeTables [len(huffmanMain)]*EncodeTable

func init() {
	// Some tables share the same tree with different linbits.
	trees := map[*uint16]*EncodeTable{}
	for i, h := range huffmanMain {
		if h.treelen == 0 {
			continue
		}
		base, ok := trees[&h.hufftable[0]]
		if !ok {
			base = &EncodeTable{}
			base.walk(h.hufftable, 0, 0, 0)
			trees[&h.hufftable[0]] = base
		}
		t := *base
		t.Linbits = h.linbits
		EncodeTables[i] = &t
	}
}

// walk traverses the decoding tree in the same way as Decode and records the
// code word of each leaf.
func (t *EncodeTable) walk(tree []uint16, point int, code uint32, length uint8) {
	if tree[point]&0xff00 == 0 {
		v := int(tree[point] & 0xff)
		t.Code[v] = code
		t.Len[v] = length
		if x := v >> 4; x > t.MaxValue {
			t.MaxValue = x
		}
		return
	}

	// Go left in tree (bit 0).
	p := point
	for tree[p]>>8 >= 250 {
		p += int(tree[p] >> 8)
	}
	p += int(tree[p] >> 8)
	t.walk(tree, p, code<<1, length+1)

	// Go right in tree (bit 1).
	p = point
	for tree[p]&0xff >= 250 {
		p += int(tree[p] & 0xff)
	}
	p += int(tree[p] & 0xff)
	t.walk(tree, p, code<<1|1, length+1)
}

// EncodePair writes a pair of values in the big-values region.
//
// The absolute values of x and y must be encodable with the table: they must
// not exceed the table's MaxValue, or MaxValue + 2^Linbits - 1 if the table
// has linbits.
func EncodePair(w *bits.Writer, table int, x, y int) {
	t := EncodeTables[table]
	if t == nil {
		// Table 0 doesn't have any code words. All the values are 0.
		return
	}

	ax, ay := x, y
	if ax < 0 {
		ax = -ax
	}
	if ay < 0 {
		ay = -ay
	}
	cx, cy := ax, ay
	if t.Linbits > 0 {
		if cx > 15 {
			cx = 15
		}
		if cy > 15 {
			cy = 15
		}
	}

	idx := cx<<4 | cy
	w.Write(t.Code[idx], int(t.Len[idx]))
	if t.Linbits > 0 && cx == 15 {
		w.Write(uint32(ax-15), t.Linbits)
	}
	if x != 0 {
		w.Write(signBit(x), 1)
	}
	if t.Linbits > 0 && cy == 15 {
		w.Write(uint32(ay-15), t.Linbits)
	}
	if y != 0 {
		w.Write(signBit(y), 1)
	}
}

// EncodeQuad writes a quadruple of values in the count1 region.
// table must be 32 or 33, and the values must be -1, 0, or 1.
func EncodeQuad(w *bits.Writer, table int, v, w_, x, y int) {
	t := EncodeTables[table]
	idx := 0
	for _, a := range [...]int{v, w_, x, y} {
		idx <<= 1
		if a != 0 {
			idx |= 1
		}
	}
	w.Write(t.Code[idx], int(t.Len[idx]))
	for _, a := range [...]int{v, w_, x, y} {
		if a != 0 {
			w.Write(signBit(a), 1)
		}
	}
}

func signBit(v int) uint32 {
	if v < 0 {
		return 1
	}
	return 0
}
