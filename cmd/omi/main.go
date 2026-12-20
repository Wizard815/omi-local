// Command omi is the Omi server: the house's own home for the Omi pendant.
//
//	omi serve                    run the server (default)
//	omi person NAME [admin]      add a person
//	omi passwd NAME              set a person's password (reads it from stdin)
//	omi key NAME read|device LABEL   make a key for a person and print it once
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wizard815/omi-local/internal/argos"
	"github.com/wizard815/omi-local/internal/house"
	"github.com/wizard815/omi-local/internal/store"
	"github.com/wizard815/omi-local/internal/web"
)

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	n, err := strconv.Atoi(env(k, ""))
	if err != nil {
		return def
	}
	return n
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	data := env("OMI_DATA", "./data")
	db, err := store.Open(filepath.Join(data, "omi.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	args := os.Args[1:]
	if len(args) == 0 {
		args = []string{"serve"}
	}
	switch args[0] {
	case "serve":
		serve(db, data)
	case "person":
		if len(args) < 2 {
			log.Fatal("usage: omi person NAME [admin|member] [AUTHENTIK_USERNAME]")
		}
		role := "member"
		if len(args) > 2 && args[2] == "admin" {
			role = "admin"
		}
		p, err := db.AddPerson(ctx, args[1], role)
		if err != nil {
			log.Fatal(err)
		}
		if len(args) > 3 {
			if err := db.SetAuthentik(ctx, p.ID, args[3]); err != nil {
				log.Fatal(err)
			}
			fmt.Printf("Linked to Authentik user %s.\n", args[3])
		}
		fmt.Printf("Added %s (%s). Set a password (optional with Authentik): omi passwd %s\n", p.Name, p.Role, p.Name)
	case "authentik":
		if len(args) < 3 {
			log.Fatal("usage: omi authentik NAME AUTHENTIK_USERNAME   (\"\" removes the link)")
		}
		p, err := db.PersonByName(ctx, args[1])
		if err != nil {
			log.Fatalf("no person %q: add them with omi person", args[1])
		}
		if err := db.SetAuthentik(ctx, p.ID, args[2]); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("%s now signs in as Authentik user %q.\n", p.Name, args[2])
	case "passwd":
		if len(args) < 2 {
			log.Fatal("usage: omi passwd NAME   (the password is read from stdin)")
		}
		p, err := db.PersonByName(ctx, args[1])
		if err != nil {
			log.Fatalf("no person %q: add them with omi person", args[1])
		}
		fmt.Fprint(os.Stderr, "New password (12 characters or more): ")
		pw, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if err := web.SetPassword(ctx, db, p.ID, strings.TrimRight(pw, "\r\n")); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Password set; their old sessions are signed out.")
	case "key":
		if len(args) < 4 {
			log.Fatal("usage: omi key NAME read|device LABEL")
		}
		p, err := db.PersonByName(ctx, args[1])
		if err != nil {
			log.Fatalf("no person %q", args[1])
		}
		k, err := web.NewKey(ctx, db, args[2], p.ID, strings.Join(args[3:], " "))
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(k)
	default:
		log.Fatalf("unknown command %q (serve, person, authentik, passwd, key)", args[0])
	}
}

func serve(db *store.DB, data string) {
	if spec := env("OMI_PEOPLE", ""); spec != "" {
		did, err := db.EnsurePeople(context.Background(), spec)
		for _, d := range did {
			log.Printf("omi: OMI_PEOPLE: %s", d)
		}
		if err != nil {
			log.Fatal(err)
		}
	}
	loc := time.Local
	if tz := env("TZ", ""); tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}
	srv := &web.Server{DB: db, Authentik: web.Authentik{Secret: env("OMI_AUTHENTIK_GATE_SECRET", "")},
		ModelsOff: env("OMI_MODEL_CALLS", "on") == "off", Secure: env("OMI_SECURE_COOKIES", "") == "on"}
	ac := &argos.Client{URL: env("OMI_ARGOS_URL", "http://argos:8080/v1"), Key: env("OMI_ARGOS_KEY", ""),
		STT: env("OMI_STT_MODEL", "whisper-1"), Chat: env("OMI_MODEL", "omi"), Embed: env("OMI_EMBED_MODEL", "omi-embed"),
		Voice: offIs(env("OMI_VOICE_MODEL", "speaker-embed")), On: srv.ModelsOn}
	if ac.Embed == "off" {
		ac.Embed = ""
	}
	links := &house.Links{
		OverseerURL: env("OMI_OVERSEER_URL", ""), OverseerToken: env("OMI_OVERSEER_TOKEN", ""),
		FaithURL: env("OMI_FAITH_URL", ""), AllglanceURL: env("OMI_ALLGLANCE_URL", ""), WikiURL: env("OMI_WIKI_URL", ""),
		MattermostURL: env("OMI_MATTERMOST_URL", ""), MattermostToken: env("OMI_MATTERMOST_TOKEN", ""), MattermostBotID: env("OMI_MATTERMOST_BOT_ID", ""),
		RadioURL: env("OMI_RADIO_URL", ""), RadioKey: env("OMI_RADIO_KEY", ""),
	}
	h := house.New(db, ac, house.Config{Data: data, Quiet: time.Duration(envInt("OMI_QUIET_MIN", 2)) * time.Minute,
		KeepAudio: envInt("OMI_KEEP_AUDIO_DAYS", 7), Loc: loc, DayAt: envInt("OMI_DAY_HOUR", 21)}, links)
	if m, err := strconv.ParseFloat(env("OMI_VOICE_MATCH", ""), 64); err == nil && m > 0 && m < 1 {
		h.Cfg.VoiceMatch = m
	}
	// Stock firmware releases (metadata only). OMI_FIRMWARE_CHECK=off stops it.
	if env("OMI_FIRMWARE_CHECK", "on") != "off" {
		h.FW = &house.FirmwareWatch{URL: env("OMI_FIRMWARE_RELEASES", "https://api.github.com/repos/BasedHardware/omi/releases?per_page=100")}
	}
	srv.H = h
	people, _ := db.People(context.Background())
	if len(people) == 0 {
		log.Print("omi: nobody is set up yet. Run: omi person Wizard admin && omi passwd Wizard")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	h.Start(ctx, envInt("OMI_WORKERS", 2))
	addr := env("OMI_ADDR", ":8125")
	hs := &http.Server{Addr: addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sh, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		hs.Shutdown(sh)
	}()
	log.Printf("omi: listening on %s (Argos %s)", addr, ac.URL)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// offIs turns "off" into "".
func offIs(v string) string {
	if v == "off" {
		return ""
	}
	return v
}
