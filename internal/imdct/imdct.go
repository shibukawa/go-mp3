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

package imdct

import (
	"math"

	"github.com/shibukawa/go-mp3/internal/vec"
)

var imdctWinData = [4][36]float64{}

func init() {
	for i := 0; i < 36; i++ {
		imdctWinData[0][i] = math.Sin(math.Pi / 36 * (float64(i) + 0.5))
	}
	for i := 0; i < 18; i++ {
		imdctWinData[1][i] = math.Sin(math.Pi / 36 * (float64(i) + 0.5))
	}
	for i := 18; i < 24; i++ {
		imdctWinData[1][i] = 1.0
	}
	for i := 24; i < 30; i++ {
		imdctWinData[1][i] = math.Sin(math.Pi / 12 * (float64(i) + 0.5 - 18.0))
	}
	for i := 30; i < 36; i++ {
		imdctWinData[1][i] = 0.0
	}
	for i := 0; i < 12; i++ {
		imdctWinData[2][i] = math.Sin(math.Pi / 12 * (float64(i) + 0.5))
	}
	for i := 12; i < 36; i++ {
		imdctWinData[2][i] = 0.0
	}
	for i := 0; i < 6; i++ {
		imdctWinData[3][i] = 0.0
	}
	for i := 6; i < 12; i++ {
		imdctWinData[3][i] = math.Sin(math.Pi / 12 * (float64(i) + 0.5 - 6.0))
	}
	for i := 12; i < 18; i++ {
		imdctWinData[3][i] = 1.0
	}
	for i := 18; i < 36; i++ {
		imdctWinData[3][i] = math.Sin(math.Pi / 36 * (float64(i) + 0.5))
	}
}

const (
	// The numbers of the columns of the matrices. These are the numbers of
	// the input values (6 and 18) rounded up to multiples of 4.
	shortCols = 8
	longCols  = 20
)

var (
	// shortMatrix is the matrix of IMDCT for short blocks (the block type 2)
	// including the window. This has 12 rows.
	shortMatrix [12 * shortCols]float32

	// longMatrices are the matrices of IMDCT for long blocks including the
	// windows, indexed by the block type. These have 36 rows.
	longMatrices [4][36 * longCols]float32
)

func init() {
	const N = 12
	for p := 0; p < N; p++ {
		for m := 0; m < N/2; m++ {
			c := math.Cos(math.Pi / (2 * N) * (2*float64(p) + 1 + N/2) * (2*float64(m) + 1))
			shortMatrix[p*shortCols+m] = float32(c * imdctWinData[2][p])
		}
	}
}

func init() {
	const N = 36
	for blockType := range longMatrices {
		for p := 0; p < N; p++ {
			for m := 0; m < N/2; m++ {
				c := math.Cos(math.Pi / (2 * N) * (2*float64(p) + 1 + N/2) * (2*float64(m) + 1))
				longMatrices[blockType][p*longCols+m] = float32(c * imdctWinData[blockType][p])
			}
		}
	}
}

// Win does the inverse modified DCT and windowing.
func Win(out *[36]float32, in *[18]float32, blockType int) {
	if blockType == 2 {
		*out = [36]float32{}
		var x [shortCols]float32
		var y [12]float32
		for i := 0; i < 3; i++ {
			for m := 0; m < 6; m++ {
				x[m] = in[i+3*m]
			}
			vec.MatVec(y[:], shortMatrix[:], x[:])
			for p, v := range y {
				out[6*i+p+6] += v
			}
		}
		return
	}
	var x [longCols]float32
	copy(x[:], in[:])
	vec.MatVec(out[:], longMatrices[blockType][:], x[:])
}
