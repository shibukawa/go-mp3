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

const (
	// fftSize is the size of FFT for the psychoacoustic model.
	fftSize = 1024

	// fftBins is the number of the frequency bins that are used.
	// The bin at the Nyquist frequency is not used.
	fftBins = fftSize / 2
)

var (
	// fftWindow is the Hann window.
	fftWindow [fftSize]float32

	// fftCos and fftSin are the twiddle factors.
	fftCos [fftSize / 2]float32
	fftSin [fftSize / 2]float32

	// fftReverse is the bit-reversed indices.
	fftReverse [fftSize]uint16
)

func init() {
	for i := range fftWindow {
		fftWindow[i] = float32(0.5 - 0.5*math.Cos(2*math.Pi*(float64(i)+0.5)/fftSize))
	}
	for i := range fftCos {
		fftCos[i] = float32(math.Cos(2 * math.Pi * float64(i) / fftSize))
		fftSin[i] = float32(math.Sin(2 * math.Pi * float64(i) / fftSize))
	}
	bits := 0
	for 1<<uint(bits) < fftSize {
		bits++
	}
	for i := range fftReverse {
		r := 0
		for b := 0; b < bits; b++ {
			if i&(1<<uint(b)) != 0 {
				r |= 1 << uint(bits-1-b)
			}
		}
		fftReverse[i] = uint16(r)
	}
}

// spectrum is a complex spectrum of windowed samples.
type spectrum struct {
	re [fftSize]float32
	im [fftSize]float32
}

// transform calculates the spectrum of the samples x with the Hann window.
//
// The explicit conversions to float32 prevent the compiler from fusing the
// operations, which would make the result depend on the architecture.
func (s *spectrum) transform(x *[fftSize]float32) {
	re, im := &s.re, &s.im
	for i, r := range fftReverse {
		re[r] = x[i] * fftWindow[i]
		im[r] = 0
	}

	// The first stage doesn't need multiplications.
	for i := 0; i < fftSize; i += 2 {
		a, b := re[i], re[i+1]
		re[i] = a + b
		re[i+1] = a - b
	}

	for size := 4; size <= fftSize; size <<= 1 {
		half := size / 2
		step := fftSize / size
		for i := 0; i < fftSize; i += size {
			ar, ai := re[i:i+half], im[i:i+half]
			br, bi := re[i+half:i+size], im[i+half:i+size]
			for j := 0; j < half; j++ {
				wr, wi := fftCos[j*step], fftSin[j*step]
				// (tr, ti) = (br, bi) * (wr, -wi)
				tr := float32(wr*br[j]) + float32(wi*bi[j])
				ti := float32(wr*bi[j]) - float32(wi*br[j])
				br[j] = ar[j] - tr
				bi[j] = ai[j] - ti
				ar[j] += tr
				ai[j] += ti
			}
		}
	}
}

// power calculates the power spectrum.
func (s *spectrum) power(p *[fftBins]float32) {
	for i := range p {
		p[i] = float32(s.re[i]*s.re[i]) + float32(s.im[i]*s.im[i])
	}
}

// midSidePower calculates the power spectra of the middle and the side
// signals from the spectra of the left and the right signals.
func midSidePower(mid, side *[fftBins]float32, left, right *spectrum) {
	for i := range mid {
		mr := left.re[i] + right.re[i]
		mi := left.im[i] + right.im[i]
		sr := left.re[i] - right.re[i]
		si := left.im[i] - right.im[i]
		mid[i] = (float32(mr*mr) + float32(mi*mi)) * 0.5
		side[i] = (float32(sr*sr) + float32(si*si)) * 0.5
	}
}
