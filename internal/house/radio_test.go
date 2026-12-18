package house

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/wizard815/omi-local/internal/fakes"
	"github.com/wizard815/omi-local/internal/omi"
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

func TestHouse_SDCardAudioLandsWhenItWasHeard(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	then := time.Now().Add(-2 * time.Hour).UnixMilli()
	pcm := append(w.Pendant.PCM(0, 2000, 1500), w.Pendant.PCM(1, 2000, 1500)...)
	body := omi.SDRecords(then, w.Pendant.Frames(pcm))
	secs, err := w.H.IngestSD(ctx, w.Wiz.ID, SDBatch{Device: "wiz-p", Seq: 100, Codec: omi.CodecOpusFS320, Body: body})
	if err != nil || secs < 6 {
		t.Fatalf("%d s, %v", secs, err)
	}
	w.H.Wait()
	segs, _ := w.DB.Between(ctx, w.Wiz.ID, 0, 1<<62)
	if len(segs) != 2 || segs[0].Text != fakes.Lines[0] || segs[1].Text != fakes.Lines[1] {
		t.Fatalf("segments: %+v", segs)
	}
	if d := segs[0].Start - then; d < -1500 || d > 1500 {
		t.Fatalf("placed %d ms off its time", d)
	}
	// Sent again (the reply was lost): taken once.
	if _, err := w.H.IngestSD(ctx, w.Wiz.ID, SDBatch{Device: "wiz-p", Seq: 100, Body: body}); err != nil {
		t.Fatal(err)
	}
	w.H.Wait()
	if segs, _ := w.DB.Between(ctx, w.Wiz.ID, 0, 1<<62); len(segs) != 2 {
		t.Fatalf("sent twice: %d segments", len(segs))
	}
	if _, err := w.H.IngestSD(ctx, w.Wiz.ID, SDBatch{Device: "wiz-p", Seq: 200, Body: body[:10]}); err == nil {
		t.Fatal("broken records taken")
	}
}
