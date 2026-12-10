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
	"errors"
	"io"

	"github.com/shibukawa/go-mp3/internal/encoder"
)

// EncoderOptions represents options for NewEncoder.
type EncoderOptions struct {
	// SampleRate is the sample rate of the stream in Hz.
	// The supported values are 32000, 44100, 48000 (MPEG-1) and
	// 16000, 22050, 24000 (MPEG-2).
	//
	// The default (zero) value means 44100.
	SampleRate int

	// ChannelCount is the number of the channels of the stream: 1 (mono) or
	// 2 (stereo).
	//
	// The default (zero) value means 2.
	ChannelCount int

	// Bitrate is the bitrate of the encoded stream in bits per second
	// (e.g., 128000). The bitrate is constant.
	//
	// The supported values are 32000, 40000, 48000, 56000, 64000, 80000,
	// 96000, 112000, 128000, 160000, 192000, 224000, 256000 and 320000 for
	// MPEG-1, and 8000, 16000, 24000, 32000, 40000, 48000, 56000, 64000,
	// 80000, 96000, 112000, 128000, 144000 and 160000 for MPEG-2.
	//
	// The default (zero) value means 64000 per channel for MPEG-1, and
	// 32000 per channel for MPEG-2.
	Bitrate int
}

// An Encoder is an MP3 (MPEG-1/2 Audio Layer III) encoder.
//
// Encoder encodes the written PCM stream on the fly and writes the result to
// its underlying writer.
type Encoder struct {
	w   io.Writer
	enc *encoder.Encoder

	// frameSize is the size of the PCM data in bytes for one MP3 frame.
	frameSize int

	// buf is the pending PCM data that is less than one frame.
	buf     []byte
	samples []int16
	out     []byte

	// written is the total size of the written PCM data in bytes.
	written int64

	err    error
	closed bool
}

// NewEncoder creates an Encoder that writes an MP3 stream to w.
//
// The PCM stream written to the Encoder must be formatted as 16bit (little
// endian). If the stream is stereo, the samples of the left channel and the
// right channel are interleaved. This is the same format as Decoder's when
// the stream is stereo.
//
// Close must be called to finish the stream.
//
// options can be nil, and the default values are used in this case.
func NewEncoder(w io.Writer, options *EncoderOptions) (*Encoder, error) {
	var o EncoderOptions
	if options != nil {
		o = *options
	}
	if o.SampleRate == 0 {
		o.SampleRate = 44100
	}
	if o.ChannelCount == 0 {
		o.ChannelCount = 2
	}
	if o.Bitrate == 0 {
		o.Bitrate = 64000 * o.ChannelCount
		if o.SampleRate < 32000 {
			o.Bitrate /= 2
		}
	}

	enc, err := encoder.New(o.SampleRate, o.Bitrate, o.ChannelCount)
	if err != nil {
		return nil, err
	}

	n := enc.SamplesPerFrame() * o.ChannelCount
	return &Encoder{
		w:         w,
		enc:       enc,
		frameSize: n * 2,
		samples:   make([]int16, n),
	}, nil
}

// Write is io.Writer's Write.
//
// Write encodes the given PCM data. The data doesn't have to be aligned to
// samples or MP3 frames: the fraction is kept until the next Write or Close.
//
// As Encoder buffers the stream, the encoded data might not be written to the
// underlying writer immediately.
func (e *Encoder) Write(p []byte) (int, error) {
	if e.closed {
		return 0, errors.New("mp3: write to a closed Encoder")
	}
	if e.err != nil {
		return 0, e.err
	}

	n := 0
	for len(p) > 0 {
		// If there is no pending data, encode the given data directly.
		if len(e.buf) == 0 && len(p) >= e.frameSize {
			if err := e.encodeFrame(p[:e.frameSize]); err != nil {
				return n, err
			}
			p = p[e.frameSize:]
			n += e.frameSize
			e.written += int64(e.frameSize)
			continue
		}

		c := e.frameSize - len(e.buf)
		if c > len(p) {
			c = len(p)
		}
		e.buf = append(e.buf, p[:c]...)
		p = p[c:]
		n += c
		e.written += int64(c)
		if len(e.buf) == e.frameSize {
			err := e.encodeFrame(e.buf)
			e.buf = e.buf[:0]
			if err != nil {
				return n, err
			}
		}
	}
	return n, nil
}

// encodeFrame encodes PCM data for one frame.
func (e *Encoder) encodeFrame(pcm []byte) error {
	for i := range e.samples {
		e.samples[i] = int16(pcm[2*i]) | int16(pcm[2*i+1])<<8
	}
	e.out = e.enc.EncodeFrame(e.out[:0], e.samples)
	return e.flushOutput()
}

func (e *Encoder) flushOutput() error {
	if len(e.out) == 0 {
		return nil
	}
	if _, err := e.w.Write(e.out); err != nil {
		e.err = err
		return err
	}
	e.out = e.out[:0]
	return nil
}

// Close finishes the MP3 stream and writes all the remaining data to the
// underlying writer.
//
// Close doesn't close the underlying writer.
//
// Silence is appended to the end of the stream so that all the written
// samples can be decoded: the decoded stream is delayed (1057 samples), and
// the stream consists of frames (1152 samples for MPEG-1 and 576 samples for
// MPEG-2). The stream has at least two frames.
func (e *Encoder) Close() error {
	if e.closed {
		return nil
	}
	e.closed = true
	if e.err != nil {
		return e.err
	}
	if e.written == 0 {
		return nil
	}

	// Encode the remaining data and silence for the delay.
	bytesPerSample := e.frameSize / e.enc.SamplesPerFrame()
	end := e.written + int64(encoder.Delay*bytesPerSample)
	encoded := e.written - int64(len(e.buf))
	e.buf = append(e.buf, make([]byte, e.frameSize-len(e.buf))...)
	// Some decoders cannot recognize a stream that consists of only one
	// frame, so the stream has at least two frames.
	if min := int64(2 * e.frameSize); end < min {
		end = min
	}
	for ; encoded < end; encoded += int64(e.frameSize) {
		if err := e.encodeFrame(e.buf); err != nil {
			return err
		}
		for i := range e.buf {
			e.buf[i] = 0
		}
	}

	e.out = e.enc.Flush(e.out[:0])
	return e.flushOutput()
}
