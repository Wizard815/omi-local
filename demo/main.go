// Command demo runs Omi against a fake Argos and a fake pendant: a few
// conversations stream in, get written down and summarized, and the page is
// at http://localhost:8125 (Wizard / demo-password-1).
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/wizard815/omi-local/internal/argos"
	"github.com/wizard815/omi-local/internal/fakes"
	"github.com/wizard815/omi-local/internal/house"
	"github.com/wizard815/omi-local/internal/omi"
	"github.com/wizard815/omi-local/internal/store"
	"github.com/wizard815/omi-local/internal/web"
)

func main() {
	dir, _ := os.MkdirTemp("", "omi-demo")
	db, err := store.Open(filepath.Join(dir, "omi.db"))
	if err != nil {
		log.Fatal(err)
	}
	fa := fakes.NewArgos()
	ctx := context.Background()
	s := &web.Server{DB: db}
	ac := &argos.Client{URL: fa.URL + "/v1", STT: "whisper-1", Chat: "omi", Embed: "omi-embed", Voice: "speaker-embed", On: s.ModelsOn}
	s.H = house.New(db, ac, house.Config{Data: dir, KeepAudio: 7}, &house.Links{Token: func(string, string) string { return "" }})
	s.H.Start(ctx, 2)
	wiz, _ := db.AddPerson(ctx, "Wizard", "admin")
	web.SetPassword(ctx, db, wiz.ID, "demo-password-1")
	kid, _ := db.AddPerson(ctx, "Kid", "member")
	_ = kid

	p, _ := fakes.NewPendant()
	seq := int64(0)
	at := time.Now().Add(-3 * time.Hour).UnixMilli()
	talk := func(lines ...int) {
		for _, l := range lines {
			seq++
			s.H.Ingest(ctx, wiz.ID, house.Batch{Device: "omi-pendant", Seq: seq, Start: at, Codec: omi.CodecOpusFS320, Packets: p.Say(l, 1800, 1200)})
			at += 3000
		}
		s.H.EndStream(ctx, wiz.ID, "omi-pendant")
		s.H.Wait()
	}
	talk(0, 1, 2)
	at += 40 * 60_000
	talk(3, 6, 5)
	db.SeeDevice(ctx, store.Device{ID: "omi-pendant", Person: wiz.ID, Name: "Omi", Firmware: "3.0.8", Battery: 74})
	db.AddMoment(ctx, wiz.ID, at-60_000, "")
	s.H.Tick(ctx, time.Now().Add(10*time.Minute))
	at = time.Now().Add(-30 * time.Second).UnixMilli()
	talk(7) // still open: shows as listening
	addr := ":8125"
	if a := os.Getenv("OMI_ADDR"); a != "" {
		addr = a
	}
	fmt.Printf("Omi demo on http://localhost%s  (Wizard / demo-password-1)\n", addr)
	log.Fatal(http.ListenAndServe(addr, s.Handler()))
}
