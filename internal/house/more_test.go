package house

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/wizard815/omi-local/internal/store"
)

func TestHouse_MarkedTalkStaysOutOfTheDaySummary(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.say(t, w.Wiz.ID, "p", 0, 1500, 1200) // plain talk
	w.say(t, w.Wiz.ID, "p", 1, 1500, 1200)
	w.clock += 5 * 60_000
	w.say(t, w.Wiz.ID, "p", 3, 1500, 1200) // more plain talk, after a gap
	w.say(t, w.Wiz.ID, "p", 6, 1500, 1200)
	if said, _ := w.H.ToggleMark(ctx, w.Wiz.ID, w.clock); said != "mark started" {
		t.Fatalf("tap: %q", said)
	}
	w.say(t, w.Wiz.ID, "p", 2, 1500, 1200) // marked
	w.clock += 5 * 60_000                  // even after a long pause...
	w.say(t, w.Wiz.ID, "p", 4, 1500, 1200) // ...still the same marked talk
	if said, _ := w.H.ToggleMark(ctx, w.Wiz.ID, w.clock); said != "mark ended" {
		t.Fatalf("second tap: %q", said)
	}
	w.H.Tick(ctx, w.later(10))
	convs, _ := w.DB.Conversations(ctx, w.Wiz.ID, 0, 1<<62, 10)
	var marked, plain []store.Conversation
	for _, c := range convs {
		if c.Mark > 0 {
			marked = append(marked, c)
		} else {
			plain = append(plain, c)
		}
	}
	if len(marked) != 1 || len(plain) != 2 {
		t.Fatalf("marked %d plain %d", len(marked), len(plain))
	}
	segs, _ := w.DB.Segments(ctx, marked[0].ID)
	if len(segs) != 2 || !strings.Contains(marked[0].Summary, "Ana moves") || !strings.Contains(marked[0].Summary, "What did Ana") {
		t.Fatalf("marked talk: %d pieces, %q", len(segs), marked[0].Summary)
	}
	day := time.UnixMilli(plain[0].Start)
	ds, err := w.H.WriteDay(ctx, w.Wiz.ID, day)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Convs != 2 || strings.Contains(ds.Summary, marked[0].Title) || !strings.Contains(ds.Summary, plain[0].Title) {
		t.Fatalf("day summary %+v (marked %q)", ds, marked[0].Title)
	}
	d, _ := w.H.Day(ctx, w.Wiz.ID, day)
	if d.Summary == nil || d.Summary.Title != ds.Title {
		t.Fatal("the day view carries the summary")
	}
	// the Kid's day is theirs alone
	if _, err := w.H.WriteDay(ctx, w.Kid.ID, day); err == nil {
		t.Fatal("Kid has no conversations")
	}
}

func TestHouse_DaySummaryGoesOutOnceTheDayIsOver(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.tokens["WIKI/Wizard"] = "wiki_wiz"
	w.DB.SetPrefs(ctx, w.Wiz.ID, `{"wiki":true}`)
	w.clock = time.Now().Add(-26 * time.Hour).UnixMilli() // yesterday
	w.say(t, w.Wiz.ID, "p", 0, 1500, 1200)
	w.say(t, w.Wiz.ID, "p", 1, 1500, 1200)
	w.clock += 10 * 60_000
	w.say(t, w.Wiz.ID, "p", 3, 1500, 1200)
	w.say(t, w.Wiz.ID, "p", 6, 1500, 1200)
	w.H.Tick(ctx, w.later(5))
	w.H.Tick(ctx, w.later(6)) // a second tick must not send it again
	var day, wiki int
	for _, r := range w.House.Requests() {
		if strings.HasPrefix(r.Path, "/api/ingest") && strings.Contains(r.Body, `"omi-day"`) {
			day++
		}
		if strings.HasPrefix(r.Path, "/family-mcp") && strings.Contains(r.Body, "Omi day: ") {
			wiki++
		}
	}
	if day != 1 || wiki != 1 {
		t.Fatalf("day summary sent overseer %d wiki %d times", day, wiki)
	}
}

func TestHouse_HeardEventsGoToTheALLGlanceCalendar(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.tokens["ALLGLANCE/Wizard"] = "alg_wiz"
	w.say(t, w.Wiz.ID, "p", 3, 1500, 1200)
	w.say(t, w.Wiz.ID, "p", 7, 1500, 1200) // "Let's watch the game at six thirty."
	w.H.Tick(ctx, w.later(5))
	date := time.UnixMilli(w.clock).UTC().Format("2006-01-02")
	evs, _ := w.DB.Events(ctx, w.Wiz.ID, date, date)
	if len(evs) != 1 || evs[0].Time != "18:30" || evs[0].Status != "new" {
		t.Fatalf("events %+v", evs)
	}
	for _, r := range w.House.Requests() {
		if strings.Contains(r.Body, "dayglance") {
			t.Fatal("nothing goes to the calendar without a tap (auto_calendar off)")
		}
	}
	if err := w.H.Links.AddEvent(ctx, w.DB, w.Wiz, evs[0]); err != nil {
		t.Fatal(err)
	}
	w.H.Links.Flush(ctx, w.DB)
	var sent map[string]any
	for _, r := range w.House.Requests() {
		if strings.Contains(r.Body, "dayglance") {
			json.Unmarshal([]byte(r.Body), &sent)
			if r.Auth != "Bearer alg_wiz" {
				t.Fatalf("auth %q", r.Auth)
			}
		}
	}
	if sent["start"] != date+" 18:30" || sent["title"] != "Watch the game" {
		t.Fatalf("sent %+v", sent)
	}
	e, _ := w.DB.Event(ctx, evs[0].ID, w.Wiz.ID)
	if e.Status != "added" || e.Ref != "dayglance:7" {
		t.Fatalf("event %+v", e)
	}
	// the Kid can't see or add Wizard's event
	if _, err := w.DB.Event(ctx, evs[0].ID, w.Kid.ID); err == nil {
		t.Fatal("events are per person")
	}
	blocks, err := w.H.Links.CalendarDay(ctx, "Wizard", date)
	if err != nil || len(blocks) != 1 || blocks[0].Title != "School pickup" {
		t.Fatalf("calendar %+v %v", blocks, err)
	}
	if _, err := w.H.Links.CalendarDay(ctx, "Kid", date); err == nil {
		t.Fatal("no token, no calendar")
	}
}

func TestHouse_ToDosSyncBothWaysWithALLGlance(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.tokens["ALLGLANCE/Wizard"] = "alg_wiz"
	w.say(t, w.Wiz.ID, "p", 1, 1500, 300)  // "...I will call them tomorrow morning."
	w.say(t, w.Wiz.ID, "p", 5, 1500, 1200) // "Remind me to order more coffee filters."
	w.H.Tick(ctx, w.later(5))
	acts, _ := w.DB.Actions(ctx, w.Wiz.ID, "new")
	if len(acts) != 2 {
		t.Fatalf("actions %+v", acts)
	}
	for _, a := range acts {
		if err := w.H.Links.AddTask(ctx, w.DB, w.Wiz, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	w.H.Links.Flush(ctx, w.DB)
	added, _ := w.DB.Actions(ctx, w.Wiz.ID, "added")
	if len(added) != 2 {
		t.Fatalf("added %+v", added)
	}
	// ticked off in ALLGlance: Omi follows on its next sync
	w.House.SetDone("42", true)
	w.H.syncTasks(ctx, w.later(20)) // it syncs every ten minutes
	done, _ := w.DB.Actions(ctx, w.Wiz.ID, "done")
	if len(done) != 2 { // both point at the fake's task 42
		t.Fatalf("done after sync %+v", done)
	}
	// ticked off in Omi: ALLGlance hears about it
	a := done[0]
	a.Status = "added"
	w.DB.SetAction(ctx, a.ID, w.Wiz.ID, "added", a.Ref)
	if err := w.H.ActionDone(ctx, w.Wiz, a, "done"); err != nil {
		t.Fatal(err)
	}
	w.H.Links.Flush(ctx, w.DB)
	patched := false
	for _, r := range w.House.Requests() {
		if r.Method == "PATCH" && strings.HasPrefix(r.Path, "/api/allglance/tasks/vikunja/42") && strings.Contains(r.Body, `"done":true`) {
			patched = true
		}
	}
	if !patched {
		t.Fatal("finishing a to-do in Omi must tick it off in ALLGlance")
	}
}

func TestHouse_VoicesGetLabelsAndNames(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.H.Argos.Voice = "speaker-embed"
	w.say(t, w.Wiz.ID, "p", 0, 1500, 1200)
	w.say(t, w.Wiz.ID, "p", 1, 1500, 1200)
	w.say(t, w.Wiz.ID, "p", 2, 1500, 1200)
	w.say(t, w.Kid.ID, "k", 0, 1500, 1200)
	convs, _ := w.DB.Conversations(ctx, w.Wiz.ID, 0, 1<<62, 10)
	segs, _ := w.DB.Segments(ctx, convs[0].ID)
	if len(segs) != 3 || segs[0].Voice == 0 || segs[0].Voice != segs[2].Voice || segs[0].Voice == segs[1].Voice {
		t.Fatalf("voices %+v", segs)
	}
	vs, _ := w.DB.Voices(ctx, w.Wiz.ID)
	if len(vs) != 2 || vs[0].Name != "Voice 1" || vs[1].Name != "Voice 2" {
		t.Fatalf("voices %+v", vs)
	}
	// the Kid's pendant heard the same voice, but voices never cross people
	kv, _ := w.DB.Voices(ctx, w.Kid.ID)
	if len(kv) != 1 || kv[0].ID == vs[0].ID {
		t.Fatalf("kid voices %+v", kv)
	}
	if err := w.DB.NameVoice(ctx, vs[0].ID, w.Wiz.ID, "Me", true); err != nil {
		t.Fatal(err)
	}
	if err := w.DB.NameVoice(ctx, vs[0].ID, w.Kid.ID, "Hacked", false); err == nil {
		t.Fatal("someone else's voice can't be renamed")
	}
	if tr := w.H.transcript(ctx, w.Wiz.ID, segs); !strings.Contains(tr, "Me: Hey, did you book") || !strings.Contains(tr, "Voice 2: Not yet") {
		t.Fatalf("transcript %q", tr)
	}
}

func TestHouse_FirmwareReleasesPickTheNewestForEveryone(t *testing.T) {
	kv := func(v string, extra string) string {
		return "notes\n<!-- KEY_VALUE_START\nrelease_firmware_version: " + v + "\nminimum_firmware_required: 3.0.0\n" + extra + "\nKEY_VALUE_END -->"
	}
	asset := []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	}{{"Omi_CV1_OTA_v3.0.30.zip", "https://example.invalid/ota.zip"}}
	rels := []ghRelease{
		{Tag: "Omi_CV1_v3.0.30", Published: "x", Body: kv("v3.0.30", ""), Assets: asset},
		{Tag: "Omi_CV1_v3.0.40", Published: "x", Body: kv("v3.0.40", "blocked: true"), Assets: asset},
		{Tag: "Omi_CV1_v3.0.41", Published: "x", Body: kv("v3.0.41", "rollout_percent: 10"), Assets: asset},
		{Tag: "Omi_CV1_v3.0.42", Published: "x", Prerelease: true, Body: kv("v3.0.42", ""), Assets: asset},
		{Tag: "Omi_CV1_v3.0.20", Published: "x", Body: kv("v3.0.20", ""), Assets: asset},
	}
	f := &FirmwareWatch{latest: pickFirmware(rels)}
	fw, ok := f.For("Omi CV 1", "3.0.24")
	if !ok || fw.Version != "3.0.30" || fw.Zip == "" {
		t.Fatalf("got %+v %v", fw, ok)
	}
	if _, ok := f.For("Omi CV 1", "3.0.30"); ok {
		t.Fatal("already up to date")
	}
	if _, ok := f.For("Some other thing", "1.0.0"); ok {
		t.Fatal("unknown model")
	}
	if !Newer("3.0.10", "3.0.9") || Newer("3.0.9", "3.0.10") {
		t.Fatal("versions compare as numbers")
	}
}

// Real audio through the pipeline: two voices, the wearer's marked "This is
// me". Talk the wearer never joins is set aside with nothing kept as theirs.
func TestHouse_OnlyMineSetsAsideTalkTheWearerNeverJoined(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.H.Argos.Voice = "speaker-embed"
	w.DB.SetPrefs(ctx, w.Wiz.ID, `{"only_mine":true}`)
	w.say(t, w.Wiz.ID, "p", 0, 1500, 1200) // the wearer (voice A)...
	w.say(t, w.Wiz.ID, "p", 2, 1500, 1200)
	w.say(t, w.Wiz.ID, "p", 1, 1500, 1200) // ...talking with someone (voice B)
	w.clock += 5 * 60_000
	w.say(t, w.Wiz.ID, "p", 3, 1500, 1200) // later: only voice B, at the next table
	w.say(t, w.Wiz.ID, "p", 5, 1500, 1200)
	vs, _ := w.DB.Voices(ctx, w.Wiz.ID)
	if len(vs) != 2 {
		t.Fatalf("voices %+v", vs)
	}
	w.DB.NameVoice(ctx, vs[0].ID, w.Wiz.ID, "Me", true)
	w.H.Tick(ctx, w.later(10))
	convs, _ := w.DB.Conversations(ctx, w.Wiz.ID, 0, 1<<62, 10)
	if len(convs) != 2 {
		t.Fatalf("conversations %d", len(convs))
	}
	var mine, nearby store.Conversation
	for _, c := range convs {
		if c.Title == NearbyTitle {
			nearby = c
		} else {
			mine = c
		}
	}
	if nearby.ID == 0 || mine.ID == 0 || mine.Status != "done" {
		t.Fatalf("convs %+v", convs)
	}
	mems, _ := w.DB.Memories(ctx, w.Wiz.ID, 50)
	for _, m := range mems {
		if m.Conversation == nearby.ID {
			t.Fatalf("memory from talk the wearer wasn't in: %+v", m)
		}
	}
	acts, _ := w.DB.Actions(ctx, w.Wiz.ID, "")
	for _, a := range acts {
		if a.Conversation == nearby.ID {
			t.Fatalf("to-do from talk the wearer wasn't in: %+v", a)
		}
	}
	ds, _ := w.H.WriteDay(ctx, w.Wiz.ID, time.UnixMilli(mine.Start))
	if ds.Convs != 1 {
		t.Fatalf("day summary takes only the wearer's talk: %+v", ds)
	}
	// Off: the same talk is summed up like any other.
	w.DB.SetPrefs(ctx, w.Wiz.ID, `{}`)
	segs, _ := w.DB.Segments(ctx, nearby.ID)
	w.DB.SetStatus(ctx, nearby.ID, "closed", "")
	if err := w.H.Summarize(ctx, nearby); err != nil {
		t.Fatal(err)
	}
	again, _ := w.DB.Conversation(ctx, nearby.ID, 0)
	if again.Title == NearbyTitle || len(segs) != 2 {
		t.Fatalf("with Only mine off: %q", again.Title)
	}
}

// Train my voice: what the pendant hears in the window is "Me", and later
// talk in that voice is matched to it; "This was me" undoes a set-aside.
func TestHouse_TrainMyVoiceAndKeepSetAsideTalk(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.H.Argos.Voice = "speaker-embed"
	w.DB.SetPrefs(ctx, w.Wiz.ID, `{"only_mine":true}`)
	w.clock = time.Now().UnixMilli()
	if _, err := w.H.TrainVoice(ctx, w.Wiz.ID); err != nil {
		t.Fatal(err)
	}
	w.say(t, w.Wiz.ID, "p", 1, 1500, 1200) // Wizard reads aloud (voice B in the fake)
	w.say(t, w.Wiz.ID, "p", 3, 1500, 1200)
	w.H.StopTraining(ctx, w.Wiz.ID)
	vs, _ := w.DB.Voices(ctx, w.Wiz.ID)
	if len(vs) != 1 || !vs[0].Me || vs[0].Name != "Me" || vs[0].Count < 2 {
		t.Fatalf("trained voices %+v", vs)
	}
	if w.H.TrainingUntil(ctx, w.Wiz.ID) != 0 {
		t.Fatal("training still on")
	}
	w.clock += 5 * 60_000
	w.say(t, w.Wiz.ID, "p", 0, 1500, 1200) // later: only someone else (voice A)
	w.say(t, w.Wiz.ID, "p", 2, 1500, 1200)
	w.H.Tick(ctx, w.later(10))
	convs, _ := w.DB.Conversations(ctx, w.Wiz.ID, 0, 1<<62, 10)
	var nearby store.Conversation
	for _, c := range convs {
		if c.Title == NearbyTitle {
			nearby = c
		}
	}
	if nearby.ID == 0 {
		t.Fatalf("talk without Wizard's voice wasn't set aside: %+v", convs)
	}
	// "This was me": Omi missed it, so it's summed up as usual
	if err := w.H.Keep(ctx, nearby.ID); err != nil {
		t.Fatal(err)
	}
	w.H.Tick(ctx, w.later(11))
	again, _ := w.DB.Conversation(ctx, nearby.ID, 0)
	if again.Title == NearbyTitle || again.Status != "done" {
		t.Fatalf("kept conversation %+v", again)
	}
}
