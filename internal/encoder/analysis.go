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

package encoder

import (
	"math"

	"github.com/shibukawa/go-mp3/internal/consts"
	"github.com/shibukawa/go-mp3/internal/vec"
)

// Delay is the number of samples by which a decoded stream is delayed
// compared to the original stream.
//
// The polyphase filterbanks (analysis + synthesis) cause 481 samples and the
// overlapping of MDCT causes 576 samples.
const Delay = 481 + consts.SamplesPerGr

const (
	numSubbands        = 32
	samplesPerSubband  = consts.SamplesPerGr / numSubbands // 18
	analysisWindowSize = 512
)

var (
	// analysisWindow is the window of the analysis polyphase filterbank
	// (C[i] in ISO/IEC 11172-3).
	analysisWindow [analysisWindowSize]float32

	// analysisMatrix is the matrix of the analysis polyphase filterbank
	// (M[i][k] in ISO/IEC 11172-3) with 32 rows and 64 columns.
	analysisMatrix [numSubbands * 64]float32

	// mdctMatrix is the matrix of MDCT for long blocks with 18 rows and 36
	// columns, including the window (the block type 0) and the scale.
	mdctMatrix [samplesPerSubband * 2 * samplesPerSubband]float32

	// aliasCs and aliasCa are the coefficients of the alias reduction
	// butterfly.
	aliasCs [8]float32
	aliasCa [8]float32
)

func init() {
	for i := range analysisWindow {
		analysisWindow[i] = consts.SynthesisWindow[i] / 32
	}

	for i := 0; i < numSubbands; i++ {
		for k := 0; k < 64; k++ {
			analysisMatrix[i*64+k] = float32(math.Cos(float64((2*i+1)*(k-16)) * math.Pi / 64))
		}
	}

	// The decoder's IMDCT doesn't scale the values, and
	// IMDCT(MDCT(x)) = (N/4) * x where N is 36. Then the scale is put here.
	const n = 2 * samplesPerSubband
	for k := 0; k < samplesPerSubband; k++ {
		for i := 0; i < n; i++ {
			w := math.Sin(math.Pi / n * (float64(i) + 0.5))
			mdctMatrix[k*n+i] = float32(w * math.Cos(math.Pi/(2*n)*float64((2*i+1+n/2)*(2*k+1))) / (n / 4))
		}
	}

	for i, c := range [...]float64{-0.6, -0.535, -0.33, -0.185, -0.095, -0.041, -0.0142, -0.0037} {
		aliasCs[i] = float32(1 / math.Sqrt(1+c*c))
		aliasCa[i] = float32(c / math.Sqrt(1+c*c))
	}
}

// filterbank is an analysis polyphase filterbank, which splits PCM samples
// into 32 subbands.
type filterbank struct {
	// x is a ring buffer of the last 512 samples. x[off] is the newest.
	// Each sample is stored twice (x[i] and x[i+512]) so that the last 512
	// samples are always contiguous at x[off:off+512].
	x   [2 * analysisWindowSize]float32
	off int
}

// analyze consumes 32 samples and calculates one sample for each subband.
func (f *filterbank) analyze(in []float32, out []float32) {
	f.off = (f.off - numSubbands) & (analysisWindowSize - 1)
	for i := 0; i < numSubbands; i++ {
		v := in[numSubbands-1-i]
		f.x[f.off+i] = v
		f.x[f.off+i+analysisWindowSize] = v
	}

	// Window the samples and fold them into 64 values.
	var y [64]float32
	x := f.x[f.off : f.off+analysisWindowSize]
	for i := 0; i < analysisWindowSize; i += 64 {
		vec.AddMul(y[:], analysisWindow[i:i+64], x[i:i+64])
	}

	vec.MatVec(out[:numSubbands], analysisMatrix[:], y[:])
}

// analyzer converts PCM samples of one channel into frequency lines.
// This is the inverse of the decoder's hybrid synthesis.
type analyzer struct {
	fb filterbank

	// sub is the samples of each subband. The first half is the samples of
	// the previous granule, and the second half is of the current granule.
	sub [numSubbands][2 * samplesPerSubband]float32
}

// analyze consumes 576 samples of pcm and calculates the 576 frequency lines.
//
// As MDCT works on the previous and the current granules, the result is
// delayed by one granule.
func (a *analyzer) analyze(pcm []float32, xr *[consts.SamplesPerGr]float32) {
	var s [numSubbands]float32
	for t := 0; t < samplesPerSubband; t++ {
		a.fb.analyze(pcm[t*numSubbands:(t+1)*numSubbands], s[:])
		for sb, v := range s {
			// Frequency inversion: this compensates the spectrum inversion of
			// the odd subbands.
			if sb&1 == 1 && t&1 == 1 {
				v = -v
			}
			a.sub[sb][samplesPerSubband+t] = v
		}
	}

	// MDCT
	for sb := range a.sub {
		z := &a.sub[sb]
		vec.MatVec(xr[sb*samplesPerSubband:(sb+1)*samplesPerSubband], mdctMatrix[:], z[:])
		copy(z[:samplesPerSubband], z[samplesPerSubband:])
	}

	// Alias reduction: this is the inverse rotation of the decoder's one.
	// The explicit conversions prevent the compiler from fusing the
	// operations, which would make the result depend on the architecture.
	for sb := 1; sb < numSubbands; sb++ {
		for i := 0; i < 8; i++ {
			li := samplesPerSubband*sb - 1 - i
			ui := samplesPerSubband*sb + i
			l, u := xr[li], xr[ui]
			xr[li] = float32(l*aliasCs[i]) + float32(u*aliasCa[i])
			xr[ui] = float32(u*aliasCs[i]) - float32(l*aliasCa[i])
		}
	}
}
