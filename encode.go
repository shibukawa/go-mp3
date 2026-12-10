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
	"fmt"
	"io"

	"github.com/shibukawa/go-mp3/internal/encoder"
)

// EncoderOptions represents options for NewEncoder.
type EncoderOptions struct {
	// SampleRate is the sample rate of the stream in Hz.
	// The supported values are 32000, 44100, 48000 (MPEG-1),
	// 16000, 22050, 24000 (MPEG-2) and 8000, 11025, 12000 (MPEG-2.5).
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
	// For MPEG-2.5, the supported values are the ones for MPEG-2 that are
	// 64000 or less.
	//
	// The default (zero) value means 64000 per channel for MPEG-1,
	// 32000 per channel for MPEG-2, and 16000 per channel for MPEG-2.5.
	Bitrate int

	// InfoFrame indicates whether an Info frame is written at the head of
	// the stream.
	//
	// An MP3 stream has extra samples at its head and its end: the delay
	// of the encoder and the decoder, and the padding to fill the last
	// frame. An Info frame (a.k.a. a Xing header or a LAME tag) records how
	// many they are, and decoders that know this, including Decoder,
	// remove them so that the decoded stream has exactly the same number
	// of the samples as the original one (gapless playback). The other
	// decoders decode an Info frame as a silent frame.
	//
	// As an Info frame depends on the length of the stream, the writer
	// must be io.WriteSeeker so that Close can rewrite this, or TotalSamples
	// must be specified. Otherwise, NewEncoder returns an error.
	InfoFrame bool

	// TotalSamples is the number of the samples per channel that will be
	// written to the Encoder. This is used only when InfoFrame is true.
	//
	// If this is not zero, the Info frame is completed before the first
	// frame is written, and the writer doesn't have to be io.WriteSeeker.
	// Close returns an error if the number of the written samples is
	// different from this.
	TotalSamples int64
}

// An Encoder is an MP3 (MPEG-1/2/2.5 Audio Layer III) encoder.
//
// Encoder encodes the written PCM stream on the fly and writes the result to
// its underlying writer.
type Encoder struct {
	w   io.Writer
	enc *encoder.Encoder

	channelCount int

	// frameLen is the number of the values (samples of all the channels)
	// for one MP3 frame.
	frameLen int

	// pending is the values that are not encoded yet, which are less than
	// one frame.
	pending []float32

	// half is the first byte of a 16bit value whose second byte is not
	// written yet.
	half    byte
	hasHalf bool

	out []byte

	// written is the number of the written values.
	written int64

	// frames is the number of the encoded frames.
	frames int64

	// infoFrame indicates whether an Info frame is written.
	infoFrame bool

	// totalSamples is the number of the samples per channel that will be
	// written, or 0 if this is not known.
	totalSamples int64

	// infoWritten indicates whether the Info frame is already written.
	infoWritten bool

	// infoPos is the position of the Info frame in the writer. This is
	// used only when the Info frame is rewritten.
	infoPos int64

	// audioSize and audioCRC are the size and CRC-16 of the written frames
	// except for the Info frame.
	audioSize int64
	audioCRC  uint16

	err    error
	closed bool
}

// NewEncoder creates an Encoder that writes an MP3 stream to w.
//
// The PCM stream written to the Encoder by Write must be formatted as 16bit
// (little endian). If the stream is stereo, the samples of the left channel
// and the right channel are interleaved. This is the same format as
// Decoder's. WriteFloat32 accepts floating point numbers instead.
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
		if o.SampleRate < 16000 {
			o.Bitrate /= 2
		}
	}
	if o.TotalSamples < 0 {
		return nil, errors.New("mp3: EncoderOptions.TotalSamples must not be negative")
	}
	if o.InfoFrame && o.TotalSamples == 0 {
		if _, ok := w.(io.WriteSeeker); !ok {
			return nil, errors.New("mp3: the writer must be io.WriteSeeker or EncoderOptions.TotalSamples must be specified when EncoderOptions.InfoFrame is true")
		}
	}

	enc, err := encoder.New(o.SampleRate, o.Bitrate, o.ChannelCount)
	if err != nil {
		return nil, err
	}

	n := enc.SamplesPerFrame() * o.ChannelCount
	e := &Encoder{
		w:            w,
		enc:          enc,
		channelCount: o.ChannelCount,
		frameLen:     n,
		pending:      make([]float32, 0, n),
		infoFrame:    o.InfoFrame,
	}
	if o.InfoFrame {
		e.totalSamples = o.TotalSamples
	}
	return e, nil
}

// Write is io.Writer's Write.
//
// Write encodes the given PCM data, which is formatted as 16bit (little
// endian) integers. The data doesn't have to be aligned to samples or MP3
// frames: the fraction is kept until the next Write or Close.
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
	if e.hasHalf && len(p) > 0 {
		v := int16(e.half) | int16(p[0])<<8
		e.hasHalf = false
		e.pending = append(e.pending, float32(v)/32768)
		e.written++
		p = p[1:]
		n++
		if err := e.encodePending(); err != nil {
			return n, err
		}
	}
	for len(p) >= 2 {
		c := e.frameLen - len(e.pending)
		if c > len(p)/2 {
			c = len(p) / 2
		}
		for i := 0; i < c; i++ {
			v := int16(p[2*i]) | int16(p[2*i+1])<<8
			e.pending = append(e.pending, float32(v)/32768)
		}
		e.written += int64(c)
		p = p[2*c:]
		n += 2 * c
		if err := e.encodePending(); err != nil {
			return n, err
		}
	}
	if len(p) == 1 {
		e.half = p[0]
		e.hasHalf = true
		n++
	}
	return n, nil
}

// WriteFloat32 encodes the given PCM data, which is formatted as 32bit
// floating point numbers in the range of [-1, 1], and returns the number of
// the encoded values. If the stream is stereo, the samples of the left
// channel and the right channel are interleaved.
//
// The values out of the range are clipped, and NaN is treated as 0.
//
// The data doesn't have to be aligned to samples or MP3 frames as Write.
// Write and WriteFloat32 can be used together for one stream: one value of
// WriteFloat32 corresponds to 2 bytes of Write. WriteFloat32 returns an
// error if the data written by Write so far is not a multiple of 2 bytes.
func (e *Encoder) WriteFloat32(samples []float32) (int, error) {
	if e.closed {
		return 0, errors.New("mp3: write to a closed Encoder")
	}
	if e.err != nil {
		return 0, e.err
	}
	if e.hasHalf {
		return 0, errors.New("mp3: WriteFloat32 is called at a position that is not a multiple of 2 bytes")
	}

	n := 0
	for len(samples) > 0 {
		c := e.frameLen - len(e.pending)
		if c > len(samples) {
			c = len(samples)
		}
		for _, v := range samples[:c] {
			switch {
			case v != v:
				v = 0
			case v > 1:
				v = 1
			case v < -1:
				v = -1
			}
			e.pending = append(e.pending, v)
		}
		e.written += int64(c)
		samples = samples[c:]
		n += c
		if err := e.encodePending(); err != nil {
			return n, err
		}
	}
	return n, nil
}

// encodePending encodes the pending values if they are for one frame.
func (e *Encoder) encodePending() error {
	if len(e.pending) < e.frameLen {
		return nil
	}
	e.out = e.enc.EncodeFrameFloat32(e.out[:0], e.pending)
	e.pending = e.pending[:0]
	e.frames++
	return e.flushOutput()
}

// streamFrames returns the number of the frames for the stream that has the
// given number of the values.
//
// Silence is appended to the end of the stream so that all the written
// samples can be decoded as the decoded stream is delayed. Also, as some
// decoders cannot recognize a stream that consists of only one frame, the
// stream has at least two frames.
func (e *Encoder) streamFrames(values int64) int64 {
	frameLen := int64(e.frameLen)
	n := (values + int64(encoder.Delay*e.channelCount) + frameLen - 1) / frameLen
	if n < 2 {
		n = 2
	}
	return n
}

// writeInfoFrame writes the Info frame before the first frame.
func (e *Encoder) writeInfoFrame() error {
	if !e.infoFrame || e.infoWritten {
		return nil
	}
	e.infoWritten = true

	var info *encoder.Info
	if e.totalSamples > 0 {
		info = &encoder.Info{
			Frames:  e.streamFrames(e.totalSamples * int64(e.channelCount)),
			Samples: e.totalSamples,
		}
	} else {
		// Write a placeholder, which is rewritten by Close.
		pos, err := e.w.(io.Seeker).Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		e.infoPos = pos
	}
	_, err := e.w.Write(e.enc.AppendInfoFrame(nil, info))
	return err
}

// rewriteInfoFrame completes the Info frame at the end of the stream.
func (e *Encoder) rewriteInfoFrame() error {
	if !e.infoFrame || !e.infoWritten || e.totalSamples > 0 {
		return nil
	}
	frame := e.enc.AppendInfoFrame(nil, &encoder.Info{
		Frames:   e.frames,
		Samples:  e.samples(),
		MusicCRC: e.audioCRC,
	})
	s := e.w.(io.Seeker)
	if _, err := s.Seek(e.infoPos, io.SeekStart); err != nil {
		return err
	}
	if _, err := e.w.Write(frame); err != nil {
		return err
	}
	_, err := s.Seek(e.infoPos+int64(len(frame))+e.audioSize, io.SeekStart)
	return err
}

// samples returns the number of the written samples per channel.
func (e *Encoder) samples() int64 {
	c := int64(e.channelCount)
	return (e.written + c - 1) / c
}

func (e *Encoder) flushOutput() error {
	if len(e.out) == 0 {
		return nil
	}
	if err := e.writeInfoFrame(); err != nil {
		e.err = err
		return err
	}
	if _, err := e.w.Write(e.out); err != nil {
		e.err = err
		return err
	}
	e.audioSize += int64(len(e.out))
	if e.infoFrame && e.totalSamples == 0 {
		e.audioCRC = encoder.CRC16(e.audioCRC, e.out)
	}
	e.out = e.out[:0]
	return nil
}

// Flush writes all the frames encoded so far to the underlying writer
// without finishing the stream. This is useful for streaming: usually,
// a frame is written only after some following frames are encoded.
//
// The written samples that are less than one frame (1152 samples for
// MPEG-1 and 576 samples for MPEG-2 and MPEG-2.5) are not encoded and kept
// until the next Write.
//
// Note that Flush makes the quality a little worse if this is called
// frequently, as a frame cannot lend its unused space to the following
// frames (the bit reservoir) across Flush, and the encoder cannot see
// whether an attack follows the last frame. Also note that a decoder outputs
// the samples of a frame completely only after the next frame comes.
func (e *Encoder) Flush() error {
	if e.closed {
		return errors.New("mp3: flush of a closed Encoder")
	}
	if e.err != nil {
		return e.err
	}
	e.out = e.enc.Flush(e.out[:0])
	return e.flushOutput()
}

// Close finishes the MP3 stream and writes all the remaining data to the
// underlying writer.
//
// Close doesn't close the underlying writer.
//
// Silence is appended to the end of the stream so that all the written
// samples can be decoded: the decoded stream is delayed (1057 samples), and
// the stream consists of frames (1152 samples for MPEG-1 and 576 samples for
// MPEG-2 and MPEG-2.5). The stream has at least two frames.
//
// If nothing is written to the Encoder, Close writes nothing.
func (e *Encoder) Close() error {
	if e.closed {
		return nil
	}
	e.closed = true
	if e.err != nil {
		return e.err
	}
	if e.hasHalf {
		// Complete the last value.
		e.hasHalf = false
		e.pending = append(e.pending, float32(int16(e.half))/32768)
		e.written++
		if err := e.encodePending(); err != nil {
			return err
		}
	}
	if e.written == 0 {
		return nil
	}

	// Encode the remaining data and silence for the delay.
	for n := e.streamFrames(e.written); e.frames < n; {
		for len(e.pending) < e.frameLen {
			e.pending = append(e.pending, 0)
		}
		if err := e.encodePending(); err != nil {
			return err
		}
	}

	e.out = e.enc.Flush(e.out[:0])
	if err := e.flushOutput(); err != nil {
		return err
	}
	if err := e.rewriteInfoFrame(); err != nil {
		e.err = err
		return err
	}
	if e.totalSamples > 0 && e.samples() != e.totalSamples {
		e.err = fmt.Errorf("mp3: the number of the written samples (%d) is different from EncoderOptions.TotalSamples (%d)", e.samples(), e.totalSamples)
		return e.err
	}
	return nil
}
