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
)

// measure calculates the energies, the form factors and the maximum values of
// the scalefactor bands from xr and xrpow.
func (g *granule) measure(sfBands []int) {
	g.setLayout(sfBands)
	for b := 0; b < g.numBands; b++ {
		var energy, formFactor float64
		for _, v := range g.xr[sfBands[b]:sfBands[b+1]] {
			energy += float64(float32(v * v))
			if v < 0 {
				v = -v
			}
			formFactor += float64(float32(math.Sqrt(float64(v))))
		}
		g.energies[b] = float32(energy)
		g.formFactors[b] = float32(formFactor)

		max := float32(0)
		for _, v := range g.xrpow[sfBands[b]:sfBands[b+1]] {
			if v > max {
				max = v
			}
		}
		g.maxXrpows[b] = max
	}
}

// bitLen returns the number of the bits to represent v.
func bitLen(v int) int {
	n := 0
	for ; v > 0; v >>= 1 {
		n++
	}
	return n
}

// roundToInt returns the nearest integer of x.
func roundToInt(x float32) int {
	return int(math.Floor(float64(x) + 0.5))
}

func clampGain(gain int) int {
	if gain < 0 {
		return 0
	}
	if gain > maxGlobalGain {
		return maxGlobalGain
	}
	return gain
}

// maxScalefac returns the maximum value of the scalefactor of the band b.
func (g *granule) maxScalefac(b int) int {
	if b < g.lowBands {
		return maxScalefacLow
	}
	return maxScalefacHigh
}

// planNoise calculates the quantizer steps with which the quantization noise
// of each scalefactor band is at its allowed distortion (xmin).
// measure must be called and xmin must be set in advance.
//
// The quantizer rounds |xr|^(3/4) / step^(3/4) to an integer, so the noise
// energy of one line is about sqrt(|xr|) * step^(3/2) / 6.75, where 1/6.75 is
// (4/3)^2 / 12. Then the noise energy of a band is about
//
//	formFactor * step^(3/2) / 6.75
//
// and the step for the allowed distortion is known without quantizing
// actually.
func (g *granule) planNoise() {
	g.maskSteps = [maxBands]float32{}
	g.audible = [maxBands]bool{}
	g.anyAudible = false
	g.maskGain = 210
	g.maskedGain = maxGlobalGain

	maxStep := float32(math.Inf(-1))
	for b := 0; b < g.numBands; b++ {
		if g.formFactors[b] == 0 {
			continue
		}
		g.maskSteps[b] = (8.0 / 3.0) * fastLog2(6.75*g.xmin[b]/g.formFactors[b])
		if g.maskSteps[b] > maxStep {
			maxStep = g.maskSteps[b]
		}
		if g.xmin[b] < g.energies[b] {
			g.audible[b] = true
			// The last bands don't have scalefactors.
			if b < g.numScalefacs {
				g.anyAudible = true
			}
		}
	}
	if math.IsInf(float64(maxStep), -1) {
		// Silent
		return
	}
	if !g.anyAudible {
		// All the bands are masked.
		g.maskGain = clampGain(roundToInt(maxStep) + 210)
		g.maskedGain = g.maskGain - maskedMargin
		return
	}

	// With the largest step of the audible bands, no noise is over the
	// allowed distortion as long as the scalefactors make the steps of the
	// other bands small enough. If the range of the scalefactors is not
	// enough, the bands requiring the smaller steps take priority.
	top := float32(math.Inf(-1))
	bottom := float32(math.Inf(1))
	fine := float32(math.Inf(1))
	for b := 0; b < g.numScalefacs; b++ {
		if !g.audible[b] {
			continue
		}
		step := g.maskSteps[b]
		if step > top {
			top = step
		}
		if step < bottom {
			bottom = step
		}
		// One scalefactor is 4 in the unit of the global gain if
		// scalefac_scale is 1. In addition, the gain of a window of a short
		// block (subblock_gain) is 8.
		v := step + float32(4*g.maxScalefac(b))
		if g.numBands != numSfBands {
			v += 8 * maxSubblockGain
		}
		if v < fine {
			fine = v
		}
	}
	if fine < top {
		top = fine
	}
	g.maskGain = clampGain(roundToInt(top) + 210)
	g.maskedGain = roundToInt(bottom) + 210 - maskedMargin
}

// setScalefacs determines the global gain and the scalefactors for offset.
//
// If offset is not positive, the global gain is maskGain + offset.
// The steps of the quantizer are the same in all the bands (the step of the
// global gain) by default, which minimizes the noise energy in total.
// A scalefactor makes the step of a band smaller, only when the noise of the
// band would be over the allowed distortion with the step of the global gain.
//
// If offset is positive, the bits are not enough to keep the noise under the
// allowed distortions. In this case, the sum of the noise-to-mask ratios of
// the bands is minimized, instead of their maximum. As the number of the
// bits to lower the noise of a band is proportional to the number of its
// frequency lines, the sum is the smallest when the noise-to-mask ratio of
// each band is proportional to the number of the lines. Then the allowed
// distortions are raised by the factor of (1 + raiseFactors[offset] * lines),
// and the global gain is the largest step for them.
//
// lsf is 0 for MPEG1 and 1 for MPEG2.
func (g *granule) setScalefacs(offset int, sfBands []int, lsf int) {
	g.setLayout(sfBands)
	steps := g.maskSteps
	globalGain := g.maskGain + offset
	if offset > 0 {
		// The explicit conversions prevent the compiler from fusing the
		// operations.
		//
		// If no band is audible, the global gain is maskGain + offset, which
		// is the same as the case when a band had all the frequency lines.
		raise := raiseFactors[offset]
		top := float32(math.Inf(-1))
		for b := 0; b < g.numScalefacs; b++ {
			if !g.audible[b] {
				continue
			}
			ratio := 1 + float32(raise*float32(sfBands[b+1]-sfBands[b]))
			steps[b] += float32((8.0 / 3.0) * fastLog2(ratio))
			if steps[b] > top {
				top = steps[b]
			}
		}
		if g.anyAudible {
			globalGain = g.maskGain
			if gain := roundToInt(top) + 210; gain > globalGain {
				globalGain = gain
			}
		}
	}
	g.globalGain = clampGain(globalGain)

	// Now steps is how much smaller the steps of the bands must be than the
	// step of the global gain.
	gain := float32(g.globalGain - 210)
	for b := 0; b < g.numBands; b++ {
		if g.audible[b] {
			steps[b] = gain - steps[b]
		} else {
			steps[b] = 0
		}
	}

	// The windows of a short block have their own gains, which make the
	// steps of all the bands of a window smaller by 8. A window uses its
	// gain when all its audible bands require smaller steps, e.g. when the
	// window is before an attack and is much quieter than the others.
	g.subblockGain = [3]int{}
	if g.numBands != numSfBands {
		for win := range g.subblockGain {
			min := float32(math.Inf(1))
			for b := win; b < g.numBands; b += 3 {
				if g.audible[b] && steps[b] < min {
					min = steps[b]
				}
			}
			if math.IsInf(float64(min), 1) || min < 8 {
				continue
			}
			n := int(min / 8)
			if n > maxSubblockGain {
				n = maxSubblockGain
			}
			g.subblockGain[win] = n
			for b := win; b < g.numBands; b += 3 {
				if g.audible[b] {
					steps[b] -= float32(8 * n)
				}
			}
		}
	}

	// A scalefactor makes the step smaller by 2^(1/2), which is 2 in the
	// unit of the global gain, or 2^1 if scalefac_scale is 1.
	g.scalefacScale = 0
	for b := 0; b < g.numScalefacs; b++ {
		if roundToInt(steps[b]/2) > g.maxScalefac(b) {
			g.scalefacScale = 1
			break
		}
	}
	unit := float32(2 * (1 + g.scalefacScale))
	g.scalefacs = [maxScalefacs]int{}
	g.scalefacLens = [maxScalefacs]int{}
	for b := 0; b < g.numScalefacs; b++ {
		sf := roundToInt(steps[b] / unit)
		if sf < 0 {
			sf = 0
		}
		if max := g.maxScalefac(b); sf > max {
			sf = max
		}
		g.scalefacs[b] = sf
	}

	g.part2Length = 0
	if lsf == 0 {
		// The bands are split into two groups, and the pairs of the numbers
		// of the bits are limited.
		var required [2]int
		for b, sf := range g.scalefacs[:g.numScalefacs] {
			group := 0
			if b >= g.lowBands {
				group = 1
			}
			if n := bitLen(sf); n > required[group] {
				required[group] = n
			}
		}
		best := -1
		for c, lens := range scalefacLensMpeg1 {
			if lens[0] < required[0] || lens[1] < required[1] {
				continue
			}
			n := g.lowBands*lens[0] + (g.numScalefacs-g.lowBands)*lens[1]
			if best < 0 || n < g.part2Length {
				best = c
				g.part2Length = n
			}
		}
		g.scalefacCompress = best
		for b := 0; b < g.numScalefacs; b++ {
			if b < g.lowBands {
				g.scalefacLens[b] = scalefacLensMpeg1[best][0]
			} else {
				g.scalefacLens[b] = scalefacLensMpeg1[best][1]
			}
		}
		return
	}

	// The bands are split into four groups, and each group can have any
	// number of the bits in its range.
	partitions := &scalefacPartitionsMpeg2
	if g.numScalefacs != numScalefacs {
		partitions = &scalefacPartitionsShortMpeg2
	}
	var lens [len(scalefacPartitionsMpeg2)]int
	b := 0
	for p, n := range partitions {
		for _, sf := range g.scalefacs[b : b+n] {
			if l := bitLen(sf); l > lens[p] {
				lens[p] = l
			}
		}
		for i := b; i < b+n; i++ {
			g.scalefacLens[i] = lens[p]
		}
		g.part2Length += n * lens[p]
		b += n
	}
	g.scalefacCompress = (lens[0]*5+lens[1])<<4 | lens[2]<<2 | lens[3]
}
