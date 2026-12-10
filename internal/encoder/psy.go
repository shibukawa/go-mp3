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

// The psychoacoustic model estimates how much quantization noise each
// scalefactor band can have without being heard (the masking threshold).
//
// The model works on the power spectrum by FFT:
//
//  1. The spectrum is split into partitions that are about 1/3 Bark wide,
//     and the energy and the tonality of each partition are calculated.
//  2. The energies are spread over the neighbor partitions with a spreading
//     function, as a sound masks the other sounds in the near frequencies.
//  3. The masking threshold is the spread energy lowered by an offset. The
//     offset depends on the tonality: a tone-like sound masks noise less
//     than a noise-like sound does.
//  4. The threshold is limited by the previous threshold (pre-echo control).
//  5. The thresholds are summed up for each scalefactor band, and the
//     absolute threshold of hearing is applied.
//  6. The thresholds are converted to the ratios to the energies. The ratios
//     are applied to the energies in the MDCT domain later.

const (
	// psyHistorySize is the number of the past samples for FFT. The rest of
	// the samples are the first samples of the current granule.
	//
	// The frequency lines of a granule represent the previous and the current
	// granules, delayed by the analysis filterbank (about 256 samples). The
	// window of FFT is centered there.
	psyHistorySize = fftSize/2 + 256

	// partitionWidth is the width of a partition in Bark.
	partitionWidth = 1.0 / 3.0

	// maxPartitions is the maximum number of the partitions.
	// This must be a multiple of 4 for vec.MatVec.
	maxPartitions = 80

	// The offsets of the masking threshold from the spread energy in dB, when
	// the masker is tone-like (tone-masking-noise) and noise-like
	// (noise-masking-tone).
	psyTMN = 24.0
	psyNMT = 6.0

	// The minimum offset in dB at 0 Bark, its slope in dB per Bark, and its
	// upper limit.
	// In the low and the middle frequencies, the critical bands are too
	// narrow for FFT to tell tones from noise, and the sounds there are
	// usually tone-like. Then the offset is kept large regardless of the
	// estimated tonality, in the same manner as minval of the psychoacoustic
	// model 2 of ISO/IEC 11172-3.
	//
	// These values are chosen so that the noise of each band is similar to
	// what LAME gives at the bitrates where the noise is around the
	// thresholds.
	psyMinOffset      = 29.5
	psyMinOffsetSlope = -1.0
	psyMaxMinOffset   = 24.5

	// psyTonalityLevels is the resolution of the tonality for
	// psyOffsetFactors.
	psyTonalityLevels = 64

	// The range of the spectral flatness in dB that is mapped to the
	// tonality: a flat spectrum (noise) is 0 and a peaky spectrum (tone)
	// is 1.
	psyFlatnessNoise = -4.0
	psyFlatnessTone  = -12.0

	// psyFlatnessMinBins is the minimum number of the bins to measure the
	// spectral flatness.
	psyFlatnessMinBins = 8

	// psyPreEchoRatio is the maximum ratio of the threshold to the previous
	// one. This lowers the threshold at an attack, where the quantization
	// noise spreads before the attack.
	psyPreEchoRatio = 2

	// psyFullScaleLevel is the assumed sound pressure level in dB of a
	// full-scale sine wave, for the absolute threshold of hearing.
	psyFullScaleLevel = 96.0
)

// psyOffsetFactors is the ratios of the masking threshold to the spread
// energy, indexed by the tonality.
var psyOffsetFactors [psyTonalityLevels + 1]float32

// log2Table[i] is log2(1 + i/256).
var log2Table [256]float32

func init() {
	for i := range psyOffsetFactors {
		t := float64(i) / psyTonalityLevels
		psyOffsetFactors[i] = float32(math.Pow(10, -(t*psyTMN+(1-t)*psyNMT)/10))
	}
	for i := range log2Table {
		log2Table[i] = float32(math.Log2(1 + float64(i)/256))
	}
}

// fastLog2 returns an approximation of log2(x) for a positive value x.
// The error is less than 0.006.
//
// This is used instead of math.Log2 so that the results are the same on all
// the architectures.
func fastLog2(x float32) float32 {
	b := math.Float32bits(x)
	e := int(b>>23&0xff) - 127
	if e == -127 {
		// Zero or a subnormal number
		return -127
	}
	return float32(e) + log2Table[b>>15&0xff]
}

// bark returns the critical band rate (Bark) of the frequency in Hz.
func bark(freq float64) float64 {
	return 13*math.Atan(0.00076*freq) + 3.5*math.Atan(freq/7500*freq/7500)
}

// absoluteThreshold returns the absolute threshold of hearing in dB SPL at
// the frequency in Hz.
func absoluteThreshold(freq float64) float64 {
	if freq < 20 {
		freq = 20
	}
	f := freq / 1000
	return 3.64*math.Pow(f, -0.8) - 6.5*math.Exp(-0.6*(f-3.3)*(f-3.3)) + 0.001*f*f*f*f
}

// spreadingFunction returns the level in dB of the masking that a masker
// gives at dz Bark above (or below if negative) it.
func spreadingFunction(dz float64) float64 {
	x := dz + 0.474
	return 15.81 + 7.5*x - 17.5*math.Sqrt(1+x*x)
}

// binWeight is a weight of an FFT bin for a scalefactor band.
type binWeight struct {
	bin    int
	weight float32
}

// psyModel is the tables of the psychoacoustic model for a sample rate.
type psyModel struct {
	numPartitions int

	// partitionStarts[b] is the first bin of the partition b.
	// partitionStarts[numPartitions] is fftBins.
	partitionStarts [maxPartitions + 1]int

	// flatnessStarts[b] and flatnessEnds[b] are the range of the bins to
	// measure the spectral flatness of the partition b.
	flatnessStarts [maxPartitions]int
	flatnessEnds   [maxPartitions]int

	// spreading is a matrix with numPartitions rows and maxPartitions
	// columns. spreading[b*maxPartitions+j] is how much the energy of the
	// partition j contributes to the partition b. Each row is normalized.
	spreading []float32

	// maxOffsetFactors[b] is the maximum ratio of the masking threshold to
	// the spread energy of the partition b.
	maxOffsetFactors [maxPartitions]float32

	// absoluteThresholds[sfb] is the absolute threshold of hearing of the
	// scalefactor band sfb in the unit of the power spectrum.
	absoluteThresholds [numSfBands]float32

	// sfBandBins[sfb] is the FFT bins that the scalefactor band sfb
	// consists of.
	sfBandBins [numSfBands][]binWeight

	// msLevelDifferences[sfb] is the masking level difference of the
	// scalefactor band sfb for the middle/side stereo.
	msLevelDifferences [numSfBands]float32

	// shortRatioBands[sfb] is the scalefactor bands for long blocks that
	// the scalefactor band sfb for short blocks overlaps. The weights are
	// the ratios of the overlaps to the band sfb.
	shortRatioBands [numShortSfBands][]binWeight

	// shortAbsoluteThresholds[sfb] is the absolute threshold of hearing of
	// one window of the scalefactor band sfb for short blocks, in the unit
	// of the energy of the frequency lines.
	shortAbsoluteThresholds [numShortSfBands]float32

	// shortLevelDifferences is msLevelDifferences for short blocks.
	shortLevelDifferences [numShortSfBands]float32
}

// linePowerPerBinPower is the ratio of the energy of the frequency lines to
// the power of the FFT bins of the same frequencies for a stationary signal.
//
// For a white noise whose variance is v, the power of a bin is
// (3/8 * fftSize) * v with the Hann window, and the energy of a line is
// v / (32 * 9): the filterbank splits the signal into 32 subbands, and MDCT
// for long blocks is scaled by 2/18 for the decoder's IMDCT. A line is
// fftSize / (2 * 576) bins wide.
const linePowerPerBinPower = 1.0 / (32 * 9) / (3.0 / 8.0 * fftSize) / (fftSize / (2.0 * consts.SamplesPerGr))

// setShortBands prepares for short blocks. long and short are the boundaries
// of the scalefactor bands for long blocks and short blocks.
func (m *psyModel) setShortBands(sampleRate int, long, short []int) {
	for sfb := 0; sfb < numShortSfBands; sfb++ {
		// One frequency line of a short block is as wide as three lines of
		// a long block. In addition, the energy of a window of a short block
		// is the same as the energy of a long block for a stationary signal:
		// the lines are 1/3, and MDCT for short blocks is scaled by 2/6
		// instead of 2/18.
		lo, hi := 3*short[sfb], 3*short[sfb+1]
		ath := 0.0
		for b := 0; b < numSfBands; b++ {
			l, h := long[b], long[b+1]
			if l < lo {
				l = lo
			}
			if h > hi {
				h = hi
			}
			if l >= h {
				continue
			}
			m.shortRatioBands[sfb] = append(m.shortRatioBands[sfb], binWeight{
				bin:    b,
				weight: float32(float64(h-l) / float64(hi-lo)),
			})
			ath += float64(m.absoluteThresholds[b]) * linePowerPerBinPower * float64(h-l) / float64(long[b+1]-long[b])
		}
		m.shortAbsoluteThresholds[sfb] = float32(ath)

		z := bark(float64(lo+hi) / 2 * float64(sampleRate) / (2 * consts.SamplesPerGr))
		m.shortLevelDifferences[sfb] = float32(math.Pow(10, 1.25*(1-math.Cos(math.Pi*math.Min(z, 15.5)/15.5))-2.5))
	}
}

// shortRatio returns the ratio of the masking threshold to the energy for
// the scalefactor band sfb for short blocks. ratios is the ratios for long
// blocks.
func (m *psyModel) shortRatio(ratios *[numSfBands]float32, sfb int) float32 {
	// The explicit conversions prevent the compiler from fusing the
	// operations.
	r := float32(0)
	for _, w := range m.shortRatioBands[sfb] {
		r += float32(ratios[w.bin] * w.weight)
	}
	return r
}

func newPsyModel(sampleRate int, sfBands []int) *psyModel {
	m := &psyModel{}
	binFreq := float64(sampleRate) / fftSize

	// Split the bins into the partitions.
	var centers [maxPartitions]float64 // The centers of the partitions in Bark
	start := 0
	for k := 1; k <= fftBins; k++ {
		if k < fftBins && bark(float64(k)*binFreq)-bark(float64(start)*binFreq) < partitionWidth {
			continue
		}
		b := m.numPartitions
		if b == maxPartitions {
			panic("encoder: too many partitions")
		}
		m.partitionStarts[b] = start
		centers[b] = bark((float64(start+k-1) / 2) * binFreq)
		m.numPartitions++
		start = k
	}
	m.partitionStarts[m.numPartitions] = fftBins

	for b := 0; b < m.numPartitions; b++ {
		lo, hi := m.partitionStarts[b], m.partitionStarts[b+1]

		minOffset := math.Max(math.Min(psyMinOffset+psyMinOffsetSlope*centers[b], psyMaxMinOffset), 0)
		m.maxOffsetFactors[b] = float32(math.Pow(10, -minOffset/10))

		// Widen the range for the spectral flatness if the partition is too
		// narrow. The bin 0 (DC) is excluded.
		if lo == 0 {
			lo = 1
		}
		for hi-lo < psyFlatnessMinBins {
			if lo > 1 {
				lo--
			}
			if hi-lo < psyFlatnessMinBins && hi < fftBins {
				hi++
			}
		}
		m.flatnessStarts[b] = lo
		m.flatnessEnds[b] = hi
	}

	m.spreading = make([]float32, m.numPartitions*maxPartitions)
	for b := 0; b < m.numPartitions; b++ {
		row := make([]float64, m.numPartitions)
		sum := 0.0
		for j := range row {
			row[j] = math.Pow(10, spreadingFunction(centers[b]-centers[j])/10)
			sum += row[j]
		}
		for j, v := range row {
			m.spreading[b*maxPartitions+j] = float32(v / sum)
		}
	}

	// A frequency line of MDCT is (sampleRate/2)/576 Hz wide, and an FFT bin
	// is sampleRate/fftSize Hz wide and centered at a multiple of that.
	// Then the line l is at ratio*l + 0.5 in the unit of bins, where the bin
	// k occupies [k, k+1).
	const ratio = float64(fftSize) / (2 * consts.SamplesPerGr)
	for sfb := 0; sfb < numSfBands; sfb++ {
		lo := ratio*float64(sfBands[sfb]) + 0.5
		hi := ratio*float64(sfBands[sfb+1]) + 0.5
		for k := int(lo); k < fftBins && float64(k) < hi; k++ {
			w := math.Min(hi, float64(k+1)) - math.Max(lo, float64(k))
			m.sfBandBins[sfb] = append(m.sfBandBins[sfb], binWeight{bin: k, weight: float32(w)})
		}

		// The absolute threshold of hearing is for a tone. Assume that a
		// noise of the same energy in a partition is at the threshold.
		// As the threshold changes steeply in the low and the high
		// frequencies, use the lowest density of the threshold in the band.
		// A full-scale sine wave has the power of 3/32 * fftSize^2 in total
		// with the Hann window.
		const fullScale = 3.0 / 32.0 * fftSize * fftSize
		density := math.Inf(1)
		for b := 0; b < m.numPartitions; b++ {
			pLo, pHi := float64(m.partitionStarts[b]), float64(m.partitionStarts[b+1])
			if pHi <= lo || hi <= pLo {
				continue
			}
			for _, k := range []float64{math.Max(pLo, lo), math.Min(pHi, hi)} {
				ath := fullScale * math.Pow(10, (absoluteThreshold(k*binFreq)-psyFullScaleLevel)/10)
				if d := ath / (pHi - pLo); d < density {
					density = d
				}
			}
		}
		m.absoluteThresholds[sfb] = float32(density * (hi - lo))

		// The masking level difference (ISO/IEC 11172-3 Annex G).
		z := bark(float64(sfBands[sfb]+sfBands[sfb+1]) / 2 * float64(sampleRate) / (2 * consts.SamplesPerGr))
		m.msLevelDifferences[sfb] = float32(math.Pow(10, 1.25*(1-math.Cos(math.Pi*math.Min(z, 15.5)/15.5))-2.5))
	}
	return m
}

// psyState is the state of the psychoacoustic model for one channel.
type psyState struct {
	// thresholds is the masking thresholds of the previous granule for the
	// pre-echo control.
	thresholds [maxPartitions]float32
	valid      bool
}

// thresholdRatios calculates the ratios of the masking threshold to the
// energy for each scalefactor band from the power spectrum.
func (m *psyModel) thresholdRatios(ratios *[numSfBands]float32, power *[fftBins]float32, state *psyState) {
	// The prefix sums of the power and its logarithm.
	var sums [fftBins + 1]float64
	var logSums [fftBins + 1]float64
	for k, p := range power {
		sums[k+1] = sums[k] + float64(p)
		logSums[k+1] = logSums[k] + float64(fastLog2(p))
	}

	// energies is the energies of the partitions, and tonalEnergies is the
	// energies weighted by the tonalities.
	var energies, tonalEnergies [maxPartitions]float32
	for b := 0; b < m.numPartitions; b++ {
		e := float32(sums[m.partitionStarts[b+1]] - sums[m.partitionStarts[b]])
		energies[b] = e

		// The spectral flatness is the ratio of the geometric mean to the
		// arithmetic mean.
		lo, hi := m.flatnessStarts[b], m.flatnessEnds[b]
		n := float64(hi - lo)
		mean := float32((sums[hi] - sums[lo]) / n)
		logMean := float32((logSums[hi] - logSums[lo]) / n)
		const dbPerLog2 = 3.0103 // 10 * log10(2)
		flatness := (logMean - fastLog2(mean)) * dbPerLog2
		tonality := (flatness - psyFlatnessNoise) * (1 / (psyFlatnessTone - psyFlatnessNoise))
		if tonality < 0 {
			tonality = 0
		}
		if tonality > 1 {
			tonality = 1
		}
		tonalEnergies[b] = e * tonality
	}

	var spread, tonalSpread [maxPartitions]float32
	vec.MatVec(spread[:m.numPartitions], m.spreading, energies[:])
	vec.MatVec(tonalSpread[:m.numPartitions], m.spreading, tonalEnergies[:])

	// densities is the masking threshold per bin.
	var densities [fftBins]float32
	for b := 0; b < m.numPartitions; b++ {
		threshold := float32(0)
		if s := spread[b]; s > 0 {
			tonality := int(float32(tonalSpread[b]/s*psyTonalityLevels) + 0.5)
			if tonality > psyTonalityLevels {
				tonality = psyTonalityLevels
			}
			threshold = s * psyOffsetFactors[tonality]
			if max := s * m.maxOffsetFactors[b]; threshold > max {
				threshold = max
			}
		}

		// Pre-echo control
		limited := threshold
		if state.valid {
			if max := state.thresholds[b] * psyPreEchoRatio; limited > max {
				limited = max
			}
		}
		state.thresholds[b] = threshold

		lo, hi := m.partitionStarts[b], m.partitionStarts[b+1]
		density := limited / float32(hi-lo)
		for k := lo; k < hi; k++ {
			densities[k] = density
		}
	}
	state.valid = true

	for sfb := range ratios {
		var energy, threshold float64
		for _, w := range m.sfBandBins[sfb] {
			energy += float64(float32(power[w.bin] * w.weight))
			threshold += float64(float32(densities[w.bin] * w.weight))
		}
		if ath := float64(m.absoluteThresholds[sfb]); threshold < ath {
			threshold = ath
		}
		// If the threshold is not lower than the energy, the band is masked
		// entirely.
		if threshold >= energy {
			ratios[sfb] = 1
			continue
		}
		ratios[sfb] = float32(threshold / energy)
	}
}
