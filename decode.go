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

package mp3

import (
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/shibukawa/go-mp3/internal/consts"
	"github.com/shibukawa/go-mp3/internal/frame"
	"github.com/shibukawa/go-mp3/internal/frameheader"
)

// DecoderOptions is options for NewDecoderWithOptions.
type DecoderOptions struct {
	// Mono makes the decoded stream single channel instead of 2 channels.
	//
	// If the source is 2 channels, the decoded stream is the average of
	// them.
	Mono bool

	// KeepChannelCount makes the decoded stream have the same number of the
	// channels as the source, which Decoder.ChannelCount returns, instead
	// of 2 channels: a single channel source is decoded to a single channel
	// stream.
	//
	// This is ignored when Mono is true.
	KeepChannelCount bool

	// KeepPadding disables removing the samples that an encoder added.
	//
	// An MP3 stream has extra samples at its head and its end: the delay
	// of the encoder and the decoder, and the padding to fill the last
	// frame. If the stream has the information about them, which most
	// encoders record in the first frame (an Info frame, a.k.a. a Xing
	// header or a LAME tag), Decoder removes them by default, and the
	// decoded stream has exactly the same number of the samples as the
	// original one.
	//
	// The first frame is never decoded as audio when this is an Info frame,
	// regardless of this option.
	KeepPadding bool
}

// A Decoder is a MP3-decoded stream.
//
// Decoder decodes its underlying source on the fly.
type Decoder struct {
	source *source

	sampleRate   int
	channelCount int

	// outChannels is the number of the channels of the decoded stream.
	outChannels int

	// first is the header of the first frame of the stream. The other
	// frames must have the same version, layer and sampling frequency.
	first frameheader.FrameHeader

	// freeFormatSize is the size of a free format frame in bytes without
	// the padding, or 0 if this is not known yet.
	freeFormatSize int

	// info is the content of the Info frame, or nil if the stream doesn't
	// have it.
	info *infoFrame

	// audioStart is the position of the first audio frame in the source.
	audioStart int64

	// frameStarts is the positions of the audio frames in the source.
	// This is available only when the source is io.Seeker.
	frameStarts []int64

	// length is the length of the decoded stream in bytes, or
	// invalidLength.
	length int64

	// samplesPerFrame is the number of the samples per channel in a frame.
	samplesPerFrame int64

	// trimStart and trimEnd are the range of the samples to output.
	// A sample here is counted per channel from the first audio frame.
	trimStart int64
	trimEnd   int64

	// frame is the last frame.
	frame *frame.Frame

	// nextSample is the index of the first sample of the next frame.
	nextSample int64

	// outSample is the index of the next sample to put into queue.
	outSample int64

	// flushed indicates whether the samples that remained in the decoder
	// after the last frame were output.
	flushed bool

	// eof indicates that there are no more samples.
	eof bool

	// resynced indicates that broken data was skipped to find the next
	// frame.
	resynced bool

	pcm [2][frame.MaxSamplesPerFrame]float32

	// queue is the decoded samples that are not read yet. The samples are
	// interleaved when the decoded stream is 2 channels.
	queue      []float32
	queueStore []float32

	// rest is the second byte of a 16bit value that is not read yet.
	rest      []byte
	restStore [2]byte

	// discard is the number of the bytes to discard before reading, which
	// is not zero after seeking to the middle of a sample.
	discard int

	// pos is the position in the decoded stream in bytes.
	pos int64
}

// maxFreeFormatFrameSize is the maximum size of a free format frame in
// bytes.
const maxFreeFormatFrameSize = 4096

// scanSize is the number of the bytes to search for a frame header at a
// time.
const scanSize = 4096

// maxSeekWarmUpFrames is the maximum number of the frames to decode before
// the target frame when seeking.
const maxSeekWarmUpFrames = 100

// knownFrameSize returns the size of the frame in bytes. The second
// returned value is false if the size is not known, i.e. this is a free
// format frame and the size is not detected yet.
func (d *Decoder) knownFrameSize(h frameheader.FrameHeader) (int, bool) {
	if h.IsFreeFormat() {
		if d.freeFormatSize == 0 {
			return 0, false
		}
		return d.freeFormatSize + h.PaddingBit(), true
	}
	size, err := h.FrameSize()
	if err != nil {
		return 0, false
	}
	return size, true
}

// isAcceptable reports whether h is a header of a frame in this stream.
func (d *Decoder) isAcceptable(h frameheader.FrameHeader) bool {
	if !h.IsValid() {
		return false
	}
	return d.first == 0 || d.first.IsCompatible(h)
}

// isFrameEnd reports whether b looks like what follows a frame whose header
// is h: another frame, a tag or the end of the stream.
func isFrameEnd(h frameheader.FrameHeader, b []byte) bool {
	if len(b) < 4 {
		return true
	}
	if tagSize(b) > 0 {
		return true
	}
	n := frameheader.New(b)
	return n.IsValid() && h.IsCompatible(n)
}

// syncIndex returns the first index in b where a frame header or a tag might
// start. syncIndex returns -1 if there is not such an index.
func syncIndex(b []byte) int {
	for i := 0; i+4 <= len(b); i++ {
		switch b[i] {
		case 0xff:
			if b[i+1]&0xe0 == 0xe0 {
				return i
			}
		case 'I':
			if b[i+1] == 'D' && b[i+2] == '3' {
				return i
			}
		case 'A':
			if len(b)-i >= 8 && string(b[i:i+8]) == "APETAGEX" {
				return i
			}
		}
	}
	return -1
}

// detectFreeFormat finds the size of the free format frame at the current
// position by searching for the next frames.
func (d *Decoder) detectFreeFormat(h frameheader.FrameHeader) (int, bool, error) {
	b, err := d.source.peek(2*(maxFreeFormatFrameSize+1) + maxTagHeaderSize)
	if err != nil {
		return 0, false, err
	}
	min := 4 + h.SideInfoSize()
	if h.ProtectionBit() == 0 {
		min += 2
	}
	// The next frame must have the same channel mode in addition to the
	// usual conditions in order not to take a wrong one.
	const modeMask = 0x000000c0
	for size := min; size+4 <= len(b) && size <= maxFreeFormatFrameSize+1; size++ {
		if b[size] != 0xff {
			continue
		}
		n := frameheader.New(b[size:])
		if !n.IsValid() || !h.IsCompatible(n) || (h^n)&modeMask != 0 {
			continue
		}
		base := size - h.PaddingBit()
		if base > maxFreeFormatFrameSize {
			continue
		}
		// Check the frame after the next.
		end := size + base + n.PaddingBit()
		if end > len(b) || !isFrameEnd(n, b[end:]) {
			continue
		}
		d.freeFormatSize = base
		return size, true, nil
	}
	return 0, false, nil
}

// confirm reports whether the header h at the current position is really
// a header of a frame by checking what follows the frame, and returns the
// size of the frame.
func (d *Decoder) confirm(h frameheader.FrameHeader) (int, bool, error) {
	size, ok := d.knownFrameSize(h)
	if !ok {
		if !h.IsFreeFormat() {
			return 0, false, nil
		}
		return d.detectFreeFormat(h)
	}
	b, err := d.source.peek(size + maxTagHeaderSize)
	if err != nil {
		return 0, false, err
	}
	if len(b) < size {
		// The frame is truncated.
		return 0, false, nil
	}
	return size, isFrameEnd(h, b[size:]), nil
}

// nextHeader finds the next frame at the current position or after that,
// and returns its header and its size in bytes. The source is at the head
// of the frame when nextHeader returns.
//
// nextHeader skips tags and broken data. nextHeader returns io.EOF when
// there are no more frames.
func (d *Decoder) nextHeader() (frameheader.FrameHeader, int, error) {
	// In most cases, a frame follows the previous one.
	if d.first != 0 {
		b, err := d.source.peek(4)
		if err != nil {
			return 0, 0, err
		}
		if len(b) == 4 {
			if h := frameheader.New(b); d.isAcceptable(h) {
				if size, ok := d.knownFrameSize(h); ok {
					return h, size, nil
				}
			}
		}
	}

	// Search for a frame. A header is checked with what follows the frame,
	// as the same bit pattern as a header can be in broken data.
	for {
		if err := d.source.skipTags(); err != nil {
			return 0, 0, err
		}
		b, err := d.source.peek(scanSize)
		if err != nil {
			return 0, 0, err
		}
		if len(b) < 4 {
			return 0, 0, io.EOF
		}
		if i := syncIndex(b); i != 0 {
			if i < 0 {
				i = len(b) - 3
			}
			if _, err := d.source.skip(int64(i)); err != nil {
				return 0, 0, err
			}
			d.resynced = true
			continue
		}
		if h := frameheader.New(b); d.isAcceptable(h) {
			size, ok, err := d.confirm(h)
			if err != nil {
				return 0, 0, err
			}
			if ok {
				return h, size, nil
			}
		}
		if _, err := d.source.skip(1); err != nil {
			return 0, 0, err
		}
		d.resynced = true
	}
}

// isEOF reports whether err indicates the end of the stream.
func isEOF(err error) bool {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return true
	}
	_, ok := err.(*consts.UnexpectedEOF)
	return ok
}

// readFrame reads and decodes the next frame, and puts the samples into
// queue. readFrame returns io.EOF when there are no more frames.
func (d *Decoder) readFrame() error {
	if d.nextSample >= d.trimEnd {
		return io.EOF
	}

	h, size, err := d.nextHeader()
	if err != nil {
		return err
	}
	if _, err := d.source.skip(4); err != nil {
		return err
	}
	if d.resynced {
		// Some frames might be lost. The frames whose main data is in the
		// lost frames cannot be decoded.
		d.resynced = false
		if d.frame != nil {
			d.frame.DropReservoir()
		}
	}
	f, err := frame.Read(d.source, h, size, d.frame)
	if err != nil {
		if isEOF(err) {
			// The last frame is truncated.
			return io.EOF
		}
		return err
	}
	d.decode(f)
	return nil
}

// flush outputs the samples that remain in the decoder after the last frame
// if they are needed.
func (d *Decoder) flush() bool {
	if d.flushed || d.frame == nil {
		return false
	}
	// The samples are needed only when the end of the stream is known and
	// is not reached.
	if d.trimEnd == math.MaxInt64 || d.trimEnd <= d.nextSample || d.outSample >= d.trimEnd {
		return false
	}
	d.flushed = true
	d.decode(frame.NewMuted(d.first, d.frame))
	return true
}

// decode decodes the frame and puts the samples into queue.
func (d *Decoder) decode(f *frame.Frame) {
	d.frame = f
	n := int64(f.Decode(&d.pcm))
	start := d.nextSample
	d.nextSample += n

	lo, hi := start, start+n
	if lo < d.outSample {
		lo = d.outSample
	}
	if hi > d.trimEnd {
		hi = d.trimEnd
	}
	if lo >= hi {
		return
	}
	d.outSample = hi

	l := d.pcm[0][lo-start : hi-start]
	r := d.pcm[1][lo-start : hi-start]
	if f.NumberOfChannels() == 1 {
		r = l
	}
	d.queue = d.queueStore[:0]
	if d.outChannels == 1 {
		if f.NumberOfChannels() == 1 {
			d.queue = append(d.queue, l...)
		} else {
			for i := range l {
				d.queue = append(d.queue, (l[i]+r[i])*0.5)
			}
		}
	} else {
		for i := range l {
			d.queue = append(d.queue, l[i], r[i])
		}
	}
}

// fill decodes frames until queue has samples.
func (d *Decoder) fill() error {
	for len(d.queue) == 0 {
		if d.eof {
			return io.EOF
		}
		if err := d.readFrame(); err != nil {
			if err != io.EOF {
				return err
			}
			if !d.flush() {
				d.eof = true
			}
		}
	}
	return nil
}

// toInt16 converts a sample to a 16bit integer.
func toInt16(v float32) int16 {
	s := int(v * 32767)
	if s > 32767 {
		s = 32767
	} else if s < -32767 {
		s = -32767
	}
	return int16(s)
}

// Read is io.Reader's Read.
//
// The stream is formatted as 16bit (little endian) integers.
func (d *Decoder) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	for d.discard > 0 {
		if err := d.fill(); err != nil {
			return 0, err
		}
		if d.discard >= 2 {
			d.queue = d.queue[1:]
			d.discard -= 2
			continue
		}
		d.splitSample()
		d.rest = d.rest[1:]
		d.discard = 0
	}
	if len(d.rest) > 0 {
		n := copy(buf, d.rest)
		d.rest = d.rest[n:]
		d.pos += int64(n)
		return n, nil
	}
	if err := d.fill(); err != nil {
		return 0, err
	}
	if len(buf) == 1 {
		d.splitSample()
		buf[0] = d.rest[0]
		d.rest = d.rest[1:]
		d.pos++
		return 1, nil
	}

	n := len(buf) / 2
	if n > len(d.queue) {
		n = len(d.queue)
	}
	for i, v := range d.queue[:n] {
		s := toInt16(v)
		buf[2*i] = byte(s)
		buf[2*i+1] = byte(s >> 8)
	}
	d.queue = d.queue[n:]
	d.pos += int64(2 * n)
	return 2 * n, nil
}

// splitSample moves the first value in queue to rest as bytes.
func (d *Decoder) splitSample() {
	s := toInt16(d.queue[0])
	d.queue = d.queue[1:]
	d.restStore[0] = byte(s)
	d.restStore[1] = byte(s >> 8)
	d.rest = d.restStore[:]
}

// ReadFloat32 reads the decoded stream as 32bit floating point numbers
// instead of 16bit integers, and returns the number of the values that are
// read. ReadFloat32 returns io.EOF at the end of the stream.
//
// A value is in the range of [-1, 1], but can exceed the range a little as
// MP3 is a lossy format. ReadFloat32 doesn't clip such values. Values are
// interleaved when the decoded stream is 2 channels, as Read does.
//
// Read and ReadFloat32 share the position: both of them proceed the same
// stream. One value of ReadFloat32 corresponds to 2 bytes of Read, and
// ReadFloat32 returns an error if the position is not a multiple of 2 bytes.
func (d *Decoder) ReadFloat32(buf []float32) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	if len(d.rest) > 0 || d.discard%2 != 0 {
		return 0, errors.New("mp3: ReadFloat32 is called at a position that is not a multiple of 2 bytes")
	}
	for d.discard > 0 {
		if err := d.fill(); err != nil {
			return 0, err
		}
		d.queue = d.queue[1:]
		d.discard -= 2
	}
	if err := d.fill(); err != nil {
		return 0, err
	}
	n := copy(buf, d.queue)
	d.queue = d.queue[n:]
	d.pos += int64(2 * n)
	return n, nil
}

// bytesPerSample returns the number of the bytes of one sample of all the
// channels in the decoded stream.
func (d *Decoder) bytesPerSample() int64 {
	return 2 * int64(d.outChannels)
}

// Seek is io.Seeker's Seek.
//
// Seek returns an error when the underlying source is not io.Seeker.
//
// Note that seek uses a byte offset but samples are aligned to 4 bytes (2
// channels, 2 bytes each), or 2 bytes if the decoded stream is single
// channel. Be careful to seek to an offset that is divisible by them if you
// want to read at full sample boundaries.
func (d *Decoder) Seek(offset int64, whence int) (int64, error) {
	if offset == 0 && whence == io.SeekCurrent {
		// Handle the special case of asking for the current position specially.
		return d.pos, nil
	}

	npos := int64(0)
	switch whence {
	case io.SeekStart:
		npos = offset
	case io.SeekCurrent:
		npos = d.pos + offset
	case io.SeekEnd:
		if d.length == invalidLength {
			return 0, errors.New("mp3: the length is not available")
		}
		npos = d.length + offset
	default:
		return 0, errors.New("mp3: invalid whence")
	}
	if npos < 0 {
		return 0, errors.New("mp3: negative position")
	}
	if !d.source.isSeekable() {
		return 0, errors.New("mp3: source must be io.Seeker")
	}

	bps := d.bytesPerSample()
	sample := d.trimStart + npos/bps

	d.pos = npos
	d.queue = nil
	d.rest = nil
	d.discard = int(npos % bps)
	d.frame = nil
	d.flushed = false
	d.eof = false
	d.resynced = false
	d.outSample = sample

	// Decoding starts lazily at the next reading.
	n := int64(len(d.frameStarts))
	if n == 0 || sample >= d.trimEnd {
		d.eof = true
		return npos, nil
	}
	// If the position is after the last frame, decoding the last frames is
	// still needed for the samples that remain in the decoder.
	f := sample / d.samplesPerFrame
	if f > n {
		f = n
	}
	f = d.seekStartFrame(f)
	d.nextSample = f * d.samplesPerFrame
	if err := d.source.seekTo(d.frameStarts[f]); err != nil {
		return 0, err
	}
	return npos, nil
}

// seekStartFrame returns the index of the frame from which decoding must
// start in order to decode the frame f correctly.
func (d *Decoder) seekStartFrame(f int64) int64 {
	// The samples of a frame depend on the two frames before that because
	// of the overlapping and the history of the filterbank.
	t := f - 2
	if t <= 0 {
		return 0
	}

	// The main data of a frame can be in the frames before that (the bit
	// reservoir). main_data_begin, which indicates how many bytes before
	// the frame the main data starts, is 9 bits in MPEG-1 and 8 bits in
	// MPEG-2.
	reservoir := int64(511)
	if d.first.LowSamplingFrequency() == 1 {
		reservoir = 255
	}
	overhead := int64(4 + d.first.SideInfoSize())
	s := t
	for s > 0 && t-s < maxSeekWarmUpFrames {
		if d.frameStarts[t]-d.frameStarts[s]-(t-s)*overhead >= reservoir {
			break
		}
		s--
	}
	return s
}

// SampleRate returns the sample rate like 44100.
//
// Note that the sample rate is retrieved from the first frame.
func (d *Decoder) SampleRate() int {
	return d.sampleRate
}

// ChannelCount returns the number of the channels of the source: 1 or 2.
//
// Note that the number of the channels is retrieved from the first frame.
//
// This is not the number of the channels of the decoded stream, which is
// always 2 unless DecoderOptions.Mono or DecoderOptions.KeepChannelCount is
// specified.
func (d *Decoder) ChannelCount() int {
	return d.channelCount
}

// scanFrames records the positions of all the audio frames. The source must
// be at the first audio frame, and the position is kept.
func (d *Decoder) scanFrames() error {
	pos := d.source.pos
	for {
		_, size, err := d.nextHeader()
		if err != nil {
			if err == io.EOF {
				break
			}
			return err
		}
		start := d.source.pos
		n, err := d.source.skip(int64(size))
		if err != nil {
			return err
		}
		if n < int64(size) {
			// The last frame is truncated.
			break
		}
		d.frameStarts = append(d.frameStarts, start)
	}
	d.resynced = false
	return d.source.seekTo(pos)
}

// setTrim determines the range of the samples to output.
func (d *Decoder) setTrim(keepPadding bool) {
	// frames is the number of the audio frames in the stream, or -1 if this
	// is not known.
	frames := int64(-1)
	if d.source.isSeekable() {
		frames = int64(len(d.frameStarts))
	}

	d.trimStart = 0
	d.trimEnd = math.MaxInt64
	if !keepPadding && d.info != nil && d.info.hasPadding {
		d.trimStart = int64(d.info.delay) + decoderDelay

		// The number of the frames in the Info frame is used if available
		// as an encoder determined the padding with it.
		n := frames
		if d.info.frames > 0 {
			n = d.info.frames
		}
		// If the stream is truncated, the padding is no longer at the end.
		if n >= 0 && (frames < 0 || frames >= n) {
			d.trimEnd = n*d.samplesPerFrame - int64(d.info.padding) + decoderDelay
			if d.trimEnd < d.trimStart {
				d.trimEnd = d.trimStart
			}
		}
	}

	d.length = invalidLength
	if frames >= 0 {
		end := frames * d.samplesPerFrame
		if d.trimEnd != math.MaxInt64 {
			end = d.trimEnd
		}
		if end < d.trimStart {
			end = d.trimStart
		}
		d.length = (end - d.trimStart) * d.bytesPerSample()
	}
	d.outSample = d.trimStart
}

const invalidLength = -1

// Length returns the total size in bytes.
//
// Length returns -1 when the total size is not available
// e.g. when the given source is not io.Seeker.
func (d *Decoder) Length() int64 {
	return d.length
}

// NewDecoder decodes the given io.Reader and returns a decoded stream.
//
// The stream is always formatted as 16bit (little endian) 2 channels
// even if the source is single channel MP3.
// Thus, a sample always consists of 4 bytes.
//
// NewDecoder is the same as NewDecoderWithOptions with the default options.
func NewDecoder(r io.Reader) (*Decoder, error) {
	return NewDecoderWithOptions(r, nil)
}

// NewDecoderWithOptions decodes the given io.Reader and returns a decoded
// stream.
//
// The stream is formatted as 16bit (little endian), and 2 channels even if
// the source is single channel MP3, unless DecoderOptions.Mono or
// DecoderOptions.KeepChannelCount is specified. Thus, a sample consists of
// 4 bytes, or 2 bytes if the stream is single channel.
//
// A Decoder supports MPEG-1, MPEG-2 and MPEG-2.5 Layer III.
//
// A Decoder skips what is not audio data: ID3v1, ID3v2 and APE tags at any
// position, and broken data. If a frame cannot be decoded, e.g. the frame
// is broken or the frames before that are missing, the frame is decoded as
// silence and decoding continues from the next frame.
//
// options can be nil, which means the default options.
func NewDecoderWithOptions(r io.Reader, options *DecoderOptions) (*Decoder, error) {
	var opts DecoderOptions
	if options != nil {
		opts = *options
	}

	d := &Decoder{
		source: &source{reader: r},
		length: invalidLength,
	}

	// Find the first frame.
	h, size, err := d.nextHeader()
	if err != nil {
		return nil, err
	}
	if h.Layer() != consts.Layer3 {
		return nil, fmt.Errorf("mp3: only layer3 (want %d; got %d) is supported", consts.Layer3, h.Layer())
	}
	d.first = h

	// The first frame can be an Info frame, which is not audio data.
	b, err := d.source.peek(size)
	if err != nil {
		return nil, err
	}
	if len(b) == size {
		body := b[4:]
		if h.ProtectionBit() == 0 && len(body) >= 2 {
			body = body[2:] // CRC
		}
		if info := parseInfoFrame(h, body); info != nil {
			d.info = info
			if _, err := d.source.skip(int64(size)); err != nil {
				return nil, err
			}
		}
	}
	d.audioStart = d.source.pos

	// The format is of the first audio frame.
	if d.info != nil {
		if ah, _, err := d.nextHeader(); err == nil {
			h = ah
		} else if err != io.EOF {
			return nil, err
		}
		// The position might be changed by skipping tags.
		d.audioStart = d.source.pos
	}
	freq, err := h.SamplingFrequencyValue()
	if err != nil {
		return nil, err
	}
	d.sampleRate = freq
	d.channelCount = h.NumberOfChannels()
	d.samplesPerFrame = int64(consts.SamplesPerGr * h.Granules())

	d.outChannels = 2
	if opts.KeepChannelCount {
		d.outChannels = d.channelCount
	}
	if opts.Mono {
		d.outChannels = 1
	}
	d.queueStore = make([]float32, 0, frame.MaxSamplesPerFrame*d.outChannels)

	if d.source.isSeekable() {
		if err := d.scanFrames(); err != nil {
			return nil, err
		}
	}
	d.setTrim(opts.KeepPadding)

	return d, nil
}
