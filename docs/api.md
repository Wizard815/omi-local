# Omi API

All JSON. Errors are `{"error": "plain words"}`.

## Phone (device key)

`Authorization: Bearer omi_dev_…`. A device key acts for one person.

| Route | What |
|---|---|
| `POST /api/v1/pair` | `{"code":"123456","name":"Pixel"}` → `{"key","person"}`. No key needed. One use, ten minutes; ten wrong codes cancel every open code. |
| `POST /api/v1/sd?device=&seq=&codec=` | SD card records as the pendant keeps them: 444 bytes each (UTC second, big endian, then length-prefixed Opus frames). `seq` is the pendant's number for the first record; a repeat is ignored. Up to 2 MB. Answers `{"seconds"}` |
| `POST /api/v1/audio?device=&seq=&start=&codec=` | body: packets, each a 2-byte little-endian length then the packet as the pendant sent it (header included). `Content-Encoding: gzip` is fine. `start` is unix ms of the first packet; `seq` only goes up per device, and a repeat is ignored. At most about a minute per batch (413 past that). |
| `POST /api/v1/events` | `{"device","events":[…]}`; event types `battery` (`level`), `info` (`model`, `firmware`, `name`, `codec`), `button` (`code` 1–5, `at` ms), `stopped`. Answers `{"said":[…]}` for button results. 409 if the pendant belongs to someone else. |
| `GET /api/v1/live?after=&asks_after=` | newest pieces written down, and hold-to-ask answers |
| `GET /api/v1/me` | person, devices, which house links are ready, model calls on or off, `pendant` settings, `quiet_min`, `marked` |
| `PUT /api/v1/pendant` | `{"muted","light" 0–100,"gain" 0–8,"buzz"}`: settings changed on the phone, saved for the person |
| `POST /api/v1/ask` | the phone's own question: `audio/wav` body (its microphone) or `{"question"}` → `{"question","answer","via"}` |
| `POST /api/v1/voices/train` | start voice training (`{"stop":true}` ends it) → `{"training_until","read"}` |
| `POST /api/v1/mark` | start or end a marked talk (same as a single tap) → `{"said","marked"}` |
| `GET /api/v1/glance` | for widgets: `conversations`, `todos`, `next_todo`, `last_title`, `day_title`, `marked`, `next_event` |
| `POST /api/v1/pair-login` | no key: `{"name","password","device"}` → `{"key","person","pendant"}`; the login lockout applies. Pairing again under the same device name replaces the old key |
| `PUT /api/v1/bond` | `{"address","name"}`: the pendant last picked, handed back on the next pairing |
| `GET /api/v1/actions?status=new` | Omi's to-dos (same as the page's) |
| `POST /api/v1/actions/{id}` | `{"do":"done"\|"dismissed"\|"new"\|"add"}` |
| `POST /api/v1/todos` | `{"text","due"}`: a typed to-do; goes to ALLGlance too when linked (also `POST /api/todos` for the page) |
| `GET /api/v1/allglance/tasks` | the person's open ALLGlance tasks |
| `POST /api/v1/allglance/tasks/{source}/{id}` | `{"done":true}` ticks one off |
| `POST /api/v1/end` | close the open conversation now |

Codecs: 1 PCM 8-bit, 20 Opus, 21 Opus 16 kHz 320 samples (stock firmware).

## Page (session cookie or Authentik)

Writes need `X-Omi: 1` (stops cross-site forms). Everything is the
signed-in person's own.

- `POST /api/login`, `POST /api/logout`, `GET /api/me`, `PUT /api/password`
- `GET /api/day?date=YYYY-MM-DD`, `GET /api/live`, `POST /api/end`
- `GET|DELETE /api/conversations/{id}`, `POST /api/conversations/{id}/again`,
  `GET /api/audio/{segment}`
- `GET /api/search?q=`, `POST /api/ask` `{"q"}`
- `GET /api/memories`, `DELETE /api/memories/{id}`
- `GET /api/calendar?from=YYYY-MM-DD&days=7`: ALLGlance blocks plus plans Omi heard
- `POST /api/events/{id}` `{"do":"add|dismissed|new","title","date","time","minutes"}`;
  editing a plan already in ALLGlance sends the new title and day there too
- `GET /api/allglance/tasks`, `POST /api/allglance/tasks/{source}/{id}` `{"done"}`
- `POST /api/day/summary` `{"date"}`: write the day summary now
- `GET /api/voices`, `PUT /api/voices/{id}` `{"name","me"}`, `POST /api/voices/train`
- `POST /api/conversations/{id}/keep`: "This was me" on a Nearby talk
- `POST /api/conversations/{id}/ignore` `{"ignore":bool}`: "Not about me" sets it
  aside (no summary, memories, to-dos, plans, wiki or search); false brings it back
- `PUT /api/segments/{id}` `{"text"}` or `{"hidden":bool}`: fix or hide one piece;
  the conversation is summarized again
- `POST /api/mark`: start or end a marked talk
- `GET /api/actions`, `POST /api/actions/{id}` `{"do":"add|done|dismissed|new"}`
- `GET|PUT /api/prefs`
- `GET /api/devices`, `DELETE /api/devices/{id}`
- `GET|POST /api/keys`, `DELETE /api/keys/{id}`, `POST /api/pair-code`

Admin only: `GET|POST /api/people`, `PUT /api/people/{id}`,
`GET|PUT /api/model-calls` `{"on":bool}`, `GET /api/status`.

## MCP (read key)

`POST /mcp`, JSON-RPC, `Authorization: Bearer omi_read_…`. Tools, all over
the key's one person. Only `omi_search` calls a model (one `omi-embed`
call for the query, behind the Model calls switch):

| Tool | Args |
|---|---|
| `omi_search` | `query` (10 hits) |
| `omi_day` | `date` (YYYY-MM-DD, default today) |
| `omi_conversation` | `id` |
| `omi_memories` | none |

## Calendar link (calendar key)

`GET /cal/<omi_cal_ key>.ics` is an iCalendar feed: events Omi heard (30 days
back, 180 ahead) and the person's ALLGlance calendar (next 14 days, cached 10
minutes). A heard event already in ALLGlance shows once. Make the link on the
page (Devices & keys, "Make a calendar link"); remove the key to stop it. A
calendar key opens nothing else. Fossify Calendar reads it through ICSx5.

## Health

`GET /healthz` → `ok`.
