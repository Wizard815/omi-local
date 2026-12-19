package house

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/wizard815/omi-local/internal/store"
)

// Voices: each piece of speech gets a voice print from Argos's speaker model.
// A print close to one of the person's known voices gets that voice's label;
// otherwise it starts "Voice N". The person names voices on the page ("This
// is me", "Ana"). Voices belong to the person whose pendant heard them and
// are never compared across people.

const minVoiceMs = 1500 // shorter pieces don't give a steady print

func (h *House) voiceMatch() float64 {
	if h.Cfg.VoiceMatch > 0 {
		return h.Cfg.VoiceMatch
	}
	return 0.75
}

// labelVoice finds or starts the voice for a piece and saves it on the piece.
func (h *House) labelVoice(ctx context.Context, person int64, device string, start, end int64, wav []byte) {
	if h.Argos.Voice == "" || end-start < minVoiceMs {
		return
	}
	vec, err := h.Argos.SpeakerEmbed(ctx, wav)
	if err != nil || len(vec) == 0 {
		if err != nil {
			log.Printf("omi: voice print: %v", err)
		}
		return
	}
	h.voiceMu.Lock() // two pieces at once mustn't both start "Voice 3"
	defer h.voiceMu.Unlock()
	var id int64
	if h.Training(ctx, person, start) {
		id, err = h.trainMe(ctx, person, vec)
	} else {
		id, err = h.matchVoice(ctx, person, vec)
	}
	if err != nil {
		log.Printf("omi: voice: %v", err)
		return
	}
	h.DB.SetVoiceAt(ctx, person, device, start, id)
}

func (h *House) matchVoice(ctx context.Context, person int64, vec []float32) (int64, error) {
	voices, err := h.DB.Voices(ctx, person)
	if err != nil {
		return 0, err
	}
	var best *store.Voice
	var bestScore float64
	for i := range voices {
		if s := store.Cosine(voices[i].Vec, vec); s > bestScore {
			best, bestScore = &voices[i], s
		}
	}
	if best != nil && bestScore >= h.voiceMatch() {
		return best.ID, h.DB.HeardVoice(ctx, *best, vec)
	}
	return h.DB.AddVoice(ctx, person, fmt.Sprintf("Voice %d", len(voices)+1), vec)
}

// voiceNames maps the person's voice ids to their names ("me" shows as "Me"
// unless renamed).
func (h *House) voiceNames(ctx context.Context, person int64) map[int64]string {
	if h.Argos == nil || h.Argos.Voice == "" {
		return nil
	}
	voices, _ := h.DB.Voices(ctx, person)
	out := map[int64]string{}
	for _, v := range voices {
		out[v.ID] = v.Name
	}
	return out
}

// NearbyTitle marks a conversation the wearer never spoke in (Only mine on).
const NearbyTitle = "Nearby talk"

// wearer says which voice is the person's own ("This is me"), whether it
// spoke in these pieces, and whether any piece has a voice label at all.
// Without a "me" voice nothing can be told apart, so labeled is false.
func (h *House) wearer(ctx context.Context, person int64, segs []store.Segment) (name string, heard, labeled bool) {
	if h.Argos == nil || h.Argos.Voice == "" {
		return "", false, false
	}
	voices, _ := h.DB.Voices(ctx, person)
	var me int64
	for _, v := range voices {
		if v.Me {
			me, name = v.ID, v.Name
		}
	}
	if me == 0 {
		return "", false, false
	}
	for _, s := range segs {
		if s.Voice != 0 {
			labeled = true
		}
		if s.Voice == me {
			heard = true
		}
	}
	return name, heard, labeled
}

// IgnoredTitle marks a conversation the person said isn't about them.
const IgnoredTitle = "Not about me"

// setAside saves a short plain note for talk that isn't the wearer's, with
// no memories, to-dos, plans, wiki page, Overseer copy, search or day summary.
func (h *House) setAside(ctx context.Context, c store.Conversation, asOf int64, title, note string, ignored int) error {
	h.DB.ClearDerived(ctx, c.ID)
	h.DB.SetIgnored(ctx, c.ID, c.Person, ignored)
	_, err := h.DB.Summarized(ctx, c.ID, asOf, title, note, "[]", nil)
	return err
}

// Ignore sets a conversation aside ("not about me") or brings it back; it
// is summed up again either way.
func (h *House) Ignore(ctx context.Context, person, conv int64, on bool) error {
	v := 0
	if on {
		v = 1
	}
	if err := h.DB.SetIgnored(ctx, conv, person, v); err != nil {
		return err
	}
	if !on {
		h.DB.SetSetting(ctx, fmt.Sprintf("keep_%d", conv), "1") // and Only mine leaves it alone
	}
	return h.DB.SetStatus(ctx, conv, "closed", "")
}

// Voice training: for a few minutes after the person presses Train my voice,
// every piece their pendant hears is taken as their own voice ("Me"). They
// read the text on the page out loud, alone.

const trainFor = 3 * time.Minute

// TrainVoice starts a training window from now; it returns when it ends.
func (h *House) TrainVoice(ctx context.Context, person int64) (int64, error) {
	from := time.Now().UnixMilli()
	to := from + trainFor.Milliseconds()
	return to, h.DB.SetSetting(ctx, fmt.Sprintf("train_%d", person), fmt.Sprintf("%d,%d", from, to))
}

// StopTraining ends the window now.
func (h *House) StopTraining(ctx context.Context, person int64) error {
	return h.DB.SetSetting(ctx, fmt.Sprintf("train_%d", person), "")
}

// TrainingUntil is when the person's training window ends (0 = none).
func (h *House) TrainingUntil(ctx context.Context, person int64) int64 {
	var from, to int64
	fmt.Sscanf(h.DB.Setting(ctx, fmt.Sprintf("train_%d", person)), "%d,%d", &from, &to)
	if to < time.Now().UnixMilli() {
		return 0
	}
	return to
}

// Training says whether a piece starting at `at` falls in the window.
func (h *House) Training(ctx context.Context, person int64, at int64) bool {
	var from, to int64
	fmt.Sscanf(h.DB.Setting(ctx, fmt.Sprintf("train_%d", person)), "%d,%d", &from, &to)
	return to > 0 && at >= from-5000 && at <= to
}

// trainMe adds a print to the person's own voice, making it if needed.
func (h *House) trainMe(ctx context.Context, person int64, vec []float32) (int64, error) {
	voices, err := h.DB.Voices(ctx, person)
	if err != nil {
		return 0, err
	}
	for _, v := range voices {
		if v.Me {
			return v.ID, h.DB.HeardVoice(ctx, v, vec)
		}
	}
	id, err := h.DB.AddVoice(ctx, person, "Me", vec)
	if err != nil {
		return 0, err
	}
	return id, h.DB.NameVoice(ctx, id, person, "Me", true)
}

// Keep undoes Only mine for one conversation ("This was me"): it is summed
// up again like any other, and stays that way.
func (h *House) Keep(ctx context.Context, conv int64) error {
	if err := h.DB.SetSetting(ctx, fmt.Sprintf("keep_%d", conv), "1"); err != nil {
		return err
	}
	h.DB.ExecContext(ctx, `UPDATE conversations SET ignored=0 WHERE id=?`, conv)
	return h.DB.SetStatus(ctx, conv, "closed", "")
}

func (h *House) Kept(ctx context.Context, conv int64) bool {
	return h.DB.Setting(ctx, fmt.Sprintf("keep_%d", conv)) == "1"
}
