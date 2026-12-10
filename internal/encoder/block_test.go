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
	"github.com/shibukawa/go-mp3/internal/imdct"
	"github.com/shibukawa/go-mp3/internal/vec"
)

// TestBlockTypes tests that MDCT of any sequences of the block types is
// inverted by the decoder's IMDCT.
func TestBlockTypes(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))

	// Generate a sequence of the block types as the encoder does.
	var types []int
	prev := blockTypeNormal
	attack := false
	for i := 0; i < 300; i++ {
		next := rnd.Intn(4) == 0
		prev = nextBlockType(prev, attack, next)
		types = append(types, prev)
		attack = next
	}
	var counts [4]int
	for i, bt := range types {
		counts[bt]++
		if i == 0 {
			continue
		}
		before := types[i-1]
		switch bt {
		case blockTypeNormal, blockTypeStart:
			if before != blockTypeNormal && before != blockTypeStop {
				t.Fatalf("granule %d: the block type %d must not follow %d", i, bt, before)
			}
		case blockTypeShort, blockTypeStop:
			if before != blockTypeStart && before != blockTypeShort {
				t.Fatalf("granule %d: the block type %d must not follow %d", i, bt, before)
			}
		}
	}
	for bt, n := range counts {
		if n < 10 {
			t.Fatalf("the block type %d is used only %d times", bt, n)
		}
	}

	// samples[i] is the samples of a subband of the granule i.
	samples := make([][samplesPerSubband]float32, len(types))
	for i := range samples {
		for j := range samples[i] {
			samples[i][j] = rnd.Float32()*2 - 1
		}
	}

	var z [2 * samplesPerSubband]float32
	var overlap [samplesPerSubband]float32
	for i, bt := range types {
		copy(z[:samplesPerSubband], z[samplesPerSubband:])
		copy(z[samplesPerSubband:], samples[i][:])
		var lines [samplesPerSubband]float32
		vec.MatVec(lines[:], mdctMatrices[bt][:], z[:])

		var out [2 * samplesPerSubband]float32
		imdct.Win(&out, &lines, bt)
		if i > 0 {
			// The first half and the second half of the previous output are
			// the samples of the previous granule.
			for j := range overlap {
				got := out[j] + overlap[j]
				if want := samples[i-1][j]; math.Abs(float64(got-want)) > 1e-5 {
					t.Fatalf("granule %d (block type %d): sample %d: got %v, want %v", i, bt, j, got, want)
				}
			}
		}
		copy(overlap[:], out[samplesPerSubband:])
	}
}

func TestShortLineOrder(t *testing.T) {
	for version := range consts.SfBandIndices {
		for index := range consts.SfBandIndices[version] {
			short := consts.SfBandIndices[version][index][consts.SfBandIndicesShort]
			bands := shortBandBoundaries(short)
			if len(bands) != maxBands+1 || bands[0] != 0 || bands[maxBands] != consts.SamplesPerGr {
				t.Fatalf("version %d: index %d: invalid boundaries: %v", version, index, bands)
			}
			for b := 0; b < maxBands; b++ {
				if got, want := bands[b+1]-bands[b], short[b/3+1]-short[b/3]; got != want {
					t.Errorf("version %d: index %d: band %d: width: got %d, want %d", version, index, b, got, want)
				}
			}

			// The order must be a permutation, and the lines of a band are
			// of one window and ascending frequencies.
			order := shortLineOrder(short)
			var used [consts.SamplesPerGr]bool
			for b := 0; b < maxBands; b++ {
				for i := bands[b]; i < bands[b+1]; i++ {
					j := int(order[i])
					if used[j] {
						t.Fatalf("version %d: index %d: the line %d is used twice", version, index, j)
					}
					used[j] = true
					if got, want := j%3, b%3; got != want {
						t.Errorf("version %d: index %d: line %d: window: got %d, want %d", version, index, i, got, want)
					}
					if got, want := j/3, short[b/3]+i-bands[b]; got != want {
						t.Errorf("version %d: index %d: line %d: frequency: got %d, want %d", version, index, i, got, want)
					}
				}
			}
		}
	}
}

func TestAttackDetector(t *testing.T) {
	const frame = 2 * consts.SamplesPerGr
	rnd := rand.New(rand.NewSource(1))

	// detect returns the indices of the granules that must be short blocks.
	detect := func(pcm []float32) []int {
		var d attackDetector
		var granules []int
		prev := false
		for i := 0; i+frame <= len(pcm); i += frame {
			var early, late [2]bool
			d.detect(pcm[i:i+frame], early[:], late[:])
			for gr := range early {
				if early[gr] || prev {
					granules = append(granules, i/consts.SamplesPerGr+gr)
				}
				prev = late[gr]
			}
		}
		return granules
	}

	// Stationary signals don't have attacks except for their beginnings.
	signals := map[string]func(i int) float32{
		"silence": func(i int) float32 { return 0 },
		"noise":   func(i int) float32 { return rnd.Float32() - 0.5 },
		"low tone": func(i int) float32 {
			return float32(0.8 * math.Sin(2*math.Pi*50*float64(i)/44100))
		},
		"tones": func(i int) float32 {
			return float32(0.4*math.Sin(2*math.Pi*440*float64(i)/44100) + 0.3*math.Sin(2*math.Pi*9000*float64(i)/44100))
		},
		"beat": func(i int) float32 {
			return float32(0.4*math.Sin(2*math.Pi*1000*float64(i)/44100) + 0.4*math.Sin(2*math.Pi*1050*float64(i)/44100))
		},
		"quiet noise": func(i int) float32 { return (rnd.Float32() - 0.5) / 20000 },
	}
	for name, f := range signals {
		pcm := make([]float32, 100*frame)
		for i := range pcm {
			pcm[i] = f(i)
		}
		for _, gr := range detect(pcm) {
			if gr > 2 {
				t.Errorf("%s: the granule %d must not have an attack", name, gr)
			}
		}
	}

	// A burst after silence or a quiet signal is an attack. The granules
	// are the ones whose windows of short blocks have the burst: the windows
	// cover the last two thirds of the samples of the subbands of the
	// previous granule and the first two thirds of the current granule.
	const third = consts.SamplesPerGr / 3
	for _, quiet := range []float32{0, 0.001} {
		for _, pos := range []int{5000, 5351, 5352, 5543, 5544, 5735, 5736, 5927, 5928, 6000, 10000} {
			pcm := make([]float32, 20*frame)
			for i := range pcm {
				pcm[i] = quiet * (rnd.Float32() - 0.5)
				if i >= pos {
					pcm[i] = rnd.Float32() - 0.5
				}
			}
			// The index of the part of the samples of the subbands.
			part := (pos + attackLead) / third
			want := map[int]bool{part / 3: true}
			switch part % 3 {
			case 1:
				want[part/3+1] = true
			case 2:
				want = map[int]bool{part/3 + 1: true}
			}
			got := map[int]bool{}
			for _, gr := range detect(pcm) {
				if gr > 2 {
					got[gr] = true
				}
			}
			if len(got) != len(want) {
				t.Errorf("quiet %v: position %d: granules: got %v, want %v", quiet, pos, got, want)
				continue
			}
			for gr := range want {
				if !got[gr] {
					t.Errorf("quiet %v: position %d: granules: got %v, want %v", quiet, pos, got, want)
				}
			}
		}
	}
}
