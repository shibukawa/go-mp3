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

// The encode command decodes an MP3 file and encodes it again with the given
// bitrate.
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/shibukawa/go-mp3"
)

var (
	flagInput   = flag.String("i", "../classic.mp3", "input MP3 file")
	flagOutput  = flag.String("o", "out.mp3", "output MP3 file")
	flagBitrate = flag.Int("bitrate", 128000, "bitrate in bits per second")
)

func run() error {
	in, err := os.Open(*flagInput)
	if err != nil {
		return err
	}
	defer in.Close()

	// The decoded stream is 16bit little endian, and has the same number of
	// the channels as the input with KeepChannelCount. This is the same
	// format as what the encoder accepts.
	d, err := mp3.NewDecoderWithOptions(in, &mp3.DecoderOptions{
		KeepChannelCount: true,
	})
	if err != nil {
		return err
	}

	out, err := os.Create(*flagOutput)
	if err != nil {
		return err
	}
	defer out.Close()

	e, err := mp3.NewEncoder(out, &mp3.EncoderOptions{
		SampleRate:   d.SampleRate(),
		ChannelCount: d.ChannelCount(),
		Bitrate:      *flagBitrate,
		// Record the length of the stream so that decoders can remove
		// the padding. This requires that the writer is io.WriteSeeker.
		InfoFrame: true,
	})
	if err != nil {
		return err
	}
	n, err := io.Copy(e, d)
	if err != nil {
		return err
	}
	// Close finishes the stream. This doesn't close the underlying file.
	if err := e.Close(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}

	fmt.Printf("Encoded %d[bytes] of PCM to %s\n", n, *flagOutput)
	return nil
}

func main() {
	flag.Parse()
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
