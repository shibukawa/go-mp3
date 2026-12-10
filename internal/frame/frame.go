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

package frame

import (
	"fmt"
	"io"
	"math"

	"github.com/shibukawa/go-mp3/internal/bits"
	"github.com/shibukawa/go-mp3/internal/consts"
	"github.com/shibukawa/go-mp3/internal/frameheader"
	"github.com/shibukawa/go-mp3/internal/imdct"
	"github.com/shibukawa/go-mp3/internal/maindata"
	"github.com/shibukawa/go-mp3/internal/sideinfo"
	"github.com/shibukawa/go-mp3/internal/vec"
)

var (
	powtab34 = make([]float64, 8207)
	pretab   = []float64{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 3, 3, 3, 2, 0}
)

func init() {
	for i := range powtab34 {
		powtab34[i] = math.Pow(float64(i), 4.0/3.0)
	}
}

// MaxSamplesPerFrame is the maximum number of the samples per channel in one
// frame.
const MaxSamplesPerFrame = consts.SamplesPerGr * consts.GranulesMpeg1

type Frame struct {
	header   frameheader.FrameHeader
	sideInfo *sideinfo.SideInfo
	mainData *maindata.MainData

	// muted indicates that the frame cannot be decoded and is treated as
	// silence.
	muted bool

	mainDataBits *bits.Bits
	store        [2][32][18]float32

	// v_vec is ring buffers. v_pos is the positions of the newest values.
	v_vec [2][1024]float32
	v_pos [2]int
}

type FullReader interface {
	ReadFull([]byte) (int, error)
}

func readCRC(source FullReader) error {
	buf := make([]byte, 2)
	if n, err := source.ReadFull(buf); n < 2 {
		if err == io.EOF {
			return &consts.UnexpectedEOF{"readCRC"}
		}
		return fmt.Errorf("mp3: error at readCRC: %v", err)
	}
	return nil
}

// Read reads a frame whose header is h. The header must be already read from
// source.
//
// frameSize is the size of the frame in bytes including the header.
// prev is the previous frame, which can be nil.
//
// Read returns an error only when the frame cannot be read from source.
// If the frame is read but cannot be decoded, e.g. the content is broken or
// the main data in the previous frames (the bit reservoir) is missing, Read
// returns a muted frame, which is decoded as silence.
func Read(source FullReader, h frameheader.FrameHeader, frameSize int, prev *Frame) (*Frame, error) {
	if h.Layer() != consts.Layer3 {
		return nil, fmt.Errorf("mp3: only layer3 (want %d; got %d) is supported", consts.Layer3, h.Layer())
	}

	mainDataSize := frameSize - 4 - h.SideInfoSize()
	if h.ProtectionBit() == 0 {
		mainDataSize -= 2
	}
	if mainDataSize < 0 {
		return nil, fmt.Errorf("mp3: the size of the frame is too small: %d", frameSize)
	}
	if h.ProtectionBit() == 0 {
		if err := readCRC(source); err != nil {
			return nil, err
		}
	}

	si, err := sideinfo.Read(source, h)
	if err != nil {
		return nil, err
	}

	// Get main data (scalefactors and Huffman coded frequency data)
	var prevM *bits.Bits
	if prev != nil {
		prevM = prev.mainDataBits
	}
	md, mdb, err := maindata.Read(source, prevM, h, si, mainDataSize)
	if err != nil {
		return nil, err
	}
	nf := &Frame{
		header:       h,
		sideInfo:     si,
		mainData:     md,
		mainDataBits: mdb,
	}
	if md == nil {
		nf.muted = true
		nf.sideInfo = &sideinfo.SideInfo{}
		nf.mainData = &maindata.MainData{}
	}
	if prev != nil {
		nf.store = prev.store
		nf.v_vec = prev.v_vec
		nf.v_pos = prev.v_pos
	}
	return nf, nil
}

// NewMuted returns a muted frame that follows prev, which can be nil.
//
// Decoding a muted frame after the last frame of a stream outputs the
// samples that remain in the decoder.
func NewMuted(h frameheader.FrameHeader, prev *Frame) *Frame {
	nf := &Frame{
		header:   h,
		sideInfo: &sideinfo.SideInfo{},
		mainData: &maindata.MainData{},
		muted:    true,
	}
	if prev != nil {
		nf.mainDataBits = prev.mainDataBits
		nf.store = prev.store
		nf.v_vec = prev.v_vec
		nf.v_pos = prev.v_pos
	}
	return nf
}

// NumberOfChannels returns the number of the channels of the frame.
func (f *Frame) NumberOfChannels() int {
	return f.header.NumberOfChannels()
}

// DropReservoir discards the main data that is kept for the following
// frames (the bit reservoir). This must be called when the next frame in the
// stream is lost: the frames after that are muted until they can be decoded
// without the lost data.
func (f *Frame) DropReservoir() {
	f.mainDataBits = nil
}

// IsMuted reports whether the frame is treated as silence as this cannot be
// decoded.
func (f *Frame) IsMuted() bool {
	return f.muted
}

// Decode decodes the frame into pcm and returns the number of the samples per
// channel. pcm[0] is the left channel and pcm[1] is the right channel.
// If the frame is single channel, only pcm[0] is filled.
//
// The samples are in the range of [-1, 1], but can be a little out of the
// range.
func (f *Frame) Decode(pcm *[2][MaxSamplesPerFrame]float32) int {
	nch := f.header.NumberOfChannels()
	for gr := 0; gr < f.header.Granules(); gr++ {
		for ch := 0; ch < nch; ch++ {
			f.requantize(gr, ch)
			f.reorder(gr, ch)
		}
		f.stereo(gr)
		for ch := 0; ch < nch; ch++ {
			f.antialias(gr, ch)
			f.hybridSynthesis(gr, ch)
			f.frequencyInversion(gr, ch)
			f.subbandSynthesis(gr, ch, pcm[ch][consts.SamplesPerGr*gr:consts.SamplesPerGr*(gr+1)])
		}
	}
	return consts.SamplesPerGr * f.header.Granules()
}

func (f *Frame) requantizeGainLong(gr, ch, sfb int) float64 {
	sf_mult := 0.5
	if f.sideInfo.ScalefacScale[gr][ch] != 0 {
		sf_mult = 1.0
	}
	pf_x_pt := float64(f.sideInfo.Preflag[gr][ch]) * pretab[sfb]
	idx := -(sf_mult * (float64(f.mainData.ScalefacL[gr][ch][sfb]) + pf_x_pt)) +
		0.25*(float64(f.sideInfo.GlobalGain[gr][ch])-210)
	return math.Pow(2.0, idx)
}

// requantizeGainShort returns the gain for the window of the scalefactor band
// of short blocks.
func (f *Frame) requantizeGainShort(gr, ch, sfb, win int) float64 {
	sf_mult := 0.5
	if f.sideInfo.ScalefacScale[gr][ch] != 0 {
		sf_mult = 1.0
	}
	idx := -(sf_mult * float64(f.mainData.ScalefacS[gr][ch][sfb][win])) +
		0.25*(float64(f.sideInfo.GlobalGain[gr][ch])-210.0-
			8.0*float64(f.sideInfo.SubblockGain[gr][ch][win]))
	return math.Pow(2.0, idx)
}

func (f *Frame) requantizeProcess(gr, ch, is_pos int, gain float64) {
	tmp2 := 0.0
	if f.mainData.Is[gr][ch][is_pos] < 0.0 {
		tmp2 = -powtab34[int(-f.mainData.Is[gr][ch][is_pos])]
	} else {
		tmp2 = powtab34[int(f.mainData.Is[gr][ch][is_pos])]
	}
	f.mainData.Is[gr][ch][is_pos] = float32(gain * tmp2)
}

func getSfBandIndicesArray(header *frameheader.FrameHeader) ([]int, []int) {
	return header.SfBandIndices()
}

func (f *Frame) requantize(gr int, ch int) {
	sfBandIndicesLong, sfBandIndicesShort := getSfBandIndicesArray(&f.header)
	// Determine type of block to process
	if f.sideInfo.WinSwitchFlag[gr][ch] == 1 && f.sideInfo.BlockType[gr][ch] == 2 { // Short blocks
		// Check if the first two subbands
		// (=2*18 samples = 8 long or 3 short sfb's) uses long blocks
		if f.sideInfo.MixedBlockFlag[gr][ch] != 0 { // 2 longbl. sb  first
			// First process the 2 long block subbands at the start
			sfb := 0
			next_sfb := sfBandIndicesLong[sfb+1]
			gain := f.requantizeGainLong(gr, ch, sfb)
			for i := 0; i < 36; i++ {
				if i == next_sfb {
					sfb++
					next_sfb = sfBandIndicesLong[sfb+1]
					gain = f.requantizeGainLong(gr, ch, sfb)
				}
				f.requantizeProcess(gr, ch, i, gain)
			}
			// And next the remaining,non-zero,bands which uses short blocks
			sfb = 3
			next_sfb = sfBandIndicesShort[sfb+1] * 3
			win_len := sfBandIndicesShort[sfb+1] -
				sfBandIndicesShort[sfb]

			for i := 36; i < int(f.sideInfo.Count1[gr][ch]); /* i++ done below! */ {
				// Check if we're into the next scalefac band
				if i == next_sfb {
					sfb++
					next_sfb = sfBandIndicesShort[sfb+1] * 3
					win_len = sfBandIndicesShort[sfb+1] -
						sfBandIndicesShort[sfb]
				}
				for win := 0; win < 3; win++ {
					gain := f.requantizeGainShort(gr, ch, sfb, win)
					for j := 0; j < win_len; j++ {
						f.requantizeProcess(gr, ch, i, gain)
						i++
					}
				}

			}
		} else { // Only short blocks
			sfb := 0
			next_sfb := sfBandIndicesShort[sfb+1] * 3
			win_len := sfBandIndicesShort[sfb+1] -
				sfBandIndicesShort[sfb]
			for i := 0; i < int(f.sideInfo.Count1[gr][ch]); /* i++ done below! */ {
				// Check if we're into the next scalefac band
				if i == next_sfb {
					sfb++
					next_sfb = sfBandIndicesShort[sfb+1] * 3
					win_len = sfBandIndicesShort[sfb+1] -
						sfBandIndicesShort[sfb]
				}
				for win := 0; win < 3; win++ {
					gain := f.requantizeGainShort(gr, ch, sfb, win)
					for j := 0; j < win_len; j++ {
						f.requantizeProcess(gr, ch, i, gain)
						i++
					}
				}
			}
		}
	} else { // Only long blocks
		sfb := 0
		next_sfb := sfBandIndicesLong[sfb+1]
		gain := f.requantizeGainLong(gr, ch, sfb)
		for i := 0; i < int(f.sideInfo.Count1[gr][ch]); i++ {
			if i == next_sfb {
				sfb++
				next_sfb = sfBandIndicesLong[sfb+1]
				gain = f.requantizeGainLong(gr, ch, sfb)
			}
			f.requantizeProcess(gr, ch, i, gain)
		}
	}
}

func (f *Frame) reorder(gr int, ch int) {
	re := make([]float32, consts.SamplesPerGr)

	_, sfBandIndicesShort := getSfBandIndicesArray(&f.header)

	// Only reorder short blocks
	if (f.sideInfo.WinSwitchFlag[gr][ch] == 1) && (f.sideInfo.BlockType[gr][ch] == 2) { // Short blocks
		// Check if the first two subbands
		// (=2*18 samples = 8 long or 3 short sfb's) uses long blocks
		sfb := 0
		// 2 longbl. sb  first
		if f.sideInfo.MixedBlockFlag[gr][ch] != 0 {
			sfb = 3
		}
		next_sfb := sfBandIndicesShort[sfb+1] * 3
		win_len := sfBandIndicesShort[sfb+1] - sfBandIndicesShort[sfb]
		i := 36
		if sfb == 0 {
			i = 0
		}
		for i < consts.SamplesPerGr {
			// Check if we're into the next scalefac band
			if i == next_sfb {
				// Copy reordered data back to the original vector
				j := 3 * sfBandIndicesShort[sfb]
				copy(f.mainData.Is[gr][ch][j:j+3*win_len], re[0:3*win_len])
				// Check if this band is above the rzero region,if so we're done
				if i >= f.sideInfo.Count1[gr][ch] {
					return
				}
				sfb++
				next_sfb = sfBandIndicesShort[sfb+1] * 3
				win_len = sfBandIndicesShort[sfb+1] - sfBandIndicesShort[sfb]
			}
			for win := 0; win < 3; win++ { // Do the actual reordering
				for j := 0; j < win_len; j++ {
					re[j*3+win] = f.mainData.Is[gr][ch][i]
					i++
				}
			}
		}
		// Copy reordered data of last band back to original vector
		j := 3 * sfBandIndicesShort[12]
		copy(f.mainData.Is[gr][ch][j:j+3*win_len], re[0:3*win_len])
	}
}

var (
	isRatios = []float32{0.000000, 0.267949, 0.577350, 1.000000, 1.732051, 3.732051}
)

func (f *Frame) stereoProcessIntensityLong(gr int, sfb int) {
	is_ratio_l := float32(0)
	is_ratio_r := float32(0)
	// Check that((is_pos[sfb]=scalefac) < 7) => no intensity stereo
	if is_pos := f.mainData.ScalefacL[gr][0][sfb]; is_pos < 7 {
		sfBandIndicesLong, _ := getSfBandIndicesArray(&f.header)
		sfb_start := sfBandIndicesLong[sfb]
		sfb_stop := sfBandIndicesLong[sfb+1]
		if is_pos == 6 { // tan((6*PI)/12 = PI/2) needs special treatment!
			is_ratio_l = 1.0
			is_ratio_r = 0.0
		} else {
			is_ratio_l = isRatios[is_pos] / (1.0 + isRatios[is_pos])
			is_ratio_r = 1.0 / (1.0 + isRatios[is_pos])
		}
		// Now decode all samples in this scale factor band
		for i := sfb_start; i < sfb_stop; i++ {
			f.mainData.Is[gr][0][i] *= is_ratio_l
			f.mainData.Is[gr][1][i] *= is_ratio_r
		}
	}
}

func (f *Frame) stereoProcessIntensityShort(gr int, sfb int) {
	is_ratio_l := float32(0)
	is_ratio_r := float32(0)
	_, sfBandIndicesShort := getSfBandIndicesArray(&f.header)
	// The window length
	win_len := sfBandIndicesShort[sfb+1] - sfBandIndicesShort[sfb]
	// The three windows within the band has different scalefactors
	for win := 0; win < 3; win++ {
		// Check that((is_pos[sfb]=scalefac) < 7) => no intensity stereo
		is_pos := f.mainData.ScalefacS[gr][0][sfb][win]
		if is_pos < 7 {
			sfb_start := sfBandIndicesShort[sfb]*3 + win_len*win
			sfb_stop := sfb_start + win_len
			if is_pos == 6 { // tan((6*PI)/12 = PI/2) needs special treatment!
				is_ratio_l = 1.0
				is_ratio_r = 0.0
			} else {
				is_ratio_l = isRatios[is_pos] / (1.0 + isRatios[is_pos])
				is_ratio_r = 1.0 / (1.0 + isRatios[is_pos])
			}
			// Now decode all samples in this scale factor band
			for i := sfb_start; i < sfb_stop; i++ {
				// https://github.com/technosaurus/PDMP3/issues/3
				f.mainData.Is[gr][0][i] *= is_ratio_l
				f.mainData.Is[gr][1][i] *= is_ratio_r
			}
		}
	}
}

func (f *Frame) stereo(gr int) {
	if f.header.UseMSStereo() {
		// Transform all the frequency lines. The lines after the last
		// non-zero line are zeros, but their positions are not known here
		// for short blocks, whose lines are already reordered.
		const invSqrt2 = math.Sqrt2 / 2
		for i := 0; i < consts.SamplesPerGr; i++ {
			left := (f.mainData.Is[gr][0][i] + f.mainData.Is[gr][1][i]) * invSqrt2
			right := (f.mainData.Is[gr][0][i] - f.mainData.Is[gr][1][i]) * invSqrt2
			f.mainData.Is[gr][0][i] = left
			f.mainData.Is[gr][1][i] = right
		}
	}

	if f.header.UseIntensityStereo() {
		sfBandIndicesLong, sfBandIndicesShort := getSfBandIndicesArray(&f.header)
		// First band that is intensity stereo encoded is first band scale factor
		// band on or above count1 frequency line. N.B.: Intensity stereo coding is
		// only done for higher subbands, but logic is here for lower subbands.
		// Determine type of block to process
		if (f.sideInfo.WinSwitchFlag[gr][0] == 1) &&
			(f.sideInfo.BlockType[gr][0] == 2) { // Short blocks
			// Check if the first two subbands
			// (=2*18 samples = 8 long or 3 short sfb's) uses long blocks
			if f.sideInfo.MixedBlockFlag[gr][0] != 0 { // 2 longbl. sb  first
				for sfb := 0; sfb < 8; sfb++ { // First process 8 sfb's at start
					// Is this scale factor band above count1 for the right channel?
					if sfBandIndicesLong[sfb] >= f.sideInfo.Count1[gr][1] {
						f.stereoProcessIntensityLong(gr, sfb)
					}
				}
				// And next the remaining bands which uses short blocks
				for sfb := 3; sfb < 12; sfb++ {
					// Is this scale factor band above count1 for the right channel?
					if sfBandIndicesShort[sfb]*3 >= f.sideInfo.Count1[gr][1] {
						f.stereoProcessIntensityShort(gr, sfb)
					}
				}
			} else { // Only short blocks
				for sfb := 0; sfb < 12; sfb++ {
					// Is this scale factor band above count1 for the right channel?
					if sfBandIndicesShort[sfb]*3 >= f.sideInfo.Count1[gr][1] {
						f.stereoProcessIntensityShort(gr, sfb)
					}
				}
			}
		} else { // Only long blocks
			for sfb := 0; sfb < 21; sfb++ {
				// Is this scale factor band above count1 for the right channel?
				if sfBandIndicesLong[sfb] >= f.sideInfo.Count1[gr][1] {
					f.stereoProcessIntensityLong(gr, sfb)
				}
			}
		}
	}
}

var (
	cs = []float32{0.857493, 0.881742, 0.949629, 0.983315, 0.995518, 0.999161, 0.999899, 0.999993}
	ca = []float32{-0.514496, -0.471732, -0.313377, -0.181913, -0.094574, -0.040966, -0.014199, -0.003700}
)

func (f *Frame) antialias(gr int, ch int) {
	// No antialiasing is done for short blocks
	if (f.sideInfo.WinSwitchFlag[gr][ch] == 1) &&
		(f.sideInfo.BlockType[gr][ch] == 2) &&
		(f.sideInfo.MixedBlockFlag[gr][ch]) == 0 {
		return
	}
	// Setup the limit for how many subbands to transform
	sblim := 32
	if (f.sideInfo.WinSwitchFlag[gr][ch] == 1) &&
		(f.sideInfo.BlockType[gr][ch] == 2) &&
		(f.sideInfo.MixedBlockFlag[gr][ch] == 1) {
		sblim = 2
	}
	// Do the actual antialiasing
	for sb := 1; sb < sblim; sb++ {
		for i := 0; i < 8; i++ {
			li := 18*sb - 1 - i
			ui := 18*sb + i
			// The explicit conversions prevent the compiler from fusing the
			// operations, which would make the result depend on the
			// architecture.
			lb := float32(f.mainData.Is[gr][ch][li]*cs[i]) - float32(f.mainData.Is[gr][ch][ui]*ca[i])
			ub := float32(f.mainData.Is[gr][ch][ui]*cs[i]) + float32(f.mainData.Is[gr][ch][li]*ca[i])
			f.mainData.Is[gr][ch][li] = lb
			f.mainData.Is[gr][ch][ui] = ub
		}
	}
}

func (f *Frame) hybridSynthesis(gr int, ch int) {
	var in [18]float32
	var rawout [36]float32
	// Loop through all 32 subbands
	for sb := 0; sb < 32; sb++ {
		// Determine blocktype for this subband
		bt := int(f.sideInfo.BlockType[gr][ch])
		if (f.sideInfo.WinSwitchFlag[gr][ch] == 1) &&
			(f.sideInfo.MixedBlockFlag[gr][ch] == 1) && (sb < 2) {
			bt = 0
		}
		lines := f.mainData.Is[gr][ch][sb*18 : sb*18+18]
		store := &f.store[ch][sb]

		// If all the lines are zero, the result of IMDCT is also zero.
		// This is common in the higher subbands.
		zero := true
		for _, v := range lines {
			if v != 0 {
				zero = false
				break
			}
		}
		if zero {
			copy(lines, store[:])
			*store = [18]float32{}
			continue
		}

		// Do the inverse modified DCT and windowing
		copy(in[:], lines)
		imdct.Win(&rawout, &in, bt)
		// Overlapp add with stored vector into main_data vector
		for i := 0; i < 18; i++ {
			lines[i] = rawout[i] + store[i]
			store[i] = rawout[i+18]
		}
	}
}

func (f *Frame) frequencyInversion(gr int, ch int) {
	for sb := 1; sb < 32; sb += 2 {
		for i := 1; i < 18; i += 2 {
			f.mainData.Is[gr][ch][sb*18+i] = -f.mainData.Is[gr][ch][sb*18+i]
		}
	}
}

// synthNWin is a matrix with 64 rows and 32 columns.
var synthNWin = [64 * 32]float32{}

func init() {
	for i := 0; i < 64; i++ {
		for j := 0; j < 32; j++ {
			synthNWin[i*32+j] =
				float32(math.Cos(float64((16+i)*(2*j+1)) * (math.Pi / 64.0)))
		}
	}
}

func (f *Frame) subbandSynthesis(gr int, ch int, out []float32) {
	var s_vec [32]float32
	var sums [32]float32

	d := &f.mainData.Is[gr][ch]
	v := &f.v_vec[ch]
	pos := f.v_pos[ch]
	for ss := 0; ss < 18; ss++ { // Loop through 18 samples in 32 subbands
		// v is a ring buffer of 16 blocks of 64 values: the block at pos is
		// the newest and the following blocks are older.
		pos = (pos - 64) & (len(v) - 1)
		for i := 0; i < 32; i++ { // Copy next 32 time samples to a temp vector
			s_vec[i] = d[i*18+ss]
		}
		// Matrix multiply input with n_win[][] matrix
		vec.MatVec(v[pos:pos+64], synthNWin[:], s_vec[:])

		// Build the U vector, window it by consts.SynthesisWindow and
		// calc 32 samples. The U vector consists of the first half of the
		// even blocks and the second half of the odd blocks.
		sums = [32]float32{}
		for i := 0; i < 8; i++ {
			p := (pos + 128*i) & (len(v) - 1)
			vec.AddMul(sums[:], v[p:p+32], consts.SynthesisWindow[64*i:64*i+32])
			p = (pos + 128*i + 96) & (len(v) - 1)
			vec.AddMul(sums[:], v[p:p+32], consts.SynthesisWindow[64*i+32:64*i+64])
		}
		copy(out[32*ss:], sums[:]) // Store 32 samples in outdata vector
	}
	f.v_pos[ch] = pos
}
