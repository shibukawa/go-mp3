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

// Package encoder implements an MPEG-1/2/2.5 Audio Layer III encoder.
//
// A psychoacoustic model (psy.go) estimates the masking thresholds, and the
// quantization noise is shaped along them by scalefactors (noise.go). Short
// blocks are used at attacks to keep the noise from spreading before them
// (block.go). The bitrate is constant, and the bit reservoir is used to spend
// more bits on the granules that are harder to encode.
package encoder

import (
	"fmt"
	"math"

	"github.com/shibukawa/go-mp3/internal/bits"
	"github.com/shibukawa/go-mp3/internal/consts"
)

const headerSize = 4

// SampleRates returns the supported sample rates in Hz.
func SampleRates() []int {
	return []int{32000, 44100, 48000, 16000, 22050, 24000, 8000, 11025, 12000}
}

// Bitrates returns the supported bitrates in bits per second for the given
// sample rate, or nil if the sample rate is not supported.
func Bitrates(sampleRate int) []int {
	version, _, ok := sampleRateIndex(sampleRate)
	if !ok {
		return nil
	}
	return versionBitrates(version)[1:]
}

// versionBitrates returns the bitrates for the version, indexed by the
// bitrate index of a frame header.
func versionBitrates(version int) []int {
	switch version {
	case versionMpeg1:
		return bitrates[0]
	case versionMpeg2:
		return bitrates[1]
	}
	// The higher bitrates are useless for the low sample rates of MPEG2.5:
	// a frame would be larger than what the side information can
	// represent.
	return bitrates[1][:maxBitrateIndexMpeg2_5+1]
}

// maxBitrateIndexMpeg2_5 is the maximum bitrate index for MPEG2.5 (64kbps).
const maxBitrateIndexMpeg2_5 = 8

// The versions of MPEG. The values are the indices of
// consts.SfBandIndices.
const (
	versionMpeg1 = iota
	versionMpeg2
	versionMpeg2_5
)

// bitrates is the bitrates of Layer III, indexed by the bitrate index of a
// frame header. The index 0 (free format) is not supported.
var bitrates = [2][]int{
	// MPEG1
	{0, 32000, 40000, 48000, 56000, 64000, 80000, 96000,
		112000, 128000, 160000, 192000, 224000, 256000, 320000},
	// MPEG2
	{0, 8000, 16000, 24000, 32000, 40000, 48000, 56000,
		64000, 80000, 96000, 112000, 128000, 144000, 160000},
}

// sampleRateIndex returns the version of MPEG for the sample rate, and the
// sampling frequency index of a frame header.
func sampleRateIndex(sampleRate int) (version int, index int, ok bool) {
	for version := versionMpeg1; version <= versionMpeg2_5; version++ {
		for i, r := range [...]int{44100, 48000, 32000} {
			if r>>uint(version) == sampleRate {
				return version, i, true
			}
		}
	}
	return 0, 0, false
}

// lowSamplingFrequency returns 0 for MPEG1, and 1 for MPEG2 and MPEG2.5,
// which have the same format except for the sample rates.
func lowSamplingFrequency(version int) int {
	if version == versionMpeg1 {
		return 0
	}
	return 1
}

// Encoder is an MP3 encoder.
type Encoder struct {
	sampleRate int
	bitrate    int
	nch        int

	version      int // versionMpeg1, versionMpeg2 or versionMpeg2_5
	lsf          int // 0 for MPEG1, 1 for MPEG2 and MPEG2.5
	srIndex      int
	brIndex      int
	granules     int // The number of granules in one frame.
	sideInfoSize int

	// sfBands is the boundaries of the scalefactor bands for long blocks.
	// shortSfBands is the ones for short blocks, and shortBands is the
	// boundaries of the bands of short blocks in the order of the bitstream
	// (see shortBandBoundaries). shortOrder is the order of the frequency
	// lines of short blocks (see shortLineOrder).
	sfBands      []int
	shortSfBands []int
	shortBands   []int
	shortOrder   *[consts.SamplesPerGr]int16

	// shortBlocks indicates whether short blocks are used.
	shortBlocks bool

	// blockType is the block type of the last granule.
	blockType int

	// As the block type of a granule depends on whether the next granule
	// has an attack, a frame is encoded when the next frame is given.
	// pending is the samples of the frame that is not encoded yet, and
	// pendingAttacks is whether each granule of the frame has an attack.
	pending        [2][]float32
	hasPending     bool
	pendingAttacks [2]bool

	detectors [2]attackDetector

	// lateAttack indicates whether the last granule has an attack in its
	// last two thirds, which the next block also has in its windows.
	lateAttack bool

	// paddingRem is the accumulated remainder of the frame size in bytes
	// multiplied by sampleRate.
	paddingRem int

	// maxReservoir is the maximum size of the bit reservoir in bytes that
	// main_data_begin can represent.
	maxReservoir int

	// maxBufferBits is the size of the buffer that a decoder is supposed to
	// have. One frame and its bit reservoir must fit into this.
	maxBufferBits int

	// reservoir is the current size of the bit reservoir in bytes.
	reservoir int

	// framesSinceFlush is the number of the frames encoded after the last
	// Flush, or -1 if Flush is never called.
	framesSinceFlush int

	// refOffset is the moving average of the offsets of the global gains
	// from the ideal ones, with which the quantization noise is at the
	// masking thresholds. This represents the quality that the stream can
	// keep on average.
	refOffset    float64
	hasRefOffset bool

	// refCount is the number of the granules that the reference offset is
	// based on, up to refWarmUpGranules.
	refCount int

	analyzers [2]analyzer
	pcm       [2][]float32
	grs       [2][2]granule // [granule][channel]

	psy *psyModel

	// psyHistory is the last samples of each channel for the psychoacoustic
	// model.
	psyHistory [2][psyHistorySize]float32

	// spectra is the spectra of the samples around each granule.
	spectra [2][2]spectrum // [granule][channel]

	// psyStates is the states of the psychoacoustic model for the channels
	// as they are, and msPsyStates is the ones for the middle/side stereo.
	psyStates   [2]psyState
	msPsyStates [2]psyState

	// msGrs is the candidates of grs in the middle/side stereo.
	msGrs [2][2]granule

	// As the main data of a frame can be put before its header (the bit
	// reservoir), a frame can be output only after the main data of the
	// following frames is fixed.
	// headers is the pending headers including the side information, and
	// slots is the sizes of the main data area of each frame.
	// mainData is the main data that is not output yet.
	headers  [][]byte
	slots    []int
	mainData []byte

	w bits.Writer
}

// New creates an Encoder.
//
// sampleRate is the sample rate in Hz, bitrate is the bitrate in bits per
// second, and channels is the number of the channels (1 or 2).
func New(sampleRate, bitrate, channels int) (*Encoder, error) {
	version, srIndex, ok := sampleRateIndex(sampleRate)
	if !ok {
		return nil, fmt.Errorf("mp3: sample rate %d is not supported: must be one of %v", sampleRate, SampleRates())
	}
	lsf := lowSamplingFrequency(version)
	brIndex := 0
	for i, b := range versionBitrates(version) {
		if i > 0 && b == bitrate {
			brIndex = i
		}
	}
	if brIndex == 0 {
		return nil, fmt.Errorf("mp3: bitrate %d is not supported for the sample rate %d: must be one of %v", bitrate, sampleRate, versionBitrates(version)[1:])
	}
	if channels != 1 && channels != 2 {
		return nil, fmt.Errorf("mp3: the number of channels must be 1 or 2 but %d", channels)
	}

	e := &Encoder{
		sampleRate: sampleRate,
		bitrate:    bitrate,
		nch:        channels,
		version:    version,
		lsf:        lsf,
		srIndex:    srIndex,
		brIndex:    brIndex,
		granules:   consts.GranulesMpeg1 >> uint(lsf),

		framesSinceFlush: -1,
		sfBands:          consts.SfBandIndices[version][srIndex][consts.SfBandIndicesLong],
		shortSfBands:     consts.SfBandIndices[version][srIndex][consts.SfBandIndicesShort],
		shortBlocks:      true,
	}
	if lsf == 0 {
		e.sideInfoSize = 17
		if channels == 2 {
			e.sideInfoSize = 32
		}
		// main_data_begin is 9 bits.
		e.maxReservoir = 511
		// The size of the largest frame (320kbps at 48kHz).
		e.maxBufferBits = 7680
	} else {
		e.sideInfoSize = 9
		if channels == 2 {
			e.sideInfoSize = 17
		}
		// main_data_begin is 8 bits.
		e.maxReservoir = 255
		// The size of the largest frame at the sample rate.
		b := versionBitrates(version)
		e.maxBufferBits = 72 * b[len(b)-1] / sampleRate * 8
	}
	for ch := range e.pcm {
		e.pcm[ch] = make([]float32, e.SamplesPerFrame())
		e.pending[ch] = make([]float32, e.SamplesPerFrame())
	}
	e.shortBands = shortBandBoundaries(e.shortSfBands)
	e.shortOrder = shortLineOrder(e.shortSfBands)
	e.psy = newPsyModel(sampleRate, e.sfBands)
	e.psy.setShortBands(sampleRate, e.sfBands, e.shortSfBands)
	return e, nil
}

// SetShortBlocks sets whether short blocks are used for attacks.
// The default is true.
func (e *Encoder) SetShortBlocks(enabled bool) {
	e.shortBlocks = enabled
}

// SamplesPerFrame returns the number of the samples per channel in one frame.
func (e *Encoder) SamplesPerFrame() int {
	return consts.SamplesPerGr * e.granules
}

// EncodeFrame encodes one frame and appends the encoded bytes to dst.
//
// pcm is interleaved samples, and its length must be SamplesPerFrame() * (the
// number of channels).
//
// The encoded bytes might not include the given frame yet, or might include
// multiple frames. Flush outputs all the remaining frames.
func (e *Encoder) EncodeFrame(dst []byte, pcm []int16) []byte {
	n := e.SamplesPerFrame()
	if len(pcm) != n*e.nch {
		panic(fmt.Sprintf("encoder: len(pcm) must be %d but %d", n*e.nch, len(pcm)))
	}
	for ch := 0; ch < e.nch; ch++ {
		buf := e.pcm[ch]
		for i := range buf {
			buf[i] = float32(pcm[i*e.nch+ch]) / 32768
		}
	}
	return e.encodeFrame(dst)
}

// EncodeFrameFloat32 is the same as EncodeFrame except that the samples are
// floating point numbers in the range of [-1, 1].
func (e *Encoder) EncodeFrameFloat32(dst []byte, pcm []float32) []byte {
	n := e.SamplesPerFrame()
	if len(pcm) != n*e.nch {
		panic(fmt.Sprintf("encoder: len(pcm) must be %d but %d", n*e.nch, len(pcm)))
	}
	for ch := 0; ch < e.nch; ch++ {
		buf := e.pcm[ch]
		for i := range buf {
			buf[i] = pcm[i*e.nch+ch]
		}
	}
	return e.encodeFrame(dst)
}

// encodeFrame consumes the samples in e.pcm as one frame.
//
// The frame is kept until the next frame is given, and the previous frame is
// encoded instead.
func (e *Encoder) encodeFrame(dst []byte) []byte {
	// All the channels have the same block type, which the middle/side
	// stereo requires.
	var early, late [2]bool
	for ch := 0; ch < e.nch; ch++ {
		var a, b [2]bool
		e.detectors[ch].detect(e.pcm[ch], a[:e.granules], b[:e.granules])
		for gr := 0; gr < e.granules; gr++ {
			early[gr] = early[gr] || a[gr]
			late[gr] = late[gr] || b[gr]
		}
	}
	// attacks is whether each granule must be a short block.
	var attacks [2]bool
	for gr := 0; gr < e.granules; gr++ {
		attacks[gr] = e.shortBlocks && (early[gr] || e.lateAttack)
		e.lateAttack = late[gr]
	}

	if e.hasPending {
		dst = e.encodePending(dst, attacks[0])
	}
	e.pcm, e.pending = e.pending, e.pcm
	e.pendingAttacks = attacks
	e.hasPending = true
	return dst
}

// encodePending encodes the frame that is kept. nextAttack indicates whether
// the first granule of the next frame has an attack.
func (e *Encoder) encodePending(dst []byte, nextAttack bool) []byte {
	e.hasPending = false

	for gr := 0; gr < e.granules; gr++ {
		next := nextAttack
		if gr+1 < e.granules {
			next = e.pendingAttacks[gr+1]
		}
		e.blockType = nextBlockType(e.blockType, e.pendingAttacks[gr], next)

		for ch := 0; ch < e.nch; ch++ {
			samples := e.pending[ch][gr*consts.SamplesPerGr : (gr+1)*consts.SamplesPerGr]
			g := &e.grs[gr][ch]
			g.blockType = e.blockType
			e.analyzers[ch].filter(samples)
			e.analyzers[ch].mdct(&g.xr, g.blockType)
			if g.blockType == blockTypeShort {
				// Sort the lines in the order of the bitstream.
				xr := g.xr
				for i, j := range e.shortOrder {
					g.xr[i] = xr[j]
				}
				g.setLayout(e.shortBands)
				// The region 0 is the first three scalefactor bands.
				g.switchRegion1Start = 3 * e.shortSfBands[3]
			} else {
				g.setLayout(e.sfBands)
				// The region 0 is the first eight scalefactor bands.
				g.switchRegion1Start = e.sfBands[8]
			}
			e.transform(gr, ch, samples)
		}
	}

	for gr := 0; gr < e.granules; gr++ {
		for ch := 0; ch < e.nch; ch++ {
			e.grs[gr][ch].prepare()
		}
	}
	ms := e.nch == 2 && e.tryMSStereo()
	for gr := 0; gr < e.granules; gr++ {
		e.shapeNoise(gr, ms)
	}

	// A frame has (144 * bitrate / sampleRate) bytes in MPEG1 and half of it
	// in MPEG2. If this is not an integer, a padding byte is added sometimes
	// to keep the average bitrate.
	num := 144 * e.bitrate >> uint(e.lsf)
	frameSize := num / e.sampleRate
	padding := 0
	e.paddingRem += num % e.sampleRate
	if e.paddingRem >= e.sampleRate {
		e.paddingRem -= e.sampleRate
		padding = 1
		frameSize++
	}
	slot := frameSize - headerSize - e.sideInfoSize

	maxReservoir := (e.maxBufferBits - frameSize*8) / 8
	if maxReservoir > e.maxReservoir {
		maxReservoir = e.maxReservoir
	}
	if maxReservoir < 0 {
		maxReservoir = 0
	}
	// The bits in the reservoir are lost at Flush. If Flush is called, do
	// not use the reservoir for a while, as Flush might be called again
	// soon, and then recover gradually.
	if e.framesSinceFlush >= 0 {
		n := e.framesSinceFlush - flushHoldOffFrames
		if n < 0 {
			n = 0
		}
		if n < flushRecoveryFrames {
			maxReservoir = maxReservoir * n / flushRecoveryFrames
		}
		e.framesSinceFlush++
	}

	// Quantize the frequency lines.
	meanBits := slot * 8 / e.granules
	reservoirBits := e.reservoir * 8
	for gr := 0; gr < e.granules; gr++ {
		n := e.quantizeGranule(gr, meanBits, reservoirBits, maxReservoir*8)
		reservoirBits += meanBits - n
	}

	// Write the main data.
	e.w.Reset()
	for gr := 0; gr < e.granules; gr++ {
		for ch := 0; ch < e.nch; ch++ {
			g := &e.grs[gr][ch]
			start := e.w.BitLen()
			g.write(&e.w)
			if got := e.w.BitLen() - start; got != g.part23Length {
				panic(fmt.Sprintf("encoder: the main data must be %d bits but %d bits", g.part23Length, got))
			}
		}
	}
	mainData := e.w.Bytes()
	mainDataBegin := e.reservoir
	e.mainData = append(e.mainData, mainData...)
	e.reservoir += slot - len(mainData)
	if e.reservoir < 0 {
		panic("encoder: the bit reservoir must not be negative")
	}
	// If the reservoir overflows, give up the bits. They are left as
	// ancillary data, which decoders skip.
	for ; e.reservoir > maxReservoir; e.reservoir-- {
		e.mainData = append(e.mainData, 0)
	}

	// Write the header and the side information.
	e.w.Reset()
	e.writeHeader(padding, ms)
	e.writeSideInfo(mainDataBegin)
	e.headers = append(e.headers, append([]byte(nil), e.w.Bytes()...))
	e.slots = append(e.slots, slot)

	return e.appendFixedFrames(dst)
}

// flushHoldOffFrames is the number of the frames after Flush that don't use
// the bit reservoir, and flushRecoveryFrames is the number of the frames
// after them to recover the size of the reservoir.
const (
	flushHoldOffFrames  = 8
	flushRecoveryFrames = 16
)

// Flush appends all the remaining encoded bytes to dst.
//
// The bits saved for the following frames (the bit reservoir) are given up.
func (e *Encoder) Flush(dst []byte) []byte {
	if e.hasPending {
		dst = e.encodePending(dst, false)
	}
	e.framesSinceFlush = 0

	// The rest of the bit reservoir is no longer used.
	n := -len(e.mainData)
	for _, s := range e.slots {
		n += s
	}
	e.mainData = append(e.mainData, make([]byte, n)...)
	e.reservoir = 0
	return e.appendFixedFrames(dst)
}

// appendFixedFrames appends the frames whose main data area is filled.
func (e *Encoder) appendFixedFrames(dst []byte) []byte {
	i := 0
	off := 0
	for ; i < len(e.headers) && len(e.mainData)-off >= e.slots[i]; i++ {
		dst = append(dst, e.headers[i]...)
		dst = append(dst, e.mainData[off:off+e.slots[i]]...)
		off += e.slots[i]
	}
	e.headers = e.headers[:copy(e.headers, e.headers[i:])]
	e.slots = e.slots[:copy(e.slots, e.slots[i:])]
	e.mainData = e.mainData[:copy(e.mainData, e.mainData[off:])]
	return dst
}

// tryMSStereo converts the current frame into the middle/side stereo if this
// is better than the left/right stereo, and reports whether the frame is
// converted.
//
// The sum of |xr|^(3/4) is roughly proportional to the sum of the quantized
// values, and the smaller one requires fewer bits.
func (e *Encoder) tryMSStereo() bool {
	sum := func(g *granule) float64 {
		s := 0.0
		for _, v := range g.xrpow {
			s += float64(v)
		}
		return s
	}

	var lr, ms float64
	for gr := 0; gr < e.granules; gr++ {
		left := &e.grs[gr][0]
		right := &e.grs[gr][1]
		mid := &e.msGrs[gr][0]
		side := &e.msGrs[gr][1]
		for i, l := range left.xr {
			r := right.xr[i]
			mid.xr[i] = (l + r) * (math.Sqrt2 / 2)
			side.xr[i] = (l - r) * (math.Sqrt2 / 2)
		}
		mid.prepare()
		side.prepare()
		lr += sum(left) + sum(right)
		ms += sum(mid) + sum(side)
	}
	if ms >= lr {
		return false
	}

	for gr := 0; gr < e.granules; gr++ {
		for ch := 0; ch < 2; ch++ {
			dst := &e.grs[gr][ch]
			src := &e.msGrs[gr][ch]
			dst.xr = src.xr
			dst.xrpow = src.xrpow
			dst.maxXrpow = src.maxXrpow
		}
	}
	return true
}

// transform calculates the spectrum for the psychoacoustic model.
//
// samples is the samples of the granule gr of the channel ch.
func (e *Encoder) transform(gr, ch int, samples []float32) {
	var x [fftSize]float32
	history := &e.psyHistory[ch]
	copy(x[:], history[:])
	copy(x[psyHistorySize:], samples)
	e.spectra[gr][ch].transform(&x)

	n := copy(history[:], history[len(samples):])
	copy(history[n:], samples)
}

// shapeNoise calculates the masking thresholds of the granule and prepares
// for determining the scalefactors.
//
// ms indicates whether the frame is in the middle/side stereo.
func (e *Encoder) shapeNoise(gr int, ms bool) {
	grs := e.grs[gr][:e.nch]
	spectra := &e.spectra[gr]

	var powers [2][fftBins]float32
	states := &e.psyStates
	unused := &e.msPsyStates
	if ms {
		midSidePower(&powers[0], &powers[1], &spectra[0], &spectra[1])
		states, unused = unused, states
	} else {
		for ch := range grs {
			spectra[ch].power(&powers[ch])
		}
	}
	// The thresholds of the other representation are no longer continuous.
	for ch := range unused {
		unused[ch].valid = false
	}

	// The model works on the spectrum by FFT. Apply the ratios of the
	// thresholds to the energies in the MDCT domain.
	for ch := range grs {
		g := &grs[ch]
		g.measure(g.bands)
		var ratios [numSfBands]float32
		e.psy.thresholdRatios(&ratios, &powers[ch], &states[ch])
		if g.blockType != blockTypeShort {
			for b, r := range ratios {
				g.xmin[b] = r * g.energies[b]
			}
			continue
		}
		// The model is for long blocks. Each window of a short block has the
		// ratio of the same frequencies.
		for sfb := 0; sfb < numShortSfBands; sfb++ {
			r := e.psy.shortRatio(&ratios, sfb)
			ath := e.psy.shortAbsoluteThresholds[sfb]
			for win := 0; win < 3; win++ {
				b := 3*sfb + win
				xmin := float32(r * g.energies[b])
				if xmin < ath {
					xmin = ath
				}
				// If the threshold is not lower than the energy, the band is
				// masked entirely.
				if xmin > g.energies[b] {
					xmin = g.energies[b]
				}
				g.xmin[b] = xmin
			}
		}
	}

	if ms {
		// A noise in one of the middle and the side signals is not masked by
		// the other signal as much as the model estimates when they are heard
		// from different directions, but is masked to some extent (ISO/IEC
		// 11172-3 Annex D.2.4).
		mid, side := &grs[0], &grs[1]
		for b := 0; b < mid.numBands; b++ {
			mld := e.psy.msLevelDifferences[b%numSfBands]
			if mid.blockType == blockTypeShort {
				mld = e.psy.shortLevelDifferences[b/3]
			}
			m, s := mid.xmin[b], side.xmin[b]
			if v := minFloat32(s, mld*side.energies[b]); v > m {
				mid.xmin[b] = v
			}
			if v := minFloat32(m, mld*mid.energies[b]); v > s {
				side.xmin[b] = v
			}
		}
	}

	for ch := range grs {
		grs[ch].planNoise()
	}
}

func minFloat32(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}

// quantizeGranule quantizes all the channels in the granule and returns the
// number of the bits to encode them.
//
// meanBits is the number of bits that the granule can use on average,
// reservoirBits is the current size of the bit reservoir, and
// maxReservoirBits is the maximum size of the bit reservoir after encoding
// the frame.
func (e *Encoder) quantizeGranule(gr int, meanBits, reservoirBits, maxReservoirBits int) int {
	grs := e.grs[gr][:e.nch]

	silent := true
	for i := range grs {
		if grs[i].maxXrpow > 0 {
			silent = false
		}
	}
	if silent {
		for i := range grs {
			grs[i].clear()
		}
		return 0
	}

	// Each channel has its own global gain with which the quantization noise
	// is at the masking threshold at most (maskGain). All the channels share
	// the same offset from them, so that the noise-to-mask ratios are the
	// same. See granule.setScalefacs for the details of the offset.
	minOffset, maxOffset := 0, maxGlobalGain
	for i := range grs {
		if v := -grs[i].maskGain; v < minOffset {
			minOffset = v
		}
	}
	lo, hi := minOffset, maxOffset

	quantize := func(offset int) int {
		n := 0
		for i := range grs {
			n += grs[i].quantize(offset, grs[i].bands, e.lsf)
			if n >= tooManyBits {
				return tooManyBits
			}
		}
		return n
	}

	// Determine the budget of the granule. If the reference offset is
	// available, the budget is the bits required to keep the quality the
	// same as before. In order to prepare for harder granules, the budget is
	// adjusted so that the reservoir is half-filled on average.
	budget := meanBits
	if e.hasRefOffset {
		offset := int(math.Floor(e.refOffset + 0.5))
		if offset < minOffset {
			offset = minOffset
		}
		if offset > maxOffset {
			offset = maxOffset
		}
		fullness := 0.5
		if maxReservoirBits > 0 {
			fullness = float64(reservoirBits) / float64(maxReservoirBits)
		}
		if n := quantize(offset); n < tooManyBits {
			budget = int(float64(n) * (0.9 + float64(0.2*fullness)))
		} else {
			budget = tooManyBits
		}

		// Do not save more bits than the reservoir can keep.
		if min := meanBits - (maxReservoirBits - reservoirBits); budget < min {
			budget = min
		}
		// The reference offset is not reliable yet at the beginning of the
		// stream. Do not save bits with it.
		if e.refCount < refWarmUpGranules && budget < meanBits {
			budget = meanBits
		}
		// Leave some bits for the following granules.
		if max := meanBits + reservoirBits*3/4; budget > max {
			budget = max
		}
	}

	// Search the minimum offset that fits to the budget.
	// The number of bits is not strictly monotonic to the offset, but the
	// result is still good enough.
	for lo < hi {
		mid := lo + (hi-lo)/2
		if quantize(mid) <= budget {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	offset := lo
	n := quantize(offset)
	for n > budget && offset < maxOffset {
		offset++
		n = quantize(offset)
	}
	if n > budget {
		for i := range grs {
			grs[i].clear()
		}
		return 0
	}

	if e.hasRefOffset {
		// The reference offset is the plain average at the beginning of the
		// stream, and then the moving average.
		rate := 1 / float64(e.refCount+1)
		if rate < 0.1 {
			rate = 0.1
		}
		e.refOffset += float64(rate * (float64(offset) - e.refOffset))
	} else {
		e.refOffset = float64(offset)
		e.hasRefOffset = true
	}
	if e.refCount < refWarmUpGranules {
		e.refCount++
	}
	return n
}

// refWarmUpGranules is the number of the granules at the beginning of the
// stream for which the reference offset is not reliable.
const refWarmUpGranules = 8

func (e *Encoder) writeHeader(padding int, ms bool) {
	mode := consts.ModeSingleChannel
	modeExtension := 0
	if e.nch == 2 {
		// Joint stereo is always used for stereo, and whether the
		// middle/side stereo is used is determined for each frame.
		mode = consts.ModeJointStereo
		if ms {
			modeExtension = 2
		}
	}

	e.writeHeaderBits(e.brIndex, padding, mode, modeExtension)
}

// writeHeaderBits writes a frame header with the given values.
func (e *Encoder) writeHeaderBits(brIndex int, padding int, mode consts.Mode, modeExtension int) {
	version := consts.Version1
	switch e.version {
	case versionMpeg2:
		version = consts.Version2
	case versionMpeg2_5:
		version = consts.Version2_5
	}

	w := &e.w
	w.Write(0x7ff, 11) // Sync word
	w.Write(uint32(version), 2)
	w.Write(uint32(consts.Layer3), 2)
	w.Write(1, 1) // Protection bit (no CRC)
	w.Write(uint32(brIndex), 4)
	w.Write(uint32(e.srIndex), 2)
	w.Write(uint32(padding), 1)
	w.Write(0, 1) // Private bit
	w.Write(uint32(mode), 2)
	w.Write(uint32(modeExtension), 2)
	w.Write(0, 1) // Copyright
	w.Write(1, 1) // Original
	w.Write(0, 2) // Emphasis
}

// StreamSize returns the size in bytes of the stream that consists of the
// given number of the frames.
func (e *Encoder) StreamSize(frames int64) int64 {
	// See encodeFrame for the size of a frame.
	num := int64(144 * e.bitrate >> uint(e.lsf))
	return frames * num / int64(e.sampleRate)
}

func (e *Encoder) writeSideInfo(mainDataBegin int) {
	w := &e.w
	start := w.BitLen()

	if e.lsf == 0 {
		w.Write(uint32(mainDataBegin), 9)
		// Private bits
		if e.nch == 1 {
			w.Write(0, 5)
		} else {
			w.Write(0, 3)
		}
		// Scalefactor selection information
		for ch := 0; ch < e.nch; ch++ {
			w.Write(0, 4)
		}
	} else {
		w.Write(uint32(mainDataBegin), 8)
		// Private bits
		if e.nch == 1 {
			w.Write(0, 1)
		} else {
			w.Write(0, 2)
		}
	}

	for gr := 0; gr < e.granules; gr++ {
		for ch := 0; ch < e.nch; ch++ {
			g := &e.grs[gr][ch]
			w.Write(uint32(g.part23Length), 12)
			w.Write(uint32(g.bigValues), 9)
			w.Write(uint32(g.globalGain), 8)
			if e.lsf == 0 {
				w.Write(uint32(g.scalefacCompress), 4)
			} else {
				w.Write(uint32(g.scalefacCompress), 9)
			}
			if g.blockType == blockTypeNormal {
				w.Write(0, 1) // window_switching_flag
				for _, t := range g.tableSelect {
					w.Write(uint32(t), 5)
				}
				w.Write(uint32(g.region0Count), 4)
				w.Write(uint32(g.region1Count), 3)
			} else {
				w.Write(1, 1) // window_switching_flag
				w.Write(uint32(g.blockType), 2)
				w.Write(0, 1) // mixed_block_flag
				// There are two regions, whose boundary is fixed.
				for _, t := range g.tableSelect[:2] {
					w.Write(uint32(t), 5)
				}
				for _, v := range g.subblockGain {
					w.Write(uint32(v), 3)
				}
			}
			if e.lsf == 0 {
				w.Write(0, 1) // preflag
			}
			w.Write(uint32(g.scalefacScale), 1)
			w.Write(uint32(g.count1Table), 1)
		}
	}

	if got := w.BitLen() - start; got != e.sideInfoSize*8 {
		panic(fmt.Sprintf("encoder: the side information must be %d bits but %d bits", e.sideInfoSize*8, got))
	}
}
