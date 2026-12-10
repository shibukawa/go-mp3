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

package frameheader_test

import (
	"testing"

	. "github.com/shibukawa/go-mp3/internal/frameheader"
)

func TestFrameSize(t *testing.T) {
	cases := []struct {
		header FrameHeader
		want   int
	}{
		// MPEG1, 128kbps, 44100Hz: 144 * 128000 / 44100 = 417.96
		{0xfffb9000, 417},
		{0xfffb9200, 418},
		// MPEG1, 320kbps, 48000Hz
		{0xfffbe400, 960},
		// MPEG2, 32kbps, 22050Hz: 72 * 32000 / 22050 = 104.49
		{0xfff34000, 104},
		{0xfff34200, 105},
		// MPEG2, 64kbps, 22050Hz: 72 * 64000 / 22050 = 208.98
		{0xfff38000, 208},
		{0xfff38200, 209},
		// MPEG2, 160kbps, 16000Hz
		{0xfff3e800, 720},
	}
	for _, c := range cases {
		if !c.header.IsValid() {
			t.Errorf("%#08x: the header must be valid", uint32(c.header))
		}
		got, err := c.header.FrameSize()
		if err != nil {
			t.Errorf("%#08x: FrameSize() returned an error: %v", uint32(c.header), err)
			continue
		}
		if got != c.want {
			t.Errorf("%#08x: FrameSize() = %d, want %d", uint32(c.header), got, c.want)
		}
	}
}
