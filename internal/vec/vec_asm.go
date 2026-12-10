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

//go:build (arm64 || amd64) && !purego
// +build arm64 amd64
// +build !purego

package vec

// The functions below are implemented in assembly.
// The preconditions are checked by the exported functions.

//go:noescape
func matVec(dst, mat, x []float32)

//go:noescape
func addMul(dst, a, b []float32)

//go:noescape
func pow34Abs(dst, src []float32) float32

//go:noescape
func quantize(dst []int32, src []float32, step, rounding float32)

//go:noescape
func pairCosts(acc *[PairCostLanes]int16, costs *[256][PairCostLanes]int16, ix []int32) int32

//go:noescape
func minMaskedDiff(a, b, mask *[PairCostLanes]int16) int16
