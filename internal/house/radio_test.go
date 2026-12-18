package house

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/wizard815/omi-local/internal/store"
)

func TestHouse_PendantNewsGoesToRadioTowerOnce(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.H.Links.RadioURL, w.H.Links.RadioKey = w.House.URL, "radio-key"
	w.DB.SeeDevice(ctx, store.Device{ID: "wiz-p", Person: w.Wiz.ID, Name: "Omi", Battery: 12})
	w.DB.SeeDevice(ctx, store.Device{ID: "kid-p", Person: w.Kid.ID, Name: "Omi", Battery: 5})
	news := func() []string {
		w.H.Links.Flush(ctx, w.DB)
		var out []string
		for _, r := range w.House.Requests() {
			if strings.HasPrefix(r.Path, "/v1/posts") {
				if r.Auth != "Bearer radio-key" || !strings.Contains(r.Body, `"room":"office"`) {
					t.Fatalf("post: %+v", r)
				}
				out = append(out, r.Body)
			}
		}
		return out
	}
	now := time.Now()
	w.H.pendantNews(ctx, now)
	got := news()
	if len(got) != 1 || !strings.Contains(got[0], "Wizard's Omi battery is at 12%") {
		t.Fatalf("battery news (members opt in, so not the kid's): %v", got)
	}
	w.H.pendantNews(ctx, now.Add(6*time.Minute))
	if len(news()) != 1 {
		t.Fatal("battery news twice")
	}
	// Gone quiet for over two hours: said once.
	w.H.pendantNews(ctx, now.Add(3*time.Hour))
	got = news()
	if len(got) != 2 || !strings.Contains(got[1], "hasn't been heard from") {
		t.Fatalf("quiet news: %v", got)
	}
	w.H.pendantNews(ctx, now.Add(4*time.Hour))
	if len(news()) != 2 {
		t.Fatal("quiet news twice")
	}
	// Off when the person turns it off.
	w.DB.SetPrefs(ctx, w.Wiz.ID, `{"radio":false}`)
	w.DB.SeeDevice(ctx, store.Device{ID: "wiz-p", Person: w.Wiz.ID, Battery: 40})
	w.DB.SeeDevice(ctx, store.Device{ID: "wiz-p", Person: w.Wiz.ID, Battery: 3})
	w.H.pendantNews(ctx, now.Add(5*time.Hour))
	if len(news()) != 2 {
		t.Fatal("news after the person turned it off")
	}
}
