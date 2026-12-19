package omi

import (
	"bytes"
	"testing"
)

func TestOmi_SDRecordsParseLikeTheFirmwareWritesThem(t *testing.T) {
	var frames [][]byte
	for i := 0; i < 30; i++ {
		frames = append(frames, bytes.Repeat([]byte{byte(i + 1)}, 40+i%5))
	}
	start := int64(1797600000_000)
	b := SDRecords(start, frames)
	if len(b)%SDRecordBytes != 0 || len(b) < 2*SDRecordBytes {
		t.Fatalf("len %d", len(b))
	}
	// Left-over bytes after the last frame (the firmware doesn't clear them).
	last := b[len(b)-SDRecordBytes:]
	for i := 4 + 300; i < SDRecordBytes; i++ {
		if last[i] == 0 {
			last[i] = 0xEE
		}
	}
	recs, err := ParseSD(b)
	if err != nil {
		t.Fatal(err)
	}
	var got [][]byte
	for _, r := range recs {
		if r.At < start/1000 || r.At > start/1000+1 {
			t.Fatalf("at %d", r.At)
		}
		got = append(got, r.Frames...)
	}
	if len(got) < len(frames) {
		t.Fatalf("frames %d of %d", len(got), len(frames))
	}
	for i := range frames {
		if !bytes.Equal(got[i], frames[i]) {
			t.Fatalf("frame %d differs", i)
		}
	}
	if _, err := ParseSD(b[:100]); err != ErrSDLength {
		t.Fatal("short record taken")
	}
	// No clock: dropped.
	if r, _ := ParseSD(SDRecords(5000, frames[:3])); len(r) != 0 {
		t.Fatal("record with no clock kept")
	}
}
