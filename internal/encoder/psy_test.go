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
	"math/rand"
	"testing"

	"github.com/shibukawa/go-mp3/internal/consts"
)

func TestFFT(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	var x [fftSize]float32
	for i := range x {
		x[i] = float32(rnd.Float64()*2 - 1)
	}
	var s spectrum
	s.transform(&x)

	for _, k := range []int{0, 1, 2, 3, 17, 100, 255, 256, 400, 511} {
		var re, im float64
		for i, v := range x {
			w := 0.5 - 0.5*math.Cos(2*math.Pi*(float64(i)+0.5)/fftSize)
			a := 2 * math.Pi * float64(k) * float64(i) / fftSize
			re += float64(v) * w * math.Cos(a)
			im -= float64(v) * w * math.Sin(a)
		}
		if math.Abs(float64(s.re[k])-re) > 1e-3 || math.Abs(float64(s.im[k])-im) > 1e-3 {
			t.Errorf("bin %d: got (%f, %f), want (%f, %f)", k, s.re[k], s.im[k], re, im)
		}
	}
}

func TestFastLog2(t *testing.T) {
	for _, x := range []float64{1e-30, 1e-10, 0.001, 0.5, 0.999, 1, 1.001, 1.5, 2, 3, 1000, 123456, 1e10, 1e30} {
		got := float64(fastLog2(float32(x)))
		want := math.Log2(float64(float32(x)))
		if math.Abs(got-want) > 0.006 {
			t.Errorf("fastLog2(%g): got %f, want %f", x, got, want)
		}
	}
}

func sfBandsForTesting(sampleRate int) []int {
	version, index, ok := sampleRateIndex(sampleRate)
	if !ok {
		panic("not reached")
	}
	return consts.SfBandIndices[version][index][consts.SfBandIndicesLong]
}

func TestPsyModelTables(t *testing.T) {
	for _, sampleRate := range SampleRates() {
		sfBands := sfBandsForTesting(sampleRate)
		m := newPsyModel(sampleRate, sfBands)

		if m.numPartitions < 20 || m.numPartitions > maxPartitions {
			t.Errorf("%d Hz: the number of the partitions is %d", sampleRate, m.numPartitions)
		}
		if m.partitionStarts[0] != 0 || m.partitionStarts[m.numPartitions] != fftBins {
			t.Errorf("%d Hz: the partitions must cover all the bins", sampleRate)
		}
		for b := 0; b < m.numPartitions; b++ {
			if m.partitionStarts[b] >= m.partitionStarts[b+1] {
				t.Errorf("%d Hz: the partition %d is empty", sampleRate, b)
			}
			if lo, hi := m.flatnessStarts[b], m.flatnessEnds[b]; lo < 1 || hi > fftBins || hi-lo < psyFlatnessMinBins {
				t.Errorf("%d Hz: the range of the flatness of the partition %d is [%d, %d)", sampleRate, b, lo, hi)
			}
			sum := 0.0
			for _, v := range m.spreading[b*maxPartitions : (b+1)*maxPartitions] {
				sum += float64(v)
			}
			if math.Abs(sum-1) > 1e-4 {
				t.Errorf("%d Hz: the sum of the spreading function of the partition %d is %f", sampleRate, b, sum)
			}
			if f := m.maxOffsetFactors[b]; f <= 0 || f > 1 {
				t.Errorf("%d Hz: the maximum offset factor of the partition %d is %f", sampleRate, b, f)
			}
		}

		for sfb := 0; sfb < numSfBands; sfb++ {
			got := 0.0
			for _, w := range m.sfBandBins[sfb] {
				got += float64(w.weight)
			}
			const ratio = float64(fftSize) / (2 * consts.SamplesPerGr)
			lo := ratio*float64(sfBands[sfb]) + 0.5
			hi := math.Min(ratio*float64(sfBands[sfb+1])+0.5, fftBins)
			if want := hi - lo; math.Abs(got-want) > 1e-4 {
				t.Errorf("%d Hz: the sum of the weights of the band %d: got %f, want %f", sampleRate, sfb, got, want)
			}
			if !(m.absoluteThresholds[sfb] > 0) {
				t.Errorf("%d Hz: the absolute threshold of the band %d is %f", sampleRate, sfb, m.absoluteThresholds[sfb])
			}
			if d := m.msLevelDifferences[sfb]; d <= 0 || d > 1 {
				t.Errorf("%d Hz: the masking level difference of the band %d is %f", sampleRate, sfb, d)
			}
		}
	}
}

const psyTestSampleRate = 44100

// thresholdRatiosForTesting returns the ratios of the masking thresholds for
// the signal.
func thresholdRatiosForTesting(m *psyModel, state *psyState, signal func(i int) float64) [numSfBands]float32 {
	var x [fftSize]float32
	for i := range x {
		x[i] = float32(signal(i))
	}
	var s spectrum
	s.transform(&x)
	var power [fftBins]float32
	s.power(&power)
	var ratios [numSfBands]float32
	m.thresholdRatios(&ratios, &power, state)
	return ratios
}

func toneForTesting(freq, amplitude float64) func(i int) float64 {
	return func(i int) float64 {
		return amplitude * math.Sin(2*math.Pi*freq*float64(i)/psyTestSampleRate)
	}
}

func noiseForTesting(amplitude float64) func(i int) float64 {
	rnd := rand.New(rand.NewSource(1))
	return func(i int) float64 {
		return amplitude * (rnd.Float64()*2 - 1)
	}
}

// sfBandForTesting returns the scalefactor band that includes the frequency.
func sfBandForTesting(sfBands []int, freq float64) int {
	line := int(freq / (psyTestSampleRate / 2.0) * consts.SamplesPerGr)
	for sfb := 0; sfb < numSfBands; sfb++ {
		if line < sfBands[sfb+1] {
			return sfb
		}
	}
	panic("not reached")
}

func decibel(ratio float32) float64 {
	return 10 * math.Log10(float64(ratio))
}

func TestThresholdRatiosQuiet(t *testing.T) {
	sfBands := sfBandsForTesting(psyTestSampleRate)
	m := newPsyModel(psyTestSampleRate, sfBands)

	// A signal under the absolute threshold of hearing is not audible.
	ratios := thresholdRatiosForTesting(m, &psyState{}, noiseForTesting(1e-6))
	for sfb, r := range ratios {
		if r != 1 {
			t.Errorf("band %d: got %f, want 1", sfb, r)
		}
	}
	ratios = thresholdRatiosForTesting(m, &psyState{}, func(int) float64 { return 0 })
	for sfb, r := range ratios {
		if r != 1 {
			t.Errorf("silence: band %d: got %f, want 1", sfb, r)
		}
	}
}

func TestThresholdRatiosMasking(t *testing.T) {
	sfBands := sfBandsForTesting(psyTestSampleRate)
	m := newPsyModel(psyTestSampleRate, sfBands)

	const (
		maskerFreq = 1000
		probeFreq  = 1350
	)
	masker := toneForTesting(maskerFreq, 0.5)
	probe := toneForTesting(probeFreq, 0.5*0.003) // -50 dB
	maskerBand := sfBandForTesting(sfBands, maskerFreq)
	probeBand := sfBandForTesting(sfBands, probeFreq)
	if maskerBand == probeBand {
		t.Fatal("the masker and the probe must be in different bands")
	}

	// A tone requires a high SNR.
	ratios := thresholdRatiosForTesting(m, &psyState{}, masker)
	if got := decibel(ratios[maskerBand]); got > -18 || got < -40 {
		t.Errorf("masker: got %.1f dB, want in [-40, -18]", got)
	}

	// A weak tone is audible by itself, but is masked by a near loud tone.
	ratios = thresholdRatiosForTesting(m, &psyState{}, probe)
	if got := decibel(ratios[probeBand]); got > -10 {
		t.Errorf("probe: got %.1f dB, want <= -10", got)
	}
	ratios = thresholdRatiosForTesting(m, &psyState{}, func(i int) float64 {
		return masker(i) + probe(i)
	})
	if got := ratios[probeBand]; got != 1 {
		t.Errorf("probe with masker: got %.1f dB, want 0", decibel(got))
	}

	// A far band is not affected by the masker.
	farBand := sfBandForTesting(sfBands, 8000)
	far := toneForTesting(8000, 0.5*0.003)
	alone := thresholdRatiosForTesting(m, &psyState{}, far)
	masked := thresholdRatiosForTesting(m, &psyState{}, func(i int) float64 {
		return masker(i) + far(i)
	})
	if a, b := decibel(alone[farBand]), decibel(masked[farBand]); a > -10 || math.Abs(a-b) > 1 {
		t.Errorf("far band: got %.1f dB alone and %.1f dB with the masker", a, b)
	}
}

func TestThresholdRatiosTonality(t *testing.T) {
	sfBands := sfBandsForTesting(psyTestSampleRate)
	m := newPsyModel(psyTestSampleRate, sfBands)

	// In the high frequencies, a tone requires a higher SNR than a noise.
	const freq = 9000
	sfb := sfBandForTesting(sfBands, freq)
	tone := decibel(thresholdRatiosForTesting(m, &psyState{}, toneForTesting(freq, 0.5))[sfb])
	noise := decibel(thresholdRatiosForTesting(m, &psyState{}, noiseForTesting(0.5))[sfb])
	if tone > -18 {
		t.Errorf("tone: got %.1f dB, want <= -18", tone)
	}
	if noise < -13 || noise > -4 {
		t.Errorf("noise: got %.1f dB, want in [-13, -4]", noise)
	}
}

func TestThresholdRatiosPreEcho(t *testing.T) {
	sfBands := sfBandsForTesting(psyTestSampleRate)
	m := newPsyModel(psyTestSampleRate, sfBands)

	// The threshold is lowered just after a quiet granule.
	steady := thresholdRatiosForTesting(m, &psyState{}, noiseForTesting(0.5))
	var state psyState
	thresholdRatiosForTesting(m, &state, noiseForTesting(0.005))
	attack := thresholdRatiosForTesting(m, &state, noiseForTesting(0.5))
	following := thresholdRatiosForTesting(m, &state, noiseForTesting(0.5))
	for sfb := 0; sfb < numScalefacs; sfb++ {
		if a, s := decibel(attack[sfb]), decibel(steady[sfb]); a > s-10 {
			t.Errorf("band %d: attack: got %.1f dB, want <= %.1f dB", sfb, a, s-10)
		}
		if f, s := decibel(following[sfb]), decibel(steady[sfb]); math.Abs(f-s) > 0.01 {
			t.Errorf("band %d: after the attack: got %.1f dB, want %.1f dB", sfb, f, s)
		}
	}
}
