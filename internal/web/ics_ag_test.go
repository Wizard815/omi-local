package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wizard815/omi-local/internal/house"
)

// The calendar link carries ALLGlance's day blocks, repeating ones included, with their length.
func TestHTTP_CalendarLinkCarriesAllglanceRepeats(t *testing.T) {
	r := newRig(t)
	ag := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		date := q.URL.Path[strings.LastIndex(q.URL.Path, "/")+1:]
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"date":"` + date + `","blocks":[{"id":"recurring-s1-` + date + `","type":"recurring_task","title":"Family dinner","date":"` + date + `","start_time":"18:00","duration_minutes":120,"all_day":false,"completed":false,"created_at":{"date":"2026-12-19","time":"11:02"},"completed_at":null,"series_id":"s1","repeat":{"frequency":"biweekly","days_of_week":["thu"],"until":"2029-12-17"},"series_start_date":"2026-12-17","owner_id":null}],"tasks":[],"overdue_count":0}`))
	}))
	t.Cleanup(ag.Close)
	r.S.H.Links = &house.Links{AllglanceURL: ag.URL, Token: func(kind, person string) string {
		if kind == "ALLGLANCE" && strings.EqualFold(person, "Wizard") {
			return "alg_test"
		}
		return ""
	}}
	wiz := r.client("Wizard", "wizard-password-1")
	var k struct{ Key string }
	read(r.do(wiz, "POST", "/api/keys", map[string]string{"kind": "calendar", "name": "Fossify"}, nil), &k)
	body := read(r.do(nil, "GET", "/cal/"+k.Key+".ics", nil, nil), nil)
	if strings.Count(body, "SUMMARY:Family dinner") != 14 {
		t.Fatalf("want 14 days of the series, got %d:\n%s", strings.Count(body, "SUMMARY:Family dinner"), body)
	}
}
