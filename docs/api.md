# Omi API

All JSON. Errors are `{"error": "plain words"}`.

## Phone (device key)

`Authorization: Bearer omi_dev_…`. A device key acts for one person.

| Route | What |
|---|---|
| `POST /api/v1/pair` | `{"code":"123456","name":"Pixel"}` → `{"key","person"}`. No key needed. One use, ten minutes; ten wrong codes cancel every open code. |
| `POST /api/v1/audio?device=&seq=&start=&codec=` | body: packets, each a 2-byte little-endian length then the packet as the pendant sent it (header included). `Content-Encoding: gzip` is fine. `start` is unix ms of the first packet; `seq` only goes up per device, and a repeat is ignored. At most about a minute per batch (413 past that). |
| `POST /api/v1/events` | `{"device","events":[…]}`; event types `battery` (`level`), `info` (`model`, `firmware`, `name`, `codec`), `button` (`code` 1–5, `at` ms), `stopped`. Answers `{"said":[…]}` for button results. 409 if the pendant belongs to someone else. |
| `GET /api/v1/live?after=&asks_after=` | newest pieces written down, and hold-to-ask answers |
| `GET /api/v1/me` | person, devices, which house links are ready, model calls on or off |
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

## Health

`GET /healthz` → `ok`.
