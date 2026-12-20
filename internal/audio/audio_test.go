package audio

import (
	"math"
	"testing"
)

func tone(ms int, amp float64) []int16 {
	out := make([]int16, ms*16)
	for i := range out {
		out[i] = int16(amp * math.Sin(2*math.Pi*220*float64(i)/16000))
	}
	return out
}

func TestAudio_OpusRoundTrip(t *testing.T) {
	en, err := NewEncoder()
	if err != nil {
		t.Fatal(err)
	}
	defer en.Close()
	de, err := NewDecoder(21, 320)
	if err != nil {
		t.Fatal(err)
	}
	defer de.Close()
	src := tone(400, 8000)
	var got []int16
	for i := 0; i+320 <= len(src); i += 320 {
		b, err := en.Encode(src[i : i+320])
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := de.Decode(b)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, pcm...)
	}
	lost, _ := de.Decode(nil)
	if len(got) != len(src) || len(lost) != 320 {
		t.Fatalf("decoded %d of %d samples, lost frame %d", len(got), len(src), len(lost))
	}
	if r := RMS(got[1600:]); r < 3000 {
		t.Fatalf("decoded tone too quiet: %v", r)
	}
	if _, err := NewDecoder(99, 320); err == nil {
		t.Fatal("unknown codec must be refused")
	}
}

func TestAudio_CutterFindsSpeechAndPauses(t *testing.T) {
	c := &Cutter{}
	var pcm []int16
	pcm = append(pcm, tone(1000, 20)...)   // room
	pcm = append(pcm, tone(2000, 6000)...) // talk
	pcm = append(pcm, tone(1500, 20)...)   // pause
	pcm = append(pcm, tone(200, 6000)...)  // a cough: too short to keep
	pcm = append(pcm, tone(1500, 20)...)
	got := c.Add(1_000_000, pcm)
	got = append(got, c.Flush()...)
	if len(got) != 1 {
		t.Fatalf("pieces %d", len(got))
	}
	p := got[0]
	if p.Start < 1_000_900 || p.Start > 1_001_100 || p.Voiced < 1900 {
		t.Fatalf("piece %d..%d voiced %d", p.Start, p.End, p.Voiced)
	}
	if len(WAV(p.PCM)) != 44+2*len(p.PCM) {
		t.Fatal("wav size")
	}
}

func TestAudio_CutterCutsLongTalkAndTimeJumps(t *testing.T) {
	c := &Cutter{MaxPiece: 5000}
	got := c.Add(0, tone(12000, 6000))
	if len(got) != 2 {
		t.Fatalf("long talk: %d pieces", len(got))
	}
	// a jump of a minute (upload from the spool) ends the open piece
	got = c.Add(60_000, tone(100, 6000))
	if len(got) != 1 || got[0].End > 12_100 {
		t.Fatalf("jump: %+v", got)
	}
}
