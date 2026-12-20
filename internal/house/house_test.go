package house

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wizard815/omi-local/internal/argos"
	"github.com/wizard815/omi-local/internal/fakes"
	"github.com/wizard815/omi-local/internal/omi"
	"github.com/wizard815/omi-local/internal/store"
)

type world struct {
	H       *House
	DB      *store.DB
	Argos   *fakes.Argos
	House   *fakes.Recorder
	Pendant *fakes.Pendant
	Wiz     store.Person
	Kid     store.Person
	seq     int64
	clock   int64
	tokens  map[string]string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "omi.db"))
	if err != nil {
		t.Fatal(err)
	}
	fa := fakes.NewArgos()
	rec := fakes.NewRecorder()
	p, err := fakes.NewPendant()
	if err != nil {
		t.Fatal(err)
	}
	w := &world{DB: db, Argos: fa, House: rec, Pendant: p, tokens: map[string]string{}}
	t.Cleanup(func() { fa.Close(); rec.Close(); p.Close(); db.Close() })
	links := &Links{OverseerURL: rec.URL, OverseerToken: "ovs", FaithURL: rec.URL, AllglanceURL: rec.URL,
		WikiURL: rec.URL + "/family-mcp", MattermostURL: rec.URL, MattermostToken: "mmbot", MattermostBotID: "bot1",
		Token: func(kind, person string) string { return w.tokens[kind+"/"+person] }}
	ac := &argos.Client{URL: fa.URL + "/v1", STT: "whisper-1", Chat: "omi", Embed: "omi-embed",
		On: func(ctx context.Context) bool { return db.Setting(ctx, "model_calls") != "off" }}
	w.H = New(db, ac, Config{Data: t.TempDir(), KeepAudio: 7, Loc: testLoc(testHour)}, links)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	w.H.Start(ctx, 2)
	w.Wiz, _ = db.AddPerson(ctx, "Wizard", "admin")
	w.Kid, _ = db.AddPerson(ctx, "Kid", "member")
	w.clock = time.Now().Add(-time.Hour).UnixMilli()
	return w
}

// say sends line i as one batch from the pendant, then quiet.
func (w *world) say(t *testing.T, person int64, device string, line, ms, quiet int) {
	t.Helper()
	pk := w.Pendant.Say(line, ms, quiet)
	w.seq++
	if err := w.H.Ingest(context.Background(), person, Batch{Device: device, Seq: w.seq, Start: w.clock, Codec: omi.CodecOpusFS320, Packets: pk}); err != nil {
		t.Fatal(err)
	}
	w.clock += int64(ms + quiet)
	w.H.Wait()
}

// testHour is the house's local hour while a test runs. Tests about "today"
// and "yesterday" broke when CI ran just after midnight; a zone that puts the
// house at midday keeps every run the same, whatever the clock says.
var testHour = 12

// testLoc is a fixed zone where it is now about the given hour.
func testLoc(hour int) *time.Location {
	now := time.Now().UTC()
	off := (hour - now.Hour()) * 3600
	if off > 14*3600 {
		off -= 24 * 3600
	} else if off < -12*3600 {
		off += 24 * 3600
	}
	return time.FixedZone("test", off)
}

func (w *world) later(mins int) time.Time { return time.Now().Add(time.Duration(mins) * time.Minute) }

func TestHouse_PendantToSummary(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.say(t, w.Wiz.ID, "pendant-1", 0, 1500, 1200)
	w.say(t, w.Wiz.ID, "pendant-1", 1, 1500, 1200)
	w.say(t, w.Wiz.ID, "pendant-1", 2, 1500, 1200)
	convs, _ := w.DB.Conversations(ctx, w.Wiz.ID, 0, 1<<62, 10)
	if len(convs) != 1 {
		t.Fatalf("conversations %d", len(convs))
	}
	segs, _ := w.DB.Segments(ctx, convs[0].ID)
	if len(segs) != 3 || segs[0].Text != fakes.Lines[0] || segs[2].Text != fakes.Lines[2] {
		t.Fatalf("segments %+v", segs)
	}
	if segs[0].Audio == "" {
		t.Fatal("audio should be kept for 7 days")
	}
	w.H.Tick(ctx, time.Now()) // just spoken: stays open
	if c, _ := w.DB.Conversation(ctx, convs[0].ID, 0); c.Status != "open" {
		t.Fatalf("closed too early: %s", c.Status)
	}
	w.H.Tick(ctx, w.later(5))
	c, _ := w.DB.Conversation(ctx, convs[0].ID, 0)
	if c.Status != "done" || c.Title == "" || !strings.Contains(c.Summary, "Denver") || len(c.Vec) == 0 {
		t.Fatalf("summary %+v", c)
	}
	mems, _ := w.DB.Memories(ctx, w.Wiz.ID, 10)
	acts, _ := w.DB.Actions(ctx, w.Wiz.ID, "")
	if len(mems) != 1 || !strings.Contains(mems[0].Text, "Ana") || len(acts) != 1 || !strings.Contains(acts[0].Text, "call them") {
		t.Fatalf("memories %+v actions %+v", mems, acts)
	}
	// summaries are background work for Argos
	for i, p := range w.Argos.Calls {
		if strings.HasSuffix(p, "/chat/completions") && w.Argos.Prio[i] != "low" {
			t.Fatalf("summary priority %q", w.Argos.Prio[i])
		}
	}
}

func TestHouse_RetryAndGapsAndSplitFrames(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.Pendant.MTU = 20 // every frame split in parts
	pk := w.Pendant.Say(3, 1500, 1200)
	pk = append(pk[:10], pk[14:]...) // a few packets lost in the air
	b := Batch{Device: "p", Seq: 7, Start: w.clock, Codec: 21, Packets: pk}
	if err := w.H.Ingest(ctx, w.Wiz.ID, b); err != nil {
		t.Fatal(err)
	}
	if err := w.H.Ingest(ctx, w.Wiz.ID, b); err != nil { // the phone retried
		t.Fatal(err)
	}
	w.H.Wait()
	segs, _ := w.DB.Recent(ctx, w.Wiz.ID, 0, 10)
	if len(segs) != 1 || segs[0].Text != fakes.Lines[3] {
		t.Fatalf("segments %+v", segs)
	}
}

func TestHouse_LateUploadLandsAtItsTime(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	start := w.clock
	w.say(t, w.Wiz.ID, "p", 0, 1500, 1200)
	w.clock = start + 10*60_000 // ten minutes later: a new conversation
	w.say(t, w.Wiz.ID, "p", 6, 1500, 1200)
	// the spool from in between arrives late, near the first talk
	w.clock = start + 30_000
	w.say(t, w.Wiz.ID, "p", 1, 1500, 1200)
	convs, _ := w.DB.Conversations(ctx, w.Wiz.ID, 0, 1<<62, 10)
	if len(convs) != 2 {
		t.Fatalf("conversations %d", len(convs))
	}
	first := convs[1] // newest first
	segs, _ := w.DB.Segments(ctx, first.ID)
	if len(segs) != 2 || segs[1].Text != fakes.Lines[1] {
		t.Fatalf("late text in the wrong place: %+v", segs)
	}
}

func TestHouse_PeopleNeverSeeEachOther(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.say(t, w.Wiz.ID, "wiz-pendant", 2, 1500, 1200)
	w.say(t, w.Kid.ID, "kid-pendant", 7, 1500, 1200)
	w.H.Tick(ctx, w.later(5))
	hits, _ := w.H.Search(ctx, w.Kid.ID, "Ana Denver sister", 10)
	if len(hits) != 0 {
		t.Fatalf("kid found Wizard's talk: %+v", hits)
	}
	hits, _ = w.H.Search(ctx, w.Wiz.ID, "sister Denver", 10)
	if len(hits) == 0 {
		t.Fatal("Wizard can't find own talk")
	}
	ctxText := w.H.context(ctx, w.Kid.ID, "where does Ana move")
	if strings.Contains(ctxText, "Ana") {
		t.Fatalf("kid's ask context has Wizard's data: %s", ctxText)
	}
	// a pendant can't be taken over by another person's key
	if err := w.DB.SeeDevice(ctx, store.Device{ID: "wiz-pendant", Person: w.Wiz.ID}); err != nil {
		t.Fatal(err)
	}
	if err := w.DB.SeeDevice(ctx, store.Device{ID: "wiz-pendant", Person: w.Kid.ID}); err == nil {
		t.Fatal("kid took over Wizard's pendant")
	}
}

func TestHouse_BadModelAnswerKeepsTranscript(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.Argos.BadJSON = true
	w.say(t, w.Wiz.ID, "p", 0, 1500, 300)
	w.say(t, w.Wiz.ID, "p", 1, 1500, 300)
	w.say(t, w.Wiz.ID, "p", 2, 1500, 1200)
	w.H.Tick(ctx, w.later(5))
	convs, _ := w.DB.Conversations(ctx, w.Wiz.ID, 0, 1<<62, 10)
	if convs[0].Status != "failed" || convs[0].Why == "" {
		t.Fatalf("want failed with a reason, got %+v", convs[0])
	}
	if segs, _ := w.DB.Segments(ctx, convs[0].ID); len(segs) != 1 || !strings.HasPrefix(segs[0].Text, fakes.Lines[0]+" "+fakes.Lines[1]) {
		t.Fatalf("transcript lost: %+v", segs)
	}
	if _, err := ParseSummary(`{"title":"x"}`); err == nil {
		t.Fatal("a summary without text must be refused")
	}
	long := `{"title":"t","summary":"s","memories":["a","b","c","d","e","f","g","h","i","j","k","l"]}`
	if s, _ := ParseSummary(long); len(s.Facts) != 10 {
		t.Fatalf("memories capped at 10, got %d", len(s.Facts))
	}
}

func TestHouse_ModelCallsOff(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.DB.SetPrefs(ctx, w.Wiz.ID, `{"keep_audio":0}`)
	w.say(t, w.Wiz.ID, "p", 0, 1500, 1200)
	w.DB.SetSetting(ctx, "model_calls", "off")
	before := len(w.Argos.Calls)
	w.say(t, w.Wiz.ID, "p", 1, 1500, 1200)
	w.say(t, w.Wiz.ID, "p", 2, 1500, 1200)
	w.H.Tick(ctx, w.later(5))
	if len(w.Argos.Calls) != before {
		t.Fatalf("calls went out while switched off: %v", w.Argos.Calls[before:])
	}
	convs, _ := w.DB.Conversations(ctx, w.Wiz.ID, 0, 1<<62, 10)
	if convs[0].Status != "closed" {
		t.Fatalf("should wait for calls to come back, got %s", convs[0].Status)
	}
	segs, _ := w.DB.Segments(ctx, convs[0].ID)
	if len(segs) != 3 || segs[0].Audio != "" || !strings.Contains(segs[1].Text, "not written down") || segs[1].Audio == "" {
		t.Fatalf("segments %+v", segs)
	}
	w.DB.SetSetting(ctx, "model_calls", "on")
	w.H.Tick(ctx, w.later(5))
	c, _ := w.DB.Conversation(ctx, convs[0].ID, 0)
	segs, _ = w.DB.Segments(ctx, convs[0].ID)
	if c.Status != "done" || segs[1].Text != fakes.Lines[1] || segs[1].Audio != "" || !strings.Contains(c.Summary, "Denver") {
		t.Fatalf("not caught up after calls came back: %s %+v", c.Status, segs)
	}
	if hits, _ := w.DB.SearchWords(ctx, w.Wiz.ID, "tomorrow morning", 5); len(hits) != 1 {
		t.Fatal("retried text not searchable")
	}
}

func TestHouse_HoldToAskUsesOwnTokenOrArgos(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.clock = time.Now().UnixMilli() - 3000 // asks run on real time
	w.say(t, w.Wiz.ID, "p", 2, 1500, 1200)  // a memory to ask about
	w.H.Tick(ctx, w.later(5))

	press := w.clock
	w.H.Button(ctx, w.Wiz.ID, "p", omi.ButtonPress, press)
	w.H.Button(ctx, w.Wiz.ID, "p", omi.ButtonLongPress, press+600)
	w.say(t, w.Wiz.ID, "p", 4, 1500, 300)
	w.H.Button(ctx, w.Wiz.ID, "p", omi.ButtonRelease, press+1800)
	w.say(t, w.Wiz.ID, "p", 7, 100, 1200) // audio after the release arrives
	a := waitAsk(t, w, w.Wiz.ID)
	if a.Via != "argos" || a.Question != fakes.Lines[4] || !strings.Contains(a.Answer, "Denver") {
		t.Fatalf("argos ask %+v", a)
	}

	// with FAITH set up for this person, she answers, with their own token
	w.tokens["FAITH/Wizard"] = "fapp_wizard"
	press = w.clock
	w.H.Button(ctx, w.Wiz.ID, "p", omi.ButtonLongPress, press)
	w.say(t, w.Wiz.ID, "p", 5, 1500, 300)
	w.H.Button(ctx, w.Wiz.ID, "p", omi.ButtonRelease, press+1800)
	w.say(t, w.Wiz.ID, "p", 7, 100, 1200)
	a = waitAskAfter(t, w, w.Wiz.ID, a.ID)
	if a.Via != "faith" || !strings.Contains(a.Answer, "coffee filters") {
		all, _ := w.DB.Asks(ctx, w.Wiz.ID, 0)
		t.Fatalf("faith ask %+v\n%+v", a, all)
	}
	var sawFaith bool
	for _, r := range w.House.Requests() {
		if strings.HasPrefix(r.Path, "/api/chat") {
			sawFaith = true
			if r.Auth != "Bearer fapp_wizard" {
				t.Fatalf("FAITH got %q", r.Auth)
			}
		}
	}
	if !sawFaith {
		t.Fatal("FAITH never asked")
	}
	// double tap pauses (the phone mutes the pendant), or marks a moment
	if said, _ := w.H.Button(ctx, w.Wiz.ID, "p", omi.ButtonDoubleTap, w.clock); said != "pause" {
		t.Fatalf("double tap: %q", said)
	}
	w.DB.SetPrefs(ctx, w.Wiz.ID, `{"double_tap":"moment"}`)
	w.H.Button(ctx, w.Wiz.ID, "p", omi.ButtonDoubleTap, w.clock)
	if m, _ := w.DB.Moments(ctx, w.Wiz.ID, 0, 1<<62); len(m) != 1 {
		t.Fatal("no moment")
	}
}

// Stock firmware sends only a release after a short hold (and powers off at
// 3 s): the question is what is said next, up to a pause.
func TestHouse_ShortHoldAsksWhatIsSaidNext(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.clock = time.Now().UnixMilli() - 3000
	w.say(t, w.Wiz.ID, "p", 2, 1500, 1200)
	w.H.Tick(ctx, w.later(5))
	if said, _ := w.H.Button(ctx, w.Wiz.ID, "p", omi.ButtonRelease, w.clock); said != "listening" {
		t.Fatalf("release: %q", said)
	}
	w.say(t, w.Wiz.ID, "p", 4, 1500, 2000) // the question, then a pause
	a := waitAsk(t, w, w.Wiz.ID)
	if a.Question != fakes.Lines[4] || !strings.Contains(a.Answer, "Denver") {
		t.Fatalf("ask %+v", a)
	}
	// nothing said: it gives up after 8 s and says so
	w.H.Button(ctx, w.Wiz.ID, "p", omi.ButtonRelease, w.clock)
	w.say(t, w.Wiz.ID, "p", 7, 0, 9000)
	b := waitAskAfter(t, w, w.Wiz.ID, a.ID)
	if b.Status != "failed" || !strings.Contains(b.Answer, "didn't hear") {
		t.Fatalf("silent ask %+v", b)
	}
}

func TestHouse_SpokenEndWaitsForThePause(t *testing.T) {
	tone := func(ms int, amp int16) []int16 {
		out := make([]int16, ms*16)
		for i := range out {
			if i%2 == 0 {
				out[i] = amp
			} else {
				out[i] = -amp
			}
		}
		return out
	}
	quiet := func(ms int) []int16 { return tone(ms, 20) }
	pcm := append(append(quiet(500), tone(2000, 3000)...), quiet(800)...)
	if e := spokenEnd(pcm, 0, 3300); e != 0 {
		t.Fatalf("a short breath isn't the end: %d", e)
	}
	pcm = append(pcm, quiet(800)...)
	if e := spokenEnd(pcm, 0, 4100); e != 2800 {
		t.Fatalf("end %d", e)
	}
	if e := spokenEnd(quiet(8000), 0, 8000); e != 8000 {
		t.Fatalf("silence ends at 8 s: %d", e)
	}
}

func waitAsk(t *testing.T, w *world, person int64) store.Ask { return waitAskAfter(t, w, person, 0) }

func waitAskAfter(t *testing.T, w *world, person, after int64) store.Ask {
	t.Helper()
	for i := 0; i < 200; i++ {
		as, _ := w.DB.Asks(context.Background(), person, after)
		if len(as) > 0 && (as[0].Status == "answered" || as[0].Status == "failed") {
			return as[0]
		}
		time.Sleep(20 * time.Millisecond)
	}
	as, _ := w.DB.Asks(context.Background(), person, after)
	t.Fatalf("no answer: %+v", as)
	return store.Ask{}
}

func TestHouse_LinksPushThroughOutbox(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.tokens["ALLGLANCE/Wizard"] = "alg_wiz"
	w.tokens["WIKI/Wizard"] = "wiki_wiz"
	w.tokens["MATTERMOST_USER/Wizard"] = "mm-wiz"
	w.DB.SetPrefs(ctx, w.Wiz.ID, `{"auto_tasks":true,"wiki":true,"recap":true,"recap_hour":1}`)
	w.House.Fail = true // the house is down at first
	w.say(t, w.Wiz.ID, "p", 1, 1500, 300)
	w.say(t, w.Wiz.ID, "p", 2, 1500, 1200)
	w.say(t, w.Kid.ID, "k", 6, 1500, 1200) // Kid is a member: no Overseer by default
	w.H.Tick(ctx, w.later(5))
	if n := w.DB.OutboxCounts(ctx); n["overseer"] != 1 {
		t.Fatalf("outbox %+v", n)
	}
	w.House.Fail = false
	w.DB.ExecContext(ctx, `UPDATE outbox SET next_at=0`)
	w.H.Tick(ctx, w.later(5))
	got := map[string]fakes.Req{}
	for _, r := range w.House.Requests() {
		got[strings.SplitN(r.Path, "?", 2)[0]] = r
	}
	ov := got["/api/ingest"]
	if ov.Auth != "Bearer ovs" || !strings.Contains(ov.Body, "omi-conversation") || strings.Contains(ov.Body, "Plex") {
		t.Fatalf("overseer %+v", ov)
	}
	if r := got["/api/allglance/tasks"]; r.Auth != "Bearer alg_wiz" || !strings.Contains(r.Body, "call them") {
		t.Fatalf("allglance %+v", r)
	}
	if r := got["/family-mcp"]; r.Auth != "Bearer wiki_wiz" || !strings.Contains(r.Body, "memory_add_source") {
		t.Fatalf("wiki %+v", r)
	}
	acts, _ := w.DB.Actions(ctx, w.Wiz.ID, "added")
	if len(acts) != 1 || acts[0].Ref != "vikunja:42" {
		t.Fatalf("action not marked added: %+v", acts)
	}
	w.H.Tick(ctx, w.later(5))
	if r := got["/api/v4/channels/direct"]; r.Path == "" {
		got = map[string]fakes.Req{}
		for _, r := range w.House.Requests() {
			got[strings.SplitN(r.Path, "?", 2)[0]] = r
		}
	}
	if r := got["/api/v4/posts"]; !strings.Contains(r.Body, "Your day with Omi") {
		t.Fatalf("recap %+v", got)
	}
	if n := w.DB.OutboxCounts(ctx); len(n) != 0 {
		t.Fatalf("outbox left %+v", n)
	}
}
