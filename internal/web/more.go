package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/wizard815/omi-local/internal/house"
	"github.com/wizard815/omi-local/internal/store"
)

// Routes added for the calendar, ALLGlance tasks, day summaries, voices,
// pendant settings, firmware, widgets and the House page.
func (s *Server) moreRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/calendar", s.page(s.calendar))
	m.HandleFunc("POST /api/events/{id}", s.page(s.setEvent))
	m.HandleFunc("GET /api/allglance/tasks", s.page(s.agTasks))
	m.HandleFunc("POST /api/allglance/tasks/{source}/{tid}", s.page(s.agTaskDone))
	m.HandleFunc("POST /api/day/summary", s.page(s.writeDay))
	m.HandleFunc("GET /api/voices", s.page(s.voices))
	m.HandleFunc("PUT /api/voices/{id}", s.page(s.nameVoice))
	m.HandleFunc("POST /api/voices/train", s.page(s.trainVoice))
	m.HandleFunc("POST /api/v1/voices/train", s.device(s.trainVoice))
	m.HandleFunc("POST /api/conversations/{id}/keep", s.page(s.keepConv))
	m.HandleFunc("POST /api/v1/ask", s.device(s.phoneAsk))
	m.HandleFunc("POST /api/conversations/{id}/ignore", s.page(s.ignoreConv))
	m.HandleFunc("PUT /api/segments/{id}", s.page(s.editSegment))
	m.HandleFunc("POST /api/mark", s.page(s.mark))

	m.HandleFunc("GET /api/v1/glance", s.device(s.glance))
	m.HandleFunc("PUT /api/v1/pendant", s.device(s.setPendant))
	m.HandleFunc("POST /api/v1/mark", s.device(s.mark))

	// the phone's To do tab and widget: Omi's own to-dos and ALLGlance's open tasks
	m.HandleFunc("PUT /api/v1/bond", s.device(s.setBond))
	m.HandleFunc("POST /api/v1/pair-login", s.pairLogin)
	m.HandleFunc("POST /api/pair-device", s.page(s.pairDevice))
	m.HandleFunc("GET /api/v1/actions", s.device(s.actions))
	m.HandleFunc("POST /api/v1/actions/{id}", s.device(s.setAction))
	m.HandleFunc("POST /api/v1/todos", s.device(s.addTodo))
	m.HandleFunc("POST /api/todos", s.page(s.addTodo))
	m.HandleFunc("GET /cal/{file}", s.icsFeed)
	m.HandleFunc("GET /api/v1/allglance/tasks", s.device(s.agTasks))
	m.HandleFunc("POST /api/v1/allglance/tasks/{source}/{tid}", s.device(s.agTaskDone))
}

// addTodo: {"text","due"} typed on the phone or page. It becomes an Omi to-do
// and, when ALLGlance is linked, goes to the person's ALLGlance list too.
func (s *Server) addTodo(w http.ResponseWriter, r *http.Request) {
	var in struct{ Text, Due string }
	if !readJSON(w, r, &in) {
		return
	}
	in.Text = strings.Join(strings.Fields(in.Text), " ")
	if in.Text == "" || len(in.Text) > 500 {
		fail(w, 400, "Write the to-do (up to 500 characters)")
		return
	}
	if in.Due != "" {
		if _, err := time.Parse(dateFmt, in.Due); err != nil {
			fail(w, 400, "due is a date like 2026-12-24")
			return
		}
	}
	ctx, p := r.Context(), person(r)
	id, err := s.DB.AddAction(ctx, store.Action{Person: p.ID, Text: in.Text, Due: in.Due, Created: time.Now().Unix()})
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	sent := false
	if s.H.Links != nil && s.H.Links.Status(p.Name)["allglance"] {
		if err := s.H.Links.AddTask(ctx, s.DB, p, id); err == nil {
			sent = true
			go s.H.Links.Flush(context.WithoutCancel(ctx), s.DB)
		}
	}
	writeJSON(w, 200, map[string]any{"id": id, "allglance": sent})
}

const dateFmt = "2006-01-02"

func (s *Server) loc() *time.Location {
	if s.H.Cfg.Loc != nil {
		return s.H.Cfg.Loc
	}
	return time.Local
}

// calendar: ?from=YYYY-MM-DD&days=7 → each day's ALLGlance items and the
// events Omi heard for it.
func (s *Server) calendar(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), person(r)
	from, err := time.ParseInLocation(dateFmt, r.URL.Query().Get("from"), s.loc())
	if err != nil {
		from = time.Now().In(s.loc())
	}
	days := 7
	if n := r.URL.Query().Get("days"); n == "1" {
		days = 1
	}
	type day struct {
		Date   string          `json:"date"`
		Blocks []house.AGBlock `json:"blocks"`
		Heard  []store.Event   `json:"heard"`
	}
	out := []day{}
	ag := s.H.Links != nil && s.H.Links.Status(p.Name)["allglance"]
	agErr := ""
	for i := 0; i < days; i++ {
		d := from.AddDate(0, 0, i).Format(dateFmt)
		dd := day{Date: d, Blocks: []house.AGBlock{}, Heard: []store.Event{}}
		if ag && agErr == "" {
			if b, err := s.H.Links.CalendarDay(ctx, p.Name, d); err != nil {
				agErr = "ALLGlance's calendar isn't answering: " + err.Error()
			} else if b != nil {
				dd.Blocks = b
			}
		}
		if ev, _ := s.DB.Events(ctx, p.ID, d, d); ev != nil {
			dd.Heard = ev
		}
		out = append(out, dd)
	}
	writeJSON(w, 200, map[string]any{"days": out, "allglance": ag, "error": agErr})
}

// setEvent: {do: add|dismissed|new, title, date, time, minutes}. The person
// can fix what Omi heard before it goes to the ALLGlance calendar.
func (s *Server) setEvent(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Do, Title, Date, Time string
		Minutes               *int
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx, p := r.Context(), person(r)
	e, err := s.DB.Event(ctx, idOf(r), p.ID)
	if err != nil {
		fail(w, 404, "No such event")
		return
	}
	if t := clipName(in.Title); t != "" {
		e.Title = t
	}
	if in.Date != "" {
		if _, err := time.Parse(dateFmt, in.Date); err != nil {
			fail(w, 400, "date is YYYY-MM-DD")
			return
		}
		e.Date = in.Date
	}
	if in.Time != "" || in.Do == "add" {
		if in.Time != "" {
			if _, err := time.Parse("15:04", in.Time); err != nil {
				fail(w, 400, "time is HH:MM (24 hours), or empty for all day")
				return
			}
		}
		e.Time = in.Time
	}
	if in.Minutes != nil && *in.Minutes >= 0 && *in.Minutes <= 24*60 {
		e.Minutes = *in.Minutes
	}
	switch in.Do {
	case "add":
		if err := s.H.Links.AddEvent(ctx, s.DB, p, e); err != nil {
			fail(w, 400, err.Error())
			return
		}
		go s.H.Links.Flush(context.WithoutCancel(ctx), s.DB)
	case "dismissed", "new", "":
		if in.Do != "" {
			e.Status = in.Do
		}
		s.DB.SetEvent(ctx, e)
		if in.Do == "" && e.Status == "added" && strings.HasPrefix(e.Ref, "dayglance:") {
			// already on the calendar: send the new title and day there too
			s.DB.Enqueue(ctx, fmt.Sprintf("calupd:%d:%d", p.ID, e.ID), "{}")
			go s.H.Links.Flush(context.WithoutCancel(ctx), s.DB)
		}
	default:
		fail(w, 400, "do is add, dismissed or new")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) agTasks(w http.ResponseWriter, r *http.Request) {
	p := person(r)
	if s.H.Links == nil || !s.H.Links.Status(p.Name)["allglance"] {
		writeJSON(w, 200, map[string]any{"allglance": false, "tasks": []any{}})
		return
	}
	tasks, err := s.H.Links.Tasks(r.Context(), p.Name)
	if err != nil {
		writeJSON(w, 200, map[string]any{"allglance": true, "tasks": []any{}, "error": "ALLGlance isn't answering: " + err.Error()})
		return
	}
	open := []house.AGTask{}
	for _, t := range tasks {
		if !t.Completed {
			open = append(open, t)
		}
	}
	writeJSON(w, 200, map[string]any{"allglance": true, "tasks": open})
}

func (s *Server) agTaskDone(w http.ResponseWriter, r *http.Request) {
	var in struct{ Done bool }
	if !readJSON(w, r, &in) {
		return
	}
	ctx, p := r.Context(), person(r)
	src, id := r.PathValue("source"), r.PathValue("tid")
	if err := s.H.Links.FinishTask(ctx, p.Name, src, id, in.Done); err != nil {
		fail(w, 502, err.Error())
		return
	}
	// an Omi to-do that points at this task follows along
	if acts, _ := s.DB.Actions(ctx, p.ID, ""); in.Done {
		for _, a := range acts {
			if a.Ref == src+":"+id && a.Status == "added" {
				s.DB.SetAction(ctx, a.ID, p.ID, "done", a.Ref)
			}
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) writeDay(w http.ResponseWriter, r *http.Request) {
	var in struct{ Date string }
	if !readJSON(w, r, &in) {
		return
	}
	d, err := time.ParseInLocation(dateFmt, in.Date, s.loc())
	if err != nil {
		d = time.Now().In(s.loc())
	}
	ds, err := s.H.WriteDay(r.Context(), person(r).ID, d)
	if err != nil {
		fail(w, 502, "Couldn't write the day: "+err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"summary": ds})
}

func (s *Server) voices(w http.ResponseWriter, r *http.Request) {
	v, _ := s.DB.Voices(r.Context(), person(r).ID)
	if v == nil {
		v = []store.Voice{}
	}
	writeJSON(w, 200, map[string]any{"voices": v, "on": s.H.Argos.Voice != "",
		"training_until": s.H.TrainingUntil(r.Context(), person(r).ID)})
}

// trainVoice starts (or with {"stop":true} ends) the person's voice training.
func (s *Server) trainVoice(w http.ResponseWriter, r *http.Request) {
	var in struct{ Stop bool }
	readJSONOptional(r, &in)
	ctx, p := r.Context(), person(r)
	if s.H.Argos.Voice == "" {
		fail(w, 400, "Voice labels are off. Set OMI_VOICE_MODEL (Argos's speaker-embed) first")
		return
	}
	if in.Stop {
		s.H.StopTraining(ctx, p.ID)
		writeJSON(w, 200, map[string]any{"training_until": 0})
		return
	}
	until, err := s.H.TrainVoice(ctx, p.ID)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"training_until": until, "read": trainingText})
}

// trainingText is read aloud while training: about a minute, varied sounds.
const trainingText = "Omi, this is my voice. I'm reading this so you can tell me apart from the people around me. " +
	"The quick brown fox jumps over the lazy dog. A warm breeze moved through the pines by the lake. " +
	"Pack my box with five dozen liquor jugs. We should check the truck, the garden, and the server before the weekend. " +
	"My favourite things are good coffee, long drives, and a quiet house in the morning. " +
	"Numbers too: one, two, three, four, five, six, seven, eight, nine, ten. " +
	"That's all for now. Thanks, Omi."

func (s *Server) keepConv(w http.ResponseWriter, r *http.Request) {
	c, err := s.DB.Conversation(r.Context(), idOf(r), person(r).ID)
	if err != nil {
		fail(w, 404, "No such conversation")
		return
	}
	if err := s.H.Keep(r.Context(), c.ID); err != nil {
		fail(w, 500, err.Error())
		return
	}
	go s.H.Tick(context.WithoutCancel(r.Context()), time.Now())
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) nameVoice(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string
		Me   bool
	}
	if !readJSON(w, r, &in) {
		return
	}
	name := clipName(in.Name)
	if name == "" {
		fail(w, 400, "Give the voice a name")
		return
	}
	if err := s.DB.NameVoice(r.Context(), idOf(r), person(r).ID, name, in.Me); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fail(w, 404, "No such voice")
		} else {
			fail(w, 500, err.Error())
		}
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// mark starts or ends a marked conversation (the pendant's single tap, or
// the button on the page and in the app).
func (s *Server) mark(w http.ResponseWriter, r *http.Request) {
	said, err := s.H.ToggleMark(r.Context(), person(r).ID, time.Now().UnixMilli())
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"said": said, "marked": said == "mark started"})
}

// glance is what the phone's widgets show.
func (s *Server) glance(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), person(r)
	now := time.Now().In(s.loc())
	d, _ := s.H.Day(ctx, p.ID, now)
	out := map[string]any{"conversations": len(d.Conversations), "todos": len(d.Actions)}
	for _, c := range d.Conversations {
		if c.Status == "done" {
			out["last_title"], out["last_at"] = c.Title, c.Start
			break
		}
	}
	if d.Summary != nil {
		out["day_title"] = d.Summary.Title
	}
	if acts, _ := s.DB.Actions(ctx, p.ID, "new"); len(acts) > 0 {
		out["todos"] = len(acts)
		out["next_todo"] = acts[0].Text
	}
	_, err := s.DB.OpenMark(ctx, p.ID)
	out["marked"] = err == nil
	// next thing on the calendar today: heard events, then ALLGlance
	hhmm := now.Format("15:04")
	if ev, _ := s.DB.Events(ctx, p.ID, now.Format(dateFmt), now.AddDate(0, 0, 7).Format(dateFmt)); len(ev) > 0 {
		for _, e := range ev {
			if e.Date > now.Format(dateFmt) || e.Time == "" || e.Time >= hhmm {
				out["next_event"] = strings.TrimSpace(e.Date + " " + e.Time + " " + e.Title)
				break
			}
		}
	}
	if s.H.Links != nil && s.H.Links.Status(p.Name)["allglance"] {
		if b, err := s.H.Links.CalendarDay(ctx, p.Name, now.Format(dateFmt)); err == nil {
			for _, x := range b {
				if !x.Completed && (x.AllDay || x.StartTime >= hhmm) {
					out["next_event"] = strings.TrimSpace(x.StartTime + " " + x.Title)
					break
				}
			}
		}
	}
	writeJSON(w, 200, out)
}

// setPendant: the app reports settings changed on the phone.
func (s *Server) setPendant(w http.ResponseWriter, r *http.Request) {
	var in house.Pendant
	if !readJSON(w, r, &in) {
		return
	}
	if err := in.Check(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, p := r.Context(), person(r)
	pr := house.ReadPrefs(p.Prefs)
	if pr.Pendant == nil {
		pr.Pendant = &house.Pendant{}
	}
	if in.Muted != nil {
		pr.Pendant.Muted = in.Muted
	}
	if in.Light != nil {
		pr.Pendant.Light = in.Light
	}
	if in.Gain != nil {
		pr.Pendant.Gain = in.Gain
	}
	if in.Buzz != nil {
		pr.Pendant.Buzz = in.Buzz
	}
	if in.PausedLight != nil {
		pr.Pendant.PausedLight = in.PausedLight
	}
	if err := s.savePrefs(ctx, p, pr); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"pendant": pr.Pendant})
}

// voiceMap is the person's voice names by id, for transcripts.
func (s *Server) voiceMap(ctx context.Context, person int64) map[int64]string {
	out := map[int64]string{}
	if v, err := s.DB.Voices(ctx, person); err == nil {
		for _, x := range v {
			out[x.ID] = x.Name
		}
	}
	return out
}

// phoneAsk is the phone's own ask (the assistant button, or typing): a WAV
// from the phone's microphone, or {"question": "..."}. Same answer path as
// the pendant: FAITH with the person's own token, else Argos on their notes.
func (s *Server) phoneAsk(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), person(r)
	var q string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "audio/") {
		wav, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20)) // about two minutes
		if err != nil || len(wav) < 44+16*2*300 {
			fail(w, 400, "I didn't hear a question")
			return
		}
		q, err = s.H.Argos.Transcribe(ctx, wav, "high")
		if err != nil {
			fail(w, 502, "I couldn't write the question down: "+err.Error())
			return
		}
	} else {
		var in struct{ Question string }
		if !readJSON(w, r, &in) {
			return
		}
		q = in.Question
	}
	q = strings.TrimSpace(q)
	if q == "" {
		fail(w, 400, "I didn't hear a question")
		return
	}
	id, _ := s.DB.StartAsk(ctx, p.ID, "phone", time.Now().UnixMilli())
	a := store.Ask{ID: id, End: time.Now().UnixMilli(), Question: q, Status: "thinking"}
	s.DB.UpdateAsk(ctx, a)
	ans, via, err := s.H.Ask(ctx, p.ID, q)
	if err != nil {
		a.Status, a.Answer = "failed", "No answer: "+err.Error()
		s.DB.UpdateAsk(ctx, a)
		fail(w, 502, a.Answer)
		return
	}
	a.Answer, a.Via, a.Status = ans, via, "answered"
	s.DB.UpdateAsk(ctx, a)
	writeJSON(w, 200, map[string]any{"id": id, "question": q, "answer": ans, "via": via})
}

// ignoreConv: {"ignore": true} sets a conversation aside as not about the
// person (no memories, to-dos, plans, search, asks or day summary);
// false brings it back.
func (s *Server) ignoreConv(w http.ResponseWriter, r *http.Request) {
	var in struct{ Ignore bool }
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.H.Ignore(r.Context(), person(r).ID, idOf(r), in.Ignore); err != nil {
		fail(w, 404, "No such conversation")
		return
	}
	go s.H.Tick(context.WithoutCancel(r.Context()), time.Now())
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// editSegment: {"text": "..."} fixes what was written down; {"hidden": true}
// leaves the piece out. The conversation is summed up again.
func (s *Server) editSegment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text   *string `json:"text"`
		Hidden *bool   `json:"hidden"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Text != nil {
		t := strings.TrimSpace(*in.Text)
		if t == "" || len(t) > 4000 {
			fail(w, 400, "The text is 1 to 4000 characters. To drop a piece, hide it")
			return
		}
		in.Text = &t
	}
	conv, err := s.DB.EditSegment(r.Context(), idOf(r), person(r).ID, in.Text, in.Hidden)
	if err != nil {
		fail(w, 404, "No such piece")
		return
	}
	go s.H.Tick(context.WithoutCancel(r.Context()), time.Now())
	writeJSON(w, 200, map[string]any{"conversation": conv})
}

var macRe = regexp.MustCompile(`^[0-9A-F]{2}(:[0-9A-F]{2}){5}$`)

// setBond: {"address","name"}, the pendant the phone just picked.
func (s *Server) setBond(w http.ResponseWriter, r *http.Request) {
	var in house.Bond
	if !readJSON(w, r, &in) {
		return
	}
	in.Address = strings.ToUpper(strings.TrimSpace(in.Address))
	if !macRe.MatchString(in.Address) || len(in.Name) > 60 || strings.ContainsAny(in.Name, "\n\r") {
		fail(w, 400, "address is a Bluetooth address like AA:BB:CC:DD:EE:FF")
		return
	}
	ctx, p := r.Context(), person(r)
	pr := house.ReadPrefs(p.Prefs)
	pr.Bond = &in
	if err := s.savePrefs(ctx, p, pr); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// pairLogin: {"name","password","device"}. The app signs in with the
// person's Omi login and gets its device key; no code needed. The login's
// lockout applies, and the session it starts is dropped at once.
func (s *Server) pairLogin(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, Password, Device string }
	if !readJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	tok, err := Login(ctx, s.DB, in.Name, in.Password)
	if err != nil {
		fail(w, 401, err.Error())
		return
	}
	id, err := s.DB.SessionPerson(ctx, HashToken(tok))
	s.DB.DropSession(ctx, HashToken(tok))
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s.giveDeviceKey(w, r, id, in.Device)
}

// pairDevice: {"device"} from a signed-in page session (or Authentik): the
// app signed in on the Omi page inside it and asks for its key.
func (s *Server) pairDevice(w http.ResponseWriter, r *http.Request) {
	var in struct{ Device string }
	if !readJSON(w, r, &in) {
		return
	}
	s.giveDeviceKey(w, r, person(r).ID, in.Device)
}

// giveDeviceKey makes the phone's key. A phone paired again under the same
// name replaces its old key, so a reinstall is the same phone in Devices.
func (s *Server) giveDeviceKey(w http.ResponseWriter, r *http.Request, person int64, device string) {
	ctx := r.Context()
	name := clipName(strings.TrimSpace(device))
	if name == "" {
		name = "phone"
	}
	if keys, err := s.DB.Keys(ctx, person); err == nil {
		for _, k := range keys {
			if k.Kind == "device" && k.Name == name && k.Person == person {
				s.DB.DropKey(ctx, k.Hash, person)
			}
		}
	}
	key, err := NewKey(ctx, s.DB, "device", person, name)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	p, _ := s.DB.Person(ctx, person)
	out := map[string]any{"key": key, "person": p.Name}
	if b := house.ReadPrefs(p.Prefs).Bond; b != nil {
		out["pendant"] = b
	}
	writeJSON(w, 200, out)
}
