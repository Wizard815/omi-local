package omi.app

import android.Manifest
import android.annotation.SuppressLint
import android.content.pm.PackageManager
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.os.Bundle
import android.speech.tts.TextToSpeech
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import omi.core.Wav
import org.json.JSONObject
import kotlin.concurrent.thread

/**
 * The assistant screen: opened by the phone's assist gesture when Omi is the
 * default digital assistant, or from the app. It listens on the phone's own
 * microphone until you stop talking, sends the question to the Omi server
 * (FAITH with your own token, else Argos on your notes), shows the answer and
 * reads it aloud when "Read answers aloud" is on. You can type instead.
 */
class AssistActivity : ComponentActivity() {
    private var state by mutableStateOf("")
    private var question by mutableStateOf("")
    private var answer by mutableStateOf("")
    private var listening by mutableStateOf(false)
    @Volatile private var stopNow = false
    private var tts: TextToSpeech? = null
    private lateinit var settings: Settings

    private val askMic = registerForActivityResult(ActivityResultContracts.RequestPermission()) { ok ->
        if (ok) listen() else state = "Omi needs the microphone to hear your question. You can type it instead."
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        settings = Settings(this)
        tts = TextToSpeech(this) {}
        setContent {
            val dark = isSystemInDarkTheme()
            MaterialTheme(colorScheme = if (dark) darkColorScheme(primary = Color(0xFF6FB3D6)) else lightColorScheme(primary = Color(0xFF2F6F8F))) {
                androidx.compose.material3.Surface(androidx.compose.ui.Modifier.safeDrawingPadding()) { Screen() }
            }
        }
        if (!settings.paired) state = "Pair the Omi app with your server first."
        else start()
    }

    override fun onDestroy() {
        stopNow = true
        tts?.shutdown()
        super.onDestroy()
    }

    private fun start() {
        if (checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) listen()
        else askMic.launch(Manifest.permission.RECORD_AUDIO)
    }

    @SuppressLint("MissingPermission") // checked in start()
    private fun listen() {
        if (listening) return
        listening = true; stopNow = false; answer = ""; question = ""
        state = "Listening…"
        thread {
            val rate = 16000
            val min = AudioRecord.getMinBufferSize(rate, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT)
            val rec = AudioRecord(MediaRecorder.AudioSource.VOICE_RECOGNITION, rate, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT, maxOf(min, 3200) * 2)
            val buf = ShortArray(1600) // 100 ms
            val ender = Wav.Ender()
            val pcm = ArrayList<Short>(rate * 20)
            try {
                rec.startRecording()
                while (!stopNow) {
                    val n = rec.read(buf, 0, buf.size)
                    if (n <= 0) break
                    for (i in 0 until n) pcm.add(buf[i])
                    if (ender.add(buf, n) || pcm.size >= rate * 30) break
                }
            } finally {
                rec.stop(); rec.release()
            }
            listening = false
            if (!ender.heard) { runOnUiThread { state = "I didn't hear a question. Tap Ask to try again, or type it." }; return@thread }
            send(Wav.of(pcm.toShortArray(), rate), "audio/wav")
        }
    }

    private fun send(body: ByteArray, type: String) {
        runOnUiThread { state = "Thinking…" }
        try {
            val r = Server({ settings.server }, { settings.key }).call("POST", "/api/v1/ask", body, type)
            if (r.code != 200) { runOnUiThread { state = Server.error(r) }; return }
            val j = JSONObject(r.body)
            runOnUiThread {
                question = j.optString("question"); answer = j.optString("answer")
                state = if (j.optString("via") == "faith") "FAITH answered" else "Omi answered"
                if (settings.speakAnswers) tts?.speak(answer, TextToSpeech.QUEUE_FLUSH, null, "assist")
            }
        } catch (e: Exception) {
            runOnUiThread { state = "The Omi server isn't answering. Check the address in the app." }
        }
    }

    @androidx.compose.runtime.Composable
    private fun Screen() {
        var typed by androidx.compose.runtime.remember { mutableStateOf("") }
        Column(Modifier.padding(20.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text("Ask Omi", style = MaterialTheme.typography.headlineSmall)
            Text(state, Modifier.semantics { liveRegion = LiveRegionMode.Polite })
            if (question.isNotEmpty()) Text("You: $question", color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (answer.isNotEmpty()) Card { Text(answer, Modifier.padding(16.dp).semantics { liveRegion = LiveRegionMode.Polite }) }
            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                if (listening) Button({ stopNow = true }) { Text("Done talking") }
                else Button({ start() }, enabled = settings.paired) { Text("Ask") }
                OutlinedButton({ tts?.stop(); finish() }) { Text("Close") }
            }
            OutlinedTextField(typed, { typed = it }, label = { Text("Or type a question") }, modifier = Modifier.fillMaxWidth())
            OutlinedButton({
                val q = typed.trim(); if (q.isEmpty()) return@OutlinedButton
                stopNow = true; typed = ""
                thread { send(JSONObject().put("question", q).toString().toByteArray(), "application/json") }
            }, enabled = settings.paired) { Text("Send") }
        }
    }
}
