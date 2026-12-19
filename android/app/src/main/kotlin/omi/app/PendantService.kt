package omi.app

import android.annotation.SuppressLint
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.bluetooth.BluetoothDevice
import android.bluetooth.BluetoothGatt
import android.bluetooth.BluetoothGattCallback
import android.bluetooth.BluetoothGattCharacteristic
import android.bluetooth.BluetoothGattDescriptor
import android.bluetooth.BluetoothManager
import android.bluetooth.BluetoothProfile
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.os.IBinder
import android.speech.tts.TextToSpeech
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import omi.core.Batch
import omi.core.Batcher
import omi.core.Json
import omi.core.Proto
import omi.core.Sd
import omi.core.SdSync
import omi.core.SilenceGate
import omi.core.Spool
import omi.core.Uploader
import org.json.JSONObject
import java.io.File
import java.util.ArrayDeque
import java.util.concurrent.ConcurrentLinkedQueue

/**
 * PendantService holds the pendant's Bluetooth connection while the phone is
 * in a pocket. Audio packets go into batches, batches into the spool, and the
 * spool to the server; button presses and battery go as events. Answers to
 * "hold to ask" are read aloud.
 */
@SuppressLint("MissingPermission") // the screen asks for Bluetooth before it starts this
class PendantService : Service() {
    private lateinit var settings: Settings
    private lateinit var server: Server
    private lateinit var spool: Spool
    private lateinit var batcher: Batcher
    private lateinit var uploader: Uploader
    private lateinit var sdSpool: Spool
    private lateinit var sdUploader: Uploader
    private lateinit var sd: SdSync
    private lateinit var micSpool: Spool
    private lateinit var micUploader: Uploader
    private lateinit var mic: PhoneMic
    private var awayAt = System.currentTimeMillis() // when the pendant went away
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val events = ConcurrentLinkedQueue<String>()
    private val bleThread = HandlerThread("omi-ble").apply { start() }
    private val ble = Handler(bleThread.looper)
    private var gatt: BluetoothGatt? = null
    private val ops = ArrayDeque<(BluetoothGatt) -> Boolean>()
    private var busy = false
    private var model = ""
    private var firmware = ""
    private var tts: TextToSpeech? = null
    private var stopping = false
    private val gate = SilenceGate()
    private var fast = false // high Bluetooth priority, only while setting up or reading the SD card
    private var audioOn = false // audio notifications switched on at the pendant
    private var askUntil = 0L // poll fast until then (an ask is waiting for its answer)

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        settings = Settings(this)
        server = Server({ settings.server }, { settings.key })
        spool = Spool(File(filesDir, "spool"))
        batcher = Batcher({ settings.nextSeq() })
        uploader = Uploader(spool, server) { settings.deviceId }
        // The SD card: what the pendant kept while the phone was away.
        sdSpool = Spool(File(filesDir, "sd"), maxBytes = 1024L * 1024 * 1024)
        sdUploader = Uploader(sdSpool, server, "sd") { settings.deviceId }
        sd = SdSync({ v -> ble.post { write(Sd.SERVICE, Sd.CONTROL, v) } }, { b -> sdSpool.put(b) })
        // The phone's own mic, while the pendant is away (Pendant tab switch).
        micSpool = Spool(File(filesDir, "mic"))
        micUploader = Uploader(micSpool, server) { "phone-" + settings.phoneName.ifEmpty { "mic" }.replace(Regex("[^A-Za-z0-9_-]"), "") }
        mic = PhoneMic({ settings.nextSeq() }) { b -> micSpool.put(b) }
        tts = TextToSpeech(this) {}
        startInForeground("Starting")
        scope.launch { uploadLoop() }
        scope.launch { pollLoop() }
        scope.launch { micLoop() }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == PAUSE) {
            ble.post { togglePause() }
            return START_STICKY
        }
        if (intent?.action == APPLY && gatt != null) {
            ble.post { applySettings() }
            return START_STICKY
        }
        if (intent?.action == MIC) {
            // the phone mic switch changed while Omi is on screen: run as a mic service (or not)
            startInForeground(AppState.status.value.pendant)
            return START_STICKY
        }
        if (intent?.action == SWITCH) {
            // A new pendant was chosen: drop the old connection and connect to it.
            stopping = false
            ble.post { disconnect(); connect(false) }
            return START_STICKY
        }
        if (intent?.action == STOP) {
            stopping = true
            settings.listening = false
            disconnect()
            stopSelf()
            return START_NOT_STICKY
        }
        if (gatt == null) ble.post { connect(false) }
        return START_STICKY
    }

    override fun onDestroy() {
        stopping = true
        disconnect()
        flushBatch()
        mic.stop()
        scope.cancel()
        tts?.shutdown()
        bleThread.quitSafely()
        AppState.update { it.copy(connected = false, pendant = "Stopped") }
        super.onDestroy()
    }

    // ---- Bluetooth ----

    private fun connect(auto: Boolean) {
        val addr = settings.pendant
        if (addr.isEmpty() || stopping) {
            AppState.update { it.copy(pendant = "No pendant chosen") }
            return
        }
        val adapter = (getSystemService(Context.BLUETOOTH_SERVICE) as BluetoothManager).adapter
        if (adapter == null || !adapter.isEnabled) {
            AppState.update { it.copy(pendant = "Bluetooth is off. Turn it on") }
            ble.postDelayed({ connect(auto) }, 15_000)
            return
        }
        val dev: BluetoothDevice = adapter.getRemoteDevice(addr)
        AppState.update { it.copy(pendant = "Looking for ${settings.pendantName.ifEmpty { "the pendant" }}") }
        gatt = dev.connectGatt(this, auto, callback, BluetoothDevice.TRANSPORT_LE)
    }

    private fun disconnect() {
        gatt?.disconnect()
        gatt?.close()
        gatt = null
    }

    private fun queue(op: (BluetoothGatt) -> Boolean) {
        ops.add(op)
        next()
    }

    private fun next() {
        if (busy) return
        val g = gatt ?: return
        while (ops.isNotEmpty()) {
            val op = ops.poll() ?: return
            if (op(g)) { busy = true; return } // wait for its callback
        }
    }

    private fun done() { busy = false; next() }

    private fun read(service: java.util.UUID, ch: java.util.UUID) = queue { g ->
        g.getService(service)?.getCharacteristic(ch)?.let { g.readCharacteristic(it) } ?: false
    }

    private fun notify(service: java.util.UUID, ch: java.util.UUID, on: Boolean = true) = queue { g ->
        val c = g.getService(service)?.getCharacteristic(ch) ?: return@queue false
        g.setCharacteristicNotification(c, on)
        val d = c.getDescriptor(Proto.CCCD) ?: return@queue false
        val value = if (on) BluetoothGattDescriptor.ENABLE_NOTIFICATION_VALUE else BluetoothGattDescriptor.DISABLE_NOTIFICATION_VALUE
        if (Build.VERSION.SDK_INT >= 33) {
            g.writeDescriptor(d, value) == BluetoothGatt.GATT_SUCCESS
        } else {
            @Suppress("DEPRECATION")
            d.value = value
            @Suppress("DEPRECATION")
            g.writeDescriptor(d)
        }
    }

    private fun write(service: java.util.UUID, ch: java.util.UUID, value: ByteArray) = queue { g ->
        val c = g.getService(service)?.getCharacteristic(ch) ?: return@queue false
        if (Build.VERSION.SDK_INT >= 33) {
            g.writeCharacteristic(c, value, BluetoothGattCharacteristic.WRITE_TYPE_DEFAULT) == BluetoothGatt.GATT_SUCCESS
        } else {
            @Suppress("DEPRECATION")
            c.value = value
            @Suppress("DEPRECATION")
            g.writeCharacteristic(c)
        }
    }

    private val callback = object : BluetoothGattCallback() {
        override fun onConnectionStateChange(g: BluetoothGatt, status: Int, state: Int) {
            ble.post {
                if (state == BluetoothProfile.STATE_CONNECTED) {
                    AppState.update { it.copy(pendant = "Connected, setting up", connected = true) }
                    ops.clear(); busy = false
                    g.requestConnectionPriority(BluetoothGatt.CONNECTION_PRIORITY_HIGH)
                    fast = true; audioOn = false
                    if (!g.requestMtu(512)) g.discoverServices()
                } else if (state == BluetoothProfile.STATE_DISCONNECTED) {
                    AppState.update { it.copy(pendant = "Pendant out of reach, waiting for it", connected = false) }
                    awayAt = System.currentTimeMillis()
                    flushBatch()
                    gate.reset()
                    sd.lost()
                    events.add(Json.STOPPED)
                    g.close()
                    gatt = null
                    // autoConnect: Android reconnects when the pendant comes back
                    if (!stopping) ble.postDelayed({ if (gatt == null) connect(true) }, 2000)
                    notifyStatus()
                }
            }
        }

        override fun onMtuChanged(g: BluetoothGatt, mtu: Int, status: Int) {
            ble.post { g.discoverServices() }
        }

        override fun onServicesDiscovered(g: BluetoothGatt, status: Int) {
            ble.post {
                if (g.getService(Proto.SERVICE_AUDIO) == null) {
                    AppState.update { it.copy(pendant = "That device isn't an Omi pendant", problem = "No Omi audio service") }
                    return@post
                }
                read(Proto.SERVICE_AUDIO, Proto.AUDIO_CODEC)
                read(Proto.SERVICE_INFO, Proto.MODEL)
                read(Proto.SERVICE_INFO, Proto.FIRMWARE)
                read(Proto.SERVICE_BATTERY, Proto.BATTERY_LEVEL)
                write(Proto.SERVICE_TIME, Proto.TIME_WRITE, Proto.timeSync(System.currentTimeMillis() / 1000))
                notify(Proto.SERVICE_BATTERY, Proto.BATTERY_LEVEL)
                notify(Proto.SERVICE_BUTTON, Proto.BUTTON)
                val has = g.getService(Proto.SERVICE_SETTINGS) != null
                AppState.update { it.copy(hasSettings = has, hasHaptic = g.getService(Proto.SERVICE_HAPTIC) != null) }
                if (has) {
                    if (hasMute()) read(Proto.SERVICE_SETTINGS, Proto.MUTE)
                    else AppState.update { it.copy(muted = settings.muted) }
                    read(Proto.SERVICE_SETTINGS, Proto.LIGHT)
                    read(Proto.SERVICE_SETTINGS, Proto.GAIN)
                    scope.launch { pullSettings() }
                }
                setAudio() // audio starts flowing, unless paused
                if (g.getService(Sd.SERVICE) != null) {
                    // Then the SD card: the firmware records there only while no phone is connected.
                    notify(Sd.SERVICE, Sd.CONTROL)
                    queue { sd.start(); false }
                }
                // Then a calmer link: audio is about 2 KB/s, so the pendant's radio can sleep between packets.
                queue { if (!sd.reading) relax(it); false }
                AppState.update { it.copy(pendant = "Listening", connected = true, problem = "") }
                notifyStatus()
            }
        }

        override fun onCharacteristicRead(g: BluetoothGatt, c: BluetoothGattCharacteristic, value: ByteArray, status: Int) {
            ble.post { gotRead(c, value); done() }
        }

        @Deprecated("Android 12 and older")
        override fun onCharacteristicRead(g: BluetoothGatt, c: BluetoothGattCharacteristic, status: Int) {
            @Suppress("DEPRECATION")
            val v = c.value ?: ByteArray(0)
            ble.post { gotRead(c, v); done() }
        }

        override fun onCharacteristicWrite(g: BluetoothGatt, c: BluetoothGattCharacteristic, status: Int) { ble.post { done() } }
        override fun onDescriptorWrite(g: BluetoothGatt, d: BluetoothGattDescriptor, status: Int) { ble.post { done() } }

        override fun onCharacteristicChanged(g: BluetoothGatt, c: BluetoothGattCharacteristic, value: ByteArray) {
            changed(c, value)
        }

        @Deprecated("Android 12 and older")
        override fun onCharacteristicChanged(g: BluetoothGatt, c: BluetoothGattCharacteristic) {
            @Suppress("DEPRECATION")
            changed(c, c.value?.clone() ?: return)
        }
    }

    private fun gotRead(c: BluetoothGattCharacteristic, v: ByteArray) {
        when (c.uuid) {
            Proto.AUDIO_CODEC -> if (v.isNotEmpty()) {
                batcher.cut()?.let { spool.put(it) } // a new codec starts a new batch
                batcher.codec = v[0].toInt() and 0xff
                sd.codec = batcher.codec
                AppState.update { it.copy(codec = batcher.codec) }
            }
            Proto.MODEL -> model = String(v).trim()
            Proto.FIRMWARE -> {
                firmware = String(v).trim()
                AppState.update { it.copy(firmware = firmware) }
                events.add(Json.info(settings.pendantName, model, firmware, batcher.codec))
            }
            Proto.BATTERY_LEVEL -> battery(v)
            Proto.MUTE -> AppState.update { it.copy(muted = Proto.byteValue(v) == 1) }
            Proto.LIGHT -> AppState.update { it.copy(light = Proto.byteValue(v)) }
            Proto.GAIN -> AppState.update { it.copy(gain = Proto.byteValue(v)) }
        }
    }

    /** The person's pendant settings from the server (set on the web page or here). */
    private fun pullSettings() {
        if (!settings.paired) return
        try {
            val r = server.call("GET", "/api/v1/me")
            if (r.code != 200) return
            val j = JSONObject(r.body)
            AppState.update { it.copy(marked = j.optBoolean("marked")) }
            settings.doubleTap = j.optString("double_tap", "pause")
            val p = j.optJSONObject("pendant") ?: return
            if (p.has("muted")) settings.muted = p.getBoolean("muted")
            if (p.has("light")) settings.light = p.getInt("light")
            if (p.has("gain")) settings.gain = p.getInt("gain")
            if (p.has("buzz")) settings.buzz = p.getBoolean("buzz")
            if (p.has("paused_light")) settings.pausedLight = p.getInt("paused_light")
            ble.post { applySettings() }
        } catch (e: Exception) {
            // keep the pendant's own settings
        }
    }

    /** Back to balanced Bluetooth: saves battery on the phone and the pendant. */
    private fun relax(g: BluetoothGatt) {
        if (!fast) return
        fast = false
        g.requestConnectionPriority(BluetoothGatt.CONNECTION_PRIORITY_BALANCED)
    }

    /** Firmware with a mute switch (3.0.24 on) mutes itself; older (3.0.21) is told to stop sending audio. */
    private fun hasMute() = gatt?.getService(Proto.SERVICE_SETTINGS)?.getCharacteristic(Proto.MUTE) != null

    // Muted means nothing is sent, on every firmware: with its own mute switch the
    // pendant still streams empty frames, so the audio stream is turned off too.
    private fun setAudio() {
        val want = !settings.muted
        if (want == audioOn) return
        audioOn = want
        if (!want) flushBatch()
        notify(Proto.SERVICE_AUDIO, Proto.AUDIO_DATA, want)
    }

    /** Writes the saved settings to the pendant; unset ones are left alone. */
    private fun applySettings() {
        if (gatt == null) return
        setAudio()
        if (!hasMute()) AppState.update { it.copy(muted = settings.muted) }
        if (gatt?.getService(Proto.SERVICE_SETTINGS) == null) return
        if (hasMute()) write(Proto.SERVICE_SETTINGS, Proto.MUTE, Proto.mute(settings.muted))
        // The stock light can't change colour, so paused shows as a dimmer light.
        val light = lightNow(if (settings.muted) settings.pausedLight else settings.light)
        if (light >= 0) write(Proto.SERVICE_SETTINGS, Proto.LIGHT, Proto.light(light))
        if (settings.gain >= 0) write(Proto.SERVICE_SETTINGS, Proto.GAIN, Proto.gain(settings.gain))
        if (hasMute()) read(Proto.SERVICE_SETTINGS, Proto.MUTE)
        read(Proto.SERVICE_SETTINGS, Proto.LIGHT)
        read(Proto.SERVICE_SETTINGS, Proto.GAIN)
    }

    /** Buzzes on the pendant's vibration motor, one after another (ms each). */
    private fun buzz(vararg ms: Int) {
        if (!settings.buzz) return
        var at = 0L
        for (m in ms) {
            ble.postDelayed({ write(Proto.SERVICE_HAPTIC, Proto.HAPTIC, Proto.buzz(m)) }, at)
            at += m + 250L
        }
    }

    /** Double tap (or the app's button): pause or resume recording. */
    private fun togglePause() {
        settings.muted = !settings.muted
        applySettings()
        AppState.update { it.copy(muted = settings.muted) }
        if (settings.muted) buzz(100, 100) else buzz(500)
        val muted = settings.muted
        scope.launch {
            try { server.call("PUT", "/api/v1/pendant", """{"muted":$muted}""".toByteArray()) } catch (e: Exception) { }
        }
        notifyStatus()
    }

    private fun battery(v: ByteArray) {
        if (v.isEmpty()) return
        val level = v[0].toInt() and 0xff
        AppState.update { it.copy(battery = level) }
        events.add(Json.battery(level))
        // Pendant battery: the light is its biggest extra draw, so at 20% or less it goes
        // to 5% (recording carries on); it comes back once charged past 30%.
        val low = if (lowBattery) level <= 30 else level <= 20
        if (low != lowBattery) { lowBattery = low; ble.post { applySettings() } }
    }

    private var lowBattery = false

    private fun lightNow(want: Int): Int = if (lowBattery) minOf(if (want >= 0) want else 100, LOW_LIGHT) else want

    /** Called on Android's Bluetooth thread for every notification: keep it quick. */
    private fun changed(c: BluetoothGattCharacteristic, v: ByteArray) {
        val now = System.currentTimeMillis()
        when (c.uuid) {
            Proto.AUDIO_DATA -> {
                if (settings.muted) return // paused: a few packets still in flight, or the firmware's empty frames
                batcher.add(v, now)?.let { keep(it) }
                AppState.update { it.copy(packets = it.packets + 1) }
            }
            Proto.BUTTON -> {
                val code = Proto.buttonCode(v)
                if (code == Proto.BUTTON_RELEASE || code == Proto.BUTTON_LONG) flushBatch() // the question's audio goes now
                events.add(Json.button(code, now))
                when (code) {
                    Proto.BUTTON_TAP -> {
                        AppState.update { it.copy(marked = !it.marked) } // the server starts or ends a marked talk
                        if (AppState.status.value.marked) buzz(300) else buzz(100)
                    }
                    Proto.BUTTON_DOUBLE -> if (settings.doubleTap != "moment") ble.post { togglePause() }
                    Proto.BUTTON_RELEASE -> { buzz(100); askUntil = now + 90_000 } // listening for a question
                }
                scope.launch { sendEvents() }
            }
            Proto.BATTERY_LEVEL -> battery(v)
            Sd.CONTROL -> {
                sd.onNotify(v)
                if (fast && !sd.reading) ble.post { gatt?.let { relax(it) } }
                AppState.update { it.copy(sdUnread = maxOf(0L, sd.unread - sd.got), sdGot = sd.got, problem = sd.problem.ifEmpty { it.problem }) }
            }
        }
    }

    private fun flushBatch() {
        batcher.cut()?.let { keep(it) }
    }

    /** A batch goes to the spool, unless it's only room noise and "Skip silence" is on. */
    @Synchronized
    private fun keep(b: Batch) {
        if (!settings.skipSilence) { spool.put(b); return }
        gate.offer(b).forEach { spool.put(it) }
        AppState.update { it.copy(skipped = gate.dropped) }
    }

    /** Mobile data or nobody looking: send every 30 s in bigger runs; otherwise every 2 s. */
    /** Someone is using Omi now: the app is on screen or an answer is on its way. */
    private fun awake(): Boolean = AppState.status.value.visible || System.currentTimeMillis() < askUntil

    private fun screenOn(): Boolean = try {
        (getSystemService(Context.POWER_SERVICE) as android.os.PowerManager).isInteractive
    } catch (e: Exception) { true }

    private fun metered(): Boolean = try {
        (getSystemService(Context.CONNECTIVITY_SERVICE) as android.net.ConnectivityManager).isActiveNetworkMetered
    } catch (e: Exception) { false }

    // ---- server ----

    private suspend fun uploadLoop() {
        var wait = 2000L
        while (scope.isActive) {
            // Sleep in 2 s steps so a question asked meanwhile goes at once.
            var slept = 0L
            while (slept < wait && System.currentTimeMillis() > askUntil) { delay(2000); slept += 2000 }
            if (slept == 0L) delay(2000)
            if (!settings.paired || settings.deviceId.isEmpty()) continue
            val onData = metered() && System.currentTimeMillis() > askUntil // a question's audio always goes
            if (onData && settings.wifiOnly) {
                // Audio stays in the spool (500 MB, days of talk) until Wi-Fi; buttons and battery are tiny.
                sendEvents()
                wait = 30_000L
                AppState.update { it.copy(waiting = spool.count(), sdWaiting = sdSpool.count(), problem = "") }
                continue
            }
            val empty = uploader.round() and sdUploader.round() and micUploader.round()
            sendEvents()
            // Phone battery: each send wakes the radio, so while nobody is looking and no
            // answer is due, send every 30 s on Wi-Fi too. Recording doesn't change.
            val calm = if (onData || !awake()) 30_000L else 2000L
            wait = if (empty || uploader.lastError.isEmpty()) calm else minOf(maxOf(wait, calm) * 2, 60_000L)
            AppState.update { it.copy(waiting = spool.count(), sent = uploader.sent, sdWaiting = sdSpool.count(), problem = uploader.lastError.ifEmpty { sdUploader.lastError }) }
        }
    }

    /**
     * The phone's mic fills in while the pendant has been away a minute (or no
     * pendant is chosen), if the person turned it on and allowed the mic. It
     * stops as soon as the pendant is back, or on pause.
     */
    private suspend fun micLoop() {
        while (scope.isActive) {
            delay(5000)
            val st = AppState.status.value
            val allowed = checkSelfPermission(android.Manifest.permission.RECORD_AUDIO) == android.content.pm.PackageManager.PERMISSION_GRANTED
            val want = settings.phoneMic && settings.paired && allowed && micType && !st.connected && !settings.muted &&
                System.currentTimeMillis() - awayAt > 60_000
            if (want && !mic.on) { mic.start(); notifyStatus() }
            if (!want && mic.on) { mic.stop(); notifyStatus() }
            AppState.update { it.copy(phoneMic = mic.on, skipped = it.skipped.coerceAtLeast(mic.gate.dropped), problem = mic.problem.ifEmpty { it.problem }) }
        }
    }

    private fun sendEvents() {
        if (events.isEmpty() || settings.deviceId.isEmpty()) return
        val batch = mutableListOf<String>()
        while (batch.size < 100) batch.add(events.poll() ?: break)
        try {
            val r = server.events(settings.deviceId, batch)
            if (r.code != 200 && r.code != 400) batch.forEach { events.add(it) }
        } catch (e: Exception) {
            if (events.size < 500) batch.forEach { events.add(it) } // try again with the next round
        }
    }

    /** Live text, and answers to read aloud; the widgets every minute. */
    private suspend fun pollLoop() {
        var last = 0L
        var widgets = 0L
        var pulled = System.currentTimeMillis()
        var reminded = 0L
        while (scope.isActive) {
            delay(2000)
            if (!settings.paired) continue
            val now = System.currentTimeMillis()
            // Fast while the screen shows Omi or an answer is coming; once a minute with the
            // screen on (widgets); every 5 minutes with the screen off, to save the phone's battery.
            val every = if (awake()) 4000L else if (screenOn()) 60_000L else 5 * 60_000L
            if (now - last < every) continue
            last = now
            if (now - widgets >= 60_000) {
                widgets = now
                Todos.notifyNew(this@PendantService) // a new to-do gets its note even with the screen off
                if (screenOn()) { OmiWidget.refresh(this@PendantService); TodoWidget.refresh(this@PendantService) }
            }
            if (now - pulled >= 15 * 60_000) { pulled = now; pullSettings() } // changes made on the web page
            // reminder alarms follow Omi and ALLGlance (moved or ticked off in Home Assistant, a kiosk...)
            if (now - reminded >= 5 * 60_000) { reminded = now; Reminders.sync(this@PendantService) }
            try {
                val r = server.call("GET", "/api/v1/live?asks_after=${settings.lastAsk}")
                if (r.code != 200) continue
                val j = JSONObject(r.body)
                val segs = j.getJSONArray("segments")
                val live = (0 until minOf(segs.length(), 12)).map { segs.getJSONObject(it).getString("text") }
                AppState.update { it.copy(live = live) }
                val asks = j.getJSONArray("asks")
                for (i in asks.length() - 1 downTo 0) {
                    val a = asks.getJSONObject(i)
                    val st = a.getString("status")
                    if (st != "answered" && st != "failed") break // wait for this one, in order
                    settings.lastAsk = a.getLong("id")
                    if (a.optString("device") == "phone") continue // the assistant screen speaks its own
                    val text = a.getString("answer")
                    AppState.update { it.copy(answer = text) }
                    if (st == "answered") buzz(300, 300)
                    if (settings.speakAnswers) tts?.speak(text, TextToSpeech.QUEUE_ADD, null, "ask-${a.getLong("id")}")
                }
            } catch (e: Exception) {
                // the upload loop reports server trouble
            }
        }
    }

    // ---- notification ----

    /** True when the service runs as a microphone service too (needed for the phone mic in the background). */
    private var micType = false

    private fun startInForeground(text: String) {
        val nm = getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "Pendant", NotificationManager.IMPORTANCE_LOW))
        val n = notification(text)
        if (Build.VERSION.SDK_INT >= 29) {
            val canMic = settings.phoneMic &&
                checkSelfPermission(android.Manifest.permission.RECORD_AUDIO) == android.content.pm.PackageManager.PERMISSION_GRANTED
            // Android only allows a microphone service started while Omi is on screen;
            // from the background (after a reboot) it runs without the phone mic.
            micType = canMic && try {
                startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE or ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE); true
            } catch (e: Exception) { false }
            if (!micType) startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE)
        } else startForeground(1, n)
    }

    private fun notification(text: String): Notification {
        val open = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val stop = PendingIntent.getService(this, 1, Intent(this, PendantService::class.java).setAction(STOP), PendingIntent.FLAG_IMMUTABLE)
        return Notification.Builder(this, CHANNEL)
            .setContentTitle("Omi")
            .setContentText(text)
            .setSmallIcon(android.R.drawable.ic_btn_speak_now)
            .setContentIntent(open)
            .setOngoing(true)
            .addAction(Notification.Action.Builder(null, "Stop listening", stop).build())
            .build()
    }

    private fun notifyStatus() {
        val s = AppState.status.value
        val text = (if (s.connected && s.muted) "Paused" else if (mic.on) "Recording with the phone mic" else s.pendant) + if (s.battery >= 0) ", battery ${s.battery}%" else ""
        getSystemService(NotificationManager::class.java).notify(1, notification(text))
    }

    companion object {
        const val CHANNEL = "pendant"
        const val LOW_LIGHT = 5 // light (%) while the pendant's battery is low
        const val STOP = "omi.STOP"
        const val APPLY = "omi.APPLY"
        const val PAUSE = "omi.PAUSE"
        const val SWITCH = "omi.SWITCH"
        const val MIC = "omi.MIC"

        /** The phone mic switch changed (call while Omi is on screen). */
        fun micChanged(ctx: Context) {
            if (!Settings(ctx).listening) return
            ctx.startForegroundService(Intent(ctx, PendantService::class.java).setAction(MIC))
        }

        /** Connects to the newly chosen pendant (starts the service if it isn't running). */
        fun switchTo(ctx: Context) {
            Settings(ctx).listening = true
            ctx.startForegroundService(Intent(ctx, PendantService::class.java).setAction(SWITCH))
        }

        /** Pauses or resumes recording, like a double tap. */
        fun togglePause(ctx: Context) {
            ctx.startService(Intent(ctx, PendantService::class.java).setAction(PAUSE))
        }

        /** Writes changed pendant settings, if the service is running. */
        fun apply(ctx: Context) {
            if (Settings(ctx).listening) ctx.startService(Intent(ctx, PendantService::class.java).setAction(APPLY))
        }

        fun start(ctx: Context) {
            Settings(ctx).listening = true
            ctx.startForegroundService(Intent(ctx, PendantService::class.java))
        }

        fun stop(ctx: Context) {
            ctx.startService(Intent(ctx, PendantService::class.java).setAction(STOP))
        }
    }
}
