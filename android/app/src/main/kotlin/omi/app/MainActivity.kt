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
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.compose.setContent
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
import androidx.compose.material3.Switch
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
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import omi.core.Proto

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val settings = Settings(this)
        if (settings.paired && settings.pendant.isNotEmpty() && settings.listening) PendantService.start(this)
        setContent {
            val dark = isSystemInDarkTheme()
            MaterialTheme(colorScheme = if (dark) darkColorScheme(primary = Color(0xFF6FB3D6)) else lightColorScheme(primary = Color(0xFF2F6F8F))) {
                Surface(Modifier.fillMaxSize()) { OmiScreen(settings) }
            }
        }
    }
}

private fun permissions(): Array<String> = when {
    Build.VERSION.SDK_INT >= 33 -> arrayOf(Manifest.permission.BLUETOOTH_SCAN, Manifest.permission.BLUETOOTH_CONNECT, Manifest.permission.POST_NOTIFICATIONS)
    Build.VERSION.SDK_INT >= 31 -> arrayOf(Manifest.permission.BLUETOOTH_SCAN, Manifest.permission.BLUETOOTH_CONNECT)
    else -> arrayOf(Manifest.permission.ACCESS_FINE_LOCATION)
}

@Composable
fun OmiScreen(settings: Settings) {
    var paired by remember { mutableStateOf(settings.paired) }
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(20.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
        Text("Omi", style = MaterialTheme.typography.headlineMedium)
        if (!paired) PairCard(settings) { paired = true } else PendantCard(settings) { paired = false }
    }
}

@Composable
fun PairCard(settings: Settings, onPaired: () -> Unit) {
    var server by remember { mutableStateOf(settings.server.ifEmpty { "http://" }) }
    var code by remember { mutableStateOf("") }
    var name by remember { mutableStateOf(Build.MODEL ?: "phone") }
    var msg by remember { mutableStateOf("") }
    val scope = rememberCoroutineScope()
    Card { Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Text("Pair this phone", style = MaterialTheme.typography.titleMedium)
        Text("On the Omi page, open Devices & keys and make a pairing code. It works once, for 10 minutes.")
        OutlinedTextField(server, { server = it }, label = { Text("Server address") }, singleLine = true, modifier = Modifier.fillMaxWidth())
        OutlinedTextField(code, { code = it.filter(Char::isDigit).take(6) }, label = { Text("Pairing code") }, singleLine = true, modifier = Modifier.fillMaxWidth())
        OutlinedTextField(name, { name = it }, label = { Text("This phone's name") }, singleLine = true, modifier = Modifier.fillMaxWidth())
        Button(onClick = {
            msg = "Pairing…"
            scope.launch {
                msg = try {
                    val (key, person) = withContext(Dispatchers.IO) { Server.pair(server, code, name) }
                    settings.server = server; settings.key = key; settings.person = person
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
    var note by remember { mutableStateOf("") }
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
                    PendantService.stop(ctx); PendantService.start(ctx); listening = true
                }, Modifier.fillMaxWidth()) { Text("Use $name") }
            }
            OutlinedButton({ scanner?.stopScan(scan); finding = false }) { Text("Stop looking") }
        }
    } }
    Card { Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Text("Sending", style = MaterialTheme.typography.titleMedium)
        Text("${s.packets} packets heard, ${s.sent} batches sent, ${s.waiting} waiting on the phone")
        if (s.problem.isNotEmpty()) Text(s.problem, color = MaterialTheme.colorScheme.error, modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite })
        OutlinedButton({
            scope.launch {
                note = withContext(Dispatchers.IO) {
                    try { val r = Server({ settings.server }, { settings.key }).call("POST", "/api/v1/end", ByteArray(0)); if (r.code == 200) "Ended. The summary comes in a minute." else Server.error(r) }
                    catch (e: Exception) { "The Omi server isn't answering." }
                }
            }
        }) { Text("End the conversation now") }
    } }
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
        Text("Double tap: mark a moment. Hold: ask a question while holding; the answer is read out.")
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Switch(speak, { speak = it; settings.speakAnswers = it })
            Text("Read answers aloud")
        }
        OutlinedButton({
            PendantService.stop(ctx)
            settings.key = ""; settings.pendant = ""; settings.pendantName = ""
            onUnpaired()
        }) { Text("Unpair this phone") }
    } }
    if (note.isNotEmpty()) Text(note, Modifier.semantics { liveRegion = LiveRegionMode.Polite })
}
