// Package omi speaks the stock Omi pendant's Bluetooth protocol: the UUIDs,
// the codec ids, the button codes and the audio packet framing. Nothing here
// talks Bluetooth; the phone app does that and sends the raw packets on.
package omi

import "errors"

// Bluetooth LE services and characteristics of the stock firmware.
const (
	ServiceAudio     = "19b10000-e8f2-537e-4f6c-d104768a1214"
	CharAudioData    = "19b10001-e8f2-537e-4f6c-d104768a1214" // notify: [idx lo, idx hi, part] + bytes
	CharAudioCodec   = "19b10002-e8f2-537e-4f6c-d104768a1214" // read: codec id
	ServiceSettings  = "19b10010-e8f2-537e-4f6c-d104768a1214"
	CharMicGain      = "19b10012-e8f2-537e-4f6c-d104768a1214"
	CharMute         = "19b10015-e8f2-537e-4f6c-d104768a1214"
	ServiceTimeSync  = "19b10030-e8f2-537e-4f6c-d104768a1214"
	CharTimeSyncW    = "19b10031-e8f2-537e-4f6c-d104768a1214"
	ServiceButton    = "23ba7924-0000-1000-7450-346eac492e92"
	CharButton       = "23ba7925-0000-1000-7450-346eac492e92"
	ServiceBattery   = "0000180f-0000-1000-8000-00805f9b34fb"
	CharBatteryLevel = "00002a19-0000-1000-8000-00805f9b34fb"
	ServiceStorage   = "30295780-4301-eabd-2904-2849adfeae43"
)

// Codec ids read from CharAudioCodec.
const (
	CodecPCM8      = 1
	CodecOpus      = 20
	CodecOpusFS320 = 21 // what current firmware sends: 16 kHz, 20 ms frames
)

// Button codes notified on CharButton.
const (
	ButtonTap       = 1
	ButtonDoubleTap = 2
	ButtonLongPress = 3
	ButtonPress     = 4
	ButtonRelease   = 5
)

// SampleRate is what the server decodes every codec to.
const SampleRate = 16000

// FrameSamples is one Opus frame at 16 kHz (20 ms).
const FrameSamples = 320

// Frame is one whole codec frame. Lost frames come back as Lost=true with no
// bytes, one per missing packet, so the timeline keeps its length.
type Frame struct {
	Data []byte
	Lost bool
}

// ErrShort means a packet had no header.
var ErrShort = errors.New("packet shorter than its 3-byte header")

// Reassembler rebuilds frames from notifications the way the stock app does:
// a part number of 0 starts a frame, higher part numbers continue it, and a
// skipped packet index drops the half-built frame.
type Reassembler struct {
	started bool
	last    int // last packet index
	part    int
	pending []byte
	Lost    int // frames given up so far
}

// Push takes one notification and returns the frames it finished.
func (r *Reassembler) Push(p []byte) ([]Frame, error) {
	if len(p) < 3 {
		return nil, ErrShort
	}
	idx := int(p[0]) | int(p[1])<<8
	part := int(p[2])
	body := append([]byte(nil), p[3:]...)
	var out []Frame
	if !r.started {
		if part != 0 {
			return nil, nil // wait for a frame start
		}
		r.started, r.last, r.part, r.pending = true, idx, 0, body
		return nil, nil
	}
	want := (r.last + 1) & 0xffff
	if idx != want || (part != 0 && part != r.part+1) {
		gap := (idx - want) & 0xffff // packets never seen
		if gap > 500 {               // a restart we can't place
			gap = 0
		}
		gap++ // and the half-built frame, which is dropped
		for i := 0; i < gap; i++ {
			out = append(out, Frame{Lost: true})
		}
		r.Lost += gap
		if part != 0 {
			r.started, r.pending = false, nil
			return out, nil
		}
		r.last, r.part, r.pending = idx, 0, body
		return out, nil
	}
	if part == 0 {
		out = append(out, Frame{Data: r.pending})
		r.pending = body
	} else {
		r.pending = append(r.pending, body...)
	}
	r.last, r.part = idx, part
	return out, nil
}

// Flush returns the half-built frame at the end of a stream.
func (r *Reassembler) Flush() []Frame {
	if !r.started || len(r.pending) == 0 {
		return nil
	}
	f := Frame{Data: r.pending}
	r.started, r.pending = false, nil
	return []Frame{f}
}
