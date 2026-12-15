package web

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/wizard815/omi-local/internal/audio"
	"github.com/wizard815/omi-local/internal/fakes"
	"github.com/wizard815/omi-local/internal/house"
	"github.com/wizard815/omi-local/internal/store"
)

func TestHTTP_EventsVoicesAndMarksStayWithTheirPerson(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	wiz := r.client("Wizard", "wizard-password-1")
	kid := r.client("Kid", "kid-password-123")
	today := time.Now().UTC().Format("2006-01-02")
	id, _ := r.DB.AddEvent(ctx, store.Event{Person: r.Wiz.ID, Title: "Dentist", Date: today, Time: "15:00"})
	var cal struct {
		Days []struct {
			Date  string
			Heard []store.Event
		}
		Allglance bool
	}
	read(r.do(wiz, "GET", "/api/calendar?from="+today, nil, nil), &cal)
	if len(cal.Days) != 7 || len(cal.Days[0].Heard) != 1 || cal.Allglance {
		t.Fatalf("calendar %+v", cal)
	}
	read(r.do(kid, "GET", "/api/calendar?from="+today, nil, nil), &cal)
	if len(cal.Days[0].Heard) != 0 {
		t.Fatal("Kid sees Wizard's events")
	}
	path := fmt.Sprintf("/api/events/%d", id)
	if res := r.do(kid, "POST", path, map[string]string{"do": "dismissed"}, nil); res.StatusCode != 404 {
		t.Fatalf("Kid changed Wizard's event: %d", res.StatusCode)
	}
	if res := r.do(wiz, "POST", path, map[string]string{"do": "add"}, nil); res.StatusCode != 400 {
		t.Fatalf("adding without ALLGlance set up must say so: %d", res.StatusCode)
	}
	if res := r.do(wiz, "POST", path, map[string]string{"time": "25:99"}, nil); res.StatusCode != 400 {
		t.Fatalf("bad time: %d", res.StatusCode)
	}
	if res := r.do(wiz, "POST", path, map[string]string{"do": "dismissed", "time": "16:30"}, nil); res.StatusCode != 200 {
		t.Fatalf("dismiss %d", res.StatusCode)
	}
	if e, _ := r.DB.Event(ctx, id, r.Wiz.ID); e.Status != "dismissed" || e.Time != "16:30" {
		t.Fatalf("event %+v", e)
	}

	vid, _ := r.DB.AddVoice(ctx, r.Wiz.ID, "Voice 1", []float32{1, 0})
	vpath := fmt.Sprintf("/api/voices/%d", vid)
	if res := r.do(kid, "PUT", vpath, map[string]any{"name": "Gotcha"}, nil); res.StatusCode != 404 {
		t.Fatalf("Kid renamed Wizard's voice: %d", res.StatusCode)
	}
	if res := r.do(wiz, "PUT", vpath, map[string]any{"name": "Me", "me": true}, nil); res.StatusCode != 200 {
		t.Fatalf("name voice %d", res.StatusCode)
	}

	// a tap from the page starts and ends a marked talk
	var m struct{ Marked bool }
	read(r.do(wiz, "POST", "/api/mark", nil, nil), &m)
	if !m.Marked {
		t.Fatal("mark should start")
	}
	if _, err := r.DB.OpenMark(ctx, r.Kid.ID); err == nil {
		t.Fatal("Wizard's mark is not the Kid's")
	}
	read(r.do(wiz, "POST", "/api/mark", nil, nil), &m)
	if m.Marked {
		t.Fatal("second tap ends it")
	}
}

func TestHTTP_PendantSettingsAndWidgets(t *testing.T) {
	r := newRig(t)
	wiz := r.client("Wizard", "wizard-password-1")
	key := r.pairPhone(wiz, 0)
	auth := map[string]string{"Authorization": "Bearer " + key}
	if res := r.do(nil, "PUT", "/api/v1/pendant", map[string]int{"light": 150}, auth); res.StatusCode != 400 {
		t.Fatalf("light out of range: %d", res.StatusCode)
	}
	if res := r.do(nil, "PUT", "/api/v1/pendant", map[string]any{"light": 20, "muted": true}, auth); res.StatusCode != 200 {
		t.Fatalf("pendant %d", res.StatusCode)
	}
	// the page sees what the phone set, and the phone sees what the page sets
	var pr struct{ Prefs house.Prefs }
	read(r.do(wiz, "GET", "/api/prefs", nil, nil), &pr)
	if pr.Prefs.Pendant == nil || *pr.Prefs.Pendant.Light != 20 || !*pr.Prefs.Pendant.Muted {
		t.Fatalf("prefs %+v", pr.Prefs.Pendant)
	}
	g := 7
	pr.Prefs.Pendant.Gain = &g
	pr.Prefs.QuietMin = 5
	if res := r.do(wiz, "PUT", "/api/prefs", pr.Prefs, nil); res.StatusCode != 200 {
		t.Fatalf("put prefs %d", res.StatusCode)
	}
	var me struct {
		Pendant  house.Pendant
		QuietMin int `json:"quiet_min"`
	}
	read(r.do(nil, "GET", "/api/v1/me", nil, auth), &me)
	if me.Pendant.Gain == nil || *me.Pendant.Gain != 7 || me.QuietMin != 5 {
		t.Fatalf("me %+v", me)
	}
	var gl map[string]any
	body := read(r.do(nil, "GET", "/api/v1/glance", nil, auth), &gl)
	if _, ok := gl["conversations"]; !ok {
		t.Fatalf("glance %s", body)
	}
	if res := r.do(nil, "GET", "/api/v1/glance", nil, nil); res.StatusCode != 401 {
		t.Fatal("widgets need the device key")
	}
	// House page: models and queue, admins only
	var st struct {
		Models map[string]string
		Queue  store.Queue
	}
	read(r.do(wiz, "GET", "/api/status", nil, nil), &st)
	if st.Models["speech"] != "whisper-1" || st.Queue.Outbox == nil {
		t.Fatalf("status %+v", st)
	}
	kid := r.client("Kid", "kid-password-123")
	if res := r.do(kid, "GET", "/api/status", nil, nil); res.StatusCode != 403 {
		t.Fatalf("members don't get the House page: %d", res.StatusCode)
	}
}

func TestHTTP_PhoneAsksWithItsOwnMicOrTyping(t *testing.T) {
	r := newRig(t)
	wiz := r.client("Wizard", "wizard-password-1")
	key := r.pairPhone(wiz, 0)
	auth := map[string]string{"Authorization": "Bearer " + key}
	var out struct{ Question, Answer, Via string }
	res := r.do(nil, "POST", "/api/v1/ask", map[string]string{"question": "what did Ana say?"}, auth)
	if res.StatusCode != 200 {
		t.Fatalf("typed ask %d %s", res.StatusCode, read(res, nil))
	}
	read(res, &out)
	if out.Question != "what did Ana say?" || out.Answer == "" || out.Via != "argos" {
		t.Fatalf("typed ask %+v", out)
	}
	pend, _ := fakes.NewPendant()
	defer pend.Close()
	wav := audio.WAV(pend.PCM(4, 1500, 300))
	res = r.do(nil, "POST", "/api/v1/ask", wav, map[string]string{"Authorization": "Bearer " + key, "Content-Type": "audio/wav"})
	read(res, &out)
	if res.StatusCode != 200 || out.Question != fakes.Lines[4] {
		t.Fatalf("spoken ask %d %+v", res.StatusCode, out)
	}
	if res := r.do(wiz, "POST", "/api/v1/ask", map[string]string{"question": "x"}, nil); res.StatusCode != 401 {
		t.Fatalf("page session used the phone route: %d", res.StatusCode)
	}
}
