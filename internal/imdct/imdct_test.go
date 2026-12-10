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

package imdct_test

import (
	"math"
	"math/rand"
	"testing"

	. "github.com/shibukawa/go-mp3/internal/imdct"
)

// window returns the window for the block type (ISO/IEC 11172-3 2.4.3.4.10.3).
func window(blockType int, i int) float64 {
	long := func(i int) float64 {
		return math.Sin(math.Pi / 36 * (float64(i) + 0.5))
	}
	short := func(i int) float64 {
		return math.Sin(math.Pi / 12 * (float64(i) + 0.5))
	}
	switch blockType {
	case 0:
		return long(i)
	case 1:
		switch {
		case i < 18:
			return long(i)
		case i < 24:
			return 1
		case i < 30:
			return short(i - 18)
		}
		return 0
	case 2:
		return short(i)
	case 3:
		switch {
		case i < 6:
			return 0
		case i < 12:
			return short(i - 6)
		case i < 18:
			return 1
		}
		return long(i)
	}
	panic("not reached")
}

// win is a naive implementation of Win.
func win(in *[18]float32, blockType int) [36]float64 {
	var out [36]float64
	if blockType == 2 {
		const n = 12
		for i := 0; i < 3; i++ {
			for p := 0; p < n; p++ {
				sum := 0.0
				for m := 0; m < n/2; m++ {
					sum += float64(in[i+3*m]) * math.Cos(math.Pi/(2*n)*float64((2*p+1+n/2)*(2*m+1)))
				}
				out[6*i+p+6] += sum * window(blockType, p)
			}
		}
		return out
	}
	const n = 36
	for p := 0; p < n; p++ {
		sum := 0.0
		for m := 0; m < n/2; m++ {
			sum += float64(in[m]) * math.Cos(math.Pi/(2*n)*float64((2*p+1+n/2)*(2*m+1)))
		}
		out[p] = sum * window(blockType, p)
	}
	return out
}

func TestWin(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for blockType := 0; blockType < 4; blockType++ {
		for i := 0; i < 100; i++ {
			var in [18]float32
			for j := range in {
				in[j] = rnd.Float32()*2 - 1
			}
			// The output must be overwritten.
			var got [36]float32
			for j := range got {
				got[j] = rnd.Float32()
			}
			Win(&got, &in, blockType)
			want := win(&in, blockType)
			for j := range got {
				if math.Abs(float64(got[j])-want[j]) > 1e-5 {
					t.Fatalf("block type %d: out[%d]: got %v, want %v", blockType, j, got[j], want[j])
				}
			}
		}
	}
}
