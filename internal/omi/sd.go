package omi

import (
	"encoding/binary"
	"errors"
)

// SD card storage of the stock CV1 firmware (3.0.21): while no phone is
// connected the pendant keeps its Opus frames on the SD card in a ring of
// fixed records. The phone reads them over the storage service and sends the
// records on as they are.
//
// One record is 444 bytes: the UTC second it was written (4 bytes, big
// endian), then 440 bytes of frames, each a length byte and the frame. A zero
// length, or a length that runs past the record, ends it (the rest is left
// over from the record before).
const (
	ServiceSD      = ServiceStorage
	CharSDControl  = "30295781-4301-eabd-2904-2849adfeae43" // write commands; notifies info, data, done
	CharSDStatus   = "30295782-4301-eabd-2904-2849adfeae43" // read: used bytes, unread records, free bytes, clock set
	SDRecordBytes  = 444
	sdFrameBytes   = 440
	sdOldestSecond = 1700000000 // the firmware won't record before its clock is set
)

// SDRecord is one record's frames and when the pendant wrote it.
type SDRecord struct {
	At     int64 // unix seconds, about when the last frame was heard
	Frames [][]byte
}

var ErrSDLength = errors.New("SD records come in 444-byte pieces")

// ParseSD splits records. Records with no clock are dropped.
func ParseSD(b []byte) ([]SDRecord, error) {
	if len(b)%SDRecordBytes != 0 {
		return nil, ErrSDLength
	}
	var out []SDRecord
	for i := 0; i < len(b); i += SDRecordBytes {
		r := b[i : i+SDRecordBytes]
		at := int64(binary.BigEndian.Uint32(r))
		body := r[4:]
		var frames [][]byte
		for pos := 0; pos < sdFrameBytes; {
			n := int(body[pos])
			if n == 0 || pos+1+n > sdFrameBytes {
				break
			}
			frames = append(frames, append([]byte(nil), body[pos+1:pos+1+n]...))
			pos += 1 + n
		}
		if at < sdOldestSecond || len(frames) == 0 {
			continue
		}
		out = append(out, SDRecord{At: at, Frames: frames})
	}
	return out, nil
}

// SDRecords packs 20 ms frames heard from startMs into records the way the
// firmware does, each stamped with the second it filled (tests and the demo).
func SDRecords(startMs int64, frames [][]byte) []byte {
	var out []byte
	rec := make([]byte, SDRecordBytes)
	pos, n := 0, 0
	flush := func() {
		binary.BigEndian.PutUint32(rec, uint32((startMs+int64(n)*20)/1000))
		out = append(out, rec...)
		rec = make([]byte, SDRecordBytes)
		pos = 0
	}
	for _, f := range frames {
		if pos+1+len(f) > sdFrameBytes-1 {
			flush()
		}
		rec[4+pos] = byte(len(f))
		copy(rec[5+pos:], f)
		pos += 1 + len(f)
		n++
	}
	if pos > 0 {
		flush()
	}
	return out
}
