# The phone app

`android/` is a Kotlin app (Jetpack Compose). It is a pipe with a spool: it
talks to the pendant over Bluetooth, keeps audio on the phone until the
server has it, and shows what was heard and hold-to-ask answers. All the
thinking is on the server.

| Module | What |
|---|---|
| `core` | plain Kotlin, no Android: the pendant protocol (`Proto.kt`), batching, the spool, the uploader rules. Unit tests in `core/src/test`. |
| `app` | the service that holds the Bluetooth link (`PendantService.kt`), the server client, settings, the screen |

Build: `cd android && ./gradlew :core:test assembleRelease`. Package
`house.omi`, Android 8 (API 26) and up.

**Download:** CI puts `Omi-android.apk` on the `apps-latest` pre-release
(from `main`) or `apps-next` (from the rebuild branch) under the repo's
Releases. The server image is `ghcr.io/wizard815/omi-local:latest`
(`:next` for the branch).

**Signing:** set repository secrets `OMI_KEYSTORE_B64` (base64 of a
keystore), `OMI_KEYSTORE_PASSWORD`, and optionally `OMI_KEY_ALIAS`
(default `omi`) and `OMI_KEY_PASSWORD`. Without them the APK is signed with
the CI machine's debug key, which changes every build, so Android makes you
uninstall before each update. Make a key once with
`keytool -genkeypair -keystore omi.jks -alias omi -keyalg RSA -validity 10000`.

**Status (2026-12-15):** builds and passes its unit tests in CI; not yet
run on a phone.

## What the app does

- **Pair.** Server address plus the six-digit code from the Omi page.
- **Find my pendant.** Scans for the audio service, or a name starting
  with Omi or Friend. It remembers the pendant and reconnects on its own,
  also after a reboot (boot receiver) when Listening was on.
- **Listening** runs as a foreground service (`connectedDevice`) with a
  Stop button in the notification.
- **Spool.** Packets are batched (about 2 s or 64 KB) into files named
  `seq_start_codec.bin`. Uploads go oldest first with backoff. 200 removes a
  file; 400, 409 or 413 drops it (it will never be taken); 401 stops and
  asks to pair again. Up to 500 MB, oldest dropped past that.
- **Buttons** go to the server as events. On a long press or release the
  app flushes the current batch at once, so hold-to-ask answers fast.
- **Answers** come back through `/api/v1/live`; "Read answers aloud" speaks
  them with the phone's text to speech.
- **Clock.** On connect the app writes the phone's time to the pendant's
  time characteristic.
- **Pendant settings.** Mute, light brightness and mic gain are read from
  the pendant and written on connect from the person's saved settings
  (`/api/v1/me`, set on the web page or in the app). Changes in the app are
  written at once and saved with `PUT /api/v1/pendant`.
- **Buttons.** Tap: marked talk. Double tap: pause/resume (mute + paused
  light brightness). Hold about a second and let go: ask, then speak.
  Holding 3 s turns the pendant off (stock firmware).
- **Buzzes.** Marked on 300 ms, off 100. Paused 100+100, recording 500.
  Listening 100, answer ready 300+300.
- **Ask Omi.** A screen that listens on the phone's microphone until you
  pause, or takes typing; answers are read aloud with the phone's speaker
  when "Read answers aloud" is on. Pick Omi under Settings → Apps → Default
  apps → Digital assistant app and the assist gesture opens it. It answers
  questions only; it doesn't read the screen or work other apps.
- **Marked talk.** A single tap, the app's button or the widget's Mark.
- **Omi page tab.** The web page inside the app (Today, Calendar, Search,
  Settings, and House for admins). It signs in on its own: password or
  Authentik. The device key is never a page login.
- **Widget.** "Omi today": the day's title, counts, next plan and to-do, the
  pendant's state, and a Mark button. Refreshed by the service about once a
  minute and by Android every 30 minutes.

## The pendant protocol (stock firmware)

| Service / characteristic | UUID | Use |
|---|---|---|
| audio service | `19b10000-e8f2-537e-4f6c-d104768a1214` | |
| audio data (notify) | `19b10001-…` | 3-byte header (index low, index high, part) then codec bytes |
| codec (read) | `19b10002-…` | 1 PCM 8-bit, 20 Opus, 21 Opus 16 kHz 320 samples |
| time sync (write) | `19b10031-…` in service `19b10030-…` | 4-byte little-endian unix seconds |
| button (notify) | `23ba7925-0000-1000-7450-346eac492e92` | 1 tap, 2 double, 3 long, 4 press, 5 release |
| battery | `180f` / `2a19` | percent |
| light (read/write) | `19b10011-…` in service `19b10010-…` | 1 byte, 0–100 |
| mic gain (read/write) | `19b10012-…` | 1 byte, 0–8 |
| mute (read/write) | `19b10015-…` | 1 byte, 1 = muted |
| haptic (write) | `cab1ab96-2ea5-4f4d-bb56-874b72cfc984` in `cab1ab95-…` | 1 = 100 ms, 2 = 300 ms, 3 = 500 ms |
| device info | `180a` / `2a24` model, `2a26` firmware | |

SD card sync (storage service `30295780-…`) is not done: its protocol
differs between firmware versions. The Devices page shows the pendant's
firmware once the app has connected; that decides which one to build.
