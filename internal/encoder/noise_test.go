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

// granuleForTesting returns a granule whose spectrum falls by tilt dB over
// the whole range, and whose allowed distortions are lower than the energies
// by offset dB.
func granuleForTesting(sfBands []int, tilt, offset float64) *granule {
	rnd := rand.New(rand.NewSource(1))
	g := &granule{}
	for i := range g.xr {
		level := math.Pow(10, -tilt*float64(i)/float64(len(g.xr))/20)
		g.xr[i] = float32(0.1 * level * rnd.NormFloat64())
	}
	g.prepare()
	g.measure(sfBands)
	for b := 0; b < numSfBands; b++ {
		g.xmin[b] = g.energies[b] * float32(math.Pow(10, -offset/10))
	}
	g.planNoise()
	return g
}

// noiseToMaskRatios returns the ratios of the actual quantization noise to
// the allowed distortions in dB.
func noiseToMaskRatios(g *granule, sfBands []int) [numSfBands]float64 {
	var ratios [numSfBands]float64
	for b := range ratios {
		sf := 0
		if b < numScalefacs {
			sf = g.scalefacs[b]
		}
		step := math.Pow(2, float64(g.globalGain-210)/4) * math.Pow(2, -0.5*float64((1+g.scalefacScale)*sf))
		noise := 0.0
		for i := sfBands[b]; i < sfBands[b+1]; i++ {
			d := math.Abs(float64(g.xr[i])) - math.Pow(float64(g.ix[i]), 4.0/3.0)*step
			noise += d * d
		}
		ratios[b] = 10 * math.Log10(noise/float64(g.xmin[b]))
	}
	return ratios
}

func TestNoiseShaping(t *testing.T) {
	for _, sampleRate := range []int{44100, 22050} {
		sfBands := sfBandsForTesting(sampleRate)
		version, _, _ := sampleRateIndex(sampleRate)
		lsf := lowSamplingFrequency(version)
		g := granuleForTesting(sfBands, 60, 20)
		for b, audible := range g.audible[:numSfBands] {
			if !audible {
				t.Fatalf("%d Hz: band %d must be audible", sampleRate, b)
			}
		}

		// With the offset 0, the noise is around the allowed distortions in
		// the bands with scalefactors, and is lower in the other bands.
		// A scalefactor changes the noise by 4.5 dB, or 9 dB if
		// scalefac_scale is 1.
		if n := g.quantize(0, sfBands, lsf); n >= tooManyBits {
			t.Fatalf("%d Hz: too many bits", sampleRate)
		}
		if g.globalGain != g.maskGain {
			t.Errorf("%d Hz: global gain: got %d, want %d", sampleRate, g.globalGain, g.maskGain)
		}
		shaped := 0
		ratios := noiseToMaskRatios(g, sfBands)
		for b, r := range ratios[:numScalefacs] {
			if r > 6 {
				t.Errorf("%d Hz: band %d: the noise-to-mask ratio is %.1f dB", sampleRate, b, r)
			}
			if g.scalefacs[b] > 0 {
				shaped++
				if r < -6 {
					t.Errorf("%d Hz: band %d: the noise-to-mask ratio is %.1f dB with the scalefactor %d", sampleRate, b, r, g.scalefacs[b])
				}
			}
		}
		if shaped < numScalefacs/4 {
			t.Errorf("%d Hz: only %d bands have scalefactors", sampleRate, shaped)
		}
		bits := g.part23Length

		// With a negative offset, the noise gets lower, and more bits are
		// required. Scalefactors are no longer required if the offset is
		// low enough.
		if n := g.quantize(-12, sfBands, lsf); n <= bits {
			t.Errorf("%d Hz: bits for the offset -12: got %d, want > %d", sampleRate, n, bits)
		}
		ratios = noiseToMaskRatios(g, sfBands)
		for b, r := range ratios[:numScalefacs] {
			if r > 6 {
				t.Errorf("%d Hz: offset -12: band %d: the noise-to-mask ratio is %.1f dB", sampleRate, b, r)
			}
		}
		if n := g.quantize(-g.maskGain+100, sfBands, lsf); n < tooManyBits {
			if g.scalefacs != [maxScalefacs]int{} || g.part2Length != 0 {
				t.Errorf("%d Hz: scalefactors must not be used with a low global gain: %v", sampleRate, g.scalefacs)
			}
		}

		// With a positive offset, the noise is over the allowed distortions,
		// and fewer bits are required.
		last := bits
		for _, offset := range []int{4, 12, 30} {
			n := g.quantize(offset, sfBands, lsf)
			if n >= last {
				t.Errorf("%d Hz: bits for the offset %d: got %d, want < %d", sampleRate, offset, n, last)
			}
			last = n
			if g.globalGain <= g.maskGain {
				t.Errorf("%d Hz: global gain for the offset %d: got %d, want > %d", sampleRate, offset, g.globalGain, g.maskGain)
			}
		}
		if n := g.quantize(maxGlobalGain, sfBands, lsf); n != 0 || g.globalGain != maxGlobalGain {
			t.Errorf("%d Hz: the maximum offset: got %d bits with the global gain %d", sampleRate, n, g.globalGain)
		}
	}
}

func TestNoiseShapingMasked(t *testing.T) {
	sfBands := sfBandsForTesting(44100)
	g := granuleForTesting(sfBands, 60, 20)

	// Make some bands masked entirely.
	masked := map[int]bool{5: true, 12: true, 21: true}
	for b := range masked {
		g.xmin[b] = g.energies[b] * 2
	}
	g.planNoise()

	isZero := func(b int) bool {
		for _, v := range g.ix[sfBands[b]:sfBands[b+1]] {
			if v != 0 {
				return false
			}
		}
		return true
	}

	// The masked bands are not encoded while the audible bands need
	// scalefactors.
	g.quantize(0, sfBands, 0)
	for b := 0; b < numSfBands; b++ {
		if got, want := isZero(b), masked[b]; got != want {
			t.Errorf("offset 0: band %d: zero: got %v, want %v", b, got, want)
		}
		if masked[b] && b < numScalefacs && g.scalefacs[b] != 0 {
			t.Errorf("offset 0: band %d: scalefactor: got %d, want 0", b, g.scalefacs[b])
		}
	}

	// The masked bands are encoded if the noise is low enough.
	g.quantize(g.maskedGain-g.maskGain, sfBands, 0)
	if g.scalefacs != [maxScalefacs]int{} {
		t.Errorf("scalefactors must not be used: %v", g.scalefacs)
	}
	for b := range masked {
		if isZero(b) {
			t.Errorf("band %d must be encoded", b)
		}
	}
}

func TestScalefacLens(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	long := sfBandsForTesting(44100)
	short := shortBandBoundaries(consts.SfBandIndices[0][0][consts.SfBandIndicesShort])
	for i := 0; i < 4000; i++ {
		lsf := i % 2
		// Long blocks and short blocks
		sfBands := long
		count := numScalefacs
		low := scalefacLowBands
		partitions := scalefacPartitionsMpeg2
		if i/2%2 == 1 {
			sfBands = short
			count = maxScalefacs
			low = scalefacLowBandsShort
			partitions = scalefacPartitionsShortMpeg2
		}

		g := &granule{maskGain: 180 + rnd.Intn(60)}
		spread := float32(1 + rnd.Intn(70))
		for b := 0; b < count; b++ {
			if rnd.Intn(8) == 0 {
				continue
			}
			g.audible[b] = true
			g.anyAudible = true
			g.maskSteps[b] = float32(g.maskGain-210) - spread*rnd.Float32()
		}
		g.setScalefacs(rnd.Intn(40)-20, sfBands, lsf)

		// The numbers of the bits must be what a decoder expects.
		var lens [maxScalefacs]int
		if lsf == 0 {
			slen := scalefacLensMpeg1[g.scalefacCompress]
			for b := 0; b < count; b++ {
				lens[b] = slen[0]
				if b >= low {
					lens[b] = slen[1]
				}
			}
		} else {
			if g.scalefacCompress < 0 || g.scalefacCompress >= 400 {
				t.Fatalf("scalefac_compress: got %d, want in [0, 400)", g.scalefacCompress)
			}
			slen := [4]int{
				(g.scalefacCompress >> 4) / 5,
				(g.scalefacCompress >> 4) % 5,
				(g.scalefacCompress & 0xf) >> 2,
				g.scalefacCompress & 3,
			}
			b := 0
			for p, n := range partitions {
				for j := 0; j < n; j++ {
					lens[b] = slen[p]
					b++
				}
			}
			if b != count {
				t.Fatalf("the partitions must have %d scalefactors but %d", count, b)
			}
		}
		if g.scalefacLens != lens {
			t.Fatalf("lsf %d: scalefac_compress %d: lens: got %v, want %v", lsf, g.scalefacCompress, g.scalefacLens, lens)
		}

		sum := 0
		for b, sf := range g.scalefacs {
			if b >= count {
				if sf != 0 {
					t.Fatalf("lsf %d: band %d: the scalefactor must be 0", lsf, b)
				}
				continue
			}
			if sf < 0 || sf > g.maxScalefac(b) || sf >= 1<<uint(lens[b]) {
				t.Fatalf("lsf %d: band %d: the scalefactor %d doesn't fit into %d bits", lsf, b, sf, lens[b])
			}
			if sf != 0 && !g.audible[b] {
				t.Fatalf("lsf %d: band %d: the scalefactor must be 0", lsf, b)
			}
			sum += lens[b]
		}
		if g.part2Length != sum {
			t.Fatalf("lsf %d: part2 length: got %d, want %d", lsf, g.part2Length, sum)
		}
		if g.scalefacScale != 0 && g.scalefacScale != 1 {
			t.Fatalf("lsf %d: scalefac_scale: got %d", lsf, g.scalefacScale)
		}
	}
}
