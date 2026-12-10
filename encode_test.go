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

package mp3

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/ioutil"
	"math"
	"math/rand"
	"testing"

	"github.com/shibukawa/go-mp3/internal/consts"
	"github.com/shibukawa/go-mp3/internal/encoder"
	"github.com/shibukawa/go-mp3/internal/frameheader"
)

// testSignal generates a PCM stream (16bit little endian, interleaved).
func testSignal(kind string, sampleRate, channelCount, sampleCount int) []byte {
	rnd := rand.New(rand.NewSource(1))
	pcm := make([]byte, 0, sampleCount*channelCount*2)
	for i := 0; i < sampleCount; i++ {
		t := float64(i) / float64(sampleRate)
		for ch := 0; ch < channelCount; ch++ {
			var v float64
			switch kind {
			case "silence":
			case "tones":
				// Each channel has different tones.
				f := 440.0 * float64(ch+1)
				v = 0.4*math.Sin(2*math.Pi*f*t) + 0.2*math.Sin(2*math.Pi*f*3.7*t)
			case "noise":
				v = rnd.Float64()*2 - 1
			case "quiet":
				v = float64(rnd.Intn(3)-1) / 32768
			case "square":
				v = 1
				if (i/50+ch)%2 == 0 {
					v = -1
				}
			case "impulses":
				if i%3000 == 100 {
					v = 1
				}
			case "bursts":
				switch i / 2000 % 3 {
				case 0:
					v = rnd.Float64()*2 - 1
				case 1:
					v = 0.01 * math.Sin(2*math.Pi*300*t)
				}
			case "left":
				if ch == 0 {
					v = 0.5 * (rnd.Float64()*2 - 1)
				}
			default:
				panic("not reached")
			}
			s := int16(math.Max(-32768, math.Min(32767, v*32768)))
			pcm = append(pcm, byte(s), byte(s>>8))
		}
	}
	return pcm
}

func encodeForTesting(t testing.TB, pcm []byte, options *EncoderOptions) []byte {
	t.Helper()

	var buf bytes.Buffer
	e, err := NewEncoder(&buf, options)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := e.Write(pcm); err != nil || n != len(pcm) {
		t.Fatalf("Write() = %d, %v, want %d, nil", n, err, len(pcm))
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func decodeForTesting(t testing.TB, stream []byte) (pcm []byte, sampleRate int) {
	t.Helper()

	d, err := NewDecoder(bytes.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	pcm, err = ioutil.ReadAll(d)
	if err != nil {
		t.Fatal(err)
	}
	return pcm, d.SampleRate()
}

// sample returns the sample at the index i of the channel ch.
func sample(pcm []byte, channelCount, i, ch int) float64 {
	idx := 2 * (i*channelCount + ch)
	return float64(int16(pcm[idx]) | int16(pcm[idx+1])<<8)
}

// snr returns the signal-to-noise ratio of the decoded stream in dB.
// decoded is always stereo.
func snr(original []byte, channelCount int, decoded []byte) float64 {
	var signal, noise float64
	for i := 0; i < len(original)/2/channelCount; i++ {
		for ch := 0; ch < channelCount; ch++ {
			o := sample(original, channelCount, i, ch)
			d := sample(decoded, 2, i+encoder.Delay, ch)
			signal += o * o
			noise += (o - d) * (o - d)
		}
	}
	return 10 * math.Log10(signal/math.Max(noise, 1))
}

// decodedSize returns the expected size of the decoded stream in bytes.
func decodedSize(sampleRate, sampleCount int) int {
	n := samplesPerFrame(sampleRate)
	frames := (sampleCount + encoder.Delay + n - 1) / n
	if frames < 2 {
		frames = 2
	}
	return frames * n * 4
}

// samplesPerFrame returns the number of the samples in one frame.
func samplesPerFrame(sampleRate int) int {
	if sampleRate < 32000 {
		// MPEG-2
		return 576
	}
	return 1152
}

func TestEncodeDecode(t *testing.T) {
	cases := []struct {
		sampleRate   int
		channelCount int
		bitrate      int
		minSNR       float64
	}{
		{44100, 2, 128000, 35},
		{44100, 2, 320000, 55},
		{44100, 2, 64000, 27},
		{44100, 1, 64000, 31},
		{48000, 2, 192000, 39},
		{48000, 1, 32000, 21},
		{32000, 2, 96000, 31},
		{24000, 2, 64000, 31},
		{22050, 2, 32000, 23},
		{22050, 1, 32000, 29},
		{16000, 1, 16000, 22},
		{16000, 2, 160000, 47},
	}
	for _, c := range cases {
		c := c
		t.Run(fmt.Sprintf("%dHz_%dch_%dbps", c.sampleRate, c.channelCount, c.bitrate), func(t *testing.T) {
			pcm := testSignal("tones", c.sampleRate, c.channelCount, c.sampleRate)
			stream := encodeForTesting(t, pcm, &EncoderOptions{
				SampleRate:   c.sampleRate,
				ChannelCount: c.channelCount,
				Bitrate:      c.bitrate,
			})

			// The bitrate must be accurate.
			seconds := float64(decodedSize(c.sampleRate, c.sampleRate)/4) / float64(c.sampleRate)
			if got := float64(len(stream)) * 8 / seconds; math.Abs(got-float64(c.bitrate)) > float64(c.bitrate)*0.01 {
				t.Errorf("bitrate: got %.0f, want %d", got, c.bitrate)
			}

			decoded, sampleRate := decodeForTesting(t, stream)
			if sampleRate != c.sampleRate {
				t.Errorf("sample rate: got %d, want %d", sampleRate, c.sampleRate)
			}
			if got, want := len(decoded), decodedSize(c.sampleRate, c.sampleRate); got != want {
				t.Fatalf("decoded size: got %d, want %d", got, want)
			}
			// The quantization noise is shaped along the masking thresholds,
			// so SNR is not as high as what a plain quantizer gives. The
			// thresholds here are to detect regressions.
			got := snr(pcm, c.channelCount, decoded)
			t.Logf("SNR: %.1f dB", got)
			if got < c.minSNR {
				t.Errorf("SNR: got %.1f dB, want >= %.1f dB", got, c.minSNR)
			}
		})
	}
}

// TestEncodeFrames tests the structure of the encoded streams for all the
// combinations of the options and various signals.
func TestEncodeFrames(t *testing.T) {
	signals := []string{"silence", "tones", "noise", "quiet", "square", "impulses", "bursts", "left"}
	for _, sampleRate := range encoder.SampleRates() {
		for _, bitrate := range encoder.Bitrates(sampleRate) {
			for channelCount := 1; channelCount <= 2; channelCount++ {
				// Use all the signals for some bitrates to save time.
				signals := signals
				if bitrate%64000 != 0 {
					signals = []string{"bursts"}
				}
				for _, signal := range signals {
					name := fmt.Sprintf("%dHz/%dbps/%dch/%s", sampleRate, bitrate, channelCount, signal)
					sampleCount := sampleRate / 4
					pcm := testSignal(signal, sampleRate, channelCount, sampleCount)
					stream := encodeForTesting(t, pcm, &EncoderOptions{
						SampleRate:   sampleRate,
						ChannelCount: channelCount,
						Bitrate:      bitrate,
					})

					// The stream must be a sequence of frames without gaps.
					frames := 0
					for pos := 0; pos < len(stream); frames++ {
						if len(stream)-pos < 4 {
							t.Fatalf("%s: frame %d: too short header", name, frames)
						}
						h := frameheader.FrameHeader(uint32(stream[pos])<<24 | uint32(stream[pos+1])<<16 | uint32(stream[pos+2])<<8 | uint32(stream[pos+3]))
						if !h.IsValid() {
							t.Fatalf("%s: frame %d: invalid header %#08x at %d", name, frames, uint32(h), pos)
						}
						if h.Layer() != consts.Layer3 {
							t.Fatalf("%s: frame %d: layer: got %d, want %d", name, frames, h.Layer(), consts.Layer3)
						}
						if got := h.Bitrate(); got != bitrate {
							t.Fatalf("%s: frame %d: bitrate: got %d, want %d", name, frames, got, bitrate)
						}
						if got, _ := h.SamplingFrequencyValue(); got != sampleRate {
							t.Fatalf("%s: frame %d: sample rate: got %d, want %d", name, frames, got, sampleRate)
						}
						if got := h.NumberOfChannels(); got != channelCount {
							t.Fatalf("%s: frame %d: channels: got %d, want %d", name, frames, got, channelCount)
						}
						size, err := h.FrameSize()
						if err != nil {
							t.Fatalf("%s: frame %d: %v", name, frames, err)
						}
						pos += size
						if pos > len(stream) {
							t.Fatalf("%s: frame %d: the frame is truncated", name, frames)
						}
					}

					decoded, _ := decodeForTesting(t, stream)
					if got, want := len(decoded), decodedSize(sampleRate, sampleCount); got != want {
						t.Errorf("%s: decoded size: got %d, want %d", name, got, want)
					}
					if got, want := frames, len(decoded)/(samplesPerFrame(sampleRate)*4); got != want {
						t.Errorf("%s: frames: got %d, want %d", name, got, want)
					}
					if signal == "silence" {
						for i, b := range decoded {
							if b != 0 {
								t.Errorf("%s: decoded[%d] = %d, want 0", name, i, b)
								break
							}
						}
					}
				}
			}
		}
	}
}

func TestEncodeDefaultOptions(t *testing.T) {
	pcm := testSignal("tones", 44100, 2, 44100)
	stream := encodeForTesting(t, pcm, nil)
	h := frameheader.FrameHeader(uint32(stream[0])<<24 | uint32(stream[1])<<16 | uint32(stream[2])<<8 | uint32(stream[3]))
	if got, want := h.Bitrate(), 128000; got != want {
		t.Errorf("bitrate: got %d, want %d", got, want)
	}
	if got, _ := h.SamplingFrequencyValue(); got != 44100 {
		t.Errorf("sample rate: got %d, want %d", got, 44100)
	}
	if got, want := h.NumberOfChannels(), 2; got != want {
		t.Errorf("channels: got %d, want %d", got, want)
	}
}

func TestEncodeInvalidOptions(t *testing.T) {
	cases := []EncoderOptions{
		{SampleRate: 8000},
		{SampleRate: 44101},
		{ChannelCount: 3},
		{ChannelCount: -1},
		{Bitrate: 128},
		{Bitrate: 129000},
		{SampleRate: 44100, Bitrate: 8000},
		{SampleRate: 22050, Bitrate: 320000},
	}
	for _, c := range cases {
		c := c
		if _, err := NewEncoder(ioutil.Discard, &c); err == nil {
			t.Errorf("NewEncoder(w, %#v) must return an error", c)
		}
	}
}

// TestEncodeChunks tests that how the stream is split for Write doesn't
// affect the result.
func TestEncodeChunks(t *testing.T) {
	pcm := testSignal("bursts", 44100, 2, 20000)
	// The stream doesn't have to be aligned to samples.
	pcm = pcm[:len(pcm)-3]
	want := encodeForTesting(t, pcm, nil)

	for _, size := range []int{1, 7, 4608, 4609, 10007} {
		var buf bytes.Buffer
		e, err := NewEncoder(&buf, nil)
		if err != nil {
			t.Fatal(err)
		}
		for p := pcm; len(p) > 0; {
			n := size
			if n > len(p) {
				n = len(p)
			}
			if got, err := e.Write(p[:n]); err != nil || got != n {
				t.Fatalf("size %d: Write() = %d, %v, want %d, nil", size, got, err, n)
			}
			p = p[n:]
		}
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(buf.Bytes(), want) {
			t.Errorf("size %d: the stream differs from the stream encoded at once", size)
		}
	}
}

func TestEncodeShort(t *testing.T) {
	// Close without any Write calls must not output anything.
	var buf bytes.Buffer
	e, err := NewEncoder(&buf, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Errorf("an empty stream must not be encoded to %d bytes", buf.Len())
	}

	for _, sampleCount := range []int{1, 95, 96, 1152, 1153} {
		pcm := testSignal("noise", 44100, 2, sampleCount)
		decoded, _ := decodeForTesting(t, encodeForTesting(t, pcm, nil))
		if got, want := len(decoded), decodedSize(44100, sampleCount); got != want {
			t.Errorf("%d samples: decoded size: got %d, want %d", sampleCount, got, want)
		}
	}
}

func TestEncodeClose(t *testing.T) {
	var buf bytes.Buffer
	e, err := NewEncoder(&buf, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Write(make([]byte, 4)); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	n := buf.Len()
	if n == 0 {
		t.Error("Close must flush the stream")
	}
	// The second Close is no-op.
	if err := e.Close(); err != nil {
		t.Errorf("the second Close() = %v, want nil", err)
	}
	if _, err := e.Write(make([]byte, 4)); err == nil {
		t.Error("Write after Close must return an error")
	}
	if buf.Len() != n {
		t.Error("nothing must be written after Close")
	}
}

type errorWriter struct {
	n   int
	err error
}

func (w *errorWriter) Write(p []byte) (int, error) {
	if w.n < len(p) {
		return 0, w.err
	}
	w.n -= len(p)
	return len(p), nil
}

func TestEncodeWriteError(t *testing.T) {
	want := errors.New("test error")
	e, err := NewEncoder(&errorWriter{n: 2000, err: want}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pcm := testSignal("noise", 44100, 2, 44100)
	if _, err := e.Write(pcm); err != want {
		t.Errorf("Write() error = %v, want %v", err, want)
	}
	if _, err := e.Write(pcm); err != want {
		t.Errorf("the second Write() error = %v, want %v", err, want)
	}
	if err := e.Close(); err != want {
		t.Errorf("Close() error = %v, want %v", err, want)
	}
}

func BenchmarkEncode(b *testing.B) {
	buf, err := ioutil.ReadFile("example/classic.mp3")
	if err != nil {
		b.Fatal(err)
	}
	d, err := NewDecoder(bytes.NewReader(buf))
	if err != nil {
		b.Fatal(err)
	}
	// Use the first 30 seconds.
	pcm := make([]byte, 30*d.SampleRate()*4)
	if _, err := io.ReadFull(d, pcm); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(pcm)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e, err := NewEncoder(ioutil.Discard, &EncoderOptions{SampleRate: d.SampleRate()})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := e.Write(pcm); err != nil {
			b.Fatal(err)
		}
		if err := e.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
