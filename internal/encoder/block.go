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
	"github.com/shibukawa/go-mp3/internal/consts"
)

const (
	// attackBlockSize is the number of the samples of a block to detect
	// attacks. A granule consists of attackBlocksPerGranule blocks.
	attackBlockSize        = 64
	attackBlocksPerGranule = consts.SamplesPerGr / attackBlockSize

	// attackLead is how many samples the range to detect attacks for a
	// granule precedes the samples of the granule.
	//
	// The filterbank delays the samples: a sample of a subband is at the
	// center of the window of the filterbank, which is 512 samples and ends
	// at the newest sample. Then the samples of the subbands of a granule
	// are at 224 samples before the samples given for the granule.
	attackLead = analysisWindowSize/2 - numSubbands

	// attackHistorySize is the number of the previous blocks to compare the
	// energy of a block with.
	attackHistorySize = 12

	// attackRatio is the ratio of the energy of a block to the maximum
	// energy of the previous blocks to treat the block as an attack.
	attackRatio = 8

	// attackFloor is the minimum energy of a block for an attack: the
	// energy of a signal at -60 dB of the full scale.
	attackFloor = 1e-6 * attackBlockSize
)

// attackDetector detects attacks, at which the signal becomes loud suddenly,
// in the samples of one channel.
//
// The quantization noise spreads in a block of MDCT. With long blocks, the
// noise before an attack is not masked by the attack and is audible
// (pre-echo), so short blocks are used around an attack.
type attackDetector struct {
	// tail is the last samples of the previous frame, which belong to the
	// first granule of the next frame.
	tail [attackLead]float32

	// last is the last sample for the high-pass filter.
	last float32

	// energies is the energies of the previous blocks.
	energies [attackHistorySize]float32
	pos      int
}

// detect consumes the samples of one frame and reports where each granule
// has attacks.
//
// The samples of the subbands of a granule are split into three parts, as
// the windows of short blocks are. early[gr] indicates whether the first two
// parts of the granule gr have an attack, and late[gr] indicates whether the
// last two parts have. The range of the samples for a granule starts at
// attackLead samples before the samples of the granule, as the samples of
// the subbands are delayed.
//
// A block of MDCT consists of the samples of the subbands of the previous
// granule and the current granule, and the windows of a short block cover
// the last two parts of the previous granule and the first two parts of the
// current granule. Then a block must be a short block when late of the
// previous granule or early of the current granule is true. The long blocks
// next to short blocks (a start block and a stop block) have zeros in their
// windows for the rest parts.
func (d *attackDetector) detect(pcm []float32, early, late []bool) {
	for gr := range early {
		early[gr] = false
		late[gr] = false
		for b := 0; b < attackBlocksPerGranule; b++ {
			// The energy of the differences of the samples: the high
			// frequency components are emphasized, as pre-echoes of them
			// are more audible. The explicit conversions prevent the
			// compiler from fusing the operations.
			energy := float32(0)
			start := gr*consts.SamplesPerGr + b*attackBlockSize - attackLead
			for i := start; i < start+attackBlockSize; i++ {
				var v float32
				if i < 0 {
					v = d.tail[i+attackLead]
				} else {
					v = pcm[i]
				}
				diff := v - d.last
				d.last = v
				energy += float32(diff * diff)
			}

			max := float32(0)
			for _, e := range d.energies {
				if e > max {
					max = e
				}
			}
			if energy > attackFloor && energy > float32(attackRatio*max) {
				if b < attackBlocksPerGranule*2/3 {
					early[gr] = true
				}
				if b >= attackBlocksPerGranule/3 {
					late[gr] = true
				}
			}
			d.energies[d.pos] = energy
			d.pos = (d.pos + 1) % attackHistorySize
		}
	}
	copy(d.tail[:], pcm[len(pcm)-attackLead:])
}

// shortBandBoundaries returns the boundaries of the bands of short blocks in
// the frequency lines in the order of the bitstream. A band is a window of
// a scalefactor band.
//
// short is the boundaries of the scalefactor bands for short blocks.
func shortBandBoundaries(short []int) []int {
	bands := make([]int, 0, maxBands+1)
	for b := 0; b < numShortSfBands; b++ {
		width := short[b+1] - short[b]
		for win := 0; win < 3; win++ {
			bands = append(bands, 3*short[b]+win*width)
		}
	}
	return append(bands, consts.SamplesPerGr)
}

// shortLineOrder returns the indices of the frequency lines of short blocks
// in the order of the subbands (see analyzer.mdct) for each line in the
// order of the bitstream.
//
// In the order of the subbands, the line 3*f+w is the frequency f of the
// window w. In the order of the bitstream, the lines of each window of each
// scalefactor band are contiguous.
func shortLineOrder(short []int) *[consts.SamplesPerGr]int16 {
	var order [consts.SamplesPerGr]int16
	for b := 0; b < numShortSfBands; b++ {
		width := short[b+1] - short[b]
		for win := 0; win < 3; win++ {
			for j := 0; j < width; j++ {
				order[3*short[b]+win*width+j] = int16(3*(short[b]+j) + win)
			}
		}
	}
	return &order
}
