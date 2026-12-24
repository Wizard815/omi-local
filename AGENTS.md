# Omi agent guide

Omi turns a stock Omi pendant's audio into transcripts, conversations,
summaries, memories and to-dos for each person in the house. A Go server
(one container, SQLite) and an Android app. Go 1.24, one module, cgo for
libopus, no build step for the page (`internal/web/page.html` is embedded).
Read [docs/design.md](docs/design.md) first.

| Path | What |
|---|---|
| `cmd/omi` | config from `OMI_*`; `serve`, `person`, `passwd`, `key` |
| `internal/omi` | the pendant's Bluetooth protocol: UUIDs, codecs, buttons, frame reassembly |
| `internal/audio` | Opus decoding (cgo, libopus), WAV, the speech cutter |
| `internal/store` | SQLite: people, keys, devices, conversations, segments (+FTS5), memories, actions, asks, outbox, settings |
| `internal/house` | the work: streams, transcribing, conversations, summaries (`summary.go`), hold-to-ask and search (`asks.go`), house links and outbox (`links.go`) |
| `internal/argos` | the Argos client (speech, chat, embeddings) |
| `internal/tags` | the house tag syntax, same as Radio Tower and FAITH |
| `internal/web` | routes, login, keys, pairing, `/mcp`, the page |
| `internal/fakes` | fake pendant, fake Argos, recorder for house links |
| `demo/` | `go run ./demo`; `demo/eval`: summaries, plans, Only mine, an injection, the day summary and asks against a real chat model (`EVAL_MODEL_URL=… go run ./demo/eval`; OpenRouter through labs' `cmd/meter`). Run it after prompt changes. |
| `android/` | the phone app; `core` is plain Kotlin with tests, `app` is Compose |
| `omi/` | stock firmware and hardware, MIT. Don't change it here. |

## Rules

- **Stock firmware.** Omi must work with the pendant's normal firmware. The
  protocol lives in `internal/omi` and `android/core/.../Proto.kt`; keep them
  in step.
- **People are walls in code.** Every query takes the person. A device key,
  read key or session sees only its own person. Admin can manage people but
  never reads their conversations.
- **Keys are hashes.** Device keys (`omi_dev_`) upload, read keys
  (`omi_read_`) only read over `/mcp`. Pairing codes are six digits, one use,
  ten minutes, and ten wrong guesses cancel every open code.
- **FAITH: the person's own token** (`OMI_FAITH_<NAME>`), never a household
  token. A FAITH answer that needs a Yes is shown, never confirmed.
- **Never lose words.** If Argos can't write a piece down, keep its audio and
  a pending placeholder, and retry. A conversation is not summarized while it
  has pending pieces.
- **Every model call goes through Argos** with `X-Argos-App: omi` and
  `X-Argos-Priority` (`low` for summaries, embeddings and retries, `high` for
  hold-to-ask), behind the Model calls switch (`OMI_MODEL_CALLS=off`).
- **House links go through the outbox.** Never call Overseer, ALLGlance, the
  wiki or Mattermost inline. Overseer is push only.
- Secrets in env vars only. Dependencies pinned, at least two weeks old.
- New behaviour gets a test (`go test ./...`), the walls especially. Test
  names: `TestOmi_*`, `TestAudio_*`, `TestStore_*`, `TestHouse_*`, `TestHTTP_*`.
  Android core: `cd android && ./gradlew :core:test`.
- Run `gofmt -w .` and `go vet ./...` before committing. Building needs
  `libopus` (Alpine `opus-dev`, Debian `libopus-dev`).
- When ports, links or tokens change, update C.E.N.T.E.R
  (`systems/omi.md`, `docs/connections.md`, `docs/ports.md`).

Where the work stands and what is next (2026-12-24): [HANDOFF.md](HANDOFF.md).
