package house

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/wizard815/omi-local/internal/store"
)

// ALLGlance is the house's family list and calendar (Vikunja tasks and
// dayGLANCE behind its gateway). Omi writes to-dos and heard events there,
// reads the person's calendar for the Calendar page, and picks up to-dos that
// were finished in ALLGlance. Every call uses the person's own token.

func (l *Links) agURL(path string) string {
	return strings.TrimRight(l.AllglanceURL, "/") + "/api/allglance" + path
}

// AGTask is one ALLGlance task as the gateway lists it.
type AGTask struct {
	Source    string `json:"source"`
	ID        string `json:"id"`
	Title     string `json:"title"`
	DueDate   string `json:"due_date"`
	Completed bool   `json:"completed"`
	AllDay    bool   `json:"all_day"`
	StartTime string `json:"start_time"`
	Minutes   *int   `json:"duration_minutes"`
}

// AGBlock is one dayGLANCE calendar item.
type AGBlock struct {
	ID        any    `json:"id"`
	Title     string `json:"title"`
	Date      string `json:"date"`
	StartTime string `json:"start_time"`
	Duration  int    `json:"duration"`
	AllDay    bool   `json:"all_day"`
	Completed bool   `json:"completed"`
	Type      string `json:"type"`
}

// UnmarshalJSON takes the length from duration or duration_minutes: ALLGlance's
// day blocks carry duration_minutes (repeating ones only that), older ones duration.
func (b *AGBlock) UnmarshalJSON(data []byte) error {
	type plain AGBlock
	var v struct {
		plain
		Minutes int `json:"duration_minutes"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*b = AGBlock(v.plain)
	if b.Duration == 0 {
		b.Duration = v.Minutes
	}
	return nil
}

// Tasks reads the person's open ALLGlance tasks, every source.
func (l *Links) Tasks(ctx context.Context, person string) ([]AGTask, error) {
	if !l.Status(person)["allglance"] {
		return nil, fmt.Errorf("ALLGlance isn't set up for %s", person)
	}
	var bySource map[string][]AGTask
	if err := l.get(ctx, l.agURL("/tasks"), l.token("ALLGLANCE", person), &bySource); err != nil {
		return nil, err
	}
	var out []AGTask
	for src, list := range bySource {
		for _, t := range list {
			if t.Source == "" {
				t.Source = src
			}
			out = append(out, t)
		}
	}
	return out, nil
}

// CalendarDay reads one day of the person's ALLGlance calendar.
func (l *Links) CalendarDay(ctx context.Context, person, date string) ([]AGBlock, error) {
	if !l.Status(person)["allglance"] {
		return nil, fmt.Errorf("ALLGlance isn't set up for %s", person)
	}
	var out struct {
		Blocks []AGBlock `json:"blocks"`
	}
	if err := l.get(ctx, l.agURL("/days/"+date), l.token("ALLGLANCE", person), &out); err != nil {
		return nil, err
	}
	return out.Blocks, nil
}

// FinishTask ticks an ALLGlance task off (or on) from Omi's To do page.
func (l *Links) FinishTask(ctx context.Context, person, source, id string, done bool) error {
	if !l.Status(person)["allglance"] {
		return fmt.Errorf("ALLGlance isn't set up for %s", person)
	}
	if source == "" || id == "" || strings.ContainsAny(source+id, "/?#") {
		return fmt.Errorf("bad task id")
	}
	return l.send2(ctx, "PATCH", l.agURL("/tasks/"+source+"/"+id), l.token("ALLGLANCE", person),
		[]byte(fmt.Sprintf(`{"done":%v}`, done)), nil)
}

func (l *Links) get(ctx context.Context, url, token string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return l.send2(ctx, "GET", url, token, nil, out)
}

// syncTasks brings back what changed in ALLGlance (from its page, Home
// Assistant, a kiosk, CalDAV) to the Omi to-dos that live there: finished ones
// are marked done, renamed ones take the new words, and moved ones take the new
// day and time, so the phone's reminder alarm moves too. It runs every five
// minutes for each person with ALLGlance set up.
func (h *House) syncTasks(ctx context.Context, now time.Time) {
	if h.Links == nil || h.Links.AllglanceURL == "" {
		return
	}
	people, _ := h.DB.People(ctx)
	for _, p := range people {
		key := fmt.Sprintf("tasksync_%d", p.ID)
		if last := h.DB.Setting(ctx, key); last != "" {
			if t, err := time.Parse(time.RFC3339, last); err == nil && now.Sub(t) < 5*time.Minute {
				continue
			}
		}
		if !h.Links.Status(p.Name)["allglance"] {
			continue
		}
		h.DB.SetSetting(ctx, key, now.UTC().Format(time.RFC3339))
		added, _ := h.DB.Actions(ctx, p.ID, "added")
		if len(added) == 0 {
			continue
		}
		tasks, err := h.Links.Tasks(ctx, p.Name)
		if err != nil {
			log.Printf("omi: ALLGlance tasks for %d: %v", p.ID, err)
			continue
		}
		state := map[string]AGTask{}
		for _, t := range tasks {
			state[t.Source+":"+t.ID] = t
		}
		for _, a := range added {
			t, ok := state[a.Ref]
			if !ok {
				continue // gone, or that source didn't answer: leave it be
			}
			if t.Completed {
				h.DB.SetAction(ctx, a.ID, p.ID, "done", a.Ref)
				continue
			}
			if text, due := followTask(a, t); text != a.Text || due != a.Due {
				h.DB.SetActionText(ctx, a.ID, p.ID, text, due)
			}
		}
	}
}

// ActionDone records a to-do finished in Omi and, when it lives in
// ALLGlance, ticks it off there too (through the outbox).
func (h *House) ActionDone(ctx context.Context, p store.Person, a store.Action, status string) error {
	wasThere := a.Status == "added" || (a.Status == "done" && a.Ref != "")
	if err := h.DB.SetAction(ctx, a.ID, p.ID, status, a.Ref); err != nil {
		return err
	}
	if wasThere && a.Ref != "" && (status == "done" || status == "added") && h.Links != nil {
		return h.DB.Enqueue(ctx, fmt.Sprintf("agdone:%d:%d", p.ID, a.ID), "{}")
	}
	return nil
}

// allglanceNotes is the person's ALLGlance calendar for the next week and
// their open tasks (the same data its CalDAV serves), for Ask. It waits at
// most four seconds; a slow ALLGlance just leaves it out.
func (h *House) allglanceNotes(ctx context.Context, person int64, now time.Time) string {
	if h.Links == nil {
		return ""
	}
	p, err := h.DB.Person(ctx, person)
	if err != nil || !h.Links.Status(p.Name)["allglance"] {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	days := make([][]AGBlock, 7)
	var tasks []AGTask
	var wg sync.WaitGroup
	for i := range days {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			days[i], _ = h.Links.CalendarDay(ctx, p.Name, now.AddDate(0, 0, i).Format("2006-01-02"))
		}(i)
	}
	wg.Add(1)
	go func() { defer wg.Done(); tasks, _ = h.Links.Tasks(ctx, p.Name) }()
	wg.Wait()
	var b strings.Builder
	for i, d := range days {
		for _, x := range d {
			if x.Completed {
				continue
			}
			if b.Len() == 0 {
				b.WriteString("\nALLGlance calendar (next 7 days):\n")
			}
			when := x.StartTime
			if x.AllDay || when == "" {
				when = "all day"
			}
			fmt.Fprintf(&b, "- %s %s %s\n", now.AddDate(0, 0, i).Format("Mon 2006-01-02"), when, x.Title)
		}
	}
	n := 0
	for _, t := range tasks {
		if t.Completed || n == 20 {
			continue
		}
		if n == 0 {
			b.WriteString("\nALLGlance tasks:\n")
		}
		n++
		fmt.Fprintf(&b, "- %s%s\n", t.Title, map[bool]string{true: " (due " + t.DueDate + ")", false: ""}[t.DueDate != ""])
	}
	return b.String()
}

// followTask is a to-do's words and due after its ALLGlance task changed. A
// task on the calendar (with a start time) gives "YYYY-MM-DD HH:MM"; an
// undated or inbox one keeps Omi's due unless ALLGlance has a day for it.
func followTask(a store.Action, t AGTask) (text, due string) {
	text, due = a.Text, a.Due
	if s := strings.TrimSpace(t.Title); s != "" && s != "(untitled)" {
		text = s
	}
	day := dayOf(t.DueDate)
	if day == "" {
		return text, due
	}
	if t.StartTime != "" && !t.AllDay && clockRe.MatchString(t.StartTime) {
		return text, day + " " + t.StartTime
	}
	if RemindAt(due) != "" && strings.HasPrefix(due, day) {
		return text, due // same day, ALLGlance just didn't say the time
	}
	return text, day
}
