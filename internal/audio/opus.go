// Package audio turns pendant frames into 16 kHz PCM, finds speech in it and
// writes WAV for Argos. Opus goes through the system libopus (the firmware
// uses Opus's CELT mode, which pure-Go decoders don't handle).
package audio

/*
#cgo LDFLAGS: -l:libopus.so.0
#include <stdint.h>
#include <stdlib.h>
typedef struct OpusDecoder OpusDecoder;
typedef struct OpusEncoder OpusEncoder;
OpusDecoder *opus_decoder_create(int32_t Fs, int channels, int *error);
int opus_decode(OpusDecoder *st, const unsigned char *data, int32_t len, int16_t *pcm, int frame_size, int decode_fec);
void opus_decoder_destroy(OpusDecoder *st);
OpusEncoder *opus_encoder_create(int32_t Fs, int channels, int application, int *error);
int32_t opus_encode(OpusEncoder *st, const int16_t *pcm, int frame_size, unsigned char *data, int32_t max_data_bytes);
void opus_encoder_destroy(OpusEncoder *st);
*/
import "C"

import (
	"fmt"
	"unsafe"
)

const maxFrame = 5760 // 120 ms at 48 kHz, the most Opus ever returns

// Decoder turns one codec frame into PCM samples. A nil frame means "lost":
// the decoder fills the gap (Opus conceals it, PCM gives silence).
type Decoder interface {
	Decode(frame []byte) ([]int16, error)
	Close()
}

// NewDecoder picks the decoder for a pendant codec id.
func NewDecoder(codec int, frameSamples int) (Decoder, error) {
	switch codec {
	case 20, 21:
		return NewOpus(frameSamples)
	case 1:
		return &pcm8{n: frameSamples}, nil
	}
	return nil, fmt.Errorf("codec %d is not supported (Opus 20/21 or PCM 1)", codec)
}

type opusDec struct {
	st *C.OpusDecoder
	n  int
}

// NewOpus makes a 16 kHz mono Opus decoder. frameSamples is used for lost
// frames (320 for the firmware's 20 ms frames).
func NewOpus(frameSamples int) (Decoder, error) {
	var e C.int
	st := C.opus_decoder_create(16000, 1, &e)
	if st == nil || e != 0 {
		return nil, fmt.Errorf("opus decoder: error %d", int(e))
	}
	if frameSamples <= 0 {
		frameSamples = 320
	}
	return &opusDec{st: st, n: frameSamples}, nil
}

func (d *opusDec) Decode(frame []byte) ([]int16, error) {
	pcm := make([]int16, maxFrame)
	var n C.int
	if len(frame) == 0 {
		n = C.opus_decode(d.st, nil, 0, (*C.int16_t)(unsafe.Pointer(&pcm[0])), C.int(d.n), 0)
	} else {
		n = C.opus_decode(d.st, (*C.uchar)(unsafe.Pointer(&frame[0])), C.int32_t(len(frame)),
			(*C.int16_t)(unsafe.Pointer(&pcm[0])), maxFrame, 0)
	}
	if n < 0 {
		return make([]int16, d.n), fmt.Errorf("opus decode: error %d", int(n))
	}
	return pcm[:int(n)], nil
}

func (d *opusDec) Close() {
	if d.st != nil {
		C.opus_decoder_destroy(d.st)
		d.st = nil
	}
}

// pcm8 is the old firmware's raw 8 kHz 16-bit PCM, doubled up to 16 kHz.
type pcm8 struct{ n int }

func (p *pcm8) Decode(frame []byte) ([]int16, error) {
	if len(frame) == 0 {
		return make([]int16, p.n), nil
	}
	out := make([]int16, 0, len(frame))
	for i := 0; i+1 < len(frame); i += 2 {
		s := int16(uint16(frame[i]) | uint16(frame[i+1])<<8)
		out = append(out, s, s)
	}
	return out, nil
}
func (p *pcm8) Close() {}

// Encoder makes Opus frames like the pendant does. Used by the fake pendant
// in tests and the demo.
type Encoder struct{ st *C.OpusEncoder }

func NewEncoder() (*Encoder, error) {
	var e C.int
	st := C.opus_encoder_create(16000, 1, 2051 /* RESTRICTED_LOWDELAY */, &e)
	if st == nil || e != 0 {
		return nil, fmt.Errorf("opus encoder: error %d", int(e))
	}
	return &Encoder{st: st}, nil
}

// Encode takes exactly 320 samples.
func (en *Encoder) Encode(pcm []int16) ([]byte, error) {
	out := make([]byte, 400)
	n := C.opus_encode(en.st, (*C.int16_t)(unsafe.Pointer(&pcm[0])), C.int(len(pcm)),
		(*C.uchar)(unsafe.Pointer(&out[0])), C.int32_t(len(out)))
	if n < 0 {
		return nil, fmt.Errorf("opus encode: error %d", int(n))
	}
	return out[:int(n)], nil
}

func (en *Encoder) Close() {
	if en.st != nil {
		C.opus_encoder_destroy(en.st)
		en.st = nil
	}
}
