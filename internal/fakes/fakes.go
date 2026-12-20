// Package fakes are stand-ins for tests and the demo: a pendant that "says"
// lines as tones, an Argos that hears the tones back as those lines, and a
// recorder for the house apps Omi pushes to.
package fakes

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/wizard815/omi-local/internal/audio"
)

// Lines is what the fake pendant can say. Line i is a tone of
// 300 + 100*i Hz; the fake Argos hears the tone and writes the line.
var Lines = []string{
	"Hey, did you book the dentist for Thursday?",
	"Not yet, I will call them tomorrow morning.",
	"My sister Ana moves to Denver in March.",
	"We should fix the porch light, it keeps flickering in the kitchen.",
	"What did Ana say about Denver?",
	"Remind me to order more coffee filters.",
	"The Plex server was slow again last night.",
	"Let's watch the game at six thirty.",
}

func freq(i int) float64 { return 300 + 100*float64(i) }

// Pendant makes stock-firmware Bluetooth packets.
type Pendant struct {
	enc *audio.Encoder
	idx int
	MTU int // bytes of Opus per packet; a frame longer than this is split (0 = never)
}

func NewPendant() (*Pendant, error) {
	e, err := audio.NewEncoder()
	return &Pendant{enc: e}, err
}

func (p *Pendant) Close() { p.enc.Close() }

// Say returns packets for line i (ms long), followed by `quiet` ms of room noise.
func (p *Pendant) Say(i, ms, quiet int) [][]byte { return p.Packets(p.PCM(i, ms, quiet)) }

// PCM is line i as raw 16 kHz audio (a phone microphone, say).
func (p *Pendant) PCM(i, ms, quiet int) []int16 {
	var pcm []int16
	for n := 0; n < ms*16; n++ {
		pcm = append(pcm, int16(7000*math.Sin(2*math.Pi*freq(i)*float64(n)/16000)))
	}
	return append(pcm, Quiet(quiet)...)
}

// Quiet is room noise.
func Quiet(ms int) []int16 {
	out := make([]int16, ms*16)
	for n := range out {
		out[n] = int16(20 * math.Sin(float64(n)))
	}
	return out
}

// Frames encodes PCM into 20 ms Opus frames (what the SD card keeps).
func (p *Pendant) Frames(pcm []int16) [][]byte {
	var out [][]byte
	for i := 0; i+320 <= len(pcm); i += 320 {
		b, err := p.enc.Encode(pcm[i : i+320])
		if err != nil {
			panic(err)
		}
		out = append(out, b)
	}
	return out
}

// Packets encodes PCM into 20 ms Opus frames and frames them like the firmware.
func (p *Pendant) Packets(pcm []int16) [][]byte {
	var out [][]byte
	for i := 0; i+320 <= len(pcm); i += 320 {
		b, err := p.enc.Encode(pcm[i : i+320])
		if err != nil {
			panic(err)
		}
		part := 0
		for len(b) > 0 || part == 0 {
			n := len(b)
			if p.MTU > 0 && n > p.MTU {
				n = p.MTU
			}
			pkt := append([]byte{byte(p.idx), byte(p.idx >> 8), byte(part)}, b[:n]...)
			out = append(out, pkt)
			b = b[n:]
			p.idx = (p.idx + 1) & 0xffff
			part++
		}
	}
	return out
}

// Argos is a fake Argos /v1: speech to text by tone, chat and embeddings.
type Argos struct {
	*httptest.Server
	mu      sync.Mutex
	Calls   []string // paths, in order
	Prio    []string // X-Argos-Priority per call
	Down    bool
	BadJSON bool // summaries come back as words, not JSON
}

func NewArgos() *Argos {
	a := &Argos{}
	a.Server = httptest.NewServer(http.HandlerFunc(a.serve))
	return a
}

func (a *Argos) Count(path string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, c := range a.Calls {
		if strings.HasSuffix(c, path) {
			n++
		}
	}
	return n
}

func (a *Argos) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.Calls = append(a.Calls, r.URL.Path)
	a.Prio = append(a.Prio, r.Header.Get("X-Argos-Priority"))
	down, bad := a.Down, a.BadJSON
	a.mu.Unlock()
	if down || r.Header.Get("X-Argos-App") != "omi" {
		http.Error(w, "down", 503)
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/models"):
		json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []map[string]string{{"id": "whisper-1"}, {"id": "omi"}, {"id": "omi-embed"}, {"id": "speaker-embed"}}})
	case strings.HasSuffix(r.URL.Path, "/audio/transcriptions"):
		f, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		wav, _ := io.ReadAll(f)
		json.NewEncoder(w).Encode(map[string]string{"text": Hear(wav)})
	case strings.HasSuffix(r.URL.Path, "/chat/completions"):
		var in struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		sys, user := in.Messages[0].Content, in.Messages[len(in.Messages)-1].Content
		var ans string
		if strings.Contains(sys, "from a single day") {
			n := strings.Count(user, "\n[")
			ans = fmt.Sprintf(`{"title": "A day of %d talks", "summary": "Day: %s"}`, n, strings.ReplaceAll(strings.ReplaceAll(user, "\n", " "), `"`, "'"))
		} else if strings.Contains(sys, "wearable microphone") {
			ans = summarize(user)
			if bad {
				ans = "Sure! Here is a summary of the talk."
			}
		} else {
			ans = "From your notes: " + firstNote(sys, user)
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": ans}}}})
	case strings.HasSuffix(r.URL.Path, "/embeddings"):
		var in struct {
			Input []string `json:"input"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		var data []any
		for i, t := range in.Input {
			data = append(data, map[string]any{"index": i, "embedding": Embed(t)})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	case strings.HasPrefix(r.URL.Path, "/upstream/") && strings.HasSuffix(r.URL.Path, "/embed"):
		f, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		wav, _ := io.ReadAll(f)
		json.NewEncoder(w).Encode(map[string]any{"embedding": VoicePrint(Hear(wav))})
	default:
		http.NotFound(w, r)
	}
}

// VoicePrint is the fake speaker model: lines 0, 2, 4, 6 are one voice and
// 1, 3, 5, 7 another (the first line heard decides).
func VoicePrint(said string) []float32 {
	for i, l := range Lines {
		if strings.HasPrefix(said, l) {
			if i%2 == 0 {
				return []float32{1, 0.1, 0, 0}
			}
			return []float32{0.1, 1, 0, 0}
		}
	}
	return []float32{0, 0, 1, 0}
}

// Hear finds the tones in a WAV and returns their lines.
func Hear(wav []byte) string {
	if len(wav) < 44 {
		return ""
	}
	pcm := make([]int16, (len(wav)-44)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(wav[44+2*i:]))
	}
	var said []string
	last, prev := -1, -2
	for i := 0; i+1600 <= len(pcm); i += 1600 { // 100 ms windows
		w := pcm[i : i+1600]
		if audio.RMS(w) < 1000 {
			last, prev = -1, -2
			continue
		}
		cross := 0
		for j := 1; j < len(w); j++ {
			if (w[j-1] < 0) != (w[j] < 0) {
				cross++
			}
		}
		f := float64(cross) / 2 / 0.1
		line := int(math.Round((f - 300) / 100))
		// a line counts once it is heard in two windows in a row (a lost
		// packet's patch-up sounds different for a moment)
		if line >= 0 && line < len(Lines) && line == prev && line != last {
			said = append(said, Lines[line])
			last = line
		}
		prev = line
	}
	return strings.Join(said, " ")
}

func summarize(transcript string) string {
	var lines []string
	for _, l := range strings.Split(transcript, "\n") {
		if _, t, ok := strings.Cut(l, "] "); ok {
			lines = append(lines, t)
		}
	}
	all := strings.Join(lines, " ")
	words := strings.Fields(all)
	title := strings.Join(words[:min(5, len(words))], " ")
	out := map[string]any{"title": title, "summary": "They talked: " + all, "action_items": []any{}, "memories": []string{}, "events": []any{}}
	// "The conversation happened on Monday 2026-12-15." comes first
	if i := strings.Index(transcript, "happened on "); i >= 0 {
		f := strings.Fields(transcript[i+len("happened on "):])
		if len(f) >= 2 && strings.Contains(all, Lines[7]) {
			out["events"] = []any{map[string]any{"title": "Watch the game", "date": strings.TrimSuffix(f[1], "."), "time": "18:30", "minutes": 0}}
		}
	}
	var acts []any
	var mems []string
	for _, l := range Lines {
		if !strings.Contains(all, l) {
			continue
		}
		if strings.Contains(l, "I will") || strings.HasPrefix(l, "Remind me") {
			acts = append(acts, map[string]string{"text": l, "due": ""})
		}
		if strings.HasPrefix(l, "My ") {
			mems = append(mems, l)
		}
	}
	if acts != nil {
		out["action_items"] = acts
	}
	if mems != nil {
		out["memories"] = mems
	}
	b, _ := json.Marshal(out)
	return "```json\n" + string(b) + "\n```"
}

func firstNote(sys, q string) string {
	for _, l := range strings.Split(sys, "\n") {
		if strings.HasPrefix(l, "- ") {
			for _, w := range strings.Fields(strings.ToLower(q)) {
				if len(w) > 3 && strings.Contains(strings.ToLower(l), strings.Trim(w, "?.,")) {
					return strings.TrimPrefix(l, "- ")
				}
			}
		}
	}
	return "nothing about that."
}

// Embed is a bag-of-words vector: texts sharing words point the same way.
func Embed(t string) []float32 {
	v := make([]float32, 64)
	for _, w := range strings.Fields(strings.ToLower(t)) {
		w = strings.Trim(w, ".,?!:")
		if len(w) < 4 {
			continue
		}
		h := fnv.New32a()
		h.Write([]byte(w))
		v[h.Sum32()%64]++
	}
	return v
}

// Recorder is a fake house app: it records what was sent where and answers
// with canned bodies.
type Recorder struct {
	*httptest.Server
	mu   sync.Mutex
	Got  []Req
	Fail bool
	Done map[string]bool // ALLGlance: task id -> completed
}

// SetDone marks a fake ALLGlance task finished (as if ticked in ALLGlance).
func (rc *Recorder) SetDone(id string, done bool) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.Done == nil {
		rc.Done = map[string]bool{}
	}
	rc.Done[id] = done
}

type Req struct {
	Path, Auth, Body string
	Method           string
}

func NewRecorder() *Recorder {
	rc := &Recorder{}
	rc.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rc.mu.Lock()
		rc.Got = append(rc.Got, Req{r.URL.Path + "?" + r.URL.RawQuery, r.Header.Get("Authorization"), string(b), r.Method})
		fail := rc.Fail
		done := map[string]bool{}
		for k, v := range rc.Done {
			done[k] = v
		}
		rc.mu.Unlock()
		if fail {
			http.Error(w, "down", 503)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/api/chat"): // FAITH
			var in struct{ Text string }
			json.Unmarshal(b, &in)
			fmt.Fprintf(w, "data: {\"type\":\"text\",\"delta\":\"FAITH heard: \"}\n\ndata: {\"type\":\"text\",\"delta\":%q}\n\ndata: {\"type\":\"done\"}\n\n", in.Text)
		case strings.HasSuffix(r.URL.Path, "/api/allglance/tasks") && r.Method == "GET":
			fmt.Fprintf(w, `{"vikunja":[{"source":"vikunja","id":"42","title":"order coffee filters","completed":%v},{"source":"vikunja","id":"43","title":"Take the bins out","completed":false}]}`, done["42"])
		case strings.HasSuffix(r.URL.Path, "/api/allglance/tasks"):
			w.WriteHeader(201)
			if strings.Contains(string(b), `"dayglance"`) {
				fmt.Fprint(w, `{"source":"dayglance","task":{"id":"7"}}`)
				return
			}
			fmt.Fprint(w, `{"source":"vikunja","task":{"id":42}}`)
		case strings.Contains(r.URL.Path, "/api/allglance/days/"):
			date := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			fmt.Fprintf(w, `{"date":%q,"blocks":[{"id":1,"type":"task","title":"School pickup","date":%q,"start_time":"15:00","duration":30}],"tasks":{}}`, date, date)
		case strings.HasSuffix(r.URL.Path, "/channels/direct"):
			fmt.Fprint(w, `{"id":"dm1"}`)
		case strings.Contains(r.URL.Path, "mcp"):
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"saved"}]}}`)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	return rc
}

func (rc *Recorder) Requests() []Req {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]Req(nil), rc.Got...)
}
