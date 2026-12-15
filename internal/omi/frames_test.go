package omi

import "testing"

func pkt(idx, part int, b ...byte) []byte {
	return append([]byte{byte(idx), byte(idx >> 8), byte(part)}, b...)
}

func TestOmi_ReassemblesFramesAndParts(t *testing.T) {
	var r Reassembler
	var got []Frame
	for _, p := range [][]byte{pkt(7, 0, 1, 2), pkt(8, 0, 3), pkt(9, 1, 4), pkt(10, 0, 5)} {
		f, err := r.Push(p)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, f...)
	}
	got = append(got, r.Flush()...)
	if len(got) != 3 || string(got[0].Data) != "\x01\x02" || string(got[1].Data) != "\x03\x04" || string(got[2].Data) != "\x05" {
		t.Fatalf("frames %+v", got)
	}
}

func TestOmi_GapCountsLostFrames(t *testing.T) {
	var r Reassembler
	r.Push(pkt(1, 0, 1))
	r.Push(pkt(2, 0, 2))
	f, _ := r.Push(pkt(5, 0, 5)) // 3 and 4 missing; pending (2) dropped
	lost := 0
	for _, x := range f {
		if x.Lost {
			lost++
		}
	}
	if lost != 3 || r.Lost != 3 {
		t.Fatalf("lost %d (%d), frames %+v", lost, r.Lost, f)
	}
	f, _ = r.Push(pkt(6, 0, 6))
	if len(f) != 1 || string(f[0].Data) != "\x05" {
		t.Fatalf("after gap %+v", f)
	}
}

func TestOmi_WrapsIndexAndWaitsForStart(t *testing.T) {
	var r Reassembler
	if f, _ := r.Push(pkt(3, 2, 9)); f != nil {
		t.Fatal("a continuation before any start must be skipped")
	}
	r.Push(pkt(0xffff, 0, 1))
	f, _ := r.Push(pkt(0, 0, 2))
	if len(f) != 1 || f[0].Lost {
		t.Fatalf("wrap %+v", f)
	}
	if _, err := r.Push([]byte{1}); err != ErrShort {
		t.Fatal("short packet must fail")
	}
}
