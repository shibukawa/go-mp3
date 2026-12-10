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

	// mdctMatrices is the matrices of MDCT with 18 rows and 36 columns,
	// including the windows and the scales, indexed by the block type.
	//
	// The matrix for short blocks consists of three MDCTs of 12 samples,
	// and the row 3*k+w is for the frequency k of the window w. This is the
	// same order as what the decoder's IMDCT accepts.
	mdctMatrices [4][samplesPerSubband * 2 * samplesPerSubband]float32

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
	// IMDCT(MDCT(x)) = (N/4) * x where N is the number of the samples (36 or
	// 12). Then the scale is put here.
	const n = 2 * samplesPerSubband
	for _, blockType := range [...]int{blockTypeNormal, blockTypeStart, blockTypeStop} {
		for k := 0; k < samplesPerSubband; k++ {
			for i := 0; i < n; i++ {
				w := mdctWindow(blockType, i)
				mdctMatrices[blockType][k*n+i] = float32(w * math.Cos(math.Pi/(2*n)*float64((2*i+1+n/2)*(2*k+1))) / (n / 4))
			}
		}
	}
	// The three windows of short blocks are at the samples [6, 18), [12, 24)
	// and [18, 30).
	const ns = n / 3
	for win := 0; win < 3; win++ {
		for k := 0; k < ns/2; k++ {
			for i := 0; i < ns; i++ {
				w := math.Sin(math.Pi / ns * (float64(i) + 0.5))
				mdctMatrices[blockTypeShort][(3*k+win)*n+ns/2*(win+1)+i] = float32(w * math.Cos(math.Pi/(2*ns)*float64((2*i+1+ns/2)*(2*k+1))) / (ns / 4))
			}
		}
	}

	for i, c := range [...]float64{-0.6, -0.535, -0.33, -0.185, -0.095, -0.041, -0.0142, -0.0037} {
		aliasCs[i] = float32(1 / math.Sqrt(1+c*c))
		aliasCa[i] = float32(c / math.Sqrt(1+c*c))
	}
}

// The block types of a granule. A block type determines the window of MDCT.
//
// A long block has a better resolution in the frequency domain, and a short
// block has a better resolution in the time domain. As the quantization noise
// spreads in the entire block, short blocks are used for sharp attacks so
// that the noise is not heard before an attack (pre-echo). A start block and
// a stop block are long blocks to switch to short blocks and from them.
const (
	blockTypeNormal = 0
	blockTypeStart  = 1
	blockTypeShort  = 2
	blockTypeStop   = 3
)

// mdctWindow returns the window for the sample i of a long block of the
// block type.
func mdctWindow(blockType int, i int) float64 {
	long := math.Sin(math.Pi / 36 * (float64(i) + 0.5))
	switch blockType {
	case blockTypeStart:
		switch {
		case i < 18:
			return long
		case i < 24:
			return 1
		case i < 30:
			return math.Sin(math.Pi / 12 * (float64(i-18) + 0.5))
		}
		return 0
	case blockTypeStop:
		switch {
		case i < 6:
			return 0
		case i < 12:
			return math.Sin(math.Pi / 12 * (float64(i-6) + 0.5))
		case i < 18:
			return 1
		}
		return long
	}
	return long
}

// nextBlockType returns the block type of a granule.
//
// prev is the block type of the previous granule. attack indicates whether
// the granule has an attack, and nextAttack is the one of the next granule.
//
// A short block must follow a start block or a short block, and must be
// followed by a short block or a stop block.
func nextBlockType(prev int, attack, nextAttack bool) int {
	if prev == blockTypeStart || prev == blockTypeShort {
		if prev == blockTypeStart || attack || nextAttack {
			return blockTypeShort
		}
		return blockTypeStop
	}
	// A short block is not available here even if the granule has an attack.
	// This happens only when the attack was not known at the previous
	// granule.
	if nextAttack {
		return blockTypeStart
	}
	return blockTypeNormal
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

// analyze consumes 576 samples of pcm and calculates the 576 frequency lines
// as a normal long block.
//
// As MDCT works on the previous and the current granules, the result is
// delayed by one granule.
func (a *analyzer) analyze(pcm []float32, xr *[consts.SamplesPerGr]float32) {
	a.filter(pcm)
	a.mdct(xr, blockTypeNormal)
}

// filter consumes 576 samples of pcm and splits them into the subbands.
func (a *analyzer) filter(pcm []float32) {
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
}

// mdct calculates the 576 frequency lines from the samples of the subbands
// that filter calculated.
//
// The lines of a short block are in the order of the subbands: the line
// 18*sb+3*k+w is the frequency k of the window w in the subband sb.
func (a *analyzer) mdct(xr *[consts.SamplesPerGr]float32, blockType int) {
	matrix := mdctMatrices[blockType][:]
	for sb := range a.sub {
		z := &a.sub[sb]
		vec.MatVec(xr[sb*samplesPerSubband:(sb+1)*samplesPerSubband], matrix, z[:])
		copy(z[:samplesPerSubband], z[samplesPerSubband:])
	}
	if blockType == blockTypeShort {
		return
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
