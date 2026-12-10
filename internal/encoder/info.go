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
	"github.com/shibukawa/go-mp3/internal/consts"
)

// DecoderDelay is the number of the samples by which a decoder delays
// a stream. This is the value that decoders suppose by convention.
const DecoderDelay = 529

// EncoderDelay is the number of the samples by which the encoder delays
// a stream.
const EncoderDelay = Delay - DecoderDelay

// infoEncoderName is the name and the version of the encoder in an Info
// frame. This must be 9 bytes.
const infoEncoderName = "LAME3.100"

const (
	// infoTagSize is the size in bytes of the content of an Info frame
	// without the extension: the tag, the flags, the number of the frames,
	// the size of the stream, the table of contents and the quality.
	infoTagSize = 4 + 4 + 4 + 4 + 100 + 4

	// infoExtensionSize is the size in bytes of the extension by LAME.
	infoExtensionSize = 36
)

// Info is the information about a stream to record in an Info frame.
type Info struct {
	// Frames is the number of the frames in the stream except for the Info
	// frame.
	Frames int64

	// Samples is the number of the samples per channel of the original
	// stream, i.e. without the delay and the padding.
	Samples int64

	// MusicCRC is CRC-16 of the frames in the stream except for the Info
	// frame. This can be 0 if this is not available.
	MusicCRC uint16
}

// infoBitrateIndex returns the bitrate index of an Info frame. The bitrate
// of an Info frame is higher than the others when a frame is too small to
// have the information.
func (e *Encoder) infoBitrateIndex() int {
	bitrates := versionBitrates(e.version)
	need := headerSize + e.sideInfoSize + infoTagSize + infoExtensionSize
	for i := e.brIndex; i < len(bitrates); i++ {
		if (144*bitrates[i]>>uint(e.lsf))/e.sampleRate >= need {
			return i
		}
	}
	return len(bitrates) - 1
}

// InfoFrameSize returns the size of an Info frame in bytes.
func (e *Encoder) InfoFrameSize() int {
	return (144 * versionBitrates(e.version)[e.infoBitrateIndex()] >> uint(e.lsf)) / e.sampleRate
}

// AppendInfoFrame appends an Info frame to dst.
//
// An Info frame (a.k.a. a Xing header or a LAME tag) is a frame at the head
// of a stream that has the information about the stream instead of audio
// data. Decoders that don't know this decode this as a silent frame. With
// the delay of the encoder and the padding in this, decoders can remove the
// samples that don't exist in the original stream.
//
// info can be nil for a placeholder that is overwritten later.
func (e *Encoder) AppendInfoFrame(dst []byte, info *Info) []byte {
	if info == nil {
		info = &Info{}
	}

	mode := consts.ModeSingleChannel
	if e.nch == 2 {
		mode = consts.ModeJointStereo
	}
	e.w.Reset()
	e.writeHeaderBits(e.infoBitrateIndex(), 0, mode, 0)
	start := len(dst)
	dst = append(dst, e.w.Bytes()...)
	e.w.Reset()

	// The side information is filled with zeros.
	dst = append(dst, make([]byte, e.sideInfoSize)...)

	be32 := func(v int64) {
		if v > 0xffffffff {
			v = 0xffffffff
		}
		dst = append(dst, byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
	}

	size := e.StreamSize(info.Frames) + int64(e.InfoFrameSize())

	// "Info" means a constant bitrate while "Xing" means a variable one.
	dst = append(dst, "Info"...)
	be32(0xf) // Flags: all the following four fields exist.
	be32(info.Frames)
	be32(size)
	// The table of contents: the positions in 1/256 of the stream for each
	// percent of the time.
	for i := 0; i < 100; i++ {
		dst = append(dst, byte(i*256/100))
	}
	be32(0) // Quality

	// The extension by LAME.
	padding := info.Frames*int64(e.SamplesPerFrame()) - EncoderDelay - info.Samples
	if padding < 0 {
		padding = 0
	}
	if padding > 0xfff {
		padding = 0xfff
	}
	if info.Frames == 0 {
		padding = 0
	}
	delay := int64(EncoderDelay)
	kbps := e.bitrate / 1000
	if kbps > 255 {
		kbps = 255
	}
	misc := 0
	if e.nch == 2 {
		misc |= 3 << 2 // Joint stereo
	}
	switch {
	case e.sampleRate == 44100:
		misc |= 1 << 6
	case e.sampleRate == 48000:
		misc |= 2 << 6
	}

	dst = append(dst, infoEncoderName...)
	dst = append(dst, 0x01)       // The revision of the tag (0) and the method (1: CBR)
	dst = append(dst, 0)          // Lowpass filter (unknown)
	dst = append(dst, 0, 0, 0, 0) // Peak signal amplitude (unknown)
	dst = append(dst, 0, 0, 0, 0) // Replay gains (not set)
	dst = append(dst, 0)          // Encoding flags and ATH type
	dst = append(dst, byte(kbps)) // Bitrate
	dst = append(dst, byte(delay>>4), byte(delay<<4)|byte(padding>>8), byte(padding))
	dst = append(dst, byte(misc))
	dst = append(dst, 0)    // MP3 gain
	dst = append(dst, 0, 0) // Preset and surround information
	be32(size)              // The size of the stream
	dst = append(dst, byte(info.MusicCRC>>8), byte(info.MusicCRC))
	// CRC-16 of the frame before this field.
	crc := CRC16(0, dst[start:])
	dst = append(dst, byte(crc>>8), byte(crc))

	// The rest of the frame is filled with zeros.
	if n := start + e.InfoFrameSize() - len(dst); n > 0 {
		dst = append(dst, make([]byte, n)...)
	}
	return dst
}

var crc16Table = func() (t [256]uint16) {
	for i := range t {
		c := uint16(i)
		for j := 0; j < 8; j++ {
			if c&1 != 0 {
				c = c>>1 ^ 0xa001
			} else {
				c >>= 1
			}
		}
		t[i] = c
	}
	return
}()

// CRC16 updates CRC-16 (the polynomial is 0x8005 and the bits are reflected)
// with the data. The initial value is 0.
func CRC16(crc uint16, data []byte) uint16 {
	for _, b := range data {
		crc = crc>>8 ^ crc16Table[byte(crc)^b]
	}
	return crc
}
