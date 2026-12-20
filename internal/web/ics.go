package web

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/wizard815/omi-local/internal/house"
	"time"
)

// The calendar link: GET /cal/<calendar key>.ics is an iCalendar feed of the
// events Omi heard and the person's ALLGlance calendar, for apps like ICSx5
// (which Fossify Calendar then shows). A calendar key reads this feed and
// nothing else. ALLGlance is read for the next two weeks, at most once every
// ten minutes per person (Omi's own events are always fresh).

// agCached is one person's next two weeks of ALLGlance, read for the feed.
type agCached struct {
	at     time.Time
	blocks []house.AGBlock
}

func (s *Server) icsFeed(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimSuffix(r.PathValue("file"), ".ics")
	if !strings.HasPrefix(tok, CalendarPrefix) {
		http.Error(w, "Use the calendar link from Omi's Devices & keys page", 404)
		return
	}
	ctx := r.Context()
	k, err := s.DB.KeyByHash(ctx, HashToken(tok))
	if err != nil || k.Kind != "calendar" {
		http.Error(w, "That calendar link isn't known. Make a new one on Omi's Devices & keys page", 404)
		return
	}
	p, err := s.DB.Person(ctx, k.Person)
	if err != nil {
		http.Error(w, "The link's person is gone", 404)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write([]byte(s.buildICS(r, p.ID, p.Name)))
}

// agFortnight is the person's ALLGlance blocks for the next 14 days, read at
// most every ten minutes. Omi's own events are never cached: they show at once.
func (s *Server) agFortnight(r *http.Request, person int64, name string, now time.Time) []house.AGBlock {
	s.mu.Lock()
	c, ok := s.agCache[person]
	s.mu.Unlock()
	if ok && time.Since(c.at) < 10*time.Minute {
		return c.blocks
	}
	var out []house.AGBlock
	for i := 0; i < 14; i++ {
		d := now.AddDate(0, 0, i).Format(dateFmt)
		blocks, err := s.H.Links.CalendarDay(r.Context(), name, d)
		if err != nil {
			if i == 0 {
				return nil // ALLGlance down: try again next time, the heard events still show
			}
			break
		}
		for _, x := range blocks {
			if x.Date == "" {
				x.Date = d
			}
			out = append(out, x)
		}
	}
	s.mu.Lock()
	if s.agCache == nil {
		s.agCache = map[int64]agCached{}
	}
	s.agCache[person] = agCached{at: time.Now(), blocks: out}
	s.mu.Unlock()
	return out
}

func (s *Server) buildICS(r *http.Request, person int64, name string) string {
	ctx, loc := r.Context(), s.loc()
	now := time.Now().In(loc)
	stamp := now.UTC().Format("20060102T150405Z")
	var b strings.Builder
	line := func(f string, a ...any) { b.WriteString(fold(fmt.Sprintf(f, a...))) }
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//omi-local//calendar//EN")
	line("CALSCALE:GREGORIAN")
	line("X-WR-CALNAME:Omi (%s)", icsText(name))
	line("X-WR-TIMEZONE:%s", loc.String())
	event := func(uid, title, date, hhmm string, minutes int, allDay bool) {
		d, err := time.ParseInLocation(dateFmt, date, loc)
		if err != nil {
			return
		}
		line("BEGIN:VEVENT")
		line("UID:%s@omi", uid)
		line("DTSTAMP:%s", stamp)
		line("SUMMARY:%s", icsText(title))
		t, terr := time.ParseInLocation("15:04", hhmm, loc)
		if allDay || hhmm == "" || terr != nil {
			line("DTSTART;VALUE=DATE:%s", d.Format("20060102"))
			line("DTEND;VALUE=DATE:%s", d.AddDate(0, 0, 1).Format("20060102"))
		} else {
			if minutes <= 0 {
				minutes = 60
			}
			start := time.Date(d.Year(), d.Month(), d.Day(), t.Hour(), t.Minute(), 0, 0, loc).UTC()
			line("DTSTART:%s", start.Format("20060102T150405Z"))
			line("DTEND:%s", start.Add(time.Duration(minutes)*time.Minute).Format("20060102T150405Z"))
		}
		line("END:VEVENT")
	}
	ag := s.H.Links != nil && s.H.Links.Status(name)["allglance"]
	if ev, _ := s.DB.Events(ctx, person, now.AddDate(0, 0, -30).Format(dateFmt), now.AddDate(0, 0, 180).Format(dateFmt)); ev != nil {
		for _, e := range ev {
			if ag && e.Status == "added" {
				continue // ALLGlance has it: shown once, from there
			}
			event(fmt.Sprintf("heard-%d", e.ID), e.Title, e.Date, e.Time, e.Minutes, false)
		}
	}
	if ag {
		for _, x := range s.agFortnight(r, person, name, now) {
			event(fmt.Sprintf("allglance-%v-%s", x.ID, x.Date), x.Title, x.Date, x.StartTime, x.Duration, x.AllDay)
		}
	}
	line("END:VCALENDAR")
	return b.String()
}

// icsText escapes a value: backslash, semicolon, comma and newlines.
func icsText(v string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r", "", "\n", `\n`).Replace(v)
}

// fold ends a content line with CRLF, folding it at 75 bytes.
func fold(l string) string {
	var b strings.Builder
	for len(l) > 75 {
		cut := 75
		for cut > 0 && !utf8Start(l[cut]) {
			cut--
		}
		b.WriteString(l[:cut] + "\r\n ")
		l = l[cut:]
	}
	b.WriteString(l + "\r\n")
	return b.String()
}

func utf8Start(c byte) bool { return c&0xC0 != 0x80 }
