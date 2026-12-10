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

// Package vec provides vector operations that are accelerated with SIMD
// instructions (NEON on arm64 and SSE2 on amd64).
//
// All the functions return exactly the same results on all the
// architectures, including the ones without SIMD implementations: the
// floating point operations are never fused (e.g., into FMA), and the order
// of the operations is fixed as if a vector register had 4 lanes.
// Thus the pure Go implementations in this package are the specifications.
//
// The pure Go implementations are always used when the build tag purego is
// specified.
package vec

// PairCostLanes is the number of lanes of the costs for PairCosts and
// MinMaskedDiff.
const PairCostLanes = 32

// MatVec calculates the product of a matrix and a vector: dst = mat * x.
//
// mat is a matrix with len(dst) rows and len(x) columns in the row-major
// order. len(x) must be a multiple of 4.
func MatVec(dst, mat, x []float32) {
	if len(x)%4 != 0 {
		panic("vec: len(x) must be a multiple of 4")
	}
	if len(mat) < len(dst)*len(x) {
		panic("vec: mat is too short")
	}
	if len(dst) == 0 || len(x) == 0 {
		for i := range dst {
			dst[i] = 0
		}
		return
	}
	matVec(dst, mat, x)
}

// AddMul adds the element-wise products of a and b to dst:
// dst[i] += a[i] * b[i].
//
// len(dst) must be a multiple of 4, and a and b must not be shorter than dst.
func AddMul(dst, a, b []float32) {
	if len(dst)%4 != 0 {
		panic("vec: len(dst) must be a multiple of 4")
	}
	if len(a) < len(dst) || len(b) < len(dst) {
		panic("vec: a and b must not be shorter than dst")
	}
	if len(dst) == 0 {
		return
	}
	addMul(dst, a, b)
}

// Pow34Abs calculates |src[i]|^(3/4) for each element, and returns the
// maximum value of the results.
//
// len(src) must be a multiple of 4, and dst must not be shorter than src.
func Pow34Abs(dst, src []float32) float32 {
	if len(src)%4 != 0 {
		panic("vec: len(src) must be a multiple of 4")
	}
	if len(dst) < len(src) {
		panic("vec: dst must not be shorter than src")
	}
	if len(src) == 0 {
		return 0
	}
	return pow34Abs(dst, src)
}

// Quantize calculates int32(src[i]*step + rounding) for each element.
// The fractions are truncated. The results must be in the range of int32.
//
// len(src) must be a multiple of 4, and dst must not be shorter than src.
func Quantize(dst []int32, src []float32, step, rounding float32) {
	if len(src)%4 != 0 {
		panic("vec: len(src) must be a multiple of 4")
	}
	if len(dst) < len(src) {
		panic("vec: dst must not be shorter than src")
	}
	if len(src) == 0 {
		return
	}
	quantize(dst, src, step, rounding)
}

// PairCosts accumulates the costs of pairs of values and returns the maximum
// value in ix.
//
// For each pair (x, y) = (ix[2*i], ix[2*i+1]), the row of costs at the index
// min(x, 15)<<4 | min(y, 15) is added to acc.
//
// len(ix) must be even, and the values must not be negative.
func PairCosts(acc *[PairCostLanes]int16, costs *[256][PairCostLanes]int16, ix []int32) int32 {
	if len(ix)%2 != 0 {
		panic("vec: len(ix) must be even")
	}
	if len(ix) == 0 {
		return 0
	}
	return pairCosts(acc, costs, ix)
}

// MinMaskedDiff returns the minimum value of (a[i] - b[i]) | mask[i].
func MinMaskedDiff(a, b, mask *[PairCostLanes]int16) int16 {
	return minMaskedDiff(a, b, mask)
}
