# go-mp3

[![Go Reference](https://pkg.go.dev/badge/github.com/shibukawa/go-mp3.svg)](https://pkg.go.dev/github.com/shibukawa/go-mp3)

> This is a fork of [hajimehoshi/go-mp3](https://github.com/hajimehoshi/go-mp3). The original repository is archived and no longer maintained, so the development continues here.
>
> Many thanks to [Hajime Hoshi](https://github.com/hajimehoshi) and all the contributors of the original project. This fork is built entirely on their work.

An MP3 decoder in pure Go based on [PDMP3](https://github.com/technosaurus/PDMP3), and an MP3 encoder.

```sh
go get github.com/shibukawa/go-mp3
```

This fork adds the following to the original:

* An MP3 encoder with a psychoacoustic model ([Encoder](#encoder))
* SIMD implementations for the decoder and the encoder ([SIMD](#simd))
* Decoder features: the number of the channels, mono output, gapless decoding, `float32` output, MPEG-2.5, free format streams and robustness to tags and broken data ([Decoder](#decoder))
* A fix for the frame size of MPEG-2 streams with padding

The original author's slide about the decoder: [Slide at golang.tokyo #11](https://docs.google.com/presentation/d/e/2PACX-1vTTXf-LWNRvMVGQ7GI4Wh8EKohot_9CMtlF4dswpYGpuYKOek5NeNP-_QZnNcRFZp9Cwm0pCcykjqDN/pub?start=false&loop=false&delayms=3000)

## Decoder

`mp3.NewDecoder` creates a decoder that reads an MP3 stream (MPEG-1/2/2.5 Audio Layer III) and outputs 16bit little endian PCM. The decoded stream is always 2 channels for compatibility with the original, even if the source is single channel.

`mp3.NewDecoderWithOptions` accepts options:

```go
d, err := mp3.NewDecoderWithOptions(r, &mp3.DecoderOptions{
	// The decoded stream has the same number of the channels as the source.
	KeepChannelCount: true,
})
if err != nil {
	return err
}
fmt.Println(d.SampleRate(), d.ChannelCount())

// Read reads 16bit little endian integers, and ReadFloat32 reads float32 in [-1, 1].
buf := make([]float32, 4096)
for {
	n, err := d.ReadFloat32(buf)
	process(buf[:n])
	if err == io.EOF {
		break
	}
	if err != nil {
		return err
	}
}
```

* `Decoder.ChannelCount` returns the number of the channels of the source (1 or 2).
* `DecoderOptions.Mono` makes the decoded stream single channel (a stereo source is mixed down), and `DecoderOptions.KeepChannelCount` makes the decoded stream have the same number of the channels as the source.
* **Gapless decoding**: an MP3 stream has extra samples at its head (the delay of the encoder and the decoder) and its end (the padding to fill the last frame). If the first frame is an Info frame (a.k.a. a Xing header or a LAME tag) that records them, the decoder removes them, so the decoded stream has exactly the same number of the samples as the original. `DecoderOptions.KeepPadding` disables this. An Info frame itself is never decoded as audio.
* `Decoder.ReadFloat32` reads the decoded stream as `float32` instead of 16bit integers.
* MPEG-2.5 (8000, 11025 and 12000 Hz) and free format streams (bitrates that are not in the standard table) are supported.
* ID3v2 tags (including ones with a footer, multiple ones and ones in the middle of the stream), ID3v1 tags and APE tags are skipped.
* Broken data is skipped and decoding continues from the next frame header that is followed by another frame. A frame that cannot be decoded, e.g. a frame whose main data is in lost frames, is decoded as silence instead of stopping the stream with an error. Only errors of the underlying reader are returned.

## Encoder

`mp3.NewEncoder` creates an encoder that accepts 16bit little endian PCM (interleaved if stereo) and writes an MP3 stream (MPEG-1/2/2.5 Audio Layer III).

```go
f, err := os.Create("out.mp3")
if err != nil {
	return err
}
defer f.Close()

e, err := mp3.NewEncoder(f, &mp3.EncoderOptions{
	SampleRate:   44100,
	ChannelCount: 2,
	Bitrate:      128000,
})
if err != nil {
	return err
}
if _, err := e.Write(pcm); err != nil {
	return err
}
// Close finishes the stream. Close doesn't close the underlying writer.
if err := e.Close(); err != nil {
	return err
}
```

See also [example/encode](example/encode).

`Encoder.WriteFloat32` accepts `float32` samples in [-1, 1] instead of 16bit integers. The values out of the range are clipped.

`Encoder.Flush` writes all the frames encoded so far without finishing the stream, which is useful for streaming. As the encoder can neither lend unused bits to the following frames (the bit reservoir) nor look ahead for attacks across `Flush`, calling this frequently makes the quality a little worse.

The features and the limitations of the encoder are:

* The bitrate is constant (CBR). The bit reservoir is used.
* The sample rates are 32000, 44100, 48000 (MPEG-1), 16000, 22050, 24000 (MPEG-2), 8000, 11025 and 12000 (MPEG-2.5).
* Stereo streams are encoded in joint stereo (middle/side stereo).
* A psychoacoustic model estimates the masking thresholds, and the quantization noise is shaped along them by scalefactors. Components that the model judges inaudible are not encoded unless there are enough bits.
* Short blocks are used at sharp attacks to suppress pre-echoes (block switching). Mixed blocks are not used. To choose the block type the encoder looks one frame ahead, so a frame is written one frame after its input is given. `Flush` and `Close` write it out. This doesn't change the delay of the stream.
* The decoded stream is delayed by 1057 samples (528 by the encoder and 529 by a decoder) unless a decoder removes the delay with an Info frame. ID3 tags are not written.

The psychoacoustic model is tuned only with objective measurements (the noise of each frequency band compared with LAME's), not with listening tests.

### Gapless

With `EncoderOptions.InfoFrame`, the encoder writes an Info frame at the head of the stream. This records the delay and the padding, and decoders that know this (this package's decoder, FFmpeg, mpg123, etc.) output exactly the same number of the samples as the input.

As an Info frame depends on the length of the stream, either of the following is required:

* The writer is `io.WriteSeeker` (e.g. `*os.File`). `Close` rewrites the Info frame.
* `EncoderOptions.TotalSamples` is specified. The Info frame is completed before the first frame is written, so the writer can be a plain `io.Writer` like a network connection.

```go
e, err := mp3.NewEncoder(w, &mp3.EncoderOptions{
	SampleRate:   44100,
	ChannelCount: 1,
	Bitrate:      64000,
	InfoFrame:    true,
	TotalSamples: int64(len(samples)), // The number of the samples per channel
})
```

The Info frame identifies the encoder as `LAME3.100` in its encoder name field. This is intentional: decoders like FFmpeg use the delay and the padding only when the name is one they know, and the meanings of the fields are the same as LAME's.

## SIMD

The hot loops of the decoder and the encoder are implemented with SIMD instructions in Go assembly: NEON on arm64 and SSE2 on amd64. The other architectures use the pure Go implementations, which return exactly the same results. Specify the build tag `purego` to use the pure Go implementations on any architectures.
