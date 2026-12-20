package house

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/wizard815/omi-local/internal/store"
)

// Links are Omi's doors to the rest of the house. Each is off until its
// address (and for per-person links, that person's token) is set. Pushes go
// through the outbox, so the house being down never loses or blocks anything.
type Links struct {
	OverseerURL, OverseerToken     string // Overseer /api/ingest (import:omi)
	FaithURL                       string // FAITH /api/chat with the person's own token
	AllglanceURL                   string // ALLGlance /api/allglance/tasks with the person's own token
	WikiURL                        string // wiki /family-mcp with the person's own member token
	MattermostURL, MattermostToken string // the omi bot; DMs only
	MattermostBotID                string
	RadioURL, RadioKey             string // Radio Tower POST /v1/posts with the omi desk key (pendant news)

	// Token finds a per-person secret: kind is FAITH, ALLGLANCE, WIKI or
	// MATTERMOST_USER, read from OMI_<KIND>_<NAME>. Tests swap it.
	Token func(kind, person string) string
	HTTP  *http.Client

	mu sync.Mutex
}

var nonWord = regexp.MustCompile(`[^A-Z0-9]+`)

// EnvToken reads OMI_<KIND>_<NAME> (name upper-cased, other characters as _).
func EnvToken(kind, person string) string {
	return os.Getenv("OMI_" + kind + "_" + strings.Trim(nonWord.ReplaceAllString(strings.ToUpper(person), "_"), "_"))
}

func (l *Links) token(kind, person string) string {
	if l.Token != nil {
		return l.Token(kind, person)
	}
	return EnvToken(kind, person)
}

func (l *Links) client() *http.Client {
	if l.HTTP != nil {
		return l.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

// Status says which links are on, for the page.
func (l *Links) Status(person string) map[string]bool {
	return map[string]bool{
		"overseer":   l.OverseerURL != "" && l.OverseerToken != "",
		"faith":      l.FaithURL != "" && l.token("FAITH", person) != "",
		"allglance":  l.AllglanceURL != "" && l.token("ALLGLANCE", person) != "",
		"wiki":       l.WikiURL != "" && l.token("WIKI", person) != "",
		"radio":      l.RadioURL != "" && l.RadioKey != "",
		"mattermost": l.MattermostURL != "" && l.MattermostToken != "" && l.token("MATTERMOST_USER", person) != "",
	}
}

// Done hands a summarized conversation to the house.
func (l *Links) Done(ctx context.Context, h *House, c store.Conversation, segs []store.Segment, s Summary, actions, events []int64) {
	p, err := h.DB.Person(ctx, c.Person)
	if err != nil {
		return
	}
	pr := ReadPrefs(p.Prefs)
	st := l.Status(p.Name)
	toOverseer := p.Role == "admin" // members opt in: it's their talk
	if pr.Overseer != nil {
		toOverseer = *pr.Overseer
	}
	if st["overseer"] && toOverseer {
		body, _ := json.Marshal(map[string]any{
			"id": fmt.Sprintf("omi-conv-%d", c.ID), "ts": time.UnixMilli(c.Start).UTC().Format(time.RFC3339),
			"kind": "omi-conversation", "text": s.Title + "\n" + s.Summary + "\n\n" + plain(segs),
			"data": map[string]any{"person": p.Name, "conversation": c.ID, "start": c.Start, "end": c.End,
				"title": s.Title, "summary": s.Summary, "memories": s.Facts, "action_items": s.Actions, "tags": json.RawMessage(c.Tags)},
		})
		h.DB.Enqueue(ctx, "overseer", string(body))
	}
	if pr.AutoTasks && st["allglance"] {
		for _, id := range actions {
			h.DB.Enqueue(ctx, fmt.Sprintf("allglance:%d:%d", c.Person, id), "{}")
		}
	}
	if pr.AutoCalendar && st["allglance"] {
		for _, id := range events {
			h.DB.Enqueue(ctx, fmt.Sprintf("cal:%d:%d", c.Person, id), "{}")
		}
	}
	if pr.Wiki && st["wiki"] {
		when := time.UnixMilli(c.Start).In(h.Cfg.Loc)
		body, _ := json.Marshal(map[string]any{"title": "Omi: " + s.Title, "date": when.Format("2006-01-02"),
			"content": s.Summary + "\n\n" + h.transcript(ctx, c.Person, segs)})
		h.DB.Enqueue(ctx, fmt.Sprintf("wiki:%d", c.Person), string(body))
	}
}

// AddTask queues one action item for the person's ALLGlance list (the tap).
func (l *Links) AddTask(ctx context.Context, db *store.DB, person store.Person, id int64) error {
	if !l.Status(person.Name)["allglance"] {
		return errors.New("ALLGlance isn't set up for " + person.Name)
	}
	if err := db.SetAction(ctx, id, person.ID, "adding", ""); err != nil {
		return err
	}
	return db.Enqueue(ctx, fmt.Sprintf("allglance:%d:%d", person.ID, id), "{}")
}

// AddEvent queues one heard event for the person's ALLGlance calendar (the tap).
func (l *Links) AddEvent(ctx context.Context, db *store.DB, person store.Person, e store.Event) error {
	if !l.Status(person.Name)["allglance"] {
		return errors.New("ALLGlance isn't set up for " + person.Name)
	}
	e.Status = "adding"
	if err := db.SetEvent(ctx, e); err != nil {
		return err
	}
	return db.Enqueue(ctx, fmt.Sprintf("cal:%d:%d", person.ID, e.ID), "{}")
}

// Flush sends what waits in the outbox.
func (l *Links) Flush(ctx context.Context, db *store.DB) {
	l.mu.Lock()
	defer l.mu.Unlock()
	outs, err := db.DueOut(ctx, 50)
	if err != nil {
		return
	}
	for _, o := range outs {
		if err := l.send(ctx, db, o); err != nil {
			db.Retry(ctx, o, shortErr(err))
			continue
		}
		db.Sent(ctx, o.ID)
	}
}

func (l *Links) send(ctx context.Context, db *store.DB, o store.Out) error {
	kind, rest, _ := strings.Cut(o.Target, ":")
	var personID, actionID int64
	fmt.Sscanf(strings.ReplaceAll(rest, ":", " "), "%d %d", &personID, &actionID)
	var person store.Person
	if personID > 0 {
		p, err := db.Person(ctx, personID)
		if err != nil {
			return nil // the person is gone: drop it
		}
		person = p
	}
	switch kind {
	case "radio":
		if l.RadioURL == "" {
			return errors.New("Radio Tower isn't set up")
		}
		return l.post(ctx, strings.TrimRight(l.RadioURL, "/")+"/v1/posts", l.RadioKey, []byte(o.Body), nil)
	case "overseer":
		if l.OverseerURL == "" {
			return errors.New("Overseer isn't set up")
		}
		return l.post(ctx, strings.TrimRight(l.OverseerURL, "/")+"/api/ingest?name=omi", l.OverseerToken, []byte(o.Body), nil)
	case "allglance":
		a, err := db.Action(ctx, actionID, personID)
		if err != nil || a.Status == "added" {
			return nil
		}
		task := map[string]any{"title": a.Text, "description": fmt.Sprintf("From Omi (conversation %d)", a.Conversation)}
		if at := RemindAt(a.Due); at != "" {
			// A reminder with a time goes on the dayGLANCE calendar at that time, so the
			// calendar link, Home Assistant and the kiosks remind too.
			task = map[string]any{"title": a.Text, "notes": fmt.Sprintf("From Omi (conversation %d)", a.Conversation),
				"source": "dayglance", "start": at, "duration_minutes": 15}
		} else if d := dayOf(a.Due); d != "" {
			task["due_date"] = d
		}
		body, _ := json.Marshal(task)
		var out struct {
			Source string `json:"source"`
			Task   struct {
				ID any `json:"id"`
			} `json:"task"`
		}
		if err := l.post(ctx, strings.TrimRight(l.AllglanceURL, "/")+"/api/allglance/tasks", l.token("ALLGLANCE", person.Name), body, &out); err != nil {
			return err
		}
		return db.SetAction(ctx, a.ID, personID, "added", fmt.Sprintf("%s:%v", out.Source, out.Task.ID))
	case "cal":
		e, err := db.Event(ctx, actionID, personID)
		if err != nil || e.Status == "added" || e.Status == "dismissed" {
			return nil
		}
		// dayGLANCE is the family calendar behind ALLGlance: "start" places it,
		// a date alone with all_day makes an all-day item.
		ev := map[string]any{"source": "dayglance", "title": e.Title, "notes": fmt.Sprintf("Heard by Omi (conversation %d)", e.Conversation)}
		if e.Time != "" {
			ev["start"] = e.Date + " " + e.Time
			if e.Minutes > 0 {
				ev["duration_minutes"] = e.Minutes
			}
		} else {
			ev["start"], ev["all_day"] = e.Date, true
		}
		body, _ := json.Marshal(ev)
		var out struct {
			Source string `json:"source"`
			Task   struct {
				ID any `json:"id"`
			} `json:"task"`
		}
		if err := l.post(ctx, strings.TrimRight(l.AllglanceURL, "/")+"/api/allglance/tasks", l.token("ALLGLANCE", person.Name), body, &out); err != nil {
			return err
		}
		e.Status, e.Ref = "added", fmt.Sprintf("%s:%v", out.Source, out.Task.ID)
		return db.SetEvent(ctx, e)
	case "wiki":
		var args map[string]any
		json.Unmarshal([]byte(o.Body), &args)
		_, err := l.mcp(ctx, l.WikiURL, l.token("WIKI", person.Name), "memory_add_source", args)
		return err
	case "mm":
		return l.dm(ctx, l.token("MATTERMOST_USER", person.Name), o.Body)
	case "calupd":
		// a plan fixed in Omi after it went out: ALLGlance takes a new title
		// and day (not a new time) for an item where it lives
		e, err := db.Event(ctx, actionID, personID)
		src, id, ok := strings.Cut(e.Ref, ":")
		if err != nil || !ok || src != "dayglance" || id == "" {
			return nil
		}
		body, _ := json.Marshal(map[string]any{"title": e.Title, "due_date": e.Date})
		return l.send2(ctx, "PATCH", l.agURL("/tasks/"+src+"/"+id), l.token("ALLGLANCE", person.Name), body, nil)
	case "agdone":
		// a to-do finished in Omi: tick it off where it lives in ALLGlance
		a, err := db.Action(ctx, actionID, personID)
		src, id, ok := strings.Cut(a.Ref, ":")
		if err != nil || !ok || src == "" || id == "" {
			return nil
		}
		body, _ := json.Marshal(map[string]any{"done": a.Status == "done"})
		return l.send2(ctx, "PATCH", l.agURL("/tasks/"+src+"/"+id), l.token("ALLGLANCE", person.Name), body, nil)
	}
	return nil // unknown target: drop
}

var isoDay = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)

// RemindAt is "YYYY-MM-DD HH:MM" when a to-do's due carries a reminder time, else "".
func RemindAt(due string) string {
	if m := remindRe.FindString(strings.TrimSpace(due)); m != "" {
		return m
	}
	return ""
}

var remindRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} ([01]\d|2[0-3]):[0-5]\d$`)

func dayOf(s string) string {
	if m := isoDay.FindString(s); m != "" {
		return m
	}
	return ""
}

func (l *Links) post(ctx context.Context, url, token string, body []byte, out any) error {
	return l.send2(ctx, "POST", url, token, body, out)
}

func (l *Links) send2(ctx context.Context, method, url, token string, body []byte, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := l.client().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%s said %d: %s", url, res.StatusCode, strings.TrimSpace(string(b[:min(len(b), 200)])))
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func (l *Links) mcp(ctx context.Context, url, token, tool string, args map[string]any) (string, error) {
	in, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	var out struct {
		Result *struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := l.post(ctx, url, token, in, &out); err != nil {
		return "", err
	}
	if out.Error != nil {
		return "", errors.New(out.Error.Message)
	}
	if out.Result == nil || out.Result.IsError {
		return "", errors.New("the wiki refused it")
	}
	var parts []string
	for _, c := range out.Result.Content {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n"), nil
}

// dm sends a Mattermost direct message from the omi bot to one person.
func (l *Links) dm(ctx context.Context, user, msg string) error {
	if l.MattermostURL == "" || user == "" {
		return errors.New("Mattermost isn't set up for this person")
	}
	base := strings.TrimRight(l.MattermostURL, "/") + "/api/v4"
	pair, _ := json.Marshal([]string{l.MattermostBotID, user})
	var ch struct {
		ID string `json:"id"`
	}
	if err := l.post(ctx, base+"/channels/direct", l.MattermostToken, pair, &ch); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"channel_id": ch.ID, "message": msg})
	return l.post(ctx, base+"/posts", l.MattermostToken, body, nil)
}

// AskFaith asks FAITH as the person, with the person's own token, never the
// household's. FAITH's answer stream is read to the end; a change FAITH
// wants a Yes for is never confirmed here.
func (l *Links) AskFaith(ctx context.Context, person, question string) (string, error) {
	tok := l.token("FAITH", person)
	if l.FaithURL == "" || tok == "" {
		return "", errors.New("FAITH isn't set up for " + person)
	}
	body, _ := json.Marshal(map[string]any{"text": question, "spoken": true})
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(l.FaithURL, "/")+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := l.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("FAITH isn't answering: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("FAITH said %d", res.StatusCode)
	}
	sc := bufio.NewScanner(io.LimitReader(res.Body, 1<<20))
	sc.Buffer(make([]byte, 64<<10), 256<<10)
	var sb strings.Builder
	var yes []string
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		var ev struct{ Type, Delta, Text, Summary, Message string }
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "text":
			sb.WriteString(ev.Delta)
		case "done":
			if ev.Text != "" {
				sb.Reset()
				sb.WriteString(ev.Text)
			}
		case "confirm", "approval":
			yes = append(yes, ev.Summary)
		case "error":
			return "", errors.New("FAITH: " + ev.Message)
		}
	}
	ans := strings.TrimSpace(sb.String())
	if len(yes) > 0 {
		ans = strings.TrimSpace(ans + "\nFAITH needs your Yes in the FAITH app for: " + strings.Join(yes, "; "))
	}
	if ans == "" {
		return "", errors.New("FAITH sent no answer")
	}
	return ans, nil
}
