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
	"fmt"
	"io"
	"io/ioutil"
	"math"
	"math/rand"
	"testing"

	"github.com/shibukawa/go-mp3/internal/encoder"
	"github.com/shibukawa/go-mp3/internal/frameheader"
)

// decodeWithOptions decodes the stream with the options.
func decodeWithOptions(t testing.TB, stream []byte, options *DecoderOptions) []byte {
	t.Helper()

	d, err := NewDecoderWithOptions(bytes.NewReader(stream), options)
	if err != nil {
		t.Fatal(err)
	}
	pcm, err := ioutil.ReadAll(d)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := d.Length(), int64(len(pcm)); got != want {
		t.Errorf("Length() = %d, want %d", got, want)
	}
	return pcm
}

// splitFrames splits the stream into frames.
func splitFrames(t testing.TB, stream []byte) [][]byte {
	t.Helper()

	var frames [][]byte
	for len(stream) > 0 {
		if len(stream) < 4 {
			t.Fatal("too short header")
		}
		h := frameheader.New(stream)
		if !h.IsValid() {
			t.Fatalf("invalid header %#08x", uint32(h))
		}
		size, err := h.FrameSize()
		if err != nil {
			t.Fatal(err)
		}
		if size > len(stream) {
			t.Fatal("the frame is truncated")
		}
		frames = append(frames, stream[:size])
		stream = stream[size:]
	}
	return frames
}

// joinFrames is the reverse of splitFrames.
func joinFrames(frames [][]byte) []byte {
	var stream []byte
	for _, f := range frames {
		stream = append(stream, f...)
	}
	return stream
}

func TestDecodeChannelCount(t *testing.T) {
	for channelCount := 1; channelCount <= 2; channelCount++ {
		const sampleCount = 10000
		pcm := testSignal("tones", 44100, channelCount, sampleCount)
		stream := encodeForTesting(t, pcm, &EncoderOptions{ChannelCount: channelCount})

		d, err := NewDecoder(bytes.NewReader(stream))
		if err != nil {
			t.Fatal(err)
		}
		if got := d.ChannelCount(); got != channelCount {
			t.Errorf("%dch: ChannelCount() = %d, want %d", channelCount, got, channelCount)
		}

		// The decoded stream is 2 channels by default.
		stereo := decodeWithOptions(t, stream, nil)
		if got, want := len(stereo), decodedSize(44100, sampleCount); got != want {
			t.Fatalf("%dch: decoded size: got %d, want %d", channelCount, got, want)
		}

		d, err = NewDecoderWithOptions(bytes.NewReader(stream), &DecoderOptions{Mono: true})
		if err != nil {
			t.Fatal(err)
		}
		if got := d.ChannelCount(); got != channelCount {
			t.Errorf("%dch: mono: ChannelCount() = %d, want %d", channelCount, got, channelCount)
		}
		mono := decodeWithOptions(t, stream, &DecoderOptions{Mono: true})
		if got, want := len(mono), len(stereo)/2; got != want {
			t.Fatalf("%dch: mono: decoded size: got %d, want %d", channelCount, got, want)
		}
		// With KeepChannelCount, the decoded stream has the same channels
		// as the source.
		kept := decodeWithOptions(t, stream, &DecoderOptions{KeepChannelCount: true})
		if channelCount == 1 {
			if !bytes.Equal(kept, mono) {
				t.Errorf("1ch: the stream decoded with KeepChannelCount must be single channel")
			}
		} else {
			if !bytes.Equal(kept, stereo) {
				t.Errorf("2ch: the stream decoded with KeepChannelCount must be 2 channels")
			}
		}
		// Mono is prior to KeepChannelCount.
		if got := decodeWithOptions(t, stream, &DecoderOptions{Mono: true, KeepChannelCount: true}); !bytes.Equal(got, mono) {
			t.Errorf("%dch: the stream decoded with Mono and KeepChannelCount must be single channel", channelCount)
		}

		different := false
		for i := 0; i < len(mono)/2; i++ {
			l := sample(stereo, 2, i, 0)
			r := sample(stereo, 2, i, 1)
			m := sample(mono, 1, i, 0)
			if l != r {
				different = true
			}
			if channelCount == 1 {
				if l != r || m != l {
					t.Fatalf("1ch: sample %d: got (%v, %v) and %v", i, l, r, m)
				}
				continue
			}
			if math.Abs(m-(l+r)/2) > 1 {
				t.Fatalf("2ch: sample %d: got %v, want the average of %v and %v", i, m, l, r)
			}
		}
		if different != (channelCount == 2) {
			t.Errorf("%dch: whether the channels are different: got %v", channelCount, different)
		}
	}
}

// seekBuffer is an in-memory io.WriteSeeker.
type seekBuffer struct {
	buf []byte
	pos int
}

func (b *seekBuffer) Write(p []byte) (int, error) {
	if n := b.pos + len(p); n > len(b.buf) {
		b.buf = append(b.buf, make([]byte, n-len(b.buf))...)
	}
	copy(b.buf[b.pos:], p)
	b.pos += len(p)
	return len(p), nil
}

func (b *seekBuffer) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		b.pos = int(offset)
	case io.SeekCurrent:
		b.pos += int(offset)
	case io.SeekEnd:
		b.pos = len(b.buf) + int(offset)
	}
	return int64(b.pos), nil
}

// encodeWithInfoFrame encodes the PCM data with an Info frame.
func encodeWithInfoFrame(t testing.TB, pcm []byte, options EncoderOptions) []byte {
	t.Helper()

	options.InfoFrame = true
	var buf seekBuffer
	e, err := NewEncoder(&buf, &options)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Write(pcm); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if buf.pos != len(buf.buf) {
		t.Errorf("the position of the writer after Close: got %d, want %d", buf.pos, len(buf.buf))
	}
	return buf.buf
}

// gaplessSNR returns the signal-to-noise ratio of the decoded stream, which
// is not delayed.
func gaplessSNR(original []byte, channelCount int, decoded []byte) float64 {
	var signal, noise float64
	for i := 0; i < len(original)/2/channelCount; i++ {
		for ch := 0; ch < channelCount; ch++ {
			o := sample(original, channelCount, i, ch)
			d := sample(decoded, 2, i, ch)
			signal += o * o
			noise += (o - d) * (o - d)
		}
	}
	return 10 * math.Log10(signal/math.Max(noise, 1))
}

func TestDecodeGapless(t *testing.T) {
	cases := []struct {
		sampleRate   int
		channelCount int
		bitrate      int
	}{
		{44100, 2, 128000},
		{48000, 1, 32000},
		{22050, 1, 32000},
		{16000, 2, 64000},
		{8000, 1, 16000},
	}
	for _, c := range cases {
		for _, sampleCount := range []int{1, 575, 576, 1152, 1153, 5000, 20000} {
			name := fmt.Sprintf("%dHz/%dch/%d", c.sampleRate, c.channelCount, sampleCount)
			pcm := testSignal("tones", c.sampleRate, c.channelCount, sampleCount)
			options := EncoderOptions{
				SampleRate:   c.sampleRate,
				ChannelCount: c.channelCount,
				Bitrate:      c.bitrate,
			}
			stream := encodeWithInfoFrame(t, pcm, options)

			// The decoded stream has exactly the same samples as the
			// original one.
			decoded := decodeWithOptions(t, stream, nil)
			if got, want := len(decoded), sampleCount*4; got != want {
				t.Fatalf("%s: decoded size: got %d, want %d", name, got, want)
			}
			if sampleCount >= 5000 {
				if got := gaplessSNR(pcm, c.channelCount, decoded); got < 15 {
					t.Errorf("%s: SNR: got %.1f dB, want >= 15 dB", name, got)
				}
			}

			// The Info frame is not decoded as audio, and the audio frames
			// are the same as the ones without the Info frame.
			plain := encodeForTesting(t, pcm, &options)
			if n := len(stream) - len(plain); n <= 0 || !bytes.Equal(stream[n:], plain) {
				t.Fatalf("%s: the stream must be an Info frame and the stream without it", name)
			}
			want := decodeWithOptions(t, plain, nil)
			kept := decodeWithOptions(t, stream, &DecoderOptions{KeepPadding: true})
			if !bytes.Equal(kept, want) {
				t.Errorf("%s: the stream decoded with KeepPadding differs from the stream without the Info frame", name)
			}
			if start := encoder.Delay * 4; !bytes.Equal(decoded, want[start:start+len(decoded)]) {
				t.Errorf("%s: the decoded stream is not a part of the stream with the padding", name)
			}

			// A source that is not io.Seeker works in the same way.
			d, err := NewDecoder(struct{ io.Reader }{bytes.NewReader(stream)})
			if err != nil {
				t.Fatal(err)
			}
			if got := d.Length(); got != -1 {
				t.Errorf("%s: Length() without io.Seeker = %d, want -1", name, got)
			}
			got, err := ioutil.ReadAll(d)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, decoded) {
				t.Errorf("%s: the stream decoded without io.Seeker differs (%d bytes and %d bytes)", name, len(got), len(decoded))
			}
		}
	}
}

// TestDecodeGaplessTruncated tests that the end of a truncated stream is not
// removed as the padding.
func TestDecodeGaplessTruncated(t *testing.T) {
	const sampleCount = 20000
	pcm := testSignal("tones", 44100, 2, sampleCount)
	stream := encodeWithInfoFrame(t, pcm, EncoderOptions{})
	frames := splitFrames(t, stream)
	frames = frames[:len(frames)-5]
	audioFrames := len(frames) - 1

	decoded := decodeWithOptions(t, joinFrames(frames), nil)
	if got, want := len(decoded), (audioFrames*1152-encoder.Delay)*4; got != want {
		t.Errorf("decoded size: got %d, want %d", got, want)
	}
}

func TestDecodeReadFloat32(t *testing.T) {
	const sampleCount = 10000
	pcm := testSignal("noise", 44100, 2, sampleCount)
	stream := encodeForTesting(t, pcm, nil)
	want := decodeWithOptions(t, stream, nil)

	for _, mono := range []bool{false, true} {
		want := want
		if mono {
			want = decodeWithOptions(t, stream, &DecoderOptions{Mono: true})
		}
		for _, size := range []int{1, 3, 1000, 4096, 100000} {
			d, err := NewDecoderWithOptions(bytes.NewReader(stream), &DecoderOptions{Mono: mono})
			if err != nil {
				t.Fatal(err)
			}
			var got []byte
			buf := make([]float32, size)
			for {
				n, err := d.ReadFloat32(buf)
				for _, v := range buf[:n] {
					// The values can exceed [-1, 1] but not so much.
					if !(v >= -4 && v <= 4) {
						t.Fatalf("mono %v: size %d: value %v is out of the range", mono, size, v)
					}
					s := toInt16(v)
					got = append(got, byte(s), byte(s>>8))
				}
				if pos, _ := d.Seek(0, io.SeekCurrent); pos != int64(len(got)) {
					t.Fatalf("mono %v: size %d: position: got %d, want %d", mono, size, pos, len(got))
				}
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if n == 0 {
					t.Fatalf("mono %v: size %d: ReadFloat32() = 0, nil", mono, size)
				}
			}
			if !bytes.Equal(got, want) {
				t.Errorf("mono %v: size %d: the stream read by ReadFloat32 differs from the one by Read", mono, size)
			}
		}
	}

	// Read and ReadFloat32 can be used together.
	d, err := NewDecoder(bytes.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	var got []byte
	b := make([]byte, 3)
	if _, err := io.ReadFull(d, b); err != nil {
		t.Fatal(err)
	}
	got = append(got, b...)
	f := make([]float32, 5)
	if _, err := d.ReadFloat32(f); err == nil {
		t.Error("ReadFloat32 at an odd position must return an error")
	}
	if _, err := io.ReadFull(d, b[:1]); err != nil {
		t.Fatal(err)
	}
	got = append(got, b[0])
	for len(got) < 20000 {
		n, err := d.ReadFloat32(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range f[:n] {
			s := toInt16(v)
			got = append(got, byte(s), byte(s>>8))
		}
		n, err = d.Read(b[:2])
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, b[:n]...)
	}
	if !bytes.Equal(got, want[:len(got)]) {
		t.Error("the stream read by Read and ReadFloat32 differs from the one by Read")
	}
}

// id3v2 returns an ID3v2 tag whose content is the given size.
func id3v2(size int, footer bool) []byte {
	tag := []byte{'I', 'D', '3', 4, 0, 0, byte(size >> 21 & 0x7f), byte(size >> 14 & 0x7f), byte(size >> 7 & 0x7f), byte(size & 0x7f)}
	// The content looks like frames in order to test that it is skipped
	// with its size.
	content := make([]byte, size)
	for i := 0; i+4 <= size; i += 4 {
		copy(content[i:], []byte{0xff, 0xfb, 0x90, 0x44})
	}
	tag = append(tag, content...)
	if footer {
		tag[5] |= 0x10
		tag = append(tag, '3', 'D', 'I', 4, 0, 0x10, tag[6], tag[7], tag[8], tag[9])
	}
	return tag
}

// apeTag returns an APEv2 tag whose items are the given size.
func apeTag(size int, header bool) []byte {
	block := func(flags uint32) []byte {
		b := make([]byte, 32)
		copy(b, "APETAGEX")
		b[8] = 0xd0 // Version 2000
		b[9] = 0x07
		n := size + 32
		b[12], b[13], b[14], b[15] = byte(n), byte(n>>8), byte(n>>16), byte(n>>24)
		b[16] = 1 // The number of the items
		b[20], b[21], b[22], b[23] = byte(flags), byte(flags>>8), byte(flags>>16), byte(flags>>24)
		return b
	}
	var tag []byte
	if header {
		tag = append(tag, block(1<<31|1<<29)...)
	}
	items := make([]byte, size)
	for i := range items {
		items[i] = byte('a' + i%26)
	}
	tag = append(tag, items...)
	flags := uint32(0)
	if header {
		flags = 1 << 31
	}
	return append(tag, block(flags)...)
}

// TestDecodeTags tests that tags at any positions are skipped.
func TestDecodeTags(t *testing.T) {
	const sampleCount = 20000
	pcm := testSignal("tones", 44100, 2, sampleCount)
	stream := encodeForTesting(t, pcm, nil)
	want := decodeWithOptions(t, stream, nil)
	frames := splitFrames(t, stream)
	half := joinFrames(frames[:len(frames)/2])
	rest := joinFrames(frames[len(frames)/2:])

	id3v1 := make([]byte, 128)
	copy(id3v1, "TAG")
	id3v1[127] = 0xff
	enhanced := make([]byte, 227)
	copy(enhanced, "TAG+")

	concat := func(parts ...[]byte) []byte {
		return bytes.Join(parts, nil)
	}
	cases := []struct {
		name   string
		stream []byte
	}{
		{"ID3v2", concat(id3v2(1000, false), stream)},
		{"empty ID3v2", concat(id3v2(0, false), stream)},
		{"large ID3v2", concat(id3v2(100000, false), stream)},
		{"multiple ID3v2", concat(id3v2(300, false), id3v2(5000, false), id3v2(1, false), stream)},
		{"ID3v2 with a footer", concat(id3v2(1000, true), stream)},
		{"ID3v2 in the middle", concat(half, id3v2(1000, false), rest)},
		{"ID3v2 with a footer in the middle", concat(id3v2(10, false), half, id3v2(3000, true), id3v2(20, false), rest)},
		{"ID3v2 at the end", concat(stream, id3v2(1000, true))},
		{"ID3v1", concat(stream, id3v1)},
		{"enhanced ID3v1", concat(stream, enhanced, id3v1)},
		{"APE", concat(stream, apeTag(500, true))},
		{"APE without a header", concat(stream, apeTag(500, false))},
		{"APE at the head", concat(apeTag(500, true), stream)},
		{"APE and ID3v1", concat(stream, apeTag(5000, true), id3v1)},
		{"all", concat(id3v2(500, false), apeTag(100, true), half, id3v2(500, true), rest, apeTag(700, true), id3v1)},
	}
	for _, c := range cases {
		got := decodeWithOptions(t, c.stream, nil)
		if !bytes.Equal(got, want) {
			t.Errorf("%s: the decoded stream differs (%d bytes and %d bytes)", c.name, len(got), len(want))
		}

		// A source that is not io.Seeker works in the same way.
		d, err := NewDecoder(struct{ io.Reader }{bytes.NewReader(c.stream)})
		if err != nil {
			t.Fatal(err)
		}
		got, err = ioutil.ReadAll(d)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: the stream decoded without io.Seeker differs (%d bytes and %d bytes)", c.name, len(got), len(want))
		}
	}

	// A stream with an Info frame after a tag is also recognized.
	tagged := concat(id3v2(1000, false), encodeWithInfoFrame(t, pcm, EncoderOptions{}), id3v1)
	if got, want := len(decodeWithOptions(t, tagged, nil)), sampleCount*4; got != want {
		t.Errorf("Info frame after a tag: decoded size: got %d, want %d", got, want)
	}
}

// TestDecodeBrokenStream tests that broken data is skipped and decoding
// continues from the next frame.
func TestDecodeBrokenStream(t *testing.T) {
	const sampleCount = 100000
	const frameBytes = 1152 * 4
	// The number of the frames after broken data that might be affected.
	const affected = 12

	for _, bitrate := range []int{128000, 32000} {
		// Make the signal quiet to detect noises caused by broken data.
		const peak = 2000
		pcm := testSignal("tones", 44100, 2, sampleCount)
		for i := 0; i < len(pcm); i += 2 {
			v := (int16(pcm[i]) | int16(pcm[i+1])<<8) / 10
			pcm[i] = byte(v)
			pcm[i+1] = byte(v >> 8)
		}
		stream := encodeForTesting(t, pcm, &EncoderOptions{Bitrate: bitrate})
		want := decodeWithOptions(t, stream, nil)
		frames := splitFrames(t, stream)
		n := len(frames)

		rnd := rand.New(rand.NewSource(1))
		garbage := make([]byte, 3000)
		for i := range garbage {
			garbage[i] = byte(rnd.Intn(256))
			// Sync words appear frequently.
			if i%7 == 0 {
				garbage[i] = 0xff
			}
		}
		clone := func() [][]byte {
			fs := make([][]byte, len(frames))
			for i, f := range frames {
				fs[i] = append([]byte(nil), f...)
			}
			return fs
		}

		// check tests the decoded stream of the broken stream that lost
		// the given number of frames at the index.
		// If quiet is true, the frames around the broken data must not be
		// noisy.
		check := func(name string, stream []byte, index int, lost int, quiet bool) {
			t.Helper()
			name = fmt.Sprintf("%dbps: %s", bitrate, name)
			got := decodeWithOptions(t, stream, nil)
			if got, want := len(got), (n-lost)*frameBytes; got != want {
				t.Errorf("%s: decoded size: got %d, want %d", name, got, want)
				return
			}
			// The frames before the broken data are not affected, except
			// for the last one, whose samples overlap the next frame.
			before := (index - 1) * frameBytes
			if before < 0 {
				before = 0
			}
			if !bytes.Equal(got[:before], want[:before]) {
				t.Errorf("%s: the frames before the broken data differ", name)
			}
			// The frames long after the broken data are not affected.
			i := (index + affected) * frameBytes
			if !bytes.Equal(got[i:], want[i+lost*frameBytes:]) {
				t.Errorf("%s: the frames after the broken data differ", name)
			}
			if !quiet {
				return
			}
			for j := before / 2; j < i/2; j++ {
				if v := math.Abs(float64(int16(got[2*j]) | int16(got[2*j+1])<<8)); v > 3*peak {
					t.Errorf("%s: sample %d: too large value %v", name, j, v)
					break
				}
			}
		}

		const index = 20

		// Garbage between frames.
		fs := clone()
		fs = append(fs[:index], append([][]byte{garbage}, fs[index:]...)...)
		check("garbage", joinFrames(fs), index, 0, true)

		// A broken header: the frame is lost.
		fs = clone()
		copy(fs[index], []byte{0, 0, 0, 0})
		check("broken header", joinFrames(fs), index, 1, true)

		// Lost frames. As there is no way to know that frames are lost, the
		// following frames can be decoded with wrong main data.
		fs = clone()
		fs = append(fs[:index], fs[index+3:]...)
		check("lost frames", joinFrames(fs), index, 3, false)

		// A frame that is cut in the middle.
		fs = clone()
		fs[index] = fs[index][:len(fs[index])/2]
		check("cut frame", joinFrames(fs), index, 1, true)

		// A frame that is overwritten by garbage: the frame is decoded as
		// something or silence, and the number of the frames is kept.
		fs = clone()
		copy(fs[index][4:], garbage)
		check("broken content", joinFrames(fs), index, 0, false)

		// Broken side information.
		fs = clone()
		for i := 4; i < 36; i++ {
			fs[index][i] = 0xff
		}
		check("broken side information", joinFrames(fs), index, 0, false)

		// Garbage at the head.
		fs = clone()
		fs = append([][]byte{garbage}, fs...)
		check("garbage at the head", joinFrames(fs), 0, 0, true)

		// Garbage at the end.
		fs = clone()
		fs = append(fs, garbage)
		got := decodeWithOptions(t, joinFrames(fs), nil)
		if !bytes.Equal(got, want) {
			t.Errorf("%dbps: garbage at the end: the decoded stream differs (%d bytes and %d bytes)", bitrate, len(got), len(want))
		}

		// The last frame that is truncated is ignored.
		for _, cut := range []int{1, 100, len(frames[n-1]) - 3} {
			got := decodeWithOptions(t, stream[:len(stream)-cut], nil)
			if !bytes.Equal(got, want[:len(want)-frameBytes]) {
				t.Errorf("%dbps: truncated by %d bytes: the decoded stream differs (%d bytes and %d bytes)", bitrate, cut, len(got), len(want)-frameBytes)
			}
		}
	}
}

// TestDecodeNoFrames tests the streams without frames.
func TestDecodeNoFrames(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	garbage := make([]byte, 20000)
	for i := range garbage {
		garbage[i] = byte(rnd.Intn(256))
		if i%5 == 0 {
			garbage[i] = 0xff
		}
	}
	stream := encodeForTesting(t, testSignal("tones", 44100, 2, 1000), nil)
	cases := []struct {
		name   string
		stream []byte
	}{
		{"empty", nil},
		{"short", []byte{0xff}},
		{"garbage", garbage},
		{"zeros", make([]byte, 10000)},
		{"tag", id3v2(100, false)},
		{"truncated tag", id3v2(100, false)[:50]},
		{"truncated frame", stream[:100]},
	}
	for _, c := range cases {
		if _, err := NewDecoder(bytes.NewReader(c.stream)); err != io.EOF {
			t.Errorf("%s: NewDecoder() error = %v, want io.EOF", c.name, err)
		}
	}
}

// TestDecodeFreeFormat tests the streams whose bitrates are not in the
// table of the bitrates.
func TestDecodeFreeFormat(t *testing.T) {
	cases := []struct {
		sampleRate   int
		channelCount int
		bitrate      int
	}{
		{44100, 2, 128000},
		{44100, 1, 32000},
		{48000, 2, 320000},
		{22050, 2, 64000},
		{8000, 1, 8000},
	}
	for _, c := range cases {
		name := fmt.Sprintf("%dHz/%dch/%dbps", c.sampleRate, c.channelCount, c.bitrate)
		pcm := testSignal("tones", c.sampleRate, c.channelCount, 30000)
		stream := encodeForTesting(t, pcm, &EncoderOptions{
			SampleRate:   c.sampleRate,
			ChannelCount: c.channelCount,
			Bitrate:      c.bitrate,
		})
		want := decodeWithOptions(t, stream, nil)

		// Make the stream a free format one by clearing the bitrate indices.
		// The sizes of the frames are kept.
		frames := splitFrames(t, stream)
		for _, f := range frames {
			f[2] &= 0x0f
		}
		free := joinFrames(frames)
		if _, err := frameheader.New(free).FrameSize(); err == nil {
			t.Fatalf("%s: the stream must be a free format one", name)
		}

		if got := decodeWithOptions(t, free, nil); !bytes.Equal(got, want) {
			t.Errorf("%s: the decoded stream differs (%d bytes and %d bytes)", name, len(got), len(want))
		}
		tagged := append(id3v2(100, false), free...)
		if got := decodeWithOptions(t, tagged, nil); !bytes.Equal(got, want) {
			t.Errorf("%s: with a tag: the decoded stream differs (%d bytes and %d bytes)", name, len(got), len(want))
		}
		d, err := NewDecoder(struct{ io.Reader }{bytes.NewReader(free)})
		if err != nil {
			t.Fatal(err)
		}
		got, err := ioutil.ReadAll(d)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: without io.Seeker: the decoded stream differs (%d bytes and %d bytes)", name, len(got), len(want))
		}
	}
}

func TestDecodeSeek(t *testing.T) {
	cases := []struct {
		sampleRate   int
		channelCount int
		bitrate      int
		infoFrame    bool
		mono         bool
	}{
		{44100, 2, 128000, false, false},
		{44100, 2, 128000, true, false},
		{44100, 2, 32000, true, false},
		{44100, 1, 64000, false, true},
		{22050, 2, 8000, false, false},
		{24000, 1, 8000, true, true},
		{16000, 2, 160000, true, false},
		{8000, 2, 8000, true, true},
	}
	for _, c := range cases {
		name := fmt.Sprintf("%dHz/%dch/%dbps/%v/%v", c.sampleRate, c.channelCount, c.bitrate, c.infoFrame, c.mono)
		pcm := testSignal("bursts", c.sampleRate, c.channelCount, 150000)
		options := EncoderOptions{
			SampleRate:   c.sampleRate,
			ChannelCount: c.channelCount,
			Bitrate:      c.bitrate,
		}
		var stream []byte
		if c.infoFrame {
			stream = encodeWithInfoFrame(t, pcm, options)
		} else {
			stream = encodeForTesting(t, pcm, &options)
		}
		decoderOptions := &DecoderOptions{Mono: c.mono}
		want := decodeWithOptions(t, stream, decoderOptions)
		length := int64(len(want))

		d, err := NewDecoderWithOptions(bytes.NewReader(stream), decoderOptions)
		if err != nil {
			t.Fatal(err)
		}
		rnd := rand.New(rand.NewSource(1))
		buf := make([]byte, 10000)
		pos := int64(0)
		for i := 0; i < 200; i++ {
			var npos int64
			var got int64
			switch i % 5 {
			case 0:
				npos = rnd.Int63n(length)
				got, err = d.Seek(npos, io.SeekStart)
			case 1:
				npos = rnd.Int63n(length)
				got, err = d.Seek(npos-pos, io.SeekCurrent)
			case 2:
				npos = length - 1 - rnd.Int63n(10000)
				got, err = d.Seek(npos-length, io.SeekEnd)
			case 3:
				// The head of the stream
				npos = rnd.Int63n(5000)
				got, err = d.Seek(npos, io.SeekStart)
			case 4:
				// Keep the position.
				npos = pos
				got, err = d.Seek(0, io.SeekCurrent)
			}
			if err != nil {
				t.Fatalf("%s: Seek to %d: %v", name, npos, err)
			}
			if got != npos {
				t.Fatalf("%s: Seek to %d returned %d", name, npos, got)
			}
			size := 1 + rnd.Intn(len(buf))
			n, err := io.ReadFull(d, buf[:size])
			if err != nil && err != io.ErrUnexpectedEOF {
				t.Fatalf("%s: Read at %d: %v", name, npos, err)
			}
			pos = npos + int64(n)
			end := npos + int64(size)
			if end > length {
				end = length
			}
			if !bytes.Equal(buf[:n], want[npos:end]) {
				t.Fatalf("%s: the stream at %d (%d bytes) differs from the stream decoded from the head (%d bytes)", name, npos, n, end-npos)
			}
		}

		// Seeking to the end or after that.
		for _, offset := range []int64{0, 1, 100000} {
			if _, err := d.Seek(offset, io.SeekEnd); err != nil {
				t.Fatalf("%s: Seek to the end + %d: %v", name, offset, err)
			}
			if n, err := d.Read(buf); n != 0 || err != io.EOF {
				t.Errorf("%s: Read at the end + %d = %d, %v, want 0, io.EOF", name, offset, n, err)
			}
		}
		if _, err := d.Seek(-1, io.SeekStart); err == nil {
			t.Errorf("%s: Seek to a negative position must return an error", name)
		}

		// ReadFloat32 after Seek.
		if _, err := d.Seek(2000, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		f := make([]float32, 100)
		n, err := d.ReadFloat32(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, v := range f[:n] {
			s := toInt16(v)
			if want[2000+2*i] != byte(s) || want[2000+2*i+1] != byte(s>>8) {
				t.Fatalf("%s: ReadFloat32 after Seek: value %d differs", name, i)
			}
		}
	}

	// Seek requires io.Seeker.
	stream := encodeForTesting(t, testSignal("tones", 44100, 2, 10000), nil)
	d, err := NewDecoder(struct{ io.Reader }{bytes.NewReader(stream)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Seek(100, io.SeekStart); err == nil {
		t.Error("Seek without io.Seeker must return an error")
	}
	if pos, err := d.Seek(0, io.SeekCurrent); pos != 0 || err != nil {
		t.Errorf("Seek(0, io.SeekCurrent) = %d, %v, want 0, nil", pos, err)
	}
}

// TestDecodeCorrupted tests that corrupted streams are decoded without
// errors nor panics.
func TestDecodeCorrupted(t *testing.T) {
	var streams [][]byte
	for _, o := range []EncoderOptions{
		{SampleRate: 44100, ChannelCount: 2, Bitrate: 128000},
		{SampleRate: 22050, ChannelCount: 1, Bitrate: 16000},
		{SampleRate: 8000, ChannelCount: 2, Bitrate: 24000},
	} {
		o := o
		pcm := testSignal("bursts", o.SampleRate, o.ChannelCount, 8000)
		streams = append(streams, encodeForTesting(t, pcm, &o), encodeWithInfoFrame(t, pcm, o))
	}

	rnd := rand.New(rand.NewSource(1))
	buf := make([]byte, 8192)
	for i := 0; i < 600; i++ {
		s := append([]byte(nil), streams[i%len(streams)]...)
		switch rnd.Intn(5) {
		case 0:
			// Flip bits.
			for j := 0; j < 1+rnd.Intn(20); j++ {
				s[rnd.Intn(len(s))] ^= 1 << uint(rnd.Intn(8))
			}
		case 1:
			// Overwrite bytes.
			for j := 0; j < 1+rnd.Intn(200); j++ {
				s[rnd.Intn(len(s))] = byte(rnd.Intn(256))
			}
		case 2:
			// Truncate the stream.
			s = s[:rnd.Intn(len(s))]
		case 3:
			// Remove a part.
			a := rnd.Intn(len(s))
			b := a + rnd.Intn(1000)
			if b > len(s) {
				b = len(s)
			}
			s = append(s[:a], s[b:]...)
		case 4:
			// Fill a part with sync words.
			a := rnd.Intn(len(s))
			for j := a; j < a+rnd.Intn(300) && j < len(s); j++ {
				s[j] = 0xff
			}
		}

		var r io.Reader = bytes.NewReader(s)
		if i%3 == 0 {
			// A source that is not io.Seeker
			r = struct{ io.Reader }{r}
		}
		d, err := NewDecoderWithOptions(r, &DecoderOptions{Mono: i%2 == 0, KeepPadding: i%5 == 0})
		if err != nil {
			if err != io.EOF {
				t.Errorf("iteration %d: NewDecoderWithOptions() error = %v, want nil or io.EOF", i, err)
			}
			continue
		}
		total := int64(0)
		for {
			n, err := d.Read(buf)
			total += int64(n)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("iteration %d: Read() error = %v", i, err)
			}
			if total > 1<<24 {
				t.Fatalf("iteration %d: the decoded stream is too long", i)
			}
		}
		if l := d.Length(); l >= 0 {
			if total != l {
				t.Fatalf("iteration %d: decoded size: got %d, want %d (Length())", i, total, l)
			}
			if l > 0 {
				if _, err := d.Seek(rnd.Int63n(l), io.SeekStart); err != nil {
					t.Fatalf("iteration %d: Seek() error = %v", i, err)
				}
				if _, err := d.Read(buf); err != nil && err != io.EOF {
					t.Fatalf("iteration %d: Read() after Seek error = %v", i, err)
				}
			}
		}
	}
}
