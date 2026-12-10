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
* A fix for the frame size of MPEG-2 streams with padding

The original author's slide about the decoder: [Slide at golang.tokyo #11](https://docs.google.com/presentation/d/e/2PACX-1vTTXf-LWNRvMVGQ7GI4Wh8EKohot_9CMtlF4dswpYGpuYKOek5NeNP-_QZnNcRFZp9Cwm0pCcykjqDN/pub?start=false&loop=false&delayms=3000)

## Encoder

`mp3.NewEncoder` creates an encoder that accepts 16bit little endian PCM (interleaved if stereo) and writes an MP3 stream (MPEG-1/2 Audio Layer III).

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

The features and the limitations of the encoder are:

* The bitrate is constant (CBR). The bit reservoir is used.
* The sample rates are 32000, 44100, 48000 (MPEG-1), 16000, 22050 and 24000 (MPEG-2). MPEG-2.5 is not supported.
* Stereo streams are encoded in joint stereo (middle/side stereo).
* A psychoacoustic model estimates the masking thresholds, and the quantization noise is shaped along them by scalefactors. Components that the model judges inaudible are not encoded unless there are enough bits.
* Only long blocks are used. As there is no block switching, pre-echoes at sharp attacks are not suppressed as well as full-featured encoders like LAME do.
* The decoded stream is delayed by 1057 samples, and tags (ID3, Xing, etc.) are not written.

The psychoacoustic model is tuned only with objective measurements (the noise of each frequency band compared with LAME's), not with listening tests.

## SIMD

The hot loops of the decoder and the encoder are implemented with SIMD instructions in Go assembly: NEON on arm64 and SSE2 on amd64. The other architectures use the pure Go implementations, which return exactly the same results. Specify the build tag `purego` to use the pure Go implementations on any architectures.
