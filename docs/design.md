# How Omi works

Omi has three parts: the pendant (stock firmware), the phone app, and the
server. The phone is a pipe with a spool; the server does all the thinking.

```mermaid
flowchart LR
  P[Omi pendant<br/>stock firmware] -- BLE Opus --> A[Android app<br/>spool]
  A -- HTTPS batches --> S[Omi server<br/>one container]
  S -- whisper-1, omi, omi-embed --> G[Argos]
  S -- hold-to-ask, own token --> F[FAITH]
  S -- outbox --> O[Overseer]
  S -- outbox --> L[ALLGlance]
  S -- outbox --> W[wiki]
  S -- outbox --> M[Mattermost DM]
  H[Hermes / FAITH tools] -- /mcp read key --> S
```

## Why new code

The old omi-local was the upstream Omi backend (Python, Firebase-shaped) and
Flutter app with the cloud parts cut out one by one. It kept breaking in new
places, and the house it lives in (Argos, FAITH, ALLGlance, Overseer,
Mattermost, the wiki) grew its own ways of doing things. The new code does
only what the house needs, in the same style as T.I.T.A.N, Radio Tower and
A.U.T.O: Go, one container, SQLite, an embedded page, fakes for every test.

## From the pendant to a summary

1. **Bluetooth.** The app subscribes to the audio characteristic. Each
   notify is a 3-byte header (packet index, little endian, then a part
   number) and Opus bytes. The codec characteristic says which codec; stock
   firmware sends 21 (Opus, 16 kHz, 20 ms frames).
2. **Spool.** The app packs packets into batches (about 2 seconds or 64 KB)
   and writes each batch to a file named for its sequence number, start time
   and codec. Batches upload oldest first. Nothing is deleted until the server
   says 200. The spool keeps up to 500 MB and drops the oldest past that.
3. **Upload.** `POST /api/v1/audio?device=…&seq=…&start=…&codec=…`. The
   server ignores a `seq` it already has, so retries are safe.
4. **Frames.** The server joins split packets back into Opus frames and
   counts lost ones (a lost frame becomes silence, so time stays right).
5. **Speech.** The cutter watches loudness against a moving floor. A piece
   ends after 800 ms of quiet or at 30 seconds. Pieces under 600 ms of voice
   are dropped.
6. **Writing down.** Each piece goes to Argos `whisper-1`. If that fails
   (Argos down, Model calls off), the piece is kept as a pending placeholder
   with its audio, and the server tries again every tick.
7. **Conversations.** A piece joins the person's conversation within the
   quiet gap (2 minutes, each person can change it), by the piece's real
   time. A late upload lands in the right place; if that conversation was
   already summed up, it is summed up again.
8. **Summary.** A conversation closes after the quiet gap and is summarized
   once none of its pieces are pending. Under 12 words it becomes "Short talk"
   with no model call. Otherwise Argos `omi` returns JSON: title, summary,
   memories, action items, tags. A bad answer keeps the transcript and marks
   the summary failed with the reason; "Again" on the page retries.
9. **Embeddings.** Summaries and pieces get `omi-embed` vectors for meaning
   search. `OMI_EMBED_MODEL=off` turns this off; search then uses words only.

## Buttons

| Press | What happens |
|---|---|
| double tap | marks a moment at that time (shown on the day) |
| long press, or hold | starts a hold-to-ask; release ends it |
| phone: End conversation | closes the open conversation now |

Hold-to-ask waits until the audio up to the release has arrived, writes the
question down with high priority, and asks FAITH with the person's own token
if one is set (`OMI_FAITH_<NAME>`). Without FAITH, Argos answers from that
person's conversations only. Approvals FAITH asks for are shown, never
confirmed. The phone app shows the answer and can read it aloud.

## People and keys

- People are added by the admin (page or `omi person`). Each signs in with a
  password, or through Authentik when the gate header is set.
- A phone pairs with a one-use six-digit code from the page. It gets a device
  key that can upload and read only that person's live view.
- Read keys are for other tools: `/mcp` with `omi_search`, `omi_day`,
  `omi_conversation`, `omi_memories`, over that person's data only. No chat-model
  calls; search embeds the query.
- A pendant belongs to the person whose phone first sent its audio. It moves
  only when removed there first.
- The admin manages people and the Model calls switch, and sees the outbox
  status. The admin page has no way to read someone else's conversations.

## House links

All links go through the outbox (SQLite). A failed send waits 30 seconds,
then doubles up to an hour, and gives up after 48 tries (about two days).

| Link | What | Token |
|---|---|---|
| Overseer | each summarized conversation (title, summary, transcript, memories, action items, tags) as an `omi-conversation` record in `/api/ingest?name=omi` | `OMI_OVERSEER_TOKEN`; on for admins, members opt in on their Settings |
| ALLGlance | action items as tasks, after a tap or on their own (`auto_tasks`) | the person's `OMI_ALLGLANCE_<NAME>` |
| wiki | each summarized conversation as a source in the person's folder (`wiki` pref, `memory_add_source`) | the person's `OMI_WIKI_<NAME>` |
| Mattermost | evening recap DM from the bot (`recap`, at `recap_hour`) | bot token; the person's `OMI_MATTERMOST_USER_<NAME>` |
| FAITH | hold-to-ask only, live, not through the outbox | the person's `OMI_FAITH_<NAME>` |

`<NAME>` is the person's name in capitals with anything but letters and
digits made `_`.

## Audio kept

Each piece's audio is kept as WAV for 7 days by default (each person can
change it, 0 means never kept). Pieces that are still pending are kept until
they are written down. Old audio is cleaned once a day.

## Not done yet

- **SD card sync.** The pendant can record to its SD card when the phone is
  away. Its storage protocol changed between firmware versions; this waits on
  knowing which firmware the pendant runs (the app shows it on the Devices
  page).
- **Radio Tower.** Omi has no desk there yet. Radio Tower refuses unknown
  desks, so it needs an `omi` desk added on its side first.
- **Speaker names.** Transcripts don't say who spoke.
- **The phone app has not run on a phone yet**, and its Kotlin has not been
  compiled in the cloud session (Maven Central rate limits). The server is
  fully tested with fakes.
