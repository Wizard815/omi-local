package omi.app

import android.Manifest
import android.annotation.SuppressLint
import android.bluetooth.BluetoothManager
import android.bluetooth.le.ScanCallback
import android.bluetooth.le.ScanResult
import android.content.Context
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.enableEdgeToEdge
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.compose.setContent
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Slider
import androidx.compose.material3.Switch
import androidx.compose.material3.Tab
import androidx.compose.material3.TabRow
import androidx.compose.material3.Text
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.viewinterop.AndroidView
import android.webkit.WebView
import android.webkit.WebViewClient
import android.webkit.CookieManager
import org.json.JSONObject
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import omi.core.Proto

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        // Before super: hands the status and navigation bar sizes to Compose, so
        // safeDrawingPadding keeps the tabs below the phone's own top bar.
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        val settings = Settings(this)
        if (settings.paired && settings.pendant.isNotEmpty() && settings.listening) PendantService.start(this)
        setContent {
            val dark = isSystemInDarkTheme()
            MaterialTheme(colorScheme = if (dark) darkColorScheme(primary = Color(0xFF6FB3D6)) else lightColorScheme(primary = Color(0xFF2F6F8F))) {
                Surface(Modifier.fillMaxSize()) { OmiScreen(settings, intent.getIntExtra("tab", 0)) }
            }
        }
    }

    override fun onResume() {
        super.onResume()
        AppState.update { it.copy(visible = true) }
        Thread { Reminders.sync(applicationContext) }.start() // alarms catch up when Omi is opened
    }
    override fun onPause() { AppState.update { it.copy(visible = false) }; super.onPause() }
}

private fun permissions(): Array<String> = when {
    Build.VERSION.SDK_INT >= 33 -> arrayOf(Manifest.permission.BLUETOOTH_SCAN, Manifest.permission.BLUETOOTH_CONNECT, Manifest.permission.POST_NOTIFICATIONS)
    Build.VERSION.SDK_INT >= 31 -> arrayOf(Manifest.permission.BLUETOOTH_SCAN, Manifest.permission.BLUETOOTH_CONNECT)
    else -> arrayOf(Manifest.permission.ACCESS_FINE_LOCATION)
}

@Composable
fun OmiScreen(settings: Settings, start: Int = 0) {
    var paired by remember { mutableStateOf(settings.paired) }
    var tab by remember { mutableStateOf(start) }
    // Android 15+ draws apps under the status and navigation bars: keep clear of them.
    Column(Modifier.fillMaxSize().safeDrawingPadding()) {
        if (paired) TabRow(selectedTabIndex = tab) {
            Tab(tab == 0, { tab = 0 }, text = { Text("Pendant") })
            Tab(tab == 1, { tab = 1 }, text = { Text("To do") })
            Tab(tab == 2, { tab = 2 }, text = { Text("Omi page") })
        }
        if (paired && tab == 2) OmiPage(settings.server)
        else if (paired && tab == 1) Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(20.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            TodoTab(settings)
        }
        else Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(20.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Text("Omi", style = MaterialTheme.typography.headlineMedium)
            if (!paired) PairCard(settings) { paired = true } else PendantCard(settings) { paired = false }
        }
    }
}

/**
 * The Omi web page inside the app: Today, Calendar, Search, Settings, and
 * House for admins. It signs in on its own (password or Authentik); the
 * phone's device key is never a page login.
 */
@SuppressLint("SetJavaScriptEnabled")
@Composable
fun OmiPage(server: String) {
    AndroidView(factory = { ctx ->
        WebView(ctx).apply {
            settings.javaScriptEnabled = true
            settings.domStorageEnabled = true
            CookieManager.getInstance().setAcceptCookie(true)
            webViewClient = WebViewClient() // links stay in the app (Authentik's sign-in too)
            loadUrl(server)
        }
    }, modifier = Modifier.fillMaxSize())
}

/** Mute, light and mic gain on the pendant, and the buzz; saved for the person on the server too. */
@Composable
fun PendantSettingsCard(settings: Settings) {
    val ctx = androidx.compose.ui.platform.LocalContext.current
    val s by AppState.status.collectAsState()
    val scope = rememberCoroutineScope()
    var muted by remember { mutableStateOf(settings.muted) }
    var light by remember { mutableStateOf(if (settings.light >= 0) settings.light else maxOf(s.light, 50)) }
    var gain by remember { mutableStateOf(if (settings.gain >= 0) settings.gain else maxOf(s.gain, 5)) }
    var buzz by remember { mutableStateOf(settings.buzz) }
    var paused by remember { mutableStateOf(settings.pausedLight) }
    var note by remember { mutableStateOf("") }
    fun save(field: String, value: Any) {
        PendantService.apply(ctx)
        scope.launch {
            note = withContext(Dispatchers.IO) {
                try {
                    val r = Server({ settings.server }, { settings.key }).call("PUT", "/api/v1/pendant", JSONObject().put(field, value).toString().toByteArray())
                    if (r.code == 200) "Saved" else Server.error(r)
                } catch (e: Exception) { "Changed on the pendant. The Omi server isn't answering, so the page shows the old value." }
            }
        }
    }
    Card { Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text("Pendant settings", style = MaterialTheme.typography.titleMedium)
        if (s.connected && !s.hasSettings) Text("This pendant's firmware has no mute, light or gain settings. Update it from Devices on the Omi page.")
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Switch(muted, { muted = it; settings.muted = it; save("muted", it) }, Modifier.semantics { contentDescription = "Mute the microphone" })
            Text(if (muted) "Microphone muted" else "Microphone on")
        }
        Text("Light brightness: $light%" + if (s.light >= 0 && s.light != light) " (pendant says ${s.light}%)" else "")
        if (muted) Text("Paused now, so the light shows \"Light while paused\" below. This one comes back when you resume.", color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text("A dimmer light saves the pendant's battery.", color = MaterialTheme.colorScheme.onSurfaceVariant)
        Slider(light.toFloat(), { light = it.toInt() }, valueRange = 0f..100f, steps = 9,
            onValueChangeFinished = { settings.light = light; save("light", light) },
            modifier = Modifier.semantics { contentDescription = "Light brightness" })
        Text("Light while paused: $paused% (the stock light can't change colour: blue is connected, red not, green charging)")
        Slider(paused.toFloat(), { paused = it.toInt() }, valueRange = 0f..100f, steps = 19,
            onValueChangeFinished = { settings.pausedLight = paused; save("paused_light", paused) },
            modifier = Modifier.semantics { contentDescription = "Light while paused" })
        Text("Mic gain: $gain of 8" + if (s.gain >= 0 && s.gain != gain) " (pendant says ${s.gain})" else "")
        Slider(gain.toFloat(), { gain = it.toInt() }, valueRange = 0f..8f, steps = 7,
            onValueChangeFinished = { settings.gain = gain; save("gain", gain) },
            modifier = Modifier.semantics { contentDescription = "Mic gain" })
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Switch(buzz, { buzz = it; settings.buzz = it; save("buzz", it) }, enabled = s.hasHaptic || !s.connected,
                modifier = Modifier.semantics { contentDescription = "Buzz when an answer is ready" })
            Text("Buzz the pendant for taps, pause, questions and answers")
        }
        if (note.isNotEmpty()) Text(note, Modifier.semantics { liveRegion = LiveRegionMode.Polite })
    } }
}

@Composable
fun PairCard(settings: Settings, onPaired: () -> Unit) {
    val ctx = androidx.compose.ui.platform.LocalContext.current
    var server by remember { mutableStateOf(settings.server.ifEmpty { "https://" }) }
    var code by remember { mutableStateOf("") }
    var name by remember { mutableStateOf(settings.phoneName.ifEmpty { Build.MODEL ?: "phone" }) }
    var user by remember { mutableStateOf(settings.person) }
    var password by remember { mutableStateOf("") }
    var withCode by remember { mutableStateOf(false) }
    var msg by remember { mutableStateOf("") }
    val scope = rememberCoroutineScope()
    Card { Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Text("Sign in", style = MaterialTheme.typography.titleMedium)
        Text("Use your Omi login. Pairing again under the same phone name replaces the old pairing, and Omi remembers your pendant.")
        OutlinedTextField(server, { server = it }, label = { Text("Server address") }, singleLine = true, modifier = Modifier.fillMaxWidth())
        OutlinedTextField(name, { name = it }, label = { Text("This phone's name") }, singleLine = true, modifier = Modifier.fillMaxWidth())
        if (!withCode) {
            OutlinedTextField(user, { user = it }, label = { Text("Your Omi name") }, singleLine = true, modifier = Modifier.fillMaxWidth())
            OutlinedTextField(password, { password = it }, label = { Text("Password") }, singleLine = true,
                visualTransformation = androidx.compose.ui.text.input.PasswordVisualTransformation(),
                keyboardOptions = androidx.compose.foundation.text.KeyboardOptions(keyboardType = androidx.compose.ui.text.input.KeyboardType.Password),
                modifier = Modifier.fillMaxWidth())
            Button(onClick = {
                msg = "Signing in…"
                scope.launch {
                    msg = try {
                        val j = withContext(Dispatchers.IO) { Server.pairLogin(server, user, password, name) }
                        password = ""
                        settings.server = server.trim().trimEnd('/'); settings.key = j.getString("key"); settings.person = j.optString("person")
                        settings.phoneName = name
                        j.optJSONObject("pendant")?.let { b ->
                            settings.pendant = b.getString("address"); settings.pendantName = b.optString("name")
                            PendantService.switchTo(ctx) // the pendant it used last: connect without looking
                        }
                        onPaired(); ""
                    } catch (e: Exception) {
                        "Couldn't sign in: ${e.message}. Check the address (like https://audio.example.com) and your name and password."
                    }
                }
            }, enabled = user.isNotBlank() && password.isNotEmpty() && server.length > 8) { Text("Sign in and pair") }
            OutlinedButton({ withCode = true }) { Text("Use a pairing code instead") }
        } else {
            Text("On the Omi page, open Devices & keys and make a pairing code. It works once, for 10 minutes. (For Authentik-only logins.)")
            OutlinedTextField(code, { code = it.filter(Char::isDigit).take(6) }, label = { Text("Pairing code") }, singleLine = true, modifier = Modifier.fillMaxWidth())
        }
        if (withCode) Button(onClick = {
            msg = "Pairing…"
            scope.launch {
                msg = try {
                    val (key, person) = withContext(Dispatchers.IO) { Server.pair(server, code, name) }
                    settings.server = server.trim().trimEnd('/'); settings.key = key; settings.person = person
                    settings.phoneName = name
                    onPaired(); ""
                } catch (e: Exception) {
                    "Couldn't pair: ${e.message}. Check the address (http://<server>:8125) and make a new code."
                }
            }
        }, enabled = code.length == 6 && server.length > 8) { Text("Pair") }
        if (msg.isNotEmpty()) Text(msg, Modifier.semantics { liveRegion = LiveRegionMode.Polite })
    } }
}

@SuppressLint("MissingPermission")
@Composable
fun PendantCard(settings: Settings, onUnpaired: () -> Unit) {
    val ctx = androidx.compose.ui.platform.LocalContext.current
    val s by AppState.status.collectAsState()
    var finding by remember { mutableStateOf(false) }
    var listening by remember { mutableStateOf(settings.listening) }
    var speak by remember { mutableStateOf(settings.speakAnswers) }
    var skip by remember { mutableStateOf(settings.skipSilence) }
    var wifi by remember { mutableStateOf(settings.wifiOnly) }
    var phoneMic by remember { mutableStateOf(settings.phoneMic) }
    var note by remember { mutableStateOf("") }
    val askMic = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { ok ->
        phoneMic = ok; settings.phoneMic = ok
        if (!ok) note = "Omi needs the microphone permission to record with the phone."
        PendantService.micChanged(ctx)
    }
    val scope = rememberCoroutineScope()
    val scanner = remember { (ctx.getSystemService(Context.BLUETOOTH_SERVICE) as BluetoothManager).adapter?.bluetoothLeScanner }
    val scan = remember {
        object : ScanCallback() {
            override fun onScanResult(type: Int, r: ScanResult) {
                val name = r.scanRecord?.deviceName ?: r.device.name ?: ""
                val omi = r.scanRecord?.serviceUuids?.any { it.uuid == Proto.SERVICE_AUDIO } == true ||
                    name.contains("omi", true) || name.contains("friend", true)
                if (omi && AppState.status.value.found.none { it.first == r.device.address })
                    AppState.update { it.copy(found = it.found + (r.device.address to name.ifEmpty { r.device.address })) }
            }
        }
    }
    val ask = rememberLauncherForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) { got ->
        if (got.values.all { it }) {
            AppState.update { it.copy(found = emptyList()) }
            finding = true
            scanner?.startScan(scan)
        } else note = "Omi needs Bluetooth permission to find the pendant."
    }

    Text("Signed in as ${settings.person} on ${settings.server}", color = MaterialTheme.colorScheme.onSurfaceVariant)
    Card { Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(settings.pendantName.ifEmpty { "Pendant" }, style = MaterialTheme.typography.titleMedium)
        Text(s.pendant, Modifier.semantics { liveRegion = LiveRegionMode.Polite })
        if (s.battery >= 0) Text("Battery ${s.battery}%")
        if (s.firmware.isNotEmpty()) Text("Firmware ${s.firmware}, codec ${s.codec}")
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Switch(listening, {
                listening = it
                if (it) PendantService.start(ctx) else PendantService.stop(ctx)
            }, enabled = settings.pendant.isNotEmpty())
            Text(if (listening) "Listening" else "Paused")
        }
        if (!finding) OutlinedButton({ ask.launch(permissions()) }) { Text(if (settings.pendant.isEmpty()) "Find my pendant" else "Choose another pendant") }
        else {
            Text("Looking for pendants nearby. Keep yours close and switched on.")
            s.found.forEach { (addr, name) ->
                Button({
                    scanner?.stopScan(scan); finding = false
                    settings.pendant = addr; settings.pendantName = name
                    PendantService.switchTo(ctx); listening = true
                    scope.launch(Dispatchers.IO) { // remembered for the next install
                        try { Server({ settings.server }, { settings.key }).call("PUT", "/api/v1/bond", org.json.JSONObject().put("address", addr).put("name", name).toString().toByteArray()) } catch (e: Exception) { }
                    }
                }, Modifier.fillMaxWidth()) { Text("Use $name") }
            }
            OutlinedButton({ scanner?.stopScan(scan); finding = false }) { Text("Stop looking") }
        }
    } }
    Card { Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Text("Sending", style = MaterialTheme.typography.titleMedium)
        Text("${s.packets} packets heard, ${s.sent} batches sent, ${s.waiting} waiting on the phone" + if (s.skipped > 0) ", ${s.skipped} quiet ones not sent" else "")
        if (s.muted) Text("Paused: the pendant isn't sending audio.")
        if (s.sdUnread > 0 || s.sdGot > 0 || s.sdWaiting > 0) {
            Text("SD card: ${s.sdGot} pieces read, ${s.sdUnread} still on the pendant, ${s.sdWaiting} chunks waiting to send")
        }
        if (s.problem.isNotEmpty()) Text(s.problem, color = MaterialTheme.colorScheme.error, modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite })
        OutlinedButton({
            scope.launch {
                note = withContext(Dispatchers.IO) {
                    try { val r = Server({ settings.server }, { settings.key }).call("POST", "/api/v1/end", ByteArray(0)); if (r.code == 200) "Ended. The summary comes in a minute." else Server.error(r) }
                    catch (e: Exception) { "The Omi server isn't answering." }
                }
            }
        }) { Text("End the conversation now") }
        OutlinedButton({
            scope.launch {
                note = withContext(Dispatchers.IO) {
                    try {
                        val r = Server({ settings.server }, { settings.key }).call("POST", "/api/v1/mark", ByteArray(0))
                        if (r.code != 200) Server.error(r) else {
                            val on = JSONObject(r.body).optBoolean("marked")
                            AppState.update { it.copy(marked = on) }
                            if (on) "Marked talk started. It stays out of the day summary." else "Marked talk ended."
                        }
                    } catch (e: Exception) { "The Omi server isn't answering." }
                }
            }
        }) { Text(if (s.marked) "End the marked talk" else "Start a marked talk") }
        OutlinedButton({ PendantService.togglePause(ctx) }, enabled = s.connected) {
            Text(if (s.muted) "Resume recording" else "Pause recording")
        }
        Button({ ctx.startActivity(android.content.Intent(ctx, AssistActivity::class.java)) }) { Text("Ask Omi") }
    } }
    PendantSettingsCard(settings)
    if (s.answer.isNotEmpty()) Card { Column(Modifier.padding(16.dp)) {
        Text("Last answer", style = MaterialTheme.typography.titleMedium)
        Text(s.answer, Modifier.semantics { liveRegion = LiveRegionMode.Polite })
    } }
    Card { Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text("Heard lately", style = MaterialTheme.typography.titleMedium)
        if (s.live.isEmpty()) Text("Nothing yet.") else s.live.forEach { Text("• $it") }
    } }
    Card { Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text("Buttons on the pendant", style = MaterialTheme.typography.titleMedium)
        Text("Tap: start or end a marked talk (kept apart from the day summary). Double tap: pause or resume recording (the light dims while paused). Hold about a second and let go: ask a question, then speak; it ends when you pause. Holding 3 seconds turns the pendant off. Quiet timer, voices and everything else: the Omi page tab.")
        Text("Make Omi your phone's assistant: Settings, Apps, Default apps, Digital assistant app, Omi. Then the assist gesture opens Ask Omi.", color = MaterialTheme.colorScheme.onSurfaceVariant)
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Switch(speak, { speak = it; settings.speakAnswers = it })
            Text("Read answers aloud")
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Switch(phoneMic, {
                if (it && ctx.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != android.content.pm.PackageManager.PERMISSION_GRANTED) askMic.launch(Manifest.permission.RECORD_AUDIO)
                else { phoneMic = it; settings.phoneMic = it; PendantService.micChanged(ctx) }
            }, Modifier.semantics { contentDescription = "Use the phone mic when the pendant is away" })
            Text("Phone mic when the pendant is away: after a minute without the pendant, the phone records instead (silence stays on the phone). It stops when the pendant is back." + if (s.phoneMic) " Recording now." else "")
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Switch(skip, { skip = it; settings.skipSilence = it }, Modifier.semantics { contentDescription = "Skip silence" })
            Text("Skip silence: don't send audio when nobody is talking (saves mobile data). On mobile data Omi sends every 30 seconds instead of every 2.")
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Switch(wifi, { wifi = it; settings.wifiOnly = it }, Modifier.semantics { contentDescription = "Wait for Wi-Fi" })
            Text("Wait for Wi-Fi: on mobile data, keep audio on the phone and send it at home. Questions to Omi still go right away.")
        }
        OutlinedButton({
            PendantService.stop(ctx)
            settings.key = ""; settings.pendant = ""; settings.pendantName = ""
            onUnpaired()
        }) { Text("Unpair this phone") }
    } }
    if (note.isNotEmpty()) Text(note, Modifier.semantics { liveRegion = LiveRegionMode.Polite })
}

/** The phone's task list: Omi's to-dos and ALLGlance's, tick off or add. */
@Composable
fun TodoTab(settings: Settings) {
    val ctx = androidx.compose.ui.platform.LocalContext.current
    val scope = rememberCoroutineScope()
    var items by remember { mutableStateOf<List<Todo>>(emptyList()) }
    var note by remember { mutableStateOf("Loading") }
    var text by remember { mutableStateOf("") }
    var due by remember { mutableStateOf("") }
    var notes by remember { mutableStateOf(settings.todoNotes) }
    var ringAg by remember { mutableStateOf(settings.ringAllglance) }
    fun reload() = scope.launch {
        val r = withContext(Dispatchers.IO) { Todos.load(ctx) }
        items = r.items
        note = r.problem.ifEmpty { if (r.items.isEmpty()) "Nothing to do." else "" }
        withContext(Dispatchers.IO) { TodoWidget.refresh(ctx) }
    }
    androidx.compose.runtime.LaunchedEffect(Unit) { reload() }
    Text("To do", style = MaterialTheme.typography.headlineMedium)
    Card { Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        OutlinedTextField(text, { text = it }, label = { Text("New to-do") }, modifier = Modifier.fillMaxWidth())
        OutlinedTextField(due, { due = it.take(10) }, label = { Text("Due (optional, like 2026-12-24)") }, modifier = Modifier.fillMaxWidth())
        Button({
            val t = text.trim(); val d = due.trim()
            scope.launch {
                val err = withContext(Dispatchers.IO) { Todos.add(ctx, t, d) }
                if (err.isEmpty()) { text = ""; due = ""; reload() } else note = err
            }
        }, enabled = text.isNotBlank()) { Text("Add") }
    } }
    if (note.isNotEmpty()) Text(note, Modifier.semantics { liveRegion = LiveRegionMode.Polite })
    items.forEach { t ->
        Card { Row(Modifier.padding(start = 16.dp, end = 8.dp, top = 6.dp, bottom = 6.dp), verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text(t.text)
                val where = if (t.kind == "omi") "Heard by Omi" else "ALLGlance"
                Text(where + if (t.due.isNotEmpty()) " · due ${t.due}" else "", color = MaterialTheme.colorScheme.onSurfaceVariant, style = MaterialTheme.typography.bodySmall)
            }
            OutlinedButton({
                scope.launch {
                    val err = withContext(Dispatchers.IO) { Todos.done(ctx, t) }
                    if (err.isEmpty()) reload() else note = err
                }
            }, Modifier.semantics { contentDescription = "Done: ${t.text}" }) { Text("Done") }
        } }
    }
    OutlinedButton({ note = "Loading"; reload() }) { Text("Refresh") }
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Switch(notes, { notes = it; settings.todoNotes = it }, Modifier.semantics { contentDescription = "Notify me of new to-dos" })
        Text("Notify me when Omi hears a to-do")
    }
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Switch(ringAg, { ringAg = it; settings.ringAllglance = it; Thread { Reminders.sync(ctx.applicationContext) }.start() },
            Modifier.semantics { contentDescription = "Ring for ALLGlance tasks with a time" })
        Text("Ring for ALLGlance tasks with a time too (from Home Assistant, kiosks, its page)")
    }
    Text("\"Remind me to … tonight\" rings this phone at that time. Moved or ticked off in ALLGlance, the alarm follows within a few minutes.", color = MaterialTheme.colorScheme.onSurfaceVariant)
    Text("Add the To do widget from your home screen's widget list. For other apps: Omi's page, Devices & keys, has a calendar link for Fossify (through ICSx5).", color = MaterialTheme.colorScheme.onSurfaceVariant)
}
