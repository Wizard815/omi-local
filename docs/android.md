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
Releases. With the house key set, every `main` build is also a numbered
release `android-v0.1.<run>` (the newest 5 are kept): Obtainium and the house
app store follow those, because a rolling tag never looks new. The server image is `ghcr.io/wizard815/omi-local:latest`
(`:next` for the branch).

**Signing:** set repository secrets `OMI_KEYSTORE_B64` (base64 of a
keystore), `OMI_KEYSTORE_PASSWORD`, and optionally `OMI_KEY_ALIAS`
(default `omi`) and `OMI_KEY_PASSWORD`. Without them the APK is signed with
the CI machine's debug key, which changes every build, so Android makes you
uninstall before each update. Make a key once with
`keytool -genkeypair -keystore omi.jks -alias omi -keyalg RSA -validity 10000`.
The house key is set (2026-12-19) and backed up root-only on the server.
Never change it: a new key means every phone uninstalls once.

**Status (2026-12-19):** running on Wizard's phone with a CV1 pendant on
firmware 3.0.21.

## What the app does

- **Sign in and pair.** Server address, the phone's name, and the Omi login.
  Pairing again under the same phone name replaces the old pairing, and the
  server hands back the pendant last picked, so a fresh install connects to
  it without looking. A six-digit code from the Omi page still works (for
  Authentik-only logins).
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

## Data and battery

- **Pause on 3.0.21.** That firmware has no mute switch (19b10015 came in
  3.0.24). Pausing there turns the audio notifications off at the pendant, so
  its radio stops sending; resume turns them back on. Packets still in flight
  are dropped. Newer firmware mutes itself.
- **Skip silence** (on by default, Pendant tab). The pendant's Opus is variable
  bitrate, so quiet frames are small. `SilenceGate` learns the room's quiet
  size and keeps a batch on the phone when under 5% of its frames are louder.
  The quiet batch before talk and two after it still go, so words aren't
  clipped. If it drops talk in a loud room, switch it off.
- **Bluetooth** runs at high priority only while setting up and reading the SD
  card, then balanced.
- **Uploads** go every 2 s on Wi-Fi and every 30 s on mobile data (fast again
  for 90 s after a question). Live text polls every 4 s while Omi is on
  screen or an answer is due, otherwise once a minute. Pendant settings made
  on the web page arrive within 15 minutes.
- **Light.** While paused the pendant shows "Light while paused", not the
  normal brightness. A dim light saves the pendant's battery.

## Phone mic

"Phone mic when the pendant is away" (Pendant tab, off by default) records
with the phone after the pendant has been gone a minute, and stops when it is
back or on pause. 16 kHz mono, Opus from the phone's own encoder (Android 10+),
sent in the pendant's packet format as device `phone-<phone name>`. Its
silence gate (`LevelGate`) uses the samples' loudness, since the phone's Opus
may be fixed bitrate. Android only lets a microphone service start while Omi
is on screen: after a reboot the phone mic waits until Omi is opened once.

## To do

The To do tab lists Omi's to-dos not yet in ALLGlance and the open ALLGlance
tasks, soonest due first. Done ticks one off (in ALLGlance too); Add makes one
and sends it to ALLGlance. The To do widget shows the first five with a Done
button each. Every minute the service checks for new heard to-dos and posts a
notification (switch on the tab). Tasks.org with DAVx5 on ALLGlance's `/dav`
shows the same list.

## Reminders

"Remind me to do the dishes tonight" becomes a to-do with a day and a time
(`2026-12-19 19:00`; tonight is 19:00, this evening 18:00, this afternoon
15:00, in the morning 08:00). The phone rings it at that time with an alarm,
even offline, and its Done button ticks it off. The same to-do goes on the
ALLGlance calendar (dayGLANCE, 15 minutes), where Home Assistant reads it.

ALLGlance is the hub, so it works the other way too. A task with a time added
in ALLGlance from anywhere (Home Assistant, a kiosk, its page) rings here as
well ("Ring for ALLGlance tasks with a time", on by default). When a task is
moved, renamed or ticked off in ALLGlance, the server picks it up within five
minutes and the phone moves or drops the alarm on its next sync (every five
minutes while the service runs, and whenever Omi is opened). A restart sets
the alarms again. What can go wrong:

- A task deleted in ALLGlance keeps its Omi to-do (and alarm): Omi can't tell
  deleted from "ALLGlance didn't answer". Tick it off in Omi.
- Calendar events (not tasks) don't ring, so Family dinner and the like stay
  with Home Assistant's notifications.
- If Home Assistant also notifies this phone, the same task can show twice.
- Without the service running (not listening), alarms only update when Omi
  is opened.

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

### SD card sync (CV1 firmware 3.0.21)

The pendant records to its SD card only while no phone is connected, and
only once its clock is set (the app writes the time on every connect). On
connect, after audio starts, the app:

1. turns on notifications of the storage control characteristic
   `30295781-4301-eabd-2904-2849adfeae43` (service `30295780-…`);
2. writes `0x10` (info). The answer `0x02` gives read seq, write seq,
   capacity, dropped and the record size (444);
3. writes `0x11` + the read seq (8 bytes, big endian). The pendant sends
   `0x05` (start seq, count), then `0x03` + data, then `0x04` (status, next
   seq);
4. cuts the data into 444-byte records and spools 64 at a time in `sd/`
   (up to 1 GB), which go to `POST /api/v1/sd`.

The pendant frees records as they reach the phone, so they're spooled
straight away. Other firmware may use another layout. If the record size
isn't 444, the app says so and reads nothing. This hasn't been tried on a
real pendant yet.
