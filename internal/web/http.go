// Package web is Omi's door: the phone API (device keys), the page
// (sign-in or the Authentik gate), /mcp for apps (read keys) and the pairing
// codes that turn a phone into a device key.
package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wizard815/omi-local/internal/house"
	"github.com/wizard815/omi-local/internal/store"
)

//go:embed page.html
var page []byte

type Server struct {
	H         *house.House
	DB        *store.DB
	Authentik Authentik
	ModelsOff bool // OMI_MODEL_CALLS=off: forced off
	Secure    bool // cookies only over https

	mu     sync.Mutex
	pairs  map[string]pairCode
	misses []time.Time // wrong pairing codes in the last 10 minutes
}

type pairCode struct {
	person  int64
	expires time.Time
}

type ctxKey int

const (
	kPerson ctxKey = iota
	kDevice
)

func person(r *http.Request) store.Person {
	p, _ := r.Context().Value(kPerson).(store.Person)
	return p
}

func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; media-src 'self' blob:; img-src 'self' data:")
		w.Write(page)
	})

	// phone (device key)
	m.HandleFunc("POST /api/v1/pair", s.pair)
	m.HandleFunc("POST /api/v1/audio", s.device(s.audio))
	m.HandleFunc("POST /api/v1/sd", s.device(s.sdAudio))
	m.HandleFunc("POST /api/v1/events", s.device(s.events))
	m.HandleFunc("GET /api/v1/live", s.device(s.live))
	m.HandleFunc("GET /api/v1/me", s.device(s.me))
	m.HandleFunc("POST /api/v1/end", s.device(s.end))

	// page (session or gate)
	m.HandleFunc("POST /api/login", s.login)
	m.HandleFunc("POST /api/logout", s.logout)
	m.HandleFunc("GET /api/me", s.page(s.me))
	m.HandleFunc("GET /api/day", s.page(s.day))
	m.HandleFunc("GET /api/live", s.page(s.live))
	m.HandleFunc("GET /api/conversations/{id}", s.page(s.conversation))
	m.HandleFunc("DELETE /api/conversations/{id}", s.page(s.deleteConversation))
	m.HandleFunc("POST /api/conversations/{id}/again", s.page(s.again))
	m.HandleFunc("GET /api/audio/{id}", s.page(s.audioFile))
	m.HandleFunc("POST /api/end", s.page(s.end))
	m.HandleFunc("GET /api/search", s.page(s.search))
	m.HandleFunc("POST /api/ask", s.page(s.ask))
	m.HandleFunc("GET /api/memories", s.page(s.memories))
	m.HandleFunc("DELETE /api/memories/{id}", s.page(s.dropMemory))
	m.HandleFunc("GET /api/actions", s.page(s.actions))
	m.HandleFunc("POST /api/actions/{id}", s.page(s.setAction))
	m.HandleFunc("GET /api/prefs", s.page(s.prefs))
	m.HandleFunc("PUT /api/prefs", s.page(s.setPrefs))
	m.HandleFunc("GET /api/devices", s.page(s.devices))
	m.HandleFunc("DELETE /api/devices/{id}", s.page(s.dropDevice))
	m.HandleFunc("GET /api/keys", s.page(s.keys))
	m.HandleFunc("POST /api/keys", s.page(s.addKey))
	m.HandleFunc("DELETE /api/keys/{id}", s.page(s.dropKey))
	m.HandleFunc("POST /api/pair-code", s.page(s.pairCode))
	m.HandleFunc("PUT /api/password", s.page(s.password))

	// Wizard only
	m.HandleFunc("GET /api/people", s.admin(s.people))
	m.HandleFunc("POST /api/people", s.admin(s.addPerson))
	m.HandleFunc("PUT /api/people/{id}", s.admin(s.editPerson))
	m.HandleFunc("GET /api/model-calls", s.admin(s.modelCalls))
	m.HandleFunc("PUT /api/model-calls", s.admin(s.setModelCalls))
	m.HandleFunc("GET /api/status", s.admin(s.status))

	m.HandleFunc("POST /mcp", s.mcp)
	s.moreRoutes(m)
	return m
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		fail(w, 400, "That body isn't the JSON this needs: "+err.Error())
		return false
	}
	return true
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if t, ok := strings.CutPrefix(h, "Bearer "); ok {
		return strings.TrimSpace(t)
	}
	return ""
}

func idOf(r *http.Request) int64 {
	n, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return n
}

// device lets a phone in with its device key.
func (s *Server) device(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := bearer(r)
		if !strings.HasPrefix(tok, DevicePrefix) {
			fail(w, 401, "Send the phone's device key: Authorization: Bearer omi_dev_…")
			return
		}
		k, err := s.DB.KeyByHash(r.Context(), HashToken(tok))
		if err != nil || k.Kind != "device" {
			fail(w, 401, "That device key isn't known. Pair the phone again on the Omi page")
			return
		}
		p, err := s.DB.Person(r.Context(), k.Person)
		if err != nil {
			fail(w, 401, "The key's person is gone")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), kPerson, p)))
	}
}

// page lets a person in by session cookie or the Authentik gate. Writes need
// the X-Omi: 1 header, which a cross-site form can't send.
func (s *Server) page(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var p store.Person
		var err error = store.ErrNotFound
		if c, e := r.Cookie("omi_session"); e == nil {
			var id int64
			if id, err = s.DB.SessionPerson(ctx, HashToken(c.Value)); err == nil {
				p, err = s.DB.Person(ctx, id)
			}
		}
		if err != nil {
			if u := s.Authentik.User(r); u != "" {
				p, err = s.DB.PersonByAuthentik(ctx, u)
			}
		}
		if err != nil {
			fail(w, 401, "Sign in first")
			return
		}
		if r.Method != "GET" && r.Header.Get("X-Omi") != "1" {
			fail(w, 403, "Page writes need the X-Omi: 1 header")
			return
		}
		next(w, r.WithContext(context.WithValue(ctx, kPerson, p)))
	}
}

func (s *Server) admin(next http.HandlerFunc) http.HandlerFunc {
	return s.page(func(w http.ResponseWriter, r *http.Request) {
		if person(r).Role != "admin" {
			fail(w, 403, "Only Wizard (an admin) can do that")
			return
		}
		next(w, r)
	})
}

// ---- sign in ----

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, Password string }
	if !readJSON(w, r, &in) {
		return
	}
	tok, err := Login(r.Context(), s.DB, in.Name, in.Password)
	if err != nil {
		fail(w, 401, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "omi_session", Value: tok, Path: "/", HttpOnly: true, Secure: s.Secure,
		SameSite: http.SameSiteStrictMode, MaxAge: int(SessionLife.Seconds())})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("omi_session"); err == nil {
		s.DB.DropSession(r.Context(), HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: "omi_session", Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) password(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password string }
	if !readJSON(w, r, &in) {
		return
	}
	if err := SetPassword(r.Context(), s.DB, person(r).ID, in.Password); err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- pairing ----

// pairCode makes a 6-digit code, good for 10 minutes, that a phone trades
// for its own device key. Wizard may make one for anyone.
func (s *Server) pairCode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Person int64 `json:"person"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in)
	who := person(r).ID
	if in.Person != 0 && in.Person != who {
		if person(r).Role != "admin" {
			fail(w, 403, "You can only pair your own phone")
			return
		}
		if _, err := s.DB.Person(r.Context(), in.Person); err != nil {
			fail(w, 404, "No such person")
			return
		}
		who = in.Person
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000))
	code := fmt.Sprintf("%06d", n.Int64())
	s.mu.Lock()
	if s.pairs == nil {
		s.pairs = map[string]pairCode{}
	}
	for c, p := range s.pairs {
		if time.Now().After(p.expires) {
			delete(s.pairs, c)
		}
	}
	s.pairs[code] = pairCode{person: who, expires: time.Now().Add(10 * time.Minute)}
	s.mu.Unlock()
	writeJSON(w, 200, map[string]any{"code": code, "expires_in": 600})
}

func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code, Name string }
	if !readJSON(w, r, &in) {
		return
	}
	code := strings.TrimSpace(in.Code)
	s.mu.Lock()
	p, ok := s.pairs[code]
	if ok {
		delete(s.pairs, code) // one use
	} else {
		// Ten wrong codes in ten minutes cancel every open code, so nobody
		// can guess their way through the million six-digit numbers.
		now := time.Now()
		keep := s.misses[:0]
		for _, t := range s.misses {
			if now.Sub(t) < 10*time.Minute {
				keep = append(keep, t)
			}
		}
		s.misses = append(keep, now)
		if len(s.misses) >= 10 {
			s.pairs = map[string]pairCode{}
			s.misses = nil
		}
	}
	s.mu.Unlock()
	if !ok || time.Now().After(p.expires) {
		time.Sleep(300 * time.Millisecond)
		fail(w, 401, "That pairing code is wrong or too old. Make a new one on the Omi page (Devices)")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "phone"
	}
	key, err := NewKey(r.Context(), s.DB, "device", p.person, clipName(name))
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	who, _ := s.DB.Person(r.Context(), p.person)
	writeJSON(w, 200, map[string]any{"key": key, "person": who.Name})
}

func clipName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

// ---- phone ----

// audio takes one batch: ?device=&seq=&start=&codec= and a body of raw
// Bluetooth packets, each as a 2-byte little-endian length and the bytes.
// gzip bodies are fine (Content-Encoding: gzip).
func (s *Server) audio(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	dev := clipName(q.Get("device"))
	seq, err1 := strconv.ParseInt(q.Get("seq"), 10, 64)
	start, err2 := strconv.ParseInt(q.Get("start"), 10, 64)
	codec, _ := strconv.Atoi(q.Get("codec"))
	if dev == "" || err1 != nil || err2 != nil {
		fail(w, 400, "Give device, seq and start (unix ms)")
		return
	}
	if d := time.Since(time.UnixMilli(start)); d < -5*time.Minute || d > 30*24*time.Hour {
		fail(w, 400, "start is off by more than the spool keeps (phone clock?)")
		return
	}
	var body io.Reader = http.MaxBytesReader(w, r.Body, 2<<20)
	if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(body)
		if err != nil {
			fail(w, 400, "The body says gzip but isn't")
			return
		}
		defer gz.Close()
		body = io.LimitReader(gz, 8<<20)
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		fail(w, 413, "That batch is too big; send at most a minute at a time")
		return
	}
	packets, err := splitPackets(raw)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	p := person(r)
	ctx := r.Context()
	if err := s.DB.SeeDevice(ctx, store.Device{ID: dev, Person: p.ID, Codec: codec, Battery: -1}); err != nil {
		fail(w, 409, err.Error())
		return
	}
	if err := s.H.Ingest(ctx, p.ID, house.Batch{Device: dev, Seq: seq, Start: start, Codec: codec, Packets: packets}); err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "packets": len(packets)})
}

// sdAudio takes SD card records the phone read from the pendant
// (?device=&seq=&codec=, body: 444-byte records as the pendant keeps them).
func (s *Server) sdAudio(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	dev := clipName(q.Get("device"))
	seq, err := strconv.ParseInt(q.Get("seq"), 10, 64)
	codec, _ := strconv.Atoi(q.Get("codec"))
	if dev == "" || err != nil || seq < 0 {
		fail(w, 400, "Give device and seq (the pendant's number for the first record)")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		fail(w, 413, "That batch is too big; send at most 2 MB at a time")
		return
	}
	p := person(r)
	ctx := r.Context()
	if err := s.DB.SeeDevice(ctx, store.Device{ID: dev, Person: p.ID, Codec: codec, Battery: -1}); err != nil {
		fail(w, 409, err.Error())
		return
	}
	secs, err := s.H.IngestSD(ctx, p.ID, house.SDBatch{Device: dev, Seq: seq, Codec: codec, Body: raw})
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "seconds": secs})
}

func splitPackets(b []byte) ([][]byte, error) {
	var out [][]byte
	for len(b) > 0 {
		if len(b) < 2 {
			return nil, errors.New("the body ends in the middle of a packet length")
		}
		n := int(binary.LittleEndian.Uint16(b))
		if n == 0 || n > 512 || len(b) < 2+n {
			return nil, errors.New("a packet length doesn't fit (each packet is 1 to 512 bytes)")
		}
		out = append(out, b[2:2+n])
		b = b[2+n:]
	}
	return out, nil
}

// events: {device, events:[{type:"button",code,at}|{type:"battery",level}|
// {type:"info",model,firmware,name,codec}|{type:"stopped"}]}
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Device string `json:"device"`
		Events []struct {
			Type     string `json:"type"`
			Code     int    `json:"code"`
			At       int64  `json:"at"`
			Level    *int   `json:"level"`
			Model    string `json:"model"`
			Firmware string `json:"firmware"`
			Name     string `json:"name"`
			Codec    int    `json:"codec"`
		} `json:"events"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Device = clipName(in.Device)
	if in.Device == "" || len(in.Events) > 200 {
		fail(w, 400, "Give the device and at most 200 events")
		return
	}
	ctx, p := r.Context(), person(r)
	dev := store.Device{ID: in.Device, Person: p.ID, Battery: -1}
	var said []string
	for _, e := range in.Events {
		switch e.Type {
		case "battery":
			if e.Level != nil && *e.Level >= 0 && *e.Level <= 100 {
				dev.Battery = *e.Level
			}
		case "info":
			dev.Model, dev.Firmware, dev.Name, dev.Codec = clipName(e.Model), clipName(e.Firmware), clipName(e.Name), e.Codec
		case "button":
			at := e.At
			if at == 0 {
				at = time.Now().UnixMilli()
			}
			if out, err := s.H.Button(ctx, p.ID, in.Device, e.Code, at); err == nil && out != "" {
				said = append(said, out)
			}
		case "stopped":
			s.H.EndStream(ctx, p.ID, in.Device)
		}
	}
	if err := s.DB.SeeDevice(ctx, dev); err != nil {
		fail(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "said": said})
}

// live: the person's newest text and asks, after the ids the caller has.
func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	askAfter, _ := strconv.ParseInt(q.Get("asks_after"), 10, 64)
	p := person(r)
	segs, err := s.DB.Recent(r.Context(), p.ID, after, 30)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	asks, _ := s.DB.Asks(r.Context(), p.ID, askAfter)
	if segs == nil {
		segs = []store.Segment{}
	}
	if asks == nil {
		asks = []store.Ask{}
	}
	writeJSON(w, 200, map[string]any{"segments": segs, "asks": asks, "voices": s.voiceMap(r.Context(), p.ID)})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	p := person(r)
	devs, _ := s.DB.Devices(r.Context(), p.ID)
	pr := house.ReadPrefs(p.Prefs)
	quiet := pr.QuietMin
	if quiet == 0 {
		quiet = int(s.H.Cfg.Quiet.Minutes())
	}
	_, markErr := s.DB.OpenMark(r.Context(), p.ID)
	writeJSON(w, 200, map[string]any{"person": p, "devices": devs, "links": s.H.Links.Status(p.Name),
		"model_calls": s.modelsOn(r.Context()), "pendant": pr.Pendant, "quiet_min": quiet, "marked": markErr == nil,
		"double_tap": map[bool]string{true: "moment", false: "pause"}[pr.DoubleTap == "moment"]})
}

// ---- page ----

func (s *Server) day(w http.ResponseWriter, r *http.Request) {
	date := time.Now()
	if d := r.URL.Query().Get("date"); d != "" {
		t, err := time.ParseInLocation("2006-01-02", d, s.H.Cfg.Loc)
		if err != nil {
			fail(w, 400, "date is YYYY-MM-DD")
			return
		}
		date = t
	}
	d, err := s.H.Day(r.Context(), person(r).ID, date)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, d)
}

func (s *Server) conversation(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), person(r)
	c, err := s.DB.Conversation(ctx, idOf(r), p.ID)
	if err != nil {
		fail(w, 404, "No such conversation")
		return
	}
	segs, _ := s.DB.Segments(ctx, c.ID)
	type seg struct {
		store.Segment
		HasAudio bool `json:"has_audio"`
	}
	var out []seg
	for _, x := range segs {
		out = append(out, seg{x, x.Audio != ""})
	}
	writeJSON(w, 200, map[string]any{"conversation": c, "tags": json.RawMessage(c.Tags), "segments": out, "voices": s.voiceMap(ctx, p.ID)})
}

func (s *Server) deleteConversation(w http.ResponseWriter, r *http.Request) {
	files, err := s.DB.DeleteConversation(r.Context(), idOf(r), person(r).ID)
	if err != nil {
		fail(w, 404, "No such conversation")
		return
	}
	for _, f := range files {
		os.Remove(f)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) again(w http.ResponseWriter, r *http.Request) {
	c, err := s.DB.Conversation(r.Context(), idOf(r), person(r).ID)
	if err != nil {
		fail(w, 404, "No such conversation")
		return
	}
	s.DB.SetStatus(r.Context(), c.ID, "closed", "")
	go s.H.Tick(context.WithoutCancel(r.Context()), time.Now())
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) audioFile(w http.ResponseWriter, r *http.Request) {
	segs, err := s.DB.Between(r.Context(), person(r).ID, 0, 1<<62)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	id := idOf(r)
	for _, x := range segs {
		if x.ID == id && x.Audio != "" {
			b, err := os.ReadFile(x.Audio)
			if err != nil {
				break
			}
			w.Header().Set("Content-Type", "audio/wav")
			http.ServeContent(w, r, "piece.wav", time.UnixMilli(x.Start), bytes.NewReader(b))
			return
		}
	}
	fail(w, 404, "No audio kept for that piece")
}

func (s *Server) end(w http.ResponseWriter, r *http.Request) {
	n := s.H.EndNow(r.Context(), person(r).ID)
	go s.H.Tick(context.WithoutCancel(r.Context()), time.Now())
	writeJSON(w, 200, map[string]int{"ended": n})
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, 200, map[string]any{"hits": []any{}})
		return
	}
	hits, err := s.H.Search(r.Context(), person(r).ID, q, 30)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if hits == nil {
		hits = []store.Hit{}
	}
	writeJSON(w, 200, map[string]any{"hits": hits})
}

func (s *Server) ask(w http.ResponseWriter, r *http.Request) {
	var in struct{ Question string }
	if !readJSON(w, r, &in) {
		return
	}
	q := strings.TrimSpace(in.Question)
	if q == "" || len(q) > 2000 {
		fail(w, 400, "Ask something (up to 2000 characters)")
		return
	}
	ans, via, err := s.H.Ask(r.Context(), person(r).ID, q)
	if err != nil {
		fail(w, 502, "No answer: "+err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"answer": ans, "via": via})
}

func (s *Server) memories(w http.ResponseWriter, r *http.Request) {
	m, err := s.DB.Memories(r.Context(), person(r).ID, 500)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if m == nil {
		m = []store.Memory{}
	}
	writeJSON(w, 200, map[string]any{"memories": m})
}

func (s *Server) dropMemory(w http.ResponseWriter, r *http.Request) {
	s.DB.DropMemory(r.Context(), idOf(r), person(r).ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) actions(w http.ResponseWriter, r *http.Request) {
	a, err := s.DB.Actions(r.Context(), person(r).ID, r.URL.Query().Get("status"))
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if a == nil {
		a = []store.Action{}
	}
	writeJSON(w, 200, map[string]any{"actions": a})
}

// setAction: {"do":"add"} sends it to ALLGlance; {"do":"done"|"dismissed"|"new"}.
func (s *Server) setAction(w http.ResponseWriter, r *http.Request) {
	var in struct{ Do string }
	if !readJSON(w, r, &in) {
		return
	}
	ctx, p := r.Context(), person(r)
	a, err := s.DB.Action(ctx, idOf(r), p.ID)
	if err != nil {
		fail(w, 404, "No such action item")
		return
	}
	switch in.Do {
	case "add":
		if err := s.H.Links.AddTask(ctx, s.DB, p, a.ID); err != nil {
			fail(w, 400, err.Error())
			return
		}
		go s.H.Links.Flush(context.WithoutCancel(ctx), s.DB)
	case "done", "dismissed", "new":
		if err := s.H.ActionDone(ctx, p, a, in.Do); err != nil {
			fail(w, 500, err.Error())
			return
		}
		go s.H.Links.Flush(context.WithoutCancel(ctx), s.DB)
	default:
		fail(w, 400, "do is add, done, dismissed or new")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) prefs(w http.ResponseWriter, r *http.Request) {
	p := person(r)
	writeJSON(w, 200, map[string]any{"prefs": house.ReadPrefs(p.Prefs), "links": s.H.Links.Status(p.Name),
		"defaults": map[string]any{"quiet_min": int(s.H.Cfg.Quiet.Minutes()), "keep_audio": s.H.Cfg.KeepAudio}})
}

func (s *Server) setPrefs(w http.ResponseWriter, r *http.Request) {
	var in house.Prefs
	if !readJSON(w, r, &in) {
		return
	}
	if in.QuietMin < 0 || in.QuietMin > 60 || in.RecapHour < 0 || in.RecapHour > 23 || (in.KeepAudio != nil && (*in.KeepAudio < 0 || *in.KeepAudio > 365)) {
		fail(w, 400, "Quiet is 0 to 60 minutes, audio 0 to 365 days, recap hour 0 to 23")
		return
	}
	if err := in.Pendant.Check(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if in.DoubleTap != "" && in.DoubleTap != "pause" && in.DoubleTap != "moment" {
		fail(w, 400, "double tap is pause or moment")
		return
	}
	if err := s.savePrefs(r.Context(), person(r), in); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"prefs": in})
}

func (s *Server) savePrefs(ctx context.Context, p store.Person, pr house.Prefs) error {
	b, _ := json.Marshal(pr)
	return s.DB.SetPrefs(ctx, p.ID, string(b))
}

func (s *Server) devices(w http.ResponseWriter, r *http.Request) {
	p := person(r)
	who := p.ID
	if p.Role == "admin" && r.URL.Query().Get("all") == "1" {
		who = 0
	}
	d, _ := s.DB.Devices(r.Context(), who)
	type dev struct {
		store.Device
		Update *house.Firmware `json:"update,omitempty"`
	}
	out := []dev{}
	for _, x := range d {
		v := dev{Device: x}
		if fw, ok := s.H.FW.For(x.Model, x.Firmware); ok {
			v.Update = &fw
		}
		out = append(out, v)
	}
	writeJSON(w, 200, map[string]any{"devices": out})
}

func (s *Server) dropDevice(w http.ResponseWriter, r *http.Request) {
	p := person(r)
	who := p.ID
	if p.Role == "admin" {
		who = 0
	}
	s.DB.DropDevice(r.Context(), r.PathValue("id"), who)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) keys(w http.ResponseWriter, r *http.Request) {
	k, _ := s.DB.Keys(r.Context(), person(r).ID)
	if k == nil {
		k = []store.Key{}
	}
	writeJSON(w, 200, map[string]any{"keys": k})
}

// addKey makes a read key (for an app's /mcp, the person's own data only)
// or a device key. The key is shown once.
func (s *Server) addKey(w http.ResponseWriter, r *http.Request) {
	var in struct{ Kind, Name string }
	if !readJSON(w, r, &in) {
		return
	}
	k, err := NewKey(r.Context(), s.DB, in.Kind, person(r).ID, in.Name)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"key": k})
}

func (s *Server) dropKey(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.DropKey(r.Context(), r.PathValue("id"), person(r).ID); err != nil {
		fail(w, 404, "No such key")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- Wizard ----

func (s *Server) people(w http.ResponseWriter, r *http.Request) {
	p, _ := s.DB.People(r.Context())
	writeJSON(w, 200, map[string]any{"people": p})
}

func (s *Server) addPerson(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, Role, Password, Authentik string }
	if !readJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	p, err := s.DB.AddPerson(ctx, in.Name, in.Role)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if in.Password != "" {
		if err := SetPassword(ctx, s.DB, p.ID, in.Password); err != nil {
			fail(w, 400, "Added "+p.Name+", but the password: "+err.Error())
			return
		}
	}
	if in.Authentik != "" {
		if err := s.DB.SetAuthentik(ctx, p.ID, in.Authentik); err != nil {
			fail(w, 400, "Added "+p.Name+", but Authentik: "+err.Error())
			return
		}
	}
	writeJSON(w, 200, map[string]any{"person": p})
}

func (s *Server) editPerson(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password  string  `json:"password"`
		Authentik *string `json:"authentik"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	p, err := s.DB.Person(ctx, idOf(r))
	if err != nil {
		fail(w, 404, "No such person")
		return
	}
	if in.Password != "" {
		if err := SetPassword(ctx, s.DB, p.ID, in.Password); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	if in.Authentik != nil {
		if err := s.DB.SetAuthentik(ctx, p.ID, *in.Authentik); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) modelsOn(ctx context.Context) bool {
	return !s.ModelsOff && s.DB.Setting(ctx, "model_calls") != "off"
}

// ModelsOn is what the Argos client asks before every call.
func (s *Server) ModelsOn(ctx context.Context) bool { return s.modelsOn(ctx) }

func (s *Server) modelCalls(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]bool{"on": s.modelsOn(r.Context()), "forced_off": s.ModelsOff})
}

func (s *Server) setModelCalls(w http.ResponseWriter, r *http.Request) {
	var in struct {
		On bool `json:"on"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	v := "on"
	if !in.On {
		v = "off"
	}
	s.DB.SetSetting(r.Context(), "model_calls", v)
	s.modelCalls(w, r)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	people, _ := s.DB.People(ctx)
	links := map[string]map[string]bool{}
	for _, p := range people {
		links[p.Name] = s.H.Links.Status(p.Name)
	}
	devs, _ := s.DB.Devices(ctx, 0)
	a := s.H.Argos
	writeJSON(w, 200, map[string]any{"outbox": s.DB.OutboxCounts(ctx), "links": links, "devices": devs,
		"model_calls": s.modelsOn(ctx), "argos": a.URL != "", "argos_url": a.URL, "argos_up": a.Ping(ctx),
		"models": map[string]string{"speech": a.STT, "chat": a.Chat, "embed": a.Embed, "voice": a.Voice},
		"queue":  s.DB.Queue(ctx), "firmware": s.H.FW.Status()})
}

// readJSONOptional reads a small JSON body if there is one.
func readJSONOptional(r *http.Request, v any) {
	if r.Body != nil {
		json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(v)
	}
}
