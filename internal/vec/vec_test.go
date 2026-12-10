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

package vec

import (
	"math"
	"math/rand"
	"testing"
)

// The tests in this file check that the implementations for the current
// architecture return exactly the same results as the pure Go ones.

// randomFloats returns random values in various magnitudes including zeros.
func randomFloats(rnd *rand.Rand, n int) []float32 {
	s := make([]float32, n)
	for i := range s {
		switch rnd.Intn(8) {
		case 0:
			// Zero
		case 1:
			s[i] = float32(math.Copysign(0, -1))
		default:
			s[i] = float32((rnd.Float64()*2 - 1) * math.Pow(2, float64(rnd.Intn(40)-30)))
		}
	}
	return s
}

func equalFloats(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Float32bits(a[i]) != math.Float32bits(b[i]) {
			return false
		}
	}
	return true
}

func TestMatVec(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for rows := 0; rows <= 9; rows++ {
		for _, cols := range []int{0, 4, 8, 12, 20, 32, 36, 64} {
			for i := 0; i < 20; i++ {
				mat := randomFloats(rnd, rows*cols)
				x := randomFloats(rnd, cols)
				got := randomFloats(rnd, rows)
				want := make([]float32, rows)
				MatVec(got, mat, x)
				if cols > 0 {
					matVecGeneric(want, mat, x)
				}
				if !equalFloats(got, want) {
					t.Fatalf("rows: %d, cols: %d: got %v, want %v", rows, cols, got, want)
				}
			}
		}
	}
}

func TestMatVecValue(t *testing.T) {
	mat := []float32{
		1, 2, 3, 4, 5, 6, 7, 8,
		-1, 0, 1, 0, -1, 0, 1, 0,
		0.5, 0.5, 0.5, 0.5, 0.25, 0.25, 0.25, 0.25,
	}
	x := []float32{1, 2, 3, 4, 5, 6, 7, 8}
	got := make([]float32, 3)
	MatVec(got, mat, x)
	if want := []float32{204, 4, 11.5}; !equalFloats(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestAddMul(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for _, n := range []int{0, 4, 8, 32, 36, 64} {
		for i := 0; i < 20; i++ {
			a := randomFloats(rnd, n)
			b := randomFloats(rnd, n)
			got := randomFloats(rnd, n)
			want := append([]float32(nil), got...)
			AddMul(got, a, b)
			addMulGeneric(want, a, b)
			if !equalFloats(got, want) {
				t.Fatalf("n: %d: got %v, want %v", n, got, want)
			}
		}
	}

	got := []float32{1, 2, 3, 4}
	AddMul(got, []float32{1, 2, 3, 4}, []float32{2, 2, -2, 0.5})
	if want := []float32{3, 6, -3, 6}; !equalFloats(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestPow34Abs(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for _, n := range []int{0, 4, 8, 36, 576} {
		for i := 0; i < 20; i++ {
			src := randomFloats(rnd, n)
			got := randomFloats(rnd, n)
			want := make([]float32, n)
			gotMax := Pow34Abs(got, src)
			wantMax := pow34AbsGeneric(want, src)
			if !equalFloats(got, want) {
				t.Fatalf("n: %d: got %v, want %v", n, got, want)
			}
			if math.Float32bits(gotMax) != math.Float32bits(wantMax) {
				t.Fatalf("n: %d: max: got %v, want %v", n, gotMax, wantMax)
			}
		}
	}

	got := make([]float32, 4)
	gotMax := Pow34Abs(got, []float32{0, 16, -81, 1})
	if want := []float32{0, 8, 27, 1}; !equalFloats(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if gotMax != 27 {
		t.Errorf("max: got %v, want 27", gotMax)
	}
}

func TestQuantize(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for _, n := range []int{0, 4, 8, 36, 576} {
		for i := 0; i < 20; i++ {
			src := make([]float32, n)
			for j := range src {
				src[j] = float32(rnd.Float64() * math.Pow(2, float64(rnd.Intn(20)-6)))
			}
			step := float32(rnd.Float64())
			const rounding = 0.4054
			got := make([]int32, n)
			for j := range got {
				got[j] = rnd.Int31()
			}
			want := make([]int32, n)
			Quantize(got, src, step, rounding)
			quantizeGeneric(want, src, step, rounding)
			for j := range got {
				if got[j] != want[j] {
					t.Fatalf("n: %d: [%d]: got %d, want %d", n, j, got[j], want[j])
				}
			}
		}
	}

	got := make([]int32, 4)
	Quantize(got, []float32{0, 1, 2.5, 100}, 2, 0.5)
	for i, want := range []int32{0, 2, 5, 200} {
		if got[i] != want {
			t.Errorf("[%d]: got %d, want %d", i, got[i], want)
		}
	}
}

func randomCosts(rnd *rand.Rand) *[256][PairCostLanes]int16 {
	var costs [256][PairCostLanes]int16
	for i := range costs {
		for j := range costs[i] {
			costs[i][j] = int16(rnd.Intn(50))
		}
	}
	return &costs
}

func TestPairCosts(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	costs := randomCosts(rnd)
	for _, n := range []int{0, 2, 4, 6, 10, 18, 576} {
		for i := 0; i < 20; i++ {
			ix := make([]int32, n)
			for j := range ix {
				switch rnd.Intn(4) {
				case 0:
					ix[j] = int32(rnd.Intn(2))
				case 1:
					ix[j] = int32(rnd.Intn(16))
				case 2:
					ix[j] = int32(rnd.Intn(20))
				default:
					ix[j] = int32(rnd.Intn(8207))
				}
			}
			var got, want [PairCostLanes]int16
			for j := range got {
				got[j] = int16(rnd.Intn(100))
				want[j] = got[j]
			}
			gotMax := PairCosts(&got, costs, ix)
			wantMax := pairCostsGeneric(&want, costs, ix)
			if got != want {
				t.Fatalf("n: %d: got %v, want %v", n, got, want)
			}
			if gotMax != wantMax {
				t.Fatalf("n: %d: max: got %d, want %d", n, gotMax, wantMax)
			}
		}
	}

	// The rows must be chosen by the clamped values.
	var acc [PairCostLanes]int16
	max := PairCosts(&acc, costs, []int32{3, 100, 15, 0, 16, 2})
	if max != 100 {
		t.Errorf("max: got %d, want 100", max)
	}
	for j := range acc {
		if want := costs[3<<4|15][j] + costs[15<<4|0][j] + costs[15<<4|2][j]; acc[j] != want {
			t.Errorf("[%d]: got %d, want %d", j, acc[j], want)
		}
	}
}

func TestMinMaskedDiff(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for i := 0; i < 1000; i++ {
		var a, b, mask [PairCostLanes]int16
		for j := range a {
			b[j] = int16(rnd.Intn(10000))
			a[j] = b[j] + int16(rnd.Intn(10000))
			if rnd.Intn(3) == 0 {
				mask[j] = math.MaxInt16
			}
		}
		got := MinMaskedDiff(&a, &b, &mask)
		want := minMaskedDiffGeneric(&a, &b, &mask)
		if got != want {
			t.Fatalf("got %d, want %d", got, want)
		}
	}

	// The minimum value can be at any lanes.
	for i := 0; i < PairCostLanes; i++ {
		var a, b, mask [PairCostLanes]int16
		for j := range a {
			a[j] = 1000
			b[j] = 100
		}
		a[i] = 500
		if got := MinMaskedDiff(&a, &b, &mask); got != 400 {
			t.Errorf("lane %d: got %d, want 400", i, got)
		}
		mask[i] = math.MaxInt16
		if got := MinMaskedDiff(&a, &b, &mask); got != 900 {
			t.Errorf("lane %d (masked): got %d, want 900", i, got)
		}
	}
}

func BenchmarkMatVec64x32(b *testing.B) {
	rnd := rand.New(rand.NewSource(1))
	mat := randomFloats(rnd, 64*32)
	x := randomFloats(rnd, 32)
	dst := make([]float32, 64)
	b.Run("simd", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			MatVec(dst, mat, x)
		}
	})
	b.Run("generic", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			matVecGeneric(dst, mat, x)
		}
	})
}

func BenchmarkPairCosts(b *testing.B) {
	rnd := rand.New(rand.NewSource(1))
	costs := randomCosts(rnd)
	ix := make([]int32, 576)
	for i := range ix {
		ix[i] = int32(rnd.Intn(16))
	}
	var acc [PairCostLanes]int16
	b.Run("simd", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			acc = [PairCostLanes]int16{}
			PairCosts(&acc, costs, ix)
		}
	})
	b.Run("generic", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			acc = [PairCostLanes]int16{}
			pairCostsGeneric(&acc, costs, ix)
		}
	})
}

func BenchmarkQuantize(b *testing.B) {
	rnd := rand.New(rand.NewSource(1))
	src := make([]float32, 576)
	for i := range src {
		src[i] = float32(rnd.Float64() * 100)
	}
	dst := make([]int32, 576)
	b.Run("simd", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			Quantize(dst, src, 0.7, 0.4054)
		}
	})
	b.Run("generic", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			quantizeGeneric(dst, src, 0.7, 0.4054)
		}
	})
}
