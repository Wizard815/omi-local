package house

import (
	"testing"
	"time"

	"github.com/wizard815/omi-local/internal/store"
)

func TestHouse_SummaryKeepsReminderTime(t *testing.T) {
	day := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	s, err := ParseSummaryOn(`{"title":"t","summary":"s","action_items":[
		{"text":"Clean the dishes","due":"2026-12-19","time":"19:00"},
		{"text":"Call mom","due":"","time":"19:00"},
		{"text":"Buy milk","due":"2026-12-20","time":"7pm"},
		{"text":"Pay rent","due":"2026-12-21","time":""}]}`, day)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"2026-12-19 19:00", "", "2026-12-20", "2026-12-21"}
	if len(s.Actions) != len(want) {
		t.Fatalf("actions %+v", s.Actions)
	}
	for i, a := range s.Actions {
		if a.Due != want[i] || a.Time != "" {
			t.Errorf("%d: due %q time %q, want %q", i, a.Due, a.Time, want[i])
		}
	}
}

func TestHouse_RemindAt(t *testing.T) {
	for in, want := range map[string]string{
		"2026-12-19 19:00": "2026-12-19 19:00",
		"2026-12-19":       "",
		"2026-12-19 25:00": "",
		"tonight":          "",
		"":                 "",
	} {
		if got := RemindAt(in); got != want {
			t.Errorf("RemindAt(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHouse_FollowTaskTakesChangesFromALLGlance(t *testing.T) {
	a := store.Action{Text: "Clean the dishes", Due: "2026-12-19 19:00"}
	cases := []struct {
		name      string
		t         AGTask
		text, due string
	}{
		{"unchanged", AGTask{Title: "Clean the dishes", DueDate: "2026-12-19", StartTime: "19:00"}, "Clean the dishes", "2026-12-19 19:00"},
		{"moved in Home Assistant", AGTask{Title: "Clean the dishes", DueDate: "2026-12-20", StartTime: "08:30"}, "Clean the dishes", "2026-12-20 08:30"},
		{"renamed", AGTask{Title: "Dishes and counters", DueDate: "2026-12-19", StartTime: "19:00"}, "Dishes and counters", "2026-12-19 19:00"},
		{"no time given back, same day", AGTask{Title: "Clean the dishes", DueDate: "2026-12-19"}, "Clean the dishes", "2026-12-19 19:00"},
		{"made all day", AGTask{Title: "Clean the dishes", DueDate: "2026-12-21", StartTime: "00:00", AllDay: true}, "Clean the dishes", "2026-12-21"},
		{"no day there", AGTask{Title: ""}, "Clean the dishes", "2026-12-19 19:00"},
	}
	for _, c := range cases {
		text, due := followTask(a, c.t)
		if text != c.text || due != c.due {
			t.Errorf("%s: got %q %q, want %q %q", c.name, text, due, c.text, c.due)
		}
	}
}
