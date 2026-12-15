# Omi

Omi is the house's ears. A stock Omi pendant streams audio to your phone over
Bluetooth, the phone sends it home, and one Go container turns it into
transcripts, conversations, summaries, memories and to-dos. Everything stays
on your server: speech goes to Argos, nothing goes to a cloud.

This is new code (December 2026). The old omi-local conversion of the
upstream Omi backend and Flutter app was removed; only the stock firmware in
[`omi/`](omi/) is kept. The pendant keeps its normal firmware.

| Part | What | Where |
|---|---|---|
| Server | Go, one container, SQLite, port 8125, web page | `cmd/omi`, `internal/` |
| Phone app | Android (Kotlin), talks to the pendant and keeps a spool | `android/` |
| Firmware | stock Omi firmware and hardware, unchanged (MIT) | `omi/` |

## What it does

- **Hears.** The phone app reads the pendant's Opus audio, keeps it in a
  spool when the server can't be reached, and uploads it in batches. The
  server decodes it, cuts out speech and has Argos (`whisper-1`) write it down.
- **Groups and sums up.** Pieces close into a conversation after a quiet gap
  (2 minutes by default). Argos (`omi`) writes a title, summary, memories and
  action items. Late uploads land at their real time.
- **Finds.** Search by words and by meaning (`omi-embed`), a day view, and
  "Ask my day".
- **Answers.** Hold the pendant's button and ask. FAITH answers with *your
  own* token when you have one set up; otherwise Argos answers from your own
  conversations only. The phone can read the answer aloud.
- **Hands things to the house.** Action items go to ALLGlance (one tap, or
  on their own if you say so), day summaries to your wiki folder, an evening
  recap by Mattermost DM, and events to Overseer. Every hand-off goes through
  an outbox that retries.
- **Keeps people apart.** Each person sees only their own conversations,
  devices and keys. Read keys give other tools (Hermes, FAITH) MCP search over
  one person's conversations.

## Quick look

```bash
go run ./demo          # fake Argos and a fake pendant; sign in as Wizard / demo-password-1
```

Open http://localhost:8125. The demo loads two summarized conversations
from earlier today and one that is still open, all made from fake pendant
audio going through the real decoder, cutter and outbox.

## Run it

See [docs/setup.md](docs/setup.md). Short version:

```bash
cp .env.example .env    # set OMI_ARGOS_KEY and the links you want
docker compose up -d --build
docker exec -it omi /omi person Wizard admin
docker exec -it omi /omi passwd Wizard
```

Then on the Omi page: Devices, Make a pairing code, and type it into the
phone app.

## Read more

- [docs/design.md](docs/design.md): how it works and why
- [docs/setup.md](docs/setup.md): env vars, Argos models, house links
- [docs/api.md](docs/api.md): phone API, page API, MCP
- [docs/android.md](docs/android.md): the phone app and the pendant protocol
- [docs/LICENSING.md](docs/LICENSING.md): PolyForm Shield for the new code, MIT for `omi/`
