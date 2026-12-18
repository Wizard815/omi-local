# Setting up Omi

## 1. Argos models

Omi asks Argos for three names. Point them at real models in Argos:

| Name | Use | Suggested |
|---|---|---|
| `whisper-1` | speech to text | in Wizard's Argos this is already an alias of `cohere-transcribe-2` (Cohere Transcribe 2.0) |
| `omi` | summaries, Ask my day | the house's main chat model |
| `omi-embed` | meaning search | the house embedder |
| `OMI_VOICE_MODEL` (default `speaker-embed`, `off` to stop) | voice labels, training, Only mine | Argos's `speaker-embed` (resemblyzer), at `/upstream/<model>/embed` |

Give Omi its own Argos key (`OMI_ARGOS_KEY`). Omi sends `X-Argos-App: omi`
so its calls show under its own name on Argos's Callers page.

## 2. The container

```bash
cp .env.example .env
docker compose up -d --build
docker exec -it omi /omi person Wizard admin
docker exec -it omi /omi passwd Wizard
```

Data lives in `/data` (`/mnt/user/appdata/omi` on Unraid): `omi.db` and
`audio/`. Back up the folder; stop the container first or copy `omi.db`
with `sqlite3 .backup`.

Port 8125 serves the page, the phone API and `/mcp`. Phones away from home
need it through the tunnel or reverse proxy with HTTPS; set
`OMI_SECURE_COOKIES=on` then.

People can come from the config too: `OMI_PEOPLE=Wizard:admin:wizard815,Kid:member:kiddo`
adds anyone missing at start and links their Authentik username (roles of
people who already exist are left to the House page). Or by command:
`omi person NAME admin AUTHENTIK_USER`, `omi authentik NAME AUTHENTIK_USER`.

If the page sits behind Authentik, have the proxy send
`X-Authentik-Gate: <OMI_AUTHENTIK_GATE_SECRET>` and `X-Authentik-Username`.
The person must already exist in Omi with that Authentik username: type it
in the person's row on the House page and press Link (or when adding them).
One Authentik user links to one person. Without the secret those headers are
ignored.

## 3. People and phones

1. House page: add each person (member or admin) and a password.
2. Each person signs in, opens Devices, and taps Make a pairing code.
3. In the phone app: type the server address and the code. The phone gets
   its own key; the code works once, for ten minutes.
4. In the app, tap Find my pendant and pick it. Turn on Listening.

## 4. House links

Set the URL for each link you want, then a token per person (see
`.env.example`). The House page (admin) shows which links are ready for each person.

| Link | Needs | Notes |
|---|---|---|
| Overseer | `OMI_OVERSEER_URL`, `OMI_OVERSEER_TOKEN` (an ingest token named `omi`) | admins on by default, members opt in |
| FAITH | `OMI_FAITH_URL`, `OMI_FAITH_<NAME>` (the person's own `fapp_` token) | hold-to-ask only |
| ALLGlance | `OMI_ALLGLANCE_URL`, `OMI_ALLGLANCE_<NAME>` (`alg_` token) | to-dos |
| wiki | `OMI_WIKI_URL` (the bridge's `/family-mcp`), `OMI_WIKI_<NAME>` | turned on per person |
| Mattermost | `OMI_MATTERMOST_URL`, `OMI_MATTERMOST_TOKEN`, `OMI_MATTERMOST_BOT_ID`, `OMI_MATTERMOST_USER_<NAME>` (their user id) | evening recap |
| Radio Tower | `OMI_RADIO_URL`, `OMI_RADIO_KEY` (`radio-tower key omi`) | pendant news only (battery at 15%, quiet 2 h, firmware), in the office; admins on, members opt in |

## 5. Read keys for other tools

Devices & keys → Make a read key. Give it to Hermes, FAITH or Studio as an
MCP server: `http://omi:8125/mcp` with `Authorization: Bearer omi_read_…`.
It reads that one person's conversations; it can't upload or change
anything.

## Moving from the old omi-local

The old backend kept data in Firestore-shaped collections; nothing is
imported. Start fresh, or keep the old container running read-only next to
this one for a while. Apps that called the old backend need changes:

- **Overseer:** turn off the old `omi` collector (it pulls `/v1/dev/user`).
  The new Omi pushes to `/api/ingest` instead.
- **FAITH:** the Omi MCP connector moves to `http://omi:8125/mcp` with an
  `omi_read_` key. The old `memory_created` webhook into FAITH is gone.
- **D.A.S.H gateway:** `omi_search` should call `/mcp` `omi_search` instead
  of `/v1/dev/user/ask`.
- **ALLGlance gateway:** its Omi adapter (`OMI_URL`, `omi_mcp` key at
  `/v1/mcp`) should move to `http://omi:8125/mcp` with an `omi_read_` key.

## Switches

- **Model calls** (House page, or `OMI_MODEL_CALLS=off` to force it off):
  nothing goes to Argos. Audio still comes in and is kept; pieces wait as
  pending and are written down when it is back on.
- **Quiet gap** and **keep audio days**: house defaults by env, each person
  can change theirs on Settings.
