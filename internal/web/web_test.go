package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wizard815/omi-local/internal/argos"
	"github.com/wizard815/omi-local/internal/fakes"
	"github.com/wizard815/omi-local/internal/house"
	"github.com/wizard815/omi-local/internal/omi"
	"github.com/wizard815/omi-local/internal/store"
)

type rig struct {
	t   *testing.T
	S   *Server
	TS  *httptest.Server
	DB  *store.DB
	Wiz store.Person
	Kid store.Person
}

func newRig(t *testing.T) *rig {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "omi.db"))
	if err != nil {
		t.Fatal(err)
	}
	fa := fakes.NewArgos()
	t.Cleanup(func() { fa.Close(); db.Close() })
	s := &Server{DB: db, Authentik: Authentik{Secret: "gate-secret"}}
	ac := &argos.Client{URL: fa.URL + "/v1", STT: "whisper-1", Chat: "omi", Embed: "omi-embed", On: s.ModelsOn}
	s.H = house.New(db, ac, house.Config{Data: t.TempDir(), KeepAudio: 7, Loc: time.UTC}, &house.Links{Token: func(string, string) string { return "" }})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.H.Start(ctx, 1)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	r := &rig{t: t, S: s, TS: ts, DB: db}
	r.Wiz, _ = db.AddPerson(ctx, "Wizard", "admin")
	r.Kid, _ = db.AddPerson(ctx, "Kid", "member")
	SetPassword(ctx, db, r.Wiz.ID, "wizard-password-1")
	SetPassword(ctx, db, r.Kid.ID, "kid-password-123")
	db.SetAuthentik(ctx, r.Kid.ID, "kiddo")
	return r
}

// client signs a person in and returns a page client.
func (r *rig) client(name, pw string) *http.Client {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	res := r.do(c, "POST", "/api/login", map[string]string{"name": name, "password": pw}, nil)
	if res.StatusCode != 200 {
		r.t.Fatalf("login %s: %d", name, res.StatusCode)
	}
	return c
}

func (r *rig) do(c *http.Client, method, path string, body any, hdr map[string]string) *http.Response {
	r.t.Helper()
	var rd io.Reader
	if b, ok := body.([]byte); ok {
		rd = bytes.NewReader(b)
	} else if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, r.TS.URL+path, rd)
	req.Header.Set("X-Omi", "1")
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	if c == nil {
		c = http.DefaultClient
	}
	res, err := c.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func read(res *http.Response, v any) string {
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if v != nil {
		json.Unmarshal(b, v)
	}
	return string(b)
}

func (r *rig) pairPhone(c *http.Client, forPerson int64) string {
	var pc struct{ Code string }
	read(r.do(c, "POST", "/api/pair-code", map[string]int64{"person": forPerson}, nil), &pc)
	var out struct{ Key, Person string }
	res := r.do(nil, "POST", "/api/v1/pair", map[string]string{"code": pc.Code, "name": "Pixel"}, nil)
	read(res, &out)
	if !strings.HasPrefix(out.Key, DevicePrefix) {
		r.t.Fatalf("pair: %+v", out)
	}
	// the code works once
	if res := r.do(nil, "POST", "/api/v1/pair", map[string]string{"code": pc.Code}, nil); res.StatusCode != 401 {
		r.t.Fatalf("code reused: %d", res.StatusCode)
	}
	return out.Key
}

func body(packets [][]byte) []byte {
	var b bytes.Buffer
	for _, p := range packets {
		binary.Write(&b, binary.LittleEndian, uint16(len(p)))
		b.Write(p)
	}
	return b.Bytes()
}

func TestHTTP_PhonePairsAndUploads(t *testing.T) {
	r := newRig(t)
	wiz := r.client("Wizard", "wizard-password-1")
	key := r.pairPhone(wiz, 0)
	auth := map[string]string{"Authorization": "Bearer " + key}
	pend, _ := fakes.NewPendant()
	defer pend.Close()
	start := time.Now().Add(-time.Minute).UnixMilli()
	b := body(pend.Say(2, 1500, 1200))
	path := fmt.Sprintf("/api/v1/audio?device=pendant-AA&seq=1&start=%d&codec=21", start)
	if res := r.do(nil, "POST", path, b, auth); res.StatusCode != 200 {
		t.Fatalf("upload %d %s", res.StatusCode, read(res, nil))
	}
	if res := r.do(nil, "POST", path, b, auth); res.StatusCode != 200 { // retry is fine
		t.Fatalf("retry %d", res.StatusCode)
	}
	res := r.do(nil, "POST", "/api/v1/events", map[string]any{"device": "pendant-AA", "events": []any{
		map[string]any{"type": "battery", "level": 81}, map[string]any{"type": "info", "firmware": "3.0.8"},
		map[string]any{"type": "button", "code": 2, "at": start + 500}}}, auth)
	if res.StatusCode != 200 || !strings.Contains(read(res, nil), "pause") {
		t.Fatal("events")
	}
	r.S.H.Wait()
	var live struct{ Segments []store.Segment }
	read(r.do(nil, "GET", "/api/v1/live", nil, auth), &live)
	if len(live.Segments) != 1 || live.Segments[0].Text != fakes.Lines[2] {
		t.Fatalf("live %+v", live)
	}
	var devs struct{ Devices []store.Device }
	read(r.do(wiz, "GET", "/api/devices", nil, nil), &devs)
	if len(devs.Devices) != 1 || devs.Devices[0].Battery != 81 || devs.Devices[0].Firmware != "3.0.8" {
		t.Fatalf("devices %+v", devs)
	}
	// bad bodies are refused
	if res := r.do(nil, "POST", path+"x", []byte{5, 0, 1}, auth); res.StatusCode != 400 {
		t.Fatalf("short packet: %d", res.StatusCode)
	}
	old := fmt.Sprintf("/api/v1/audio?device=p&seq=2&start=%d", time.Now().AddDate(0, -3, 0).UnixMilli())
	if res := r.do(nil, "POST", old, b, auth); res.StatusCode != 400 {
		t.Fatalf("a start months away must be refused: %d", res.StatusCode)
	}
}

func TestHTTP_KeysAndSessionsStayInTheirLane(t *testing.T) {
	r := newRig(t)
	wiz := r.client("Wizard", "wizard-password-1")
	kid := r.client("Kid", "kid-password-123")
	wizKey := r.pairPhone(wiz, 0)
	pend, _ := fakes.NewPendant()
	defer pend.Close()
	r.do(nil, "POST", fmt.Sprintf("/api/v1/audio?device=w&seq=1&start=%d", time.Now().Add(-time.Hour).UnixMilli()),
		body(pend.Say(2, 1500, 1200)), map[string]string{"Authorization": "Bearer " + wizKey})
	r.S.H.Wait()
	convs, _ := r.DB.Conversations(context.Background(), r.Wiz.ID, 0, 1<<62, 5)
	if len(convs) != 1 {
		t.Fatal("no conversation")
	}
	id := fmt.Sprint(convs[0].ID)
	if res := r.do(kid, "GET", "/api/conversations/"+id, nil, nil); res.StatusCode != 404 {
		t.Fatalf("kid read Wizard's conversation: %d", res.StatusCode)
	}
	if res := r.do(kid, "DELETE", "/api/conversations/"+id, nil, nil); res.StatusCode != 404 {
		t.Fatalf("kid deleted Wizard's conversation: %d", res.StatusCode)
	}
	if res := r.do(wiz, "GET", "/api/conversations/"+id, nil, nil); res.StatusCode != 200 {
		t.Fatal("Wizard can't read own")
	}
	// the phone's key is not a page login, and the page needs X-Omi on writes
	if res := r.do(nil, "GET", "/api/day", nil, map[string]string{"Authorization": "Bearer " + wizKey}); res.StatusCode != 401 {
		t.Fatalf("device key opened the page: %d", res.StatusCode)
	}
	if res := r.do(wiz, "POST", "/api/end", nil, map[string]string{"X-Omi": ""}); res.StatusCode != 403 {
		t.Fatalf("write without X-Omi: %d", res.StatusCode)
	}
	// members can't do Wizard things or pair someone else's phone
	for _, p := range []string{"/api/people", "/api/status", "/api/model-calls"} {
		if res := r.do(kid, "GET", p, nil, nil); res.StatusCode != 403 {
			t.Fatalf("kid opened %s: %d", p, res.StatusCode)
		}
	}
	for _, w := range []struct{ m, p string }{{"POST", "/api/people"}, {"PUT", fmt.Sprintf("/api/people/%d", r.Kid.ID)}, {"PUT", "/api/model-calls"}} {
		if res := r.do(kid, w.m, w.p, map[string]any{"name": "x", "role": "admin", "on": false}, nil); res.StatusCode != 403 {
			t.Fatalf("kid changed %s %s: %d", w.m, w.p, res.StatusCode)
		}
	}
	if res := r.do(kid, "POST", "/api/pair-code", map[string]int64{"person": r.Wiz.ID}, nil); res.StatusCode != 403 {
		t.Fatalf("kid paired for Wizard: %d", res.StatusCode)
	}
	// a wrong password locks after five tries
	for i := 0; i < 5; i++ {
		r.do(nil, "POST", "/api/login", map[string]string{"name": "Kid", "password": "wrong-wrong-wrong"}, nil)
	}
	if res := r.do(nil, "POST", "/api/login", map[string]string{"name": "Kid", "password": "kid-password-123"}, nil); res.StatusCode != 401 {
		t.Fatalf("not locked: %d", res.StatusCode)
	}
}

func TestHTTP_AuthentikGate(t *testing.T) {
	r := newRig(t)
	gate := func(secret, user string) int {
		return r.do(nil, "GET", "/api/me", nil, map[string]string{"X-Authentik-Gate": secret, "X-Authentik-Username": user}).StatusCode
	}
	if c := gate("gate-secret", "kiddo"); c != 200 {
		t.Fatalf("gate with secret: %d", c)
	}
	if c := gate("wrong", "kiddo"); c != 401 {
		t.Fatalf("gate without the secret: %d", c)
	}
	if c := gate("gate-secret", "stranger"); c != 401 {
		t.Fatalf("unknown Authentik user got in: %d", c)
	}
	var me struct{ Person store.Person }
	read(r.do(nil, "GET", "/api/me", nil, map[string]string{"X-Authentik-Gate": "gate-secret", "X-Authentik-Username": "kiddo"}), &me)
	if me.Person.Name != "Kid" || me.Person.Role != "member" {
		t.Fatalf("gate person %+v", me)
	}
	// the admin links an existing person on the House page
	wiz := r.client("Wizard", "wizard-password-1")
	if c := gate("gate-secret", "wizard815"); c != 401 {
		t.Fatalf("not linked yet: %d", c)
	}
	if res := r.do(wiz, "PUT", fmt.Sprintf("/api/people/%d", r.Wiz.ID), map[string]string{"authentik": "wizard815"}, nil); res.StatusCode != 200 {
		t.Fatalf("link: %d", res.StatusCode)
	}
	read(r.do(nil, "GET", "/api/me", nil, map[string]string{"X-Authentik-Gate": "gate-secret", "X-Authentik-Username": "wizard815"}), &me)
	if me.Person.Name != "Wizard" {
		t.Fatalf("linked person %+v", me)
	}
	if res := r.do(wiz, "PUT", fmt.Sprintf("/api/people/%d", r.Kid.ID), map[string]string{"authentik": "WIZARD815"}, nil); res.StatusCode != 400 {
		t.Fatalf("two people got one Authentik user: %d", res.StatusCode)
	}
}

func TestHTTP_MCPReadsOnePerson(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.DB.PlaceSegment(ctx, r.Wiz.ID, "p", 1000, 2000, "the porch light keeps flickering", "", false, 60000)
	r.DB.PlaceSegment(ctx, r.Kid.ID, "k", 1000, 2000, "secret plans for the porch party", "", false, 60000)
	kidKey, _ := NewKey(ctx, r.DB, "read", r.Kid.ID, "FAITH")
	devKey, _ := NewKey(ctx, r.DB, "device", r.Kid.ID, "phone")
	call := func(key, tool string, args map[string]any) string {
		res := r.do(nil, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": args}}, map[string]string{"Authorization": "Bearer " + key})
		return read(res, nil)
	}
	out := call(kidKey, "omi_search", map[string]any{"query": "porch"})
	if !strings.Contains(out, "party") || strings.Contains(out, "flickering") {
		t.Fatalf("search %s", out)
	}
	if out := call(devKey, "omi_search", map[string]any{"query": "porch"}); !strings.Contains(out, "read key") {
		t.Fatalf("a device key used /mcp: %s", out)
	}
	res := r.do(nil, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"}, map[string]string{"Authorization": "Bearer " + kidKey})
	if b := read(res, nil); !strings.Contains(b, "omi_day") || strings.Contains(b, "omi_ask") {
		t.Fatalf("tools %s", b)
	}
}

func TestHTTP_ModelCallsSwitch(t *testing.T) {
	r := newRig(t)
	wiz := r.client("Wizard", "wizard-password-1")
	var mc struct{ On bool }
	read(r.do(wiz, "PUT", "/api/model-calls", map[string]bool{"on": false}, nil), &mc)
	if mc.On || r.S.ModelsOn(context.Background()) {
		t.Fatal("still on")
	}
	if res := r.do(wiz, "POST", "/api/ask", map[string]string{"question": "what did I do?"}, nil); res.StatusCode != 502 || !strings.Contains(read(res, nil), "switched off") {
		t.Fatal("ask must say model calls are off")
	}
	r.S.ModelsOff = true // OMI_MODEL_CALLS=off wins over the page
	read(r.do(wiz, "PUT", "/api/model-calls", map[string]bool{"on": true}, nil), &mc)
	if mc.On {
		t.Fatal("forced off was overridden")
	}
}

func TestHTTP_PairingCodesCannotBeGuessed(t *testing.T) {
	r := newRig(t)
	wiz := r.client("Wizard", "wizard-password-1")
	var pc struct{ Code string }
	read(r.do(wiz, "POST", "/api/pair-code", map[string]int64{"person": 0}, nil), &pc)
	for i := 0; i < 10; i++ {
		wrong := fmt.Sprintf("%06d", i)
		if wrong == pc.Code {
			wrong = "999999x"
		}
		if res := r.do(nil, "POST", "/api/v1/pair", map[string]string{"code": wrong}, nil); res.StatusCode != 401 {
			t.Fatalf("wrong code %s: %d", wrong, res.StatusCode)
		}
	}
	// ten misses cancelled the open code, even the right one
	if res := r.do(nil, "POST", "/api/v1/pair", map[string]string{"code": pc.Code}, nil); res.StatusCode != 401 {
		t.Fatalf("code should be cancelled after guessing: %d", res.StatusCode)
	}
	// a fresh code works again
	r.pairPhone(wiz, 0)
}

func TestHTTP_PhoneSendsTheSDCard(t *testing.T) {
	r := newRig(t)
	wiz := r.client("Wizard", "wizard-password-1")
	key := r.pairPhone(wiz, 0)
	auth := map[string]string{"Authorization": "Bearer " + key}
	pend, _ := fakes.NewPendant()
	defer pend.Close()
	then := time.Now().Add(-3 * time.Hour).UnixMilli()
	b := omi.SDRecords(then, pend.Frames(pend.PCM(2, 1500, 1200)))
	path := "/api/v1/sd?device=pendant-AA&seq=40&codec=21"
	if res := r.do(nil, "POST", path, b, auth); res.StatusCode != 200 {
		t.Fatalf("sd %d %s", res.StatusCode, read(res, nil))
	}
	if res := r.do(nil, "POST", path, b[:30], auth); res.StatusCode != 400 {
		t.Fatalf("broken records: %d", res.StatusCode)
	}
	if res := r.do(nil, "POST", "/api/v1/sd?device=pendant-AA&seq=41", b, nil); res.StatusCode != 401 {
		t.Fatalf("no key: %d", res.StatusCode)
	}
	r.S.H.Wait()
	segs, _ := r.DB.Between(context.Background(), r.Wiz.ID, 0, 1<<62)
	if len(segs) != 1 || segs[0].Text != fakes.Lines[2] || segs[0].Start > then+2000 {
		t.Fatalf("segments %+v", segs)
	}
}

func TestHTTP_PhoneTodosStayWithTheirPerson(t *testing.T) {
	r := newRig(t)
	wiz := r.client("Wizard", "wizard-password-1")
	kid := r.client("Kid", "kid-password-123")
	wkey := r.pairPhone(wiz, 0)
	kkey := r.pairPhone(kid, 0)
	wa := map[string]string{"Authorization": "Bearer " + wkey}
	ka := map[string]string{"Authorization": "Bearer " + kkey}
	var got struct{ ID int64 }
	if res := r.do(nil, "POST", "/api/v1/todos", map[string]string{"text": "  buy   milk ", "due": "2026-12-24"}, wa); res.StatusCode != 200 {
		t.Fatalf("add %d %s", res.StatusCode, read(res, nil))
	} else {
		read(res, &got)
	}
	if res := r.do(nil, "POST", "/api/v1/todos", map[string]string{"text": "x", "due": "soon"}, wa); res.StatusCode != 400 {
		t.Fatalf("bad due: %d", res.StatusCode)
	}
	var list struct{ Actions []store.Action }
	read(r.do(nil, "GET", "/api/v1/actions?status=new", nil, wa), &list)
	if len(list.Actions) != 1 || list.Actions[0].Text != "buy milk" || list.Actions[0].Due != "2026-12-24" {
		t.Fatalf("wizard's list %+v", list.Actions)
	}
	read(r.do(nil, "GET", "/api/v1/actions?status=new", nil, ka), &list)
	if len(list.Actions) != 0 {
		t.Fatalf("the kid sees %+v", list.Actions)
	}
	path := fmt.Sprintf("/api/v1/actions/%d", got.ID)
	if res := r.do(nil, "POST", path, map[string]string{"do": "done"}, ka); res.StatusCode != 404 {
		t.Fatalf("kid ticked wizard's to-do: %d", res.StatusCode)
	}
	if res := r.do(nil, "POST", path, map[string]string{"do": "done"}, wa); res.StatusCode != 200 {
		t.Fatalf("tick %d %s", res.StatusCode, read(res, nil))
	}
	read(r.do(nil, "GET", "/api/v1/actions?status=new", nil, wa), &list)
	if len(list.Actions) != 0 {
		t.Fatalf("still open %+v", list.Actions)
	}
}

func TestHTTP_CalendarLinkShowsOnlyItsPersonsEvents(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	wiz := r.client("Wizard", "wizard-password-1")
	day := time.Now().AddDate(0, 0, 2).Format("2006-01-02")
	r.DB.AddEvent(ctx, store.Event{Person: r.Wiz.ID, Title: "Dentist, then lunch; bring card", Date: day, Time: "14:30", Minutes: 45})
	r.DB.AddEvent(ctx, store.Event{Person: r.Kid.ID, Title: "Kid's party", Date: day})
	var k struct{ Key string }
	read(r.do(wiz, "POST", "/api/keys", map[string]string{"kind": "calendar", "name": "Fossify"}, nil), &k)
	if !strings.HasPrefix(k.Key, CalendarPrefix) {
		t.Fatalf("key %q", k.Key)
	}
	res := r.do(nil, "GET", "/cal/"+k.Key+".ics", nil, nil)
	body := read(res, nil)
	if res.StatusCode != 200 || !strings.Contains(body, `SUMMARY:Dentist\, then lunch\; bring card`) || strings.Contains(body, "party") ||
		!strings.Contains(body, "BEGIN:VCALENDAR\r\n") || !strings.Contains(body, "DTSTART:") {
		t.Fatalf("feed %d %s", res.StatusCode, body)
	}
	// a calendar key opens nothing else, and other keys don't open the feed
	if res := r.do(nil, "GET", "/api/v1/actions", nil, map[string]string{"Authorization": "Bearer " + k.Key}); res.StatusCode != 401 {
		t.Fatalf("calendar key read actions: %d", res.StatusCode)
	}
	dev := r.pairPhone(wiz, 0)
	if res := r.do(nil, "GET", "/cal/"+dev+".ics", nil, nil); res.StatusCode != 404 {
		t.Fatalf("device key opened the feed: %d", res.StatusCode)
	}
	if res := r.do(nil, "GET", "/cal/"+CalendarPrefix+"nope.ics", nil, nil); res.StatusCode != 404 {
		t.Fatalf("made-up key: %d", res.StatusCode)
	}
}

func TestHTTP_EmptyDayHasListsNotNull(t *testing.T) {
	r := newRig(t)
	wiz := r.client("Wizard", "wizard-password-1")
	body := read(r.do(wiz, "GET", "/api/day?date=2001-01-01", nil, nil), nil)
	for _, k := range []string{`"conversations":[]`, `"moments":[]`, `"actions":[]`, `"events":[]`} {
		if !strings.Contains(body, k) {
			t.Fatalf("missing %s in %s", k, body)
		}
	}
}

func TestHTTP_PhoneSignsInToPairAndKeepsItsPendant(t *testing.T) {
	r := newRig(t)
	var bad map[string]any
	if res := r.do(nil, "POST", "/api/v1/pair-login", map[string]string{"name": "Wizard", "password": "nope", "device": "LilGuy"}, nil); res.StatusCode != 401 {
		t.Fatalf("wrong password: %d", res.StatusCode)
	} else {
		read(res, &bad)
	}
	var one struct{ Key, Person string }
	read(r.do(nil, "POST", "/api/v1/pair-login", map[string]string{"name": "Wizard", "password": "wizard-password-1", "device": "LilGuy"}, nil), &one)
	if !strings.HasPrefix(one.Key, DevicePrefix) || one.Person != "Wizard" {
		t.Fatalf("pair %+v", one)
	}
	auth := map[string]string{"Authorization": "Bearer " + one.Key}
	if res := r.do(nil, "PUT", "/api/v1/bond", map[string]string{"address": "aa:bb:cc:dd:ee:ff", "name": "Omi"}, auth); res.StatusCode != 200 {
		t.Fatalf("bond %d", res.StatusCode)
	}
	if res := r.do(nil, "PUT", "/api/v1/bond", map[string]string{"address": "nope"}, auth); res.StatusCode != 400 {
		t.Fatalf("bad bond %d", res.StatusCode)
	}
	// a reinstall pairs again under the same name: the old key goes, the pendant comes back
	var two struct {
		Key     string
		Pendant struct{ Address, Name string }
	}
	read(r.do(nil, "POST", "/api/v1/pair-login", map[string]string{"name": "Wizard", "password": "wizard-password-1", "device": "LilGuy"}, nil), &two)
	if two.Pendant.Address != "AA:BB:CC:DD:EE:FF" || two.Key == one.Key {
		t.Fatalf("second pair %+v", two)
	}
	if res := r.do(nil, "GET", "/api/v1/me", nil, auth); res.StatusCode != 401 {
		t.Fatalf("old key still works: %d", res.StatusCode)
	}
	keys, _ := r.DB.Keys(context.Background(), r.Wiz.ID)
	n := 0
	for _, k := range keys {
		if k.Kind == "device" && k.Name == "LilGuy" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d LilGuy keys", n)
	}
	// the page way: a signed-in session asks for the key; the kid's bond stays the kid's
	kid := r.client("Kid", "kid-password-123")
	var k struct{ Key, Person string }
	read(r.do(kid, "POST", "/api/pair-device", map[string]string{"device": "KidPhone"}, map[string]string{"X-Omi": "1"}), &k)
	if k.Person != "Kid" || !strings.HasPrefix(k.Key, DevicePrefix) {
		t.Fatalf("kid pair %+v", k)
	}
}
