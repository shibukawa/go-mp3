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
)

// The functions in this file are the pure Go implementations, and also the
// specifications for the SIMD implementations.
//
// The explicit conversions to float32 prevent the compiler from fusing a
// multiplication and an addition.

func matVecGeneric(dst, mat, x []float32) {
	n := len(x)
	for i := range dst {
		row := mat[i*n : (i+1)*n]
		// The accumulators represent the lanes of a vector register.
		var a0, a1, a2, a3 float32
		for j := 0; j < n; j += 4 {
			a0 += float32(row[j] * x[j])
			a1 += float32(row[j+1] * x[j+1])
			a2 += float32(row[j+2] * x[j+2])
			a3 += float32(row[j+3] * x[j+3])
		}
		dst[i] = (a0 + a2) + (a1 + a3)
	}
}

func addMulGeneric(dst, a, b []float32) {
	for i := range dst {
		dst[i] += float32(a[i] * b[i])
	}
}

func pow34AbsGeneric(dst, src []float32) float32 {
	var max float32
	for i, v := range src {
		if v < 0 {
			v = -v
		}
		// x^(3/4) = sqrt(x * sqrt(x))
		r := float32(math.Sqrt(float64(v)))
		p := float32(math.Sqrt(float64(float32(v * r))))
		dst[i] = p
		if p > max {
			max = p
		}
	}
	return max
}

func quantizeGeneric(dst []int32, src []float32, step, rounding float32) {
	for i, v := range src {
		dst[i] = int32(float32(v*step) + rounding)
	}
}

func pairCostsGeneric(acc *[PairCostLanes]int16, costs *[256][PairCostLanes]int16, ix []int32) int32 {
	var max int32
	for i := 0; i < len(ix); i += 2 {
		x, y := ix[i], ix[i+1]
		if x > max {
			max = x
		}
		if y > max {
			max = y
		}
		if x > 15 {
			x = 15
		}
		if y > 15 {
			y = 15
		}
		row := &costs[x<<4|y]
		for j := range acc {
			acc[j] += row[j]
		}
	}
	return max
}

func minMaskedDiffGeneric(a, b, mask *[PairCostLanes]int16) int16 {
	min := int16(math.MaxInt16)
	for i := range a {
		if v := (a[i] - b[i]) | mask[i]; v < min {
			min = v
		}
	}
	return min
}
