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
9. **Embeddings.** Summaries and memories get `omi-embed` vectors for
   meaning search (Search, Ask my day, `/mcp` `omi_search`). Vectors stay in
   Omi's database under the person; nothing else reads them.
   `OMI_EMBED_MODEL=off` turns this off; search then uses words only.
10. **Voices.** With `OMI_VOICE_MODEL` set, each piece of 1.5 s or more gets
   a voice print from Argos (`POST /upstream/<model>/embed`). A print close to
   one of the person's voices (cosine ≥ `OMI_VOICE_MATCH`) gets that label,
   otherwise a new "Voice N". People name voices and mark one "This is me".
   Voices are per person and never compared across people.
11. **Only mine** (a Settings switch). When the person has a "This is me"
   voice, a conversation where labelled voices speak but never theirs becomes
   "Nearby talk": no memories, to-dos, plans, wiki page, Overseer record or
   day summary. When they did speak, the model is told their label and keeps
   only what they said or agreed to. "This was me, keep it" on a Nearby
   talk sums it up as yours. **Train my voice** (Settings) takes three
   minutes of what the pendant hears as "Me": read the text out loud, alone.
12. **Plans.** The summary also returns plans with a day ("dentist Thursday
   at 3"). Code checks the date and time. They show on the Calendar page and
   go to the ALLGlance calendar (dayGLANCE) after a tap, or on their own with
   `auto_calendar`.
13. **Day summary.** From `OMI_DAY_HOUR` (21) today's unmarked conversations
   are written up as one day summary, rewritten at most hourly. Yesterday's is
   rewritten if a late conversation changed it, then sent once to Overseer
   (`omi-day`) and the wiki. Marked talks and "Short talk"/"Nearby talk" stay
   out.

## Buttons

| Press | What happens |
|---|---|
| single tap | starts a marked talk; the next tap ends it. Everything heard in between is one conversation (even across pauses, up to 30 quiet minutes), kept apart from the day summary. Buzz: on 1 medium, off 1 short |
| double tap | pauses or resumes recording: the phone mutes the pendant and dims its light to the paused brightness. Buzz: paused 2 short, recording 1 long. Settings can make it mark a moment instead |
| hold about a second, let go | asks a question: what you say next, up to a 1.5 s pause (nothing in 8 s gives up). Buzz: 1 short when it listens, 2 medium when the answer is ready |
| hold 3 seconds | the stock firmware turns the pendant off |

The stock CV1 firmware sends only tap, double tap and release (after a hold
of 0.3 to 3 s). It never sends press or long press, and it can't change the
light's colour from the app (blue connected, red not, green charging). Pause
is shown by brightness and buzzes. Firmware that does send press gets a true
hold-to-ask (the question is the hold).
| phone: End conversation | closes the open conversation now |

Hold-to-ask waits until the audio up to the release has arrived, writes the
question down with high priority, and asks FAITH with the person's own token
if one is set (`OMI_FAITH_<NAME>`). Without FAITH, Argos answers from that
person's conversations only. Approvals FAITH asks for are shown, never
confirmed. The phone app shows the answer, buzzes the pendant (its
vibration motor; the consumer pendant has no speaker) and can read it aloud.

## Other people's talk

- Voices: each piece gets a voice label (Argos `speaker-embed`). "Train my
  voice" listens for 3 minutes and marks that voice as you.
- Only mine (Settings): a talk where your voice never speaks becomes "Nearby
  talk": no summary, memories, to-dos, plans, wiki or search. "This was me"
  keeps it.
- Not about me: any conversation can be set aside by hand. Pieces can be
  fixed (text) or hidden; hidden pieces leave search and summaries.
- The prompts say other people's facts about their own lives are theirs, not
  yours. What people tell you in a talk you're part of (a kid's school date)
  counts.
- Heard words are data. The summary model only returns JSON that code checks;
  it has no tools. To-dos reach ALLGlance only after a tap (or `auto_tasks`).

## Wake words

Off by default (Settings: Wake words). "FAITH, shut down Plex" or "Omi, what's
on Friday" in your own voice (once a voice is marked as you) starts an ask:
FAITH gets it with your own token and still asks for her own Yes on changes;
Omi answers from your notes. Talk without the name never acts. At most one
wake ask per 10 seconds. More names go in `wakeAgents` (`internal/house/wake.go`).

## Plans that change

The summary sees plans already known (next two months) and can move or
cancel them (`plan_changes`). Only ids it was shown can change. A plan already
in ALLGlance gets the new title and day through the outbox (`calupd`); a new
time can't be sent (ALLGlance's PATCH takes a day only).

Ask also reads your ALLGlance calendar for the next 7 days and open tasks
(same data its CalDAV serves), next to word and meaning search of your talks.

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
| ALLGlance | action items as tasks, after a tap or on their own (`auto_tasks`); plans as dayGLANCE calendar entries (`auto_calendar`); every 5 minutes, tasks done, renamed or moved in ALLGlance (by Home Assistant, a kiosk, anyone) follow in Omi, and Done in Omi is sent back; a to-do with a time ("tonight") goes on the dayGLANCE calendar and rings on the phone. Uses ALLGlance's REST (`/api/allglance/…`), not CalDAV; plan edits are sent when made | the person's `OMI_ALLGLANCE_<NAME>` |
| wiki | each summarized conversation as a source in the person's folder (`wiki` pref, `memory_add_source`) | the person's `OMI_WIKI_<NAME>` |
| Mattermost | evening recap DM from the bot (`recap`, at `recap_hour`) | bot token; the person's `OMI_MATTERMOST_USER_<NAME>` |
| Radio Tower | pendant news only: battery at 15% or less, not heard from for 2 hours, a firmware update. Once each, checked every 5 minutes, in Wizard's office. Never anything heard. Its desk can post but not read | `OMI_RADIO_KEY`; on for admins, members opt in |
| FAITH | hold-to-ask only, live, not through the outbox | the person's `OMI_FAITH_<NAME>` |

`<NAME>` is the person's name in capitals with anything but letters and
digits made `_`.

## Pendant firmware

Once a day Omi reads BasedHardware's GitHub releases (`OMI_FIRMWARE_CHECK`,
off to stop) and picks the newest full rollout for each model
(`Omi_CV1_v…` for "Omi CV 1"). Devices shows "Update" when the pendant's
firmware is older, with the OTA zip link. Updating is done on the phone with
nRF Connect Device Manager; Omi never flashes the pendant.

## Audio kept

Each piece's audio is kept as WAV for 7 days by default (each person can
change it, 0 means never kept). Pieces that are still pending are kept until
they are written down. Old audio is cleaned once a day.

## Not done yet

- **SD card sync** is built for CV1 firmware 3.0.21 (docs/android.md). It is
  tested against records packed the way the firmware writes them, not on a
  real pendant. Talk from the SD card lands at the time it was heard and
  never starts an ask or a wake word.
- **Radio Tower** needs its `omi` desk (radio-tower PR #1) before pendant
  news can post.
- **Voices with a real model.** Voice labels, training and Only mine are
  tested with a stand-in voice model only. Argos's `speaker-embed`
  (resemblyzer) is the default; it hasn't been tried on pendant audio.
- **The phone app has not run on a phone yet**, and its Kotlin has not been
  compiled in the cloud session (Maven Central rate limits). The server is
  fully tested with fakes.
