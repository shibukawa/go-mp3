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
	"github.com/shibukawa/go-mp3/internal/sideinfo"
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
			case "attacks":
				// Sharp attacks after silence. The first attack is at the
				// sample 2012.
				if p := (i + 4989) % 7001; p < 1500 {
					v = 0.8 * math.Exp(-float64(p)/300) * (rnd.Float64()*2 - 1)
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
		{12000, 2, 32000, 29},
		{12000, 1, 64000, 53},
		{11025, 1, 16000, 26},
		{11025, 2, 64000, 34},
		{8000, 1, 8000, 9},
		{8000, 1, 16000, 28},
		{8000, 2, 64000, 40},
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
		{SampleRate: 4000},
		{SampleRate: 44101},
		{SampleRate: 8000, Bitrate: 80000},
		{SampleRate: 12000, Bitrate: 160000},
		{TotalSamples: -1},
		// The writer is not io.WriteSeeker.
		{InfoFrame: true},
		{InfoFrame: true, TotalSamples: -1},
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

// toFloat32 converts 16bit PCM data to floating point numbers.
func toFloat32(pcm []byte) []float32 {
	values := make([]float32, len(pcm)/2)
	for i := range values {
		values[i] = float32(int16(pcm[2*i])|int16(pcm[2*i+1])<<8) / 32768
	}
	return values
}

func TestEncodeWriteFloat32(t *testing.T) {
	for channelCount := 1; channelCount <= 2; channelCount++ {
		options := &EncoderOptions{ChannelCount: channelCount}
		pcm := testSignal("bursts", 44100, channelCount, 20001)
		values := toFloat32(pcm)
		want := encodeForTesting(t, pcm, options)

		// The same samples are encoded to the same stream regardless of the
		// sizes of the chunks.
		for _, size := range []int{1, 7, 2304, 2305, 100000} {
			var buf bytes.Buffer
			e, err := NewEncoder(&buf, options)
			if err != nil {
				t.Fatal(err)
			}
			for v := values; len(v) > 0; {
				n := size
				if n > len(v) {
					n = len(v)
				}
				if got, err := e.WriteFloat32(v[:n]); err != nil || got != n {
					t.Fatalf("size %d: WriteFloat32() = %d, %v, want %d, nil", size, got, err, n)
				}
				v = v[n:]
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(buf.Bytes(), want) {
				t.Errorf("%dch: size %d: the stream differs from the stream encoded by Write", channelCount, size)
			}
		}

		// Write and WriteFloat32 can be used together.
		var buf bytes.Buffer
		e, err := NewEncoder(&buf, options)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(values); {
			n := 1 + i%500
			if n > len(values)-i {
				n = len(values) - i
			}
			if i%2 == 0 {
				_, err = e.WriteFloat32(values[i : i+n])
			} else {
				_, err = e.Write(pcm[2*i : 2*(i+n)])
			}
			if err != nil {
				t.Fatal(err)
			}
			i += n
		}
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(buf.Bytes(), want) {
			t.Errorf("%dch: the stream encoded by Write and WriteFloat32 differs from the stream encoded by Write", channelCount)
		}
	}

	// The values out of the range are clipped.
	values := make([]float32, 10000)
	clipped := make([]float32, len(values))
	for i := range values {
		switch i / 100 % 5 {
		case 0:
			values[i], clipped[i] = 1.5, 1
		case 1:
			values[i], clipped[i] = float32(math.Inf(-1)), -1
		case 2:
			values[i], clipped[i] = float32(math.NaN()), 0
		case 3:
			values[i], clipped[i] = float32(math.Inf(1)), 1
		case 4:
			values[i], clipped[i] = -0.25, -0.25
		}
	}
	var streams [2]bytes.Buffer
	for i, v := range [][]float32{values, clipped} {
		e, err := NewEncoder(&streams[i], nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.WriteFloat32(v); err != nil {
			t.Fatal(err)
		}
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(streams[0].Bytes(), streams[1].Bytes()) {
		t.Error("the values out of the range must be clipped")
	}

	// WriteFloat32 requires that the written bytes are aligned to 16bit
	// values.
	e, err := NewEncoder(ioutil.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Write(make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.WriteFloat32(values); err == nil {
		t.Error("WriteFloat32 at an odd position must return an error")
	}
	if _, err := e.Write(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.WriteFloat32(values); err != nil {
		t.Errorf("WriteFloat32() error = %v, want nil", err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.WriteFloat32(values); err == nil {
		t.Error("WriteFloat32 after Close must return an error")
	}
}

func TestEncodeFlush(t *testing.T) {
	cases := []struct {
		sampleRate   int
		channelCount int
		bitrate      int
	}{
		{44100, 2, 128000},
		{44100, 1, 32000},
		{16000, 2, 24000},
		{8000, 1, 8000},
	}
	for _, c := range cases {
		name := fmt.Sprintf("%dHz/%dch/%dbps", c.sampleRate, c.channelCount, c.bitrate)
		options := &EncoderOptions{
			SampleRate:   c.sampleRate,
			ChannelCount: c.channelCount,
			Bitrate:      c.bitrate,
		}
		const sampleCount = 30000
		pcm := testSignal("tones", c.sampleRate, c.channelCount, sampleCount)
		plain := encodeForTesting(t, pcm, options)
		frameBytes := samplesPerFrame(c.sampleRate) * c.channelCount * 2

		var buf bytes.Buffer
		e, err := NewEncoder(&buf, options)
		if err != nil {
			t.Fatal(err)
		}
		// Flush before writing does nothing.
		if err := e.Flush(); err != nil {
			t.Fatal(err)
		}
		if buf.Len() != 0 {
			t.Errorf("%s: Flush before Write must not output anything", name)
		}
		written := 0
		for i := 0; len(pcm)-written > 0; i++ {
			n := 1000 + 777*i
			if n > len(pcm)-written {
				n = len(pcm) - written
			}
			if _, err := e.Write(pcm[written : written+n]); err != nil {
				t.Fatal(err)
			}
			written += n
			if err := e.Flush(); err != nil {
				t.Fatal(err)
			}
			// All the frames encoded so far are output, and the stream is
			// a sequence of complete frames.
			frames := splitFrames(t, buf.Bytes())
			if got, want := len(frames), written/frameBytes; got != want {
				t.Fatalf("%s: frames after Flush at %d bytes: got %d, want %d", name, written, got, want)
			}
			// The second Flush does nothing.
			size := buf.Len()
			if err := e.Flush(); err != nil {
				t.Fatal(err)
			}
			if buf.Len() != size {
				t.Fatalf("%s: the second Flush must not output anything", name)
			}
		}
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		if err := e.Flush(); err == nil {
			t.Errorf("%s: Flush after Close must return an error", name)
		}

		// Flush doesn't change the structure of the stream.
		stream := buf.Bytes()
		if got, want := len(stream), len(plain); got != want {
			t.Errorf("%s: the size of the stream: got %d, want %d", name, got, want)
		}
		decoded, _ := decodeForTesting(t, stream)
		if got, want := len(decoded), decodedSize(c.sampleRate, sampleCount); got != want {
			t.Fatalf("%s: decoded size: got %d, want %d", name, got, want)
		}
		// The quality is a little worse as the bit reservoir is given up,
		// but must not be much worse.
		want, _ := decodeForTesting(t, plain)
		got := snr(pcm, c.channelCount, decoded)
		base := snr(pcm, c.channelCount, want)
		t.Logf("%s: SNR: %.1f dB (%.1f dB without Flush)", name, got, base)
		if got < base-10 {
			t.Errorf("%s: SNR: got %.1f dB, want >= %.1f dB", name, got, base-10)
		}
	}
}

func TestEncodeInfoFrame(t *testing.T) {
	be32 := func(b []byte) int {
		return int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
	}

	for _, sampleRate := range encoder.SampleRates() {
		bitrates := encoder.Bitrates(sampleRate)
		for _, bitrate := range []int{bitrates[0], bitrates[len(bitrates)/2], bitrates[len(bitrates)-1]} {
			for channelCount := 1; channelCount <= 2; channelCount++ {
				for _, sampleCount := range []int{1, 1000, 12345} {
					name := fmt.Sprintf("%dHz/%dbps/%dch/%d", sampleRate, bitrate, channelCount, sampleCount)
					options := EncoderOptions{
						SampleRate:   sampleRate,
						ChannelCount: channelCount,
						Bitrate:      bitrate,
					}
					pcm := testSignal("tones", sampleRate, channelCount, sampleCount)
					plain := encodeForTesting(t, pcm, &options)
					stream := encodeWithInfoFrame(t, pcm, options)

					// The stream is the Info frame and the same frames as the
					// stream without the Info frame.
					frames := splitFrames(t, stream)
					info := frames[0]
					if !bytes.Equal(stream[len(info):], plain) {
						t.Fatalf("%s: the frames after the Info frame differ from the stream without the Info frame", name)
					}
					audioFrames := len(frames) - 1

					// The header is the same as the audio frames except for the
					// bitrate.
					h := frameheader.New(info)
					if got, _ := h.SamplingFrequencyValue(); got != sampleRate {
						t.Errorf("%s: sample rate: got %d, want %d", name, got, sampleRate)
					}
					if got := h.NumberOfChannels(); got != channelCount {
						t.Errorf("%s: channels: got %d, want %d", name, got, channelCount)
					}
					if got := h.Bitrate(); got < bitrate {
						t.Errorf("%s: bitrate: got %d, want >= %d", name, got, bitrate)
					}

					// The side information is filled with zeros so that the
					// frame is decoded as silence.
					tag := 4 + h.SideInfoSize()
					for i := 4; i < tag; i++ {
						if info[i] != 0 {
							t.Fatalf("%s: the side information must be zeros", name)
						}
					}
					if len(info) < tag+156 {
						t.Fatalf("%s: the Info frame is too small: %d bytes", name, len(info))
					}
					b := info[tag:]
					if got := string(b[:4]); got != "Info" {
						t.Errorf("%s: tag: got %q, want %q", name, got, "Info")
					}
					if got := be32(b[4:]); got != 0xf {
						t.Errorf("%s: flags: got %#x, want 0xf", name, got)
					}
					if got := be32(b[8:]); got != audioFrames {
						t.Errorf("%s: frames: got %d, want %d", name, got, audioFrames)
					}
					if got := be32(b[12:]); got != len(stream) {
						t.Errorf("%s: size: got %d, want %d", name, got, len(stream))
					}
					for i := 0; i < 100; i++ {
						if got, want := int(b[16+i]), i*256/100; got != want {
							t.Errorf("%s: TOC[%d]: got %d, want %d", name, i, got, want)
							break
						}
					}
					ext := b[120:]
					delay := int(ext[21])<<4 | int(ext[22])>>4
					padding := int(ext[22]&0xf)<<8 | int(ext[23])
					if delay != encoder.EncoderDelay {
						t.Errorf("%s: delay: got %d, want %d", name, delay, encoder.EncoderDelay)
					}
					if got, want := padding, audioFrames*samplesPerFrame(sampleRate)-delay-sampleCount; got != want {
						t.Errorf("%s: padding: got %d, want %d", name, got, want)
					}
					// The padding must have the delay of a decoder so that
					// all the samples can be decoded.
					if padding < encoder.DecoderDelay {
						t.Errorf("%s: padding: got %d, want >= %d", name, padding, encoder.DecoderDelay)
					}
					if got := be32(ext[28:]); got != len(stream) {
						t.Errorf("%s: music length: got %d, want %d", name, got, len(stream))
					}
					if got, want := uint16(ext[32])<<8|uint16(ext[33]), encoder.CRC16(0, plain); got != want {
						t.Errorf("%s: music CRC: got %#04x, want %#04x", name, got, want)
					}
					if got, want := uint16(ext[34])<<8|uint16(ext[35]), encoder.CRC16(0, info[:tag+154]); got != want {
						t.Errorf("%s: tag CRC: got %#04x, want %#04x", name, got, want)
					}
					for _, v := range info[tag+156:] {
						if v != 0 {
							t.Errorf("%s: the rest of the Info frame must be zeros", name)
							break
						}
					}

					// With TotalSamples, the same Info frame is written before
					// the first frame except for CRC, which is not available.
					options.InfoFrame = true
					options.TotalSamples = int64(sampleCount)
					var buf bytes.Buffer
					e, err := NewEncoder(&buf, &options)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := e.Write(pcm[:len(pcm)/2]); err != nil {
						t.Fatal(err)
					}
					if err := e.Flush(); err != nil {
						t.Fatal(err)
					}
					if sampleCount > 5000 && buf.Len() < len(info) {
						t.Errorf("%s: the Info frame must be written before Close", name)
					}
					if _, err := e.Write(pcm[len(pcm)/2:]); err != nil {
						t.Fatal(err)
					}
					if err := e.Close(); err != nil {
						t.Fatal(err)
					}
					got := buf.Bytes()
					if len(got) != len(stream) {
						t.Fatalf("%s: TotalSamples: the size of the stream: got %d, want %d", name, len(got), len(stream))
					}
					if !bytes.Equal(got[:tag+120+32], stream[:tag+120+32]) {
						t.Errorf("%s: TotalSamples: the Info frame differs", name)
					}
					if got, want := decodeWithOptions(t, got, nil), decodeWithOptions(t, stream, nil); len(got) != sampleCount*4 || len(got) != len(want) {
						t.Errorf("%s: TotalSamples: decoded size: got %d, want %d", name, len(got), sampleCount*4)
					}
				}
			}
		}
	}
}

func TestEncodeInfoFrameErrors(t *testing.T) {
	pcm := testSignal("tones", 44100, 2, 5000)

	// The number of the written samples must be TotalSamples.
	for _, total := range []int64{4999, 5001} {
		var buf bytes.Buffer
		e, err := NewEncoder(&buf, &EncoderOptions{InfoFrame: true, TotalSamples: total})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Write(pcm); err != nil {
			t.Fatal(err)
		}
		if err := e.Close(); err == nil {
			t.Errorf("TotalSamples %d: Close must return an error", total)
		}
	}

	// TotalSamples is ignored without InfoFrame.
	want := encodeForTesting(t, pcm, nil)
	if got := encodeForTesting(t, pcm, &EncoderOptions{TotalSamples: 1}); !bytes.Equal(got, want) {
		t.Error("TotalSamples without InfoFrame must be ignored")
	}

	// Nothing is written for an empty stream.
	var buf seekBuffer
	e, err := NewEncoder(&buf, &EncoderOptions{InfoFrame: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if len(buf.buf) != 0 {
		t.Errorf("an empty stream must not be encoded to %d bytes", len(buf.buf))
	}

	// The Info frame is at the position where the stream starts.
	buf = seekBuffer{}
	prefix := id3v2(100, false)
	buf.Write(prefix)
	e, err = NewEncoder(&buf, &EncoderOptions{InfoFrame: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Write(pcm); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.buf[:len(prefix)], prefix) {
		t.Error("the data before the stream must be kept")
	}
	if got, want := buf.buf[len(prefix):], encodeWithInfoFrame(t, pcm, EncoderOptions{}); !bytes.Equal(got, want) {
		t.Error("the stream after the other data differs")
	}
	if got, want := len(decodeWithOptions(t, buf.buf, nil)), len(pcm); got != want {
		t.Errorf("decoded size: got %d, want %d", got, want)
	}
}

type fullReader struct {
	r io.Reader
}

func (f fullReader) ReadFull(buf []byte) (int, error) {
	return io.ReadFull(f.r, buf)
}

// blockTypes returns the block types of the granules of each channel in the
// stream.
func blockTypes(t testing.TB, stream []byte) [2][]int {
	t.Helper()

	var types [2][]int
	for _, f := range splitFrames(t, stream) {
		h := frameheader.New(f)
		si, err := sideinfo.Read(fullReader{bytes.NewReader(f[4:])}, h)
		if err != nil {
			t.Fatal(err)
		}
		for gr := 0; gr < h.Granules(); gr++ {
			for ch := 0; ch < h.NumberOfChannels(); ch++ {
				if si.MixedBlockFlag[gr][ch] != 0 {
					t.Fatal("a mixed block is used")
				}
				if si.WinSwitchFlag[gr][ch] == 0 && si.BlockType[gr][ch] != 0 {
					t.Fatalf("block type: got %d without window switching", si.BlockType[gr][ch])
				}
				if si.WinSwitchFlag[gr][ch] != 0 && si.BlockType[gr][ch] == 0 {
					t.Fatal("block type: got 0 with window switching")
				}
				types[ch] = append(types[ch], si.BlockType[gr][ch])
			}
		}
	}
	return types
}

// preEcho returns the energy of the decoded stream just before the attacks of
// the test signal "attacks", where the original signal is silent, in dB.
// decoded is always stereo.
func preEcho(channelCount int, decoded []byte, sampleCount int) float64 {
	var energy float64
	var n int
	for onset := 2012; onset < sampleCount; onset += 7001 {
		for i := onset - 576; i < onset-192; i++ {
			for ch := 0; ch < channelCount; ch++ {
				d := sample(decoded, 2, i+encoder.Delay, ch)
				energy += d * d
				n++
			}
		}
	}
	return 10 * math.Log10(math.Max(energy/float64(n), 1e-3))
}

func TestEncodeShortBlocks(t *testing.T) {
	cases := []struct {
		sampleRate   int
		channelCount int
		bitrate      int
	}{
		{44100, 2, 128000},
		{44100, 1, 64000},
		{48000, 2, 320000},
		{48000, 2, 64000},
		{32000, 1, 48000},
		{24000, 2, 64000},
		{22050, 1, 32000},
		{16000, 2, 32000},
		{12000, 1, 16000},
		{11025, 2, 32000},
		{8000, 1, 16000},
	}
	for _, c := range cases {
		c := c
		t.Run(fmt.Sprintf("%dHz %dch %dbps", c.sampleRate, c.channelCount, c.bitrate), func(t *testing.T) {
			const sampleCount = 60000
			pcm := testSignal("attacks", c.sampleRate, c.channelCount, sampleCount)
			options := &EncoderOptions{
				SampleRate:   c.sampleRate,
				ChannelCount: c.channelCount,
				Bitrate:      c.bitrate,
			}

			stream := encodeForTesting(t, pcm, options)
			decoded, _ := decodeForTesting(t, stream)
			if got, want := len(decoded), decodedSize(c.sampleRate, sampleCount); got != want {
				t.Fatalf("decoded size: got %d, want %d", got, want)
			}

			// The block types must follow the state machine of the window
			// switching.
			types := blockTypes(t, stream)
			var counts [4]int
			for ch := 0; ch < c.channelCount; ch++ {
				prev := 0
				for i, typ := range types[ch] {
					var ok bool
					switch prev {
					case 0, 3:
						ok = typ == 0 || typ == 1
					case 1, 2:
						ok = typ == 2 || typ == 3 && prev == 2
					}
					if !ok {
						t.Fatalf("block type at the granule %d of the channel %d: got %d after %d", i, ch, typ, prev)
					}
					counts[typ]++
					prev = typ
				}
			}
			if counts[2] == 0 {
				t.Fatal("no short blocks are used")
			}
			if counts[0] < counts[1]+counts[2]+counts[3] {
				t.Errorf("block types: got %v, want mostly long blocks", counts)
			}

			// Encode the same signal only with long blocks.
			var buf bytes.Buffer
			e, err := NewEncoder(&buf, options)
			if err != nil {
				t.Fatal(err)
			}
			e.enc.SetShortBlocks(false)
			if _, err := e.Write(pcm); err != nil {
				t.Fatal(err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			if got, want := buf.Len(), len(stream); got != want {
				t.Fatalf("stream size with long blocks: got %d, want %d", got, want)
			}
			for ch, typs := range blockTypes(t, buf.Bytes()) {
				for i, typ := range typs {
					if typ != 0 {
						t.Fatalf("block type at the granule %d of the channel %d with long blocks: got %d", i, ch, typ)
					}
				}
			}
			long, _ := decodeForTesting(t, buf.Bytes())

			// Short blocks keep the quantization noise from spreading before
			// the attacks.
			got, base := preEcho(c.channelCount, decoded, sampleCount), preEcho(c.channelCount, long, sampleCount)
			t.Logf("pre-echo: %.1f dB (%.1f dB with long blocks), SNR: %.1f dB (%.1f dB)", got, base, snr(pcm, c.channelCount, decoded), snr(pcm, c.channelCount, long))
			if got > base-10 {
				t.Errorf("pre-echo: got %.1f dB, want <= %.1f dB", got, base-10)
			}
		})
	}
}

func TestEncodeLongBlocks(t *testing.T) {
	// A stationary signal does not need short blocks.
	for _, kind := range []string{"tones", "noise", "quiet", "silence"} {
		pcm := testSignal(kind, 44100, 2, 44100)
		stream := encodeForTesting(t, pcm, &EncoderOptions{SampleRate: 44100, ChannelCount: 2})
		for ch, typs := range blockTypes(t, stream) {
			// The signal starts suddenly at the beginning.
			for i, typ := range typs[4:] {
				if typ != 0 {
					t.Errorf("%s: block type at the granule %d of the channel %d: got %d, want 0", kind, i+4, ch, typ)
				}
			}
		}
	}
}
