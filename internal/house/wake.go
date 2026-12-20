package house

import (
	"context"
	"log"
	"regexp"
	"strings"
	"sync"

	"github.com/wizard815/omi-local/internal/store"
)

// Wake words: Omi never acts on what it hears. Only a piece that starts with
// an agent's name ("FAITH, turn off the porch light", "Omi, when is the
// dentist?") becomes a request, and only when the person turned wake words
// on. When their voice is trained, only their own voice counts, so someone
// nearby saying "FAITH, …" does nothing. FAITH gets it with the person's own
// token and still asks for a Yes on anything that changes the house; Omi
// never confirms. The answer comes back like a pendant question (buzz,
// spoken by the phone).

// wakeAgents are the names a request can start with.
var wakeAgents = map[string]string{"faith": "faith", "omi": "omi"}

var wakeRe = regexp.MustCompile(`(?i)^\s*(?:hey|ok|okay)?[\s,]*(faith|omi)\b[\s,.:!?-]*(.*)$`)

// WakeRequest finds "<agent>, <request>" at the start of what was said.
func WakeRequest(text string) (agent, request string, ok bool) {
	m := wakeRe.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return "", "", false
	}
	req := strings.TrimSpace(m[2])
	if len(strings.Fields(req)) < 2 { // "Faith." or "Omi, hi" is talk, not a request
		return "", "", false
	}
	return wakeAgents[strings.ToLower(m[1])], req, true
}

var wakeMu sync.Mutex

func (h *House) heardWake(ctx context.Context, person int64, device string, start, end int64, text string) {
	agent, req, ok := WakeRequest(text)
	if !ok || !h.prefs(ctx, person).Wake {
		return
	}
	if me, heard, _ := h.wearer(ctx, person, []store.Segment{h.segmentAt(ctx, person, device, start)}); me != "" && !heard {
		log.Printf("omi: wake word from a voice that isn't %d's; ignored", person)
		return
	}
	wakeMu.Lock()
	defer wakeMu.Unlock()
	if last, err := h.DB.LastAsk(ctx, person); err == nil && last.Created > nowMs()-10_000 {
		return // one spoken request every 10 seconds at most
	}
	id, err := h.DB.StartAsk(ctx, person, device, start)
	if err != nil {
		return
	}
	a := store.Ask{ID: id, End: end, Question: req, Via: "wake:" + agent, Status: "thinking"}
	h.DB.UpdateAsk(ctx, a)
	go func() {
		ctx := context.WithoutCancel(ctx)
		ans, via, err := h.AskAgent(ctx, person, agent, req)
		if err != nil {
			a.Status, a.Answer = "failed", "No answer: "+shortErr(err)
		} else {
			a.Status, a.Answer, a.Via = "answered", ans, via
		}
		h.DB.UpdateAsk(ctx, a)
	}()
}

// segmentAt finds the piece just saved (for its voice label).
func (h *House) segmentAt(ctx context.Context, person int64, device string, start int64) store.Segment {
	segs, _ := h.DB.Between(ctx, person, start, start+1)
	for _, s := range segs {
		if s.Device == device && s.Start == start {
			return s
		}
	}
	return store.Segment{}
}
