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

//go:build (!arm64 && !amd64) || purego
// +build !arm64,!amd64 purego

package vec

func matVec(dst, mat, x []float32) {
	matVecGeneric(dst, mat, x)
}

func addMul(dst, a, b []float32) {
	addMulGeneric(dst, a, b)
}

func pow34Abs(dst, src []float32) float32 {
	return pow34AbsGeneric(dst, src)
}

func quantize(dst []int32, src []float32, step, rounding float32) {
	quantizeGeneric(dst, src, step, rounding)
}

func pairCosts(acc *[PairCostLanes]int16, costs *[256][PairCostLanes]int16, ix []int32) int32 {
	return pairCostsGeneric(acc, costs, ix)
}

func minMaskedDiff(a, b, mask *[PairCostLanes]int16) int16 {
	return minMaskedDiffGeneric(a, b, mask)
}
