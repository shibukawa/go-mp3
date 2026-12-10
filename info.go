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
	"github.com/shibukawa/go-mp3/internal/frameheader"
)

// decoderDelay is the delay of a decoder in samples.
//
// An encoder records how many samples its own delay is in an Info frame.
// The delay of a decoder is not recorded, and is this value by convention.
const decoderDelay = 529

// infoFrame is the content of an Info frame (a.k.a. a Xing header or a LAME
// tag).
//
// An Info frame is a frame at the head of a stream that has information
// about the stream instead of audio data.
type infoFrame struct {
	// frames is the number of the frames in the stream except for the Info
	// frame, or -1 if this is not available.
	frames int64

	// hasPadding indicates whether delay and padding are available.
	hasPadding bool

	// delay is the number of the samples that the encoder added at the
	// head of the stream.
	delay int

	// padding is the number of the samples that the encoder added at the
	// end of the stream.
	padding int
}

// parseInfoFrame parses an Info frame. body is the content of the frame
// after the header h. parseInfoFrame returns nil if the frame is not an
// Info frame.
func parseInfoFrame(h frameheader.FrameHeader, body []byte) *infoFrame {
	// The tag is put just after the side information, which is filled with
	// zeros.
	offset := h.SideInfoSize()
	if len(body) < offset+8 {
		return nil
	}
	if tag := string(body[offset : offset+4]); tag != "Xing" && tag != "Info" {
		// The header by Fraunhofer encoders is at a fixed position.
		// This doesn't have information for trimming.
		const vbriOffset = 32
		if len(body) >= vbriOffset+4 && string(body[vbriOffset:vbriOffset+4]) == "VBRI" {
			return &infoFrame{frames: -1}
		}
		return nil
	}

	be32 := func(b []byte) uint32 {
		return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	}

	info := &infoFrame{frames: -1}
	b := body[offset+4:]
	flags := be32(b)
	b = b[4:]
	if flags&0x1 != 0 { // The number of the frames
		if len(b) < 4 {
			return info
		}
		info.frames = int64(be32(b))
		b = b[4:]
	}
	if flags&0x2 != 0 { // The size of the stream
		if len(b) < 4 {
			return info
		}
		b = b[4:]
	}
	if flags&0x4 != 0 { // The table of contents
		if len(b) < 100 {
			return info
		}
		b = b[100:]
	}
	if flags&0x8 != 0 { // The quality
		if len(b) < 4 {
			return info
		}
		b = b[4:]
	}

	// The extension by LAME follows. This starts with the name and the
	// version of the encoder like "LAME3.100". If there is no extension, the
	// rest is usually filled with zeros.
	if len(b) < 24 {
		return info
	}
	for _, c := range b[:4] {
		if c < 0x20 || c > 0x7e {
			return info
		}
	}
	info.hasPadding = true
	info.delay = int(b[21])<<4 | int(b[22])>>4
	info.padding = int(b[22]&0xf)<<8 | int(b[23])
	return info
}
