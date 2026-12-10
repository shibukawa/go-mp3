// Copyright 2017 The go-mp3 Authors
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
)

// source is a buffered reader of an MP3 stream.
type source struct {
	reader io.Reader

	// buf[r:w] is the bytes that are read from reader but not consumed yet.
	buf  []byte
	r, w int

	// pos is the position of the next byte to consume.
	pos int64

	// err is the error that reader returned.
	err error
}

// minReadSize is the minimum size of the free space of the buffer when
// reading from the reader.
const minReadSize = 4096

// isSeekable reports whether the underlying reader is io.Seeker.
func (s *source) isSeekable() bool {
	_, ok := s.reader.(io.Seeker)
	return ok
}

// seekTo moves the position to the given one from the head of the stream.
func (s *source) seekTo(position int64) error {
	seeker, ok := s.reader.(io.Seeker)
	if !ok {
		return errors.New("mp3: source must be io.Seeker")
	}
	// The bytes in the buffer can be reused when seeking forward a little.
	if d := position - s.pos; d >= 0 && d <= int64(s.w-s.r) {
		s.r += int(d)
		s.pos = position
		return nil
	}
	s.r = 0
	s.w = 0
	s.err = nil
	n, err := seeker.Seek(position, io.SeekStart)
	if err != nil {
		return err
	}
	s.pos = n
	return nil
}

// fill reads from the reader until the buffer has n bytes or the reader
// returns an error.
func (s *source) fill(n int) {
	if s.w-s.r >= n || s.err != nil {
		return
	}
	if s.r > 0 {
		s.w = copy(s.buf, s.buf[s.r:s.w])
		s.r = 0
	}
	if len(s.buf) < n+minReadSize {
		buf := make([]byte, n+minReadSize)
		copy(buf, s.buf[:s.w])
		s.buf = buf
	}
	for empty := 0; s.w < n && s.err == nil; {
		// Call Read only once at a time instead of io.ReadFull so that this
		// doesn't wait for more bytes than needed.
		m, err := s.reader.Read(s.buf[s.w:])
		s.w += m
		if err != nil {
			s.err = err
			break
		}
		if m > 0 {
			empty = 0
			continue
		}
		empty++
		if empty >= 100 {
			s.err = io.ErrNoProgress
		}
	}
}

// ReadFull reads bytes and fills buf.
//
// ReadFull returns io.EOF if the stream ends before filling buf, even if
// some bytes are read.
func (s *source) ReadFull(buf []byte) (int, error) {
	s.fill(len(buf))
	n := copy(buf, s.buf[s.r:s.w])
	s.r += n
	s.pos += int64(n)
	if n < len(buf) {
		// Allow if all data can't be read. This is common.
		if s.err == io.ErrUnexpectedEOF {
			return n, io.EOF
		}
		return n, s.err
	}
	return n, nil
}

// peek returns the next n bytes without consuming them. The returned bytes
// are fewer than n if the stream ends. The returned bytes are valid until
// the next call of a function of source, and must not be modified.
func (s *source) peek(n int) ([]byte, error) {
	s.fill(n)
	if s.w-s.r < n {
		if s.err != io.EOF && s.err != io.ErrUnexpectedEOF {
			return nil, s.err
		}
		return s.buf[s.r:s.w], nil
	}
	return s.buf[s.r : s.r+n], nil
}

// skip consumes n bytes, and returns the number of the consumed bytes, which
// is less than n if the stream ends.
func (s *source) skip(n int64) (int64, error) {
	skipped := int64(0)
	for skipped < n {
		s.fill(1)
		c := int64(s.w - s.r)
		if c == 0 {
			if s.err != io.EOF && s.err != io.ErrUnexpectedEOF {
				return skipped, s.err
			}
			break
		}
		if c > n-skipped {
			c = n - skipped
		}
		s.r += int(c)
		s.pos += c
		skipped += c
	}
	return skipped, nil
}

// maxTagHeaderSize is the number of the bytes required to detect a tag and
// know its size.
const maxTagHeaderSize = 32

// tagSize returns the size of the tag that starts at the head of b, or 0 if
// b doesn't start with a tag. A tag is metadata that is not a part of the
// audio stream.
//
// b must have maxTagHeaderSize bytes unless the stream ends.
func tagSize(b []byte) int64 {
	// ID3v2: there can be multiple tags, and a tag can be at any place in
	// the stream.
	if len(b) >= 10 && string(b[:3]) == "ID3" && b[3] != 0xff && b[4] != 0xff &&
		b[6]&0x80 == 0 && b[7]&0x80 == 0 && b[8]&0x80 == 0 && b[9]&0x80 == 0 {
		size := int64(b[6])<<21 | int64(b[7])<<14 | int64(b[8])<<7 | int64(b[9])
		size += 10 // The header
		if b[5]&0x10 != 0 {
			size += 10 // The footer (ID3v2.4)
		}
		return size
	}

	// APEv2 or APEv1: a tag consists of an optional header, items and a
	// footer. The header and the footer are in the same format.
	if len(b) >= 32 && string(b[:8]) == "APETAGEX" {
		size := int64(b[12]) | int64(b[13])<<8 | int64(b[14])<<16 | int64(b[15])<<24
		flags := uint32(b[20]) | uint32(b[21])<<8 | uint32(b[22])<<16 | uint32(b[23])<<24
		const isHeader = 1 << 29
		if flags&isHeader != 0 {
			// The size includes the items and the footer.
			return 32 + size
		}
		// This is a footer: the items were already passed.
		return 32
	}

	// The enhanced tag of ID3v1, which precedes ID3v1.
	if len(b) >= 4 && string(b[:4]) == "TAG+" {
		return 227
	}

	// ID3v1
	if len(b) >= 3 && string(b[:3]) == "TAG" {
		return 128
	}

	return 0
}

// skipTags consumes tags at the current position.
func (s *source) skipTags() error {
	for {
		b, err := s.peek(maxTagHeaderSize)
		if err != nil {
			return err
		}
		size := tagSize(b)
		if size == 0 {
			return nil
		}
		if _, err := s.skip(size); err != nil {
			return err
		}
	}
}
