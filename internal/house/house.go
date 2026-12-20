// Package house is Omi's work: it takes pendant audio from phones, finds the
// speech, has Argos write it down, groups it into conversations, summarizes
// them, answers hold-to-ask questions and hands the results to the house.
package house

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/wizard815/omi-local/internal/argos"
	"github.com/wizard815/omi-local/internal/audio"
	"github.com/wizard815/omi-local/internal/omi"
	"github.com/wizard815/omi-local/internal/store"
)

type Config struct {
	Data       string        // audio files live under Data/audio
	Quiet      time.Duration // default quiet that ends a conversation (2m)
	KeepAudio  int           // default days to keep audio (7; 0 = never kept)
	AskMax     time.Duration // longest hold-to-ask question (20s)
	Loc        *time.Location
	VoiceMatch float64 // how close two voice prints must be to be one voice (0.75)
	DayAt      int     // hour the day summary is written (21); the next morning it is redone if the day changed
}

// Pendant settings (stock firmware 3.0.x): set on the page or in the app;
// the phone applies them when it connects. nil = leave the pendant as it is.
type Pendant struct {
	Muted *bool `json:"muted,omitempty"`
	Light *int  `json:"light,omitempty"` // LED brightness 0-100
	Gain  *int  `json:"gain,omitempty"`  // mic gain 0-8
	Buzz  *bool `json:"buzz,omitempty"`  // buzz patterns for taps, pause and answers (default on)
	// PausedLight is the light while paused (muted), 0-100; stock firmware
	// can't change the light's colour, only its brightness. Default 5.
	PausedLight *int `json:"paused_light,omitempty"`
}

// Check keeps pendant values in the firmware's ranges.
func (p *Pendant) Check() error {
	if p == nil {
		return nil
	}
	if p.Light != nil && (*p.Light < 0 || *p.Light > 100) {
		return errors.New("light is 0 to 100")
	}
	if p.Gain != nil && (*p.Gain < 0 || *p.Gain > 8) {
		return errors.New("mic gain is 0 to 8")
	}
	if p.PausedLight != nil && (*p.PausedLight < 0 || *p.PausedLight > 100) {
		return errors.New("paused light is 0 to 100")
	}
	return nil
}

// Prefs are a person's own settings.
type Prefs struct {
	QuietMin     int      `json:"quiet_min,omitempty"`     // 0 = house default
	KeepAudio    *int     `json:"keep_audio,omitempty"`    // days; nil = house default
	AutoTasks    bool     `json:"auto_tasks,omitempty"`    // add action items to ALLGlance without a tap
	AutoCalendar bool     `json:"auto_calendar,omitempty"` // put heard events on the ALLGlance calendar without a tap
	Wiki         bool     `json:"wiki,omitempty"`          // each summary into the person's wiki folder
	DoubleTap    string   `json:"double_tap,omitempty"`    // "pause" (default) or "moment"
	Wake         bool     `json:"wake,omitempty"`          // "FAITH, …" or "Omi, …" spoken asks (off by default)
	OnlyMine     bool     `json:"only_mine,omitempty"`     // talk where "Me" never speaks is set aside: no memories, plans or links
	Recap        bool     `json:"recap,omitempty"`         // evening recap by Mattermost DM
	RecapHour    int      `json:"recap_hour,omitempty"`    // 21 by default
	Overseer     *bool    `json:"overseer,omitempty"`      // nil = on for admins, off for members
	Radio        *bool    `json:"radio,omitempty"`         // pendant news to Radio Tower; nil = on for admins, off for members
	Pendant      *Pendant `json:"pendant,omitempty"`       // settings the phone writes to the pendant
	// Bond is the pendant this person last picked in the app, so a new
	// install connects to it again without looking.
	Bond *Bond `json:"bond,omitempty"`
}

// Bond is a pendant's Bluetooth address and name.
type Bond struct {
	Address string `json:"address"`
	Name    string `json:"name,omitempty"`
}

func ReadPrefs(js string) Prefs {
	var p Prefs
	json.Unmarshal([]byte(js), &p)
	return p
}

type House struct {
	DB    *store.DB
	Argos *argos.Client
	Cfg   Config
	Links *Links
	FW    *FirmwareWatch

	mu      sync.Mutex
	newsAt  time.Time // last pendant news check (radio.go)
	voiceMu sync.Mutex
	streams map[string]*stream
	work    chan job
	wg      sync.WaitGroup
	busy    sync.WaitGroup
}

type stream struct {
	person int64
	codec  int
	re     omi.Reassembler
	dec    audio.Decoder
	cut    audio.Cutter
	nextAt int64
	ring   []chunk // the last 90 s, for hold-to-ask
	press  int64   // when the button went down
	lastIn time.Time
}

type chunk struct {
	at  int64
	pcm []int16
}

type job struct {
	person int64
	device string
	piece  audio.Piece
	old    bool // from the SD card: heard earlier, so no wake words
}

func New(db *store.DB, a *argos.Client, cfg Config, links *Links) *House {
	if cfg.Quiet == 0 {
		cfg.Quiet = 2 * time.Minute
	}
	if cfg.AskMax == 0 {
		cfg.AskMax = 20 * time.Second
	}
	if cfg.Loc == nil {
		cfg.Loc = time.Local
	}
	if links == nil {
		links = &Links{}
	}
	return &House{DB: db, Argos: a, Cfg: cfg, Links: links, streams: map[string]*stream{}, work: make(chan job, 256)}
}

// Start runs the transcribe workers and the clock (closing conversations,
// summaries, asks, the outbox, clean-up) until ctx ends.
func (h *House) Start(ctx context.Context, workers int) {
	for i := 0; i < max(1, workers); i++ {
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case j := <-h.work:
					h.transcribe(ctx, j)
					h.busy.Done()
				}
			}
		}()
	}
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.Tick(ctx, time.Now())
			}
		}
	}()
}

// Wait waits for queued pieces to be written down (tests, shutdown).
func (h *House) Wait() { h.busy.Wait() }

// Batch is one upload from the phone: raw Bluetooth packets in the order
// they came, the time the first one came (phone clock, unix ms) and the
// phone's running number for the batch (retries carry the same number).
type Batch struct {
	Device  string
	Seq     int64
	Start   int64
	Codec   int
	Packets [][]byte
}

// Ingest takes one batch. A batch the server already has is skipped, so the
// phone can retry safely.
func (h *House) Ingest(ctx context.Context, person int64, b Batch) error {
	if b.Device == "" {
		return errors.New("no device id")
	}
	dup, err := h.DB.SeenBatch(ctx, b.Device, b.Seq)
	if err != nil || dup {
		return err
	}
	h.mu.Lock()
	st, err := h.streamFor(person, b.Device, b.Codec)
	if err != nil {
		h.mu.Unlock()
		return err
	}
	at := b.Start
	if st.nextAt != 0 && abs(b.Start-st.nextAt) < 1000 {
		at = st.nextAt // keep the stream's own clock: no jitter between batches
	} else if st.nextAt != 0 {
		st.re = omi.Reassembler{}
	}
	var pieces []audio.Piece
	add := func(fr []omi.Frame) {
		for _, f := range fr {
			pcm, _ := st.dec.Decode(f.Data)
			pieces = append(pieces, st.cut.Add(at, pcm)...)
			st.keep(at, pcm)
			at += int64(len(pcm) / 16)
		}
	}
	for _, p := range b.Packets {
		fr, err := st.re.Push(p)
		if err != nil {
			continue
		}
		add(fr)
	}
	st.nextAt, st.lastIn = at, time.Now()
	h.mu.Unlock()
	h.DB.SetLastAudio(ctx, b.Device, at)
	for _, p := range pieces {
		h.queue(job{person: person, device: b.Device, piece: p})
	}
	h.checkAsks(ctx, person, b.Device, at, time.Now())
	return nil
}

func (h *House) queue(j job) {
	h.busy.Add(1)
	h.work <- j
}

func (h *House) streamFor(person int64, device string, codec int) (*stream, error) {
	st := h.streams[device]
	if st != nil && st.person == person && (codec == 0 || codec == st.codec) {
		return st, nil
	}
	if codec == 0 {
		codec = omi.CodecOpusFS320
	}
	dec, err := audio.NewDecoder(codec, omi.FrameSamples)
	if err != nil {
		return nil, err
	}
	if st != nil && st.dec != nil {
		st.dec.Close()
	}
	st = &stream{person: person, codec: codec, dec: dec}
	h.streams[device] = st
	return st, nil
}

func (s *stream) keep(at int64, pcm []int16) {
	s.ring = append(s.ring, chunk{at, pcm})
	for len(s.ring) > 0 && s.ring[0].at < at-90_000 {
		s.ring = s.ring[1:]
	}
}

func (s *stream) window(from, to int64) []int16 {
	var out []int16
	for _, c := range s.ring {
		end := c.at + int64(len(c.pcm)/16)
		if end <= from || c.at >= to {
			continue
		}
		i := max(0, int((from-c.at)*16))
		j := min(len(c.pcm), int((to-c.at)*16))
		if i < j {
			out = append(out, c.pcm[i:j]...)
		}
	}
	return out
}

// EndStream flushes a device's open speech (the phone says it stopped).
func (h *House) EndStream(ctx context.Context, person int64, device string) {
	h.mu.Lock()
	st := h.streams[device]
	var pieces []audio.Piece
	if st != nil && st.person == person {
		for _, f := range st.re.Flush() {
			pcm, _ := st.dec.Decode(f.Data)
			pieces = append(pieces, st.cut.Add(st.nextAt, pcm)...)
			st.nextAt += int64(len(pcm) / 16)
		}
		pieces = append(pieces, st.cut.Flush()...)
	}
	h.mu.Unlock()
	for _, p := range pieces {
		h.queue(job{person: person, device: device, piece: p})
	}
}

func (h *House) prefs(ctx context.Context, person int64) Prefs {
	p, err := h.DB.Person(ctx, person)
	if err != nil {
		return Prefs{}
	}
	return ReadPrefs(p.Prefs)
}

func (h *House) quiet(p Prefs) int64 {
	if p.QuietMin > 0 {
		return int64(p.QuietMin) * 60_000
	}
	return h.Cfg.Quiet.Milliseconds()
}

func (h *House) keepDays(p Prefs) int {
	if p.KeepAudio != nil {
		return *p.KeepAudio
	}
	return h.Cfg.KeepAudio
}

func (h *House) transcribe(ctx context.Context, j job) {
	wav := audio.WAV(j.piece.PCM)
	text, err := h.Argos.Transcribe(ctx, wav, "")
	if err != nil {
		log.Printf("omi: transcribe %s at %d: %v", j.device, j.piece.Start, err)
		text = ""
	}
	pr := h.prefs(ctx, j.person)
	file := ""
	// Audio is kept for the person's days, and always when Argos couldn't
	// write it down, so it can be tried again.
	if days := h.keepDays(pr); (days > 0 || err != nil) && h.Cfg.Data != "" {
		file = filepath.Join(h.Cfg.Data, "audio", fmt.Sprint(j.person), fmt.Sprintf("%d-%s.wav", j.piece.Start, safe(j.device)))
		if os.MkdirAll(filepath.Dir(file), 0o700) != nil || os.WriteFile(file, wav, 0o600) != nil {
			file = ""
		}
	}
	pending := false
	if text == "" {
		if err == nil {
			return // Argos heard nothing worth keeping
		}
		text, pending = "(not written down yet: "+shortErr(err)+")", file != ""
	}
	if _, err := h.DB.PlaceSegment(ctx, j.person, j.device, j.piece.Start, j.piece.End, text, file, pending, h.quiet(pr)); err != nil {
		log.Printf("omi: saving text: %v", err)
		return
	}
	if !pending {
		h.labelVoice(ctx, j.person, j.device, j.piece.Start, j.piece.End, wav)
		if !j.old {
			h.heardWake(ctx, j.person, j.device, j.piece.Start, j.piece.End, text)
		}
	}
}

// Tick is the clock: close quiet conversations, summarize, finish asks,
// push the outbox, clean up old audio.
func (h *House) Tick(ctx context.Context, now time.Time) {
	h.flushIdle(ctx, now)
	h.retryPending(ctx)
	h.closeQuiet(ctx, now)
	h.summarizeWaiting(ctx)
	h.finishStaleAsks(ctx, now)
	h.daySummaries(ctx, now)
	h.syncTasks(ctx, now)
	h.FW.Check(ctx, now)
	h.pendantNews(ctx, now)
	if h.Links != nil {
		h.Links.Flush(ctx, h.DB)
		h.recaps(ctx, now)
	}
	h.cleanAudio(ctx, now)
}

// flushIdle ends the open speech of phones that stopped sending.
func (h *House) flushIdle(ctx context.Context, now time.Time) {
	h.mu.Lock()
	var idle []string
	var who []int64
	for id, st := range h.streams {
		if !st.lastIn.IsZero() && now.Sub(st.lastIn) > 10*time.Second {
			idle, who = append(idle, id), append(who, st.person)
			st.lastIn = time.Time{}
		}
	}
	h.mu.Unlock()
	for i := range idle {
		h.EndStream(ctx, who[i], idle[i])
	}
}

// retryPending writes down pieces Argos missed before.
func (h *House) retryPending(ctx context.Context) {
	segs, err := h.DB.PendingSegments(ctx, 20)
	if err != nil {
		return
	}
	for _, s := range segs {
		wav, err := os.ReadFile(s.Audio)
		if err != nil {
			h.DB.Rewritten(ctx, s, "(audio lost before it was written down)")
			continue
		}
		text, err := h.Argos.Transcribe(ctx, wav, "low")
		if err != nil {
			return // Argos still away: try the rest next time
		}
		h.DB.Rewritten(ctx, s, text)
		h.labelVoice(ctx, s.Person, s.Device, s.Start, s.End, wav)
		if h.keepDays(h.prefs(ctx, s.Person)) == 0 {
			os.Remove(s.Audio)
			h.DB.ForgetAudio(ctx, s.ID)
		}
	}
}

func (h *House) closeQuiet(ctx context.Context, now time.Time) {
	open, err := h.DB.DueToClose(ctx, now.Add(-time.Minute).UnixMilli(), now.UnixMilli())
	if err != nil {
		return
	}
	latest := map[int64]int64{}
	if devs, err := h.DB.Devices(ctx, 0); err == nil {
		for _, d := range devs {
			latest[d.Person] = max(latest[d.Person], d.LastAudio)
		}
	}
	for _, c := range open {
		q := h.quiet(h.prefs(ctx, c.Person))
		markOn := false
		if c.Mark > 0 {
			if m, err := h.DB.OpenMark(ctx, c.Person); err == nil && m.ID == c.Mark {
				markOn, q = true, markQuiet // a marked talk waits longer for its second tap
			}
		}
		if c.End+q < now.UnixMilli() || c.End+q < latest[c.Person] {
			if markOn {
				h.DB.EndMark(ctx, c.Person, c.Mark, c.End) // forgot the second tap
			}
			h.DB.SetStatus(ctx, c.ID, "closed", "")
		}
	}
}

// markQuiet ends a marked conversation nobody tapped closed.
const markQuiet = int64(30 * 60 * 1000)

// ToggleMark is a single tap: the first starts a marked conversation (the
// talk before it closes), the second ends it. Marked conversations keep
// their own summary, out of the day summary.
func (h *House) ToggleMark(ctx context.Context, person, at int64) (string, error) {
	if m, err := h.DB.OpenMark(ctx, person); err == nil {
		if err := h.DB.EndMark(ctx, person, m.ID, at); err != nil {
			return "", err
		}
		open, _ := h.DB.OpenFor(ctx, person)
		for _, c := range open {
			if c.Mark == m.ID {
				h.DB.SetStatus(ctx, c.ID, "closed", "")
			}
		}
		return "mark ended", nil
	}
	h.EndNow(ctx, person)
	if _, err := h.DB.StartMark(ctx, person, at); err != nil {
		return "", err
	}
	return "mark started", nil
}

// EndNow closes a person's open conversations (the End button).
func (h *House) EndNow(ctx context.Context, person int64) int {
	open, _ := h.DB.OpenFor(ctx, person)
	for _, c := range open {
		h.DB.SetStatus(ctx, c.ID, "closed", "")
	}
	return len(open)
}

func (h *House) cleanAudio(ctx context.Context, now time.Time) {
	if h.DB.Setting(ctx, "audio_cleaned") == now.Format("2006-01-02") {
		return
	}
	people, _ := h.DB.People(ctx)
	for _, p := range people {
		days := h.keepDays(ReadPrefs(p.Prefs))
		segs, _ := h.DB.OldAudio(ctx, now.AddDate(0, 0, -days).UnixMilli(), p.ID)
		for _, s := range segs {
			os.Remove(s.Audio)
			h.DB.ForgetAudio(ctx, s.ID)
		}
	}
	h.DB.SetSetting(ctx, "audio_cleaned", now.Format("2006-01-02"))
}

func safe(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '_'
		}
	}
	return string(b)
}

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

func abs(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}
