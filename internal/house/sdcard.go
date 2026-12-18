package house

import (
	"context"
	"errors"
	"time"

	"github.com/wizard815/omi-local/internal/audio"
	"github.com/wizard815/omi-local/internal/omi"
)

// SDBatch is a run of SD card records the phone read from the pendant. Seq is
// the pendant's own number for the first record, so a batch sent twice is
// taken once.
type SDBatch struct {
	Device string
	Seq    int64
	Codec  int
	Body   []byte
}

// IngestSD writes down audio the pendant kept on its SD card while the phone
// was away. It lands at the time it was heard, in its own conversations.
// It never starts an ask or a wake word: those were for then, not now.
// It returns how many seconds of audio it took.
func (h *House) IngestSD(ctx context.Context, person int64, b SDBatch) (int, error) {
	if b.Device == "" {
		return 0, errors.New("no device id")
	}
	recs, err := omi.ParseSD(b.Body)
	if err != nil {
		return 0, err
	}
	dup, err := h.DB.SeenBatch(ctx, b.Device+"#sd", b.Seq)
	if err != nil || dup {
		return 0, err
	}
	codec := b.Codec
	if codec == 0 {
		codec = omi.CodecOpusFS320
	}
	dec, err := audio.NewDecoder(codec, omi.FrameSamples)
	if err != nil {
		return 0, err
	}
	defer dec.Close()
	var cut audio.Cutter
	var pieces []audio.Piece
	var at, heard int64
	future := time.Now().Add(10 * time.Minute).Unix()
	for _, r := range recs {
		if r.At > future {
			continue // the pendant's clock is wrong
		}
		start := r.At*1000 - int64(len(r.Frames))*20
		// The record's second is rough: keep the frames back to back unless
		// there was a real gap (the pendant stopped recording).
		if at == 0 || abs(start-at) > 2000 {
			at = start
		}
		for _, f := range r.Frames {
			pcm, err := dec.Decode(f)
			if err != nil {
				pcm = make([]int16, omi.FrameSamples)
			}
			pieces = append(pieces, cut.Add(at, pcm)...)
			at += int64(len(pcm) / 16)
			heard += int64(len(pcm) / 16)
		}
	}
	pieces = append(pieces, cut.Flush()...)
	for _, p := range pieces {
		h.queue(job{person: person, device: b.Device, piece: p, old: true})
	}
	return int(heard / 1000), nil
}
