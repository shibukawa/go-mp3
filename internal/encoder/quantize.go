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

	"github.com/shibukawa/go-mp3/internal/bits"
	"github.com/shibukawa/go-mp3/internal/consts"
	"github.com/shibukawa/go-mp3/internal/huffman"
	"github.com/shibukawa/go-mp3/internal/vec"
)

const (
	maxGlobalGain = 255

	// maxPart23Length is the maximum value of part2_3_length (12 bits).
	maxPart23Length = 4095

	// tooManyBits is a bit count that never fits into any budgets.
	tooManyBits = 1 << 20

	// quantizeRounding is the rounding offset of the quantizer
	// (ISO/IEC 11172-3 C.1.5.4.4.1: nint(x - 0.0946)).
	quantizeRounding = 0.5 - 0.0946

	// numSfBands is the number of the scalefactor bands for long blocks.
	numSfBands = 22

	// numTables is the number of the Huffman tables for the big-values
	// region.
	numTables = 32

	// maskedMargin is the margin for the bands that are masked entirely.
	// Such bands are encoded only when the noise of all the audible bands is
	// lower than their masking thresholds by the margin even without
	// scalefactors. In other words, a safety margin for the audible bands
	// takes priority over inaudible bands.
	//
	// The unit is the same as the global gain: 4 is the double of the
	// quantizer step, or 9 dB of the noise.
	maskedMargin = 4

	// numScalefacs is the number of the scalefactors for long blocks.
	// The last scalefactor band doesn't have a scalefactor.
	numScalefacs = numSfBands - 1

	// The scalefactors of the bands [0, scalefacLowBands) are represented
	// with at most 4 bits, and the others are with at most 3 bits.
	scalefacLowBands = 11
	maxScalefacLow   = 15
	maxScalefacHigh  = 7

	// numShortSfBands is the number of the scalefactor bands for short
	// blocks. A granule of short blocks has three windows, and each of them
	// has its own frequency lines.
	numShortSfBands = 13

	// maxBands is the maximum number of the bands of a granule. A band here
	// is a range of the frequency lines that share a scalefactor: a
	// scalefactor band for long blocks, or a window of a scalefactor band
	// for short blocks.
	maxBands = 3 * numShortSfBands

	// maxScalefacs is the maximum number of the scalefactors. The windows
	// of the last scalefactor band for short blocks don't have scalefactors.
	maxScalefacs = maxBands - 3

	// scalefacLowBandsShort is scalefacLowBands for short blocks.
	scalefacLowBandsShort = 18
)

// scalefacLensMpeg1[scalefac_compress] is the numbers of the bits of the
// scalefactors for the bands [0, 11) and [11, 21) in MPEG1.
var scalefacLensMpeg1 = [16][2]int{
	{0, 0}, {0, 1}, {0, 2}, {0, 3}, {3, 0}, {1, 1}, {1, 2}, {1, 3},
	{2, 1}, {2, 2}, {2, 3}, {3, 1}, {3, 2}, {3, 3}, {4, 2}, {4, 3},
}

// scalefacPartitionsMpeg2 is the numbers of the scalefactor bands that share
// the same number of the bits in MPEG2, and scalefacPartitionsShortMpeg2 is
// the ones for short blocks.
var (
	scalefacPartitionsMpeg2      = [4]int{6, 5, 5, 5}
	scalefacPartitionsShortMpeg2 = [4]int{9, 9, 9, 9}
)

// raiseFactors[d] is how much the allowed distortion of a scalefactor band
// is raised per frequency line of the band, relative to the allowed
// distortion, for the offset d.
//
// If a band had all the frequency lines, its step of the quantizer would be d
// larger in the unit of the global gain: as the noise energy is proportional
// to step^(3/2), the ratio of the noise energy is 2^(d/4 * 3/2).
var raiseFactors [maxGlobalGain + 1]float32

// scalefacMultipliers[scalefac_scale][scalefac] is the factor by which a
// scalefactor amplifies the values in the domain of the power of 3/4.
// A scalefactor makes the quantizer step smaller by 2^(-(1+scalefac_scale)/2).
var scalefacMultipliers [2][maxScalefacLow + 1]float32

// subblockMultipliers[subblock_gain] is the factor by which the gain of
// a window of a short block amplifies the values in the domain of the power
// of 3/4. subblock_gain makes the quantizer step smaller by 2^(-2).
var subblockMultipliers [maxSubblockGain + 1]float32

// maxSubblockGain is the maximum value of subblock_gain (3 bits).
const maxSubblockGain = 7

var (
	// quantizeSteps[g] is the inverse of the quantizer step for the global
	// gain g, in the domain of the power of 3/4.
	quantizeSteps [maxGlobalGain + 1]float32

	// pairCosts[x<<4|y][t] is the number of the bits to encode the pair
	// (x, y) with the Huffman table t, including the linbits and the sign
	// bits. Values larger than 15 are treated as 15.
	//
	// If the table cannot represent the pair, the cost is not defined.
	// costMasks excludes such tables.
	pairCosts [256][vec.PairCostLanes]int16

	// costClassMaxValues[c] is the maximum value of the cost class c.
	//
	// A cost class is a range of values that the same set of the Huffman
	// tables can represent. The class 0 is for zeros.
	costClassMaxValues []int32

	// costMasks[c][t] is 0 if the table t can represent the values in the
	// cost class c, or math.MaxInt16 otherwise.
	costMasks [][vec.PairCostLanes]int16
)

func init() {
	for g := range quantizeSteps {
		quantizeSteps[g] = float32(math.Pow(2, -3.0/16.0*float64(g-210)))
	}
	for d := range raiseFactors {
		raiseFactors[d] = float32((math.Pow(2, 3.0/8.0*float64(d)) - 1) / consts.SamplesPerGr)
	}
	for i := range subblockMultipliers {
		subblockMultipliers[i] = float32(math.Pow(2, 0.75*2*float64(i)))
	}
	for scale := range scalefacMultipliers {
		for sf := range scalefacMultipliers[scale] {
			scalefacMultipliers[scale][sf] = float32(math.Pow(2, 0.75*0.5*float64((1+scale)*sf)))
		}
	}
}

// tableMaxValue returns the maximum value that the Huffman table t can
// represent, or -1 if the table is not available.
func tableMaxValue(t int) int32 {
	et := huffman.EncodeTables[t]
	if et == nil {
		return -1
	}
	return int32(et.MaxValue + 1<<uint(et.Linbits) - 1)
}

func init() {
	if numTables != vec.PairCostLanes {
		panic("encoder: the number of the tables must match with the cost lanes")
	}

	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			idx := x<<4 | y
			for t := 0; t < numTables; t++ {
				et := huffman.EncodeTables[t]
				if et == nil {
					continue
				}
				if et.Linbits == 0 && (x > et.MaxValue || y > et.MaxValue) {
					continue
				}
				n := int(et.Len[idx])
				if x != 0 {
					n++
				}
				if y != 0 {
					n++
				}
				if et.Linbits > 0 {
					if x == 15 {
						n += et.Linbits
					}
					if y == 15 {
						n += et.Linbits
					}
				}
				// The accumulated costs of one granule must not overflow.
				if n*consts.SamplesPerGr/2 >= math.MaxInt16 {
					panic("encoder: too large cost")
				}
				pairCosts[idx][t] = int16(n)
			}
		}
	}

	// Enumerate the maximum values of the tables in the ascending order.
	costClassMaxValues = []int32{0}
	for {
		last := costClassMaxValues[len(costClassMaxValues)-1]
		next := int32(math.MaxInt32)
		for t := 0; t < numTables; t++ {
			if m := tableMaxValue(t); m > last && m < next {
				next = m
			}
		}
		if next == math.MaxInt32 {
			break
		}
		costClassMaxValues = append(costClassMaxValues, next)
	}
	if costClassMaxValues[len(costClassMaxValues)-1] != huffman.MaxLinbitsValue {
		panic("encoder: the maximum value of the Huffman tables is not expected")
	}

	costMasks = make([][vec.PairCostLanes]int16, len(costClassMaxValues))
	for c, max := range costClassMaxValues {
		for t := 0; t < numTables; t++ {
			if tableMaxValue(t) < max {
				costMasks[c][t] = math.MaxInt16
			}
		}
	}
}

// costClass returns the cost class for the maximum value max.
func costClass(max int32) int8 {
	for c, m := range costClassMaxValues {
		if max <= m {
			return int8(c)
		}
	}
	panic("encoder: too large value")
}

// granule is the data of one channel of one granule.
type granule struct {
	// blockType is the block type.
	blockType int

	// switchRegion1Start is the index of the frequency line where the
	// region 1 of the big-values region starts if the block type is not
	// normal. The regions are fixed in this case.
	switchRegion1Start int

	// bands is the boundaries of the bands in the frequency lines.
	// numBands is the number of the bands, numScalefacs is the number of the
	// bands with scalefactors, and lowBands is the number of the bands
	// whose scalefactors can be 4 bits.
	bands        []int
	numBands     int
	numScalefacs int
	lowBands     int

	// xr is the frequency lines. For short blocks, the lines are in the
	// order of the bitstream: the lines of each window of each scalefactor
	// band are contiguous.
	xr [consts.SamplesPerGr]float32

	// xrpow is |xr|^(3/4).
	xrpow    [consts.SamplesPerGr]float32
	maxXrpow float32

	// ix is the absolute values of the quantized frequency lines.
	// The signs are the same as xr's.
	ix [consts.SamplesPerGr]int32

	// scaled is xrpow amplified by the scalefactors.
	scaled [consts.SamplesPerGr]float32

	// energies is the energies of the scalefactor bands, formFactors is the
	// sums of sqrt(|xr|) of them, and maxXrpows is the maximum values of
	// xrpow of them.
	energies    [maxBands]float32
	formFactors [maxBands]float32
	maxXrpows   [maxBands]float32

	// xmin is the allowed distortion (the masking thresholds) of the
	// scalefactor bands.
	xmin [maxBands]float32

	// maskSteps is the quantizer steps of the scalefactor bands with which
	// the quantization noise is at xmin, in the unit of the global gain
	// (2^(1/4)) without its offset 210.
	maskSteps [maxBands]float32

	// audible indicates whether each scalefactor band has an audible
	// component (a component over xmin). Only audible bands use
	// scalefactors. anyAudible indicates whether any of the bands with a
	// scalefactor is audible.
	audible    [maxBands]bool
	anyAudible bool

	// maskGain is the largest global gain with which the quantization noise
	// is not over xmin in any audible bands.
	maskGain int

	// maskedGain is the largest global gain with which the bands that are
	// masked entirely are encoded.
	maskedGain int

	scalefacs    [maxScalefacs]int
	scalefacLens [maxScalefacs]int // The numbers of the bits of the scalefactors.
	part2Length  int               // The number of the bits of the scalefactors in total.

	// The members below are the side information.

	scalefacCompress int
	scalefacScale    int

	// subblockGain is the gains of the windows of a short block.
	subblockGain [3]int

	part23Length int
	bigValues    int // The number of the pairs in the big-values region.
	count1       int // The number of the quadruples in the count1 region.
	globalGain   int
	tableSelect  [3]int
	region0Count int
	region1Count int
	count1Table  int

	// region1Start and region2Start are the indices of the frequency lines
	// where the regions 1 and 2 of the big-values region start.
	region1Start int
	region2Start int
}

// setLayout sets the boundaries of the bands.
func (g *granule) setLayout(bands []int) {
	g.bands = bands
	g.numBands = len(bands) - 1
	if g.numBands == numSfBands {
		g.numScalefacs = numScalefacs
		g.lowBands = scalefacLowBands
	} else {
		g.numScalefacs = maxScalefacs
		g.lowBands = scalefacLowBandsShort
	}
}

// prepare calculates the values used by the quantizer from xr.
func (g *granule) prepare() {
	g.maxXrpow = vec.Pow34Abs(g.xrpow[:], g.xr[:])
}

// quantize quantizes the frequency lines and returns the number of the bits
// to encode them. The global gain and the scalefactors are determined by
// offset (see setScalefacs).
//
// lsf is 0 for MPEG1 and 1 for MPEG2.
//
// quantize returns tooManyBits if the values don't fit into one granule.
func (g *granule) quantize(offset int, sfBands []int, lsf int) int {
	g.setScalefacs(offset, sfBands, lsf)

	// Apply the scalefactors.
	multipliers := &scalefacMultipliers[g.scalefacScale]
	max := float32(0)
	g.scaled = g.xrpow
	for b := 0; b < g.numBands; b++ {
		m := float32(1)
		if b < g.numScalefacs {
			m = multipliers[g.scalefacs[b]]
		}
		if g.blockType == blockTypeShort {
			// The explicit conversion prevents the compiler from fusing the
			// operations.
			m = float32(m * subblockMultipliers[g.subblockGain[b%3]])
		}
		if v := g.maxXrpows[b] * m; v > max {
			max = v
		}
		if m == 1 {
			continue
		}
		band := g.scaled[sfBands[b]:sfBands[b+1]]
		for i := range band {
			band[i] *= m
		}
	}

	// All the quantized values must be in the encodable range.
	// This must be the same calculation as the quantization.
	step := quantizeSteps[g.globalGain]
	if !(float32(max*step)+quantizeRounding < huffman.MaxLinbitsValue+1) {
		return tooManyBits
	}
	vec.Quantize(g.ix[:], g.scaled[:], step, quantizeRounding)
	// The bands under the masking thresholds are not audible, and are not
	// worth encoding unless the noise of the audible bands is low enough.
	if g.globalGain > g.maskedGain {
		for b, audible := range g.audible[:g.numBands] {
			if audible {
				continue
			}
			band := g.ix[sfBands[b]:sfBands[b+1]]
			for i := range band {
				band[i] = 0
			}
		}
	}

	n := g.part2Length + g.countBits(sfBands)
	if n > maxPart23Length {
		return tooManyBits
	}
	g.part23Length = n
	return n
}

// clear makes the granule silent.
func (g *granule) clear() {
	g.ix = [consts.SamplesPerGr]int32{}
	g.scalefacs = [maxScalefacs]int{}
	g.scalefacLens = [maxScalefacs]int{}
	g.part2Length = 0
	g.scalefacCompress = 0
	g.scalefacScale = 0
	g.subblockGain = [3]int{}
	g.part23Length = 0
	g.bigValues = 0
	g.count1 = 0
	g.globalGain = 210
	g.tableSelect = [3]int{}
	g.region0Count = 0
	g.region1Count = 0
	g.count1Table = 0
	g.region1Start = 0
	g.region2Start = 0
}

// countBits determines how to encode ix with Huffman codes, updates the
// side information, and returns the number of the bits of the Huffman codes.
//
// The frequency lines are split into three parts from the lower:
// the big-values region (pairs of any values), the count1 region (quadruples
// of the values whose absolute values are 0 or 1) and the rzero region
// (zeros, not encoded).
func (g *granule) countBits(sfBands []int) int {
	ix := &g.ix

	end := consts.SamplesPerGr
	for end > 1 && ix[end-1]|ix[end-2] == 0 {
		end -= 2
	}

	// As the values are not negative, an OR-ed value is 0 or 1 if and only if
	// all the values are 0 or 1.
	tableA := huffman.EncodeTables[32]
	tableB := huffman.EncodeTables[33]
	bitsA, bitsB := 0, 0
	count1 := 0
	for end > 3 && ix[end-1]|ix[end-2]|ix[end-3]|ix[end-4] <= 1 {
		idx := ix[end-4]<<3 | ix[end-3]<<2 | ix[end-2]<<1 | ix[end-1]
		signs := int(ix[end-4] + ix[end-3] + ix[end-2] + ix[end-1])
		bitsA += int(tableA.Len[idx]) + signs
		bitsB += int(tableB.Len[idx]) + signs
		count1++
		end -= 4
	}

	n := bitsA
	g.count1Table = 0
	if bitsB < bitsA {
		n = bitsB
		g.count1Table = 1
	}
	g.count1 = count1
	g.bigValues = end / 2

	return n + g.countBigValueBits(sfBands, end)
}

// bigValueCosts is the costs to encode the big-values region, accumulated
// for each scalefactor band.
type bigValueCosts struct {
	// bits[b][t] is the number of the bits to encode the bands [0, b) with
	// the Huffman table t. The value is valid only when the table can
	// represent all the values in the bands.
	bits [numSfBands + 1][vec.PairCostLanes]int16

	// classes[b] is the cost class of the band b.
	classes [numSfBands]int8
}

// class returns the cost class of the bands [b0, b1).
func (c *bigValueCosts) class(b0, b1 int) int8 {
	class := int8(0)
	for _, v := range c.classes[b0:b1] {
		if v > class {
			class = v
		}
	}
	return class
}

// regionBits returns the number of the bits to encode the bands [b0, b1)
// with the best table. class is the cost class of the bands.
func (c *bigValueCosts) regionBits(b0, b1 int, class int8) int {
	if class == 0 {
		// Table 0 represents zeros without any bits.
		return 0
	}
	return int(vec.MinMaskedDiff(&c.bits[b1], &c.bits[b0], &costMasks[class]))
}

// regionTable returns the best table to encode the bands [b0, b1).
func (c *bigValueCosts) regionTable(b0, b1 int) int {
	class := c.class(b0, b1)
	if class == 0 {
		return 0
	}
	table := 0
	min := int16(math.MaxInt16)
	for t, mask := range costMasks[class] {
		if mask != 0 {
			continue
		}
		if n := c.bits[b1][t] - c.bits[b0][t]; n < min {
			table = t
			min = n
		}
	}
	return table
}

// countBigValueBits determines how to encode the big-values region [0, end)
// and returns the number of the bits.
//
// The big-values region is split into three regions at boundaries of
// scalefactor bands, and each region has its own Huffman table.
// This function searches the best boundaries and the best tables.
func (g *granule) countBigValueBits(sfBands []int, end int) int {
	g.tableSelect = [3]int{}
	g.region0Count = 0
	g.region1Count = 0
	g.region1Start = 0
	g.region2Start = 0
	if end == 0 {
		return 0
	}

	var costs bigValueCosts
	if g.blockType != blockTypeNormal {
		// There are only two regions, and their boundary is fixed.
		for r := 0; r < 2; r++ {
			costs.bits[r+1] = costs.bits[r]
			lo, hi := 0, g.switchRegion1Start
			if r == 1 {
				lo, hi = g.switchRegion1Start, consts.SamplesPerGr
			}
			if hi > end {
				hi = end
			}
			if lo < hi {
				max := vec.PairCosts(&costs.bits[r+1], &pairCosts, g.ix[lo:hi])
				costs.classes[r] = costClass(max)
			}
		}
		g.region1Start = g.switchRegion1Start
		g.region2Start = consts.SamplesPerGr
		g.tableSelect[0] = costs.regionTable(0, 1)
		g.tableSelect[1] = costs.regionTable(1, 2)
		return costs.regionBits(0, 1, costs.classes[0]) + costs.regionBits(1, 2, costs.classes[1])
	}

	for b := 0; b < numSfBands; b++ {
		costs.bits[b+1] = costs.bits[b]
		lo, hi := sfBands[b], sfBands[b+1]
		if hi > end {
			hi = end
		}
		if lo < hi {
			max := vec.PairCosts(&costs.bits[b+1], &pairCosts, g.ix[lo:hi])
			costs.classes[b] = costClass(max)
		}
	}

	// The region 0 is the bands [0, region0Count+1), the region 1 is the
	// bands [region0Count+1, region0Count+region1Count+2), and the region 2
	// is the rest.

	// region2Classes[b] is the cost class of the bands [b, numSfBands), and
	// region2Bits[b] is the number of the bits for them, or -1 if this is not
	// calculated yet.
	var region2Classes [numSfBands + 1]int8
	var region2Bits [numSfBands + 1]int
	for b := numSfBands - 1; b >= 0; b-- {
		region2Classes[b] = region2Classes[b+1]
		if costs.classes[b] > region2Classes[b] {
			region2Classes[b] = costs.classes[b]
		}
	}
	for b := range region2Bits {
		region2Bits[b] = -1
	}

	best := tooManyBits
	class0 := int8(0)
	for r0 := 0; r0 < 16; r0++ {
		if c := costs.classes[r0]; c > class0 {
			class0 = c
		}
		n0 := costs.regionBits(0, r0+1, class0)

		class1 := int8(0)
		for r1 := 0; r1 < 8 && r0+r1+2 <= numSfBands; r1++ {
			b := r0 + r1 + 2
			if c := costs.classes[b-1]; c > class1 {
				class1 = c
			}
			n1 := costs.regionBits(r0+1, b, class1)

			if region2Bits[b] < 0 {
				region2Bits[b] = costs.regionBits(b, numSfBands, region2Classes[b])
			}

			if n := n0 + n1 + region2Bits[b]; n < best {
				best = n
				g.region0Count = r0
				g.region1Count = r1
			}
			// The further boundaries are out of the big-values region.
			if sfBands[b] >= end {
				break
			}
		}
		if sfBands[r0+1] >= end {
			break
		}
	}

	b1 := g.region0Count + 1
	b2 := g.region0Count + g.region1Count + 2
	g.tableSelect[0] = costs.regionTable(0, b1)
	g.tableSelect[1] = costs.regionTable(b1, b2)
	g.tableSelect[2] = costs.regionTable(b2, numSfBands)
	g.region1Start = sfBands[b1]
	g.region2Start = sfBands[b2]
	return best
}

// write writes the scalefactors and the Huffman-coded frequency lines.
func (g *granule) write(w *bits.Writer) {
	for i, sf := range g.scalefacs[:g.numScalefacs] {
		w.Write(uint32(sf), g.scalefacLens[i])
	}

	region1Start := g.region1Start
	region2Start := g.region2Start

	value := func(i int) int {
		if g.xr[i] < 0 {
			return -int(g.ix[i])
		}
		return int(g.ix[i])
	}

	i := 0
	for ; i < g.bigValues*2; i += 2 {
		table := g.tableSelect[2]
		if i < region1Start {
			table = g.tableSelect[0]
		} else if i < region2Start {
			table = g.tableSelect[1]
		}
		huffman.EncodePair(w, table, value(i), value(i+1))
	}
	for end := i + g.count1*4; i < end; i += 4 {
		huffman.EncodeQuad(w, 32+g.count1Table, value(i), value(i+1), value(i+2), value(i+3))
	}
}
