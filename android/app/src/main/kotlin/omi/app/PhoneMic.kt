package omi.app

import android.annotation.SuppressLint
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaCodec
import android.media.MediaFormat
import android.media.MediaRecorder
import omi.core.Batch
import omi.core.Batcher
import omi.core.LevelGate

/**
 * PhoneMic records with the phone's own microphone while the pendant is away:
 * 16 kHz mono, encoded to Opus (20 ms frames, like the pendant's codec 21),
 * wrapped in the pendant's 3-byte packet header so the server takes it the
 * same way. Quiet batches stay on the phone (LevelGate). [put] gets the
 * batches to keep. Needs Android 10+ for the Opus encoder.
 */
class PhoneMic(private val nextSeq: () -> Long, private val put: (Batch) -> Unit) {
    @Volatile private var running = false
    private var thread: Thread? = null
    val gate = LevelGate()
    var problem = ""
        private set
    var packets = 0L
        private set

    val on get() = running

    @SuppressLint("MissingPermission") // the service checks RECORD_AUDIO first
    fun start() {
        if (running) return
        if (android.os.Build.VERSION.SDK_INT < 29) { problem = "The phone mic needs Android 10 or newer"; return }
        running = true
        problem = ""
        thread = Thread({ run() }, "omi-phone-mic").apply { start() }
    }

    fun stop() {
        running = false
        thread?.join(2000)
        thread = null
    }

    @SuppressLint("MissingPermission")
    private fun run() {
        val rate = 16000
        val frame = 320 // 20 ms
        val batcher = Batcher(nextSeq).apply { codec = 21 }
        var rec: AudioRecord? = null
        var enc: MediaCodec? = null
        try {
            val min = AudioRecord.getMinBufferSize(rate, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT)
            rec = AudioRecord(MediaRecorder.AudioSource.VOICE_RECOGNITION, rate, AudioFormat.CHANNEL_IN_MONO,
                AudioFormat.ENCODING_PCM_16BIT, maxOf(min, frame * 2 * 10))
            val fmt = MediaFormat.createAudioFormat(MediaFormat.MIMETYPE_AUDIO_OPUS, rate, 1).apply {
                setInteger(MediaFormat.KEY_BIT_RATE, 24000)
                setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, frame * 2)
            }
            enc = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_AUDIO_OPUS)
            enc.configure(fmt, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE)
            enc.start()
            rec.startRecording()
            val pcm = ShortArray(frame)
            val bytes = java.nio.ByteBuffer.allocate(frame * 2).order(java.nio.ByteOrder.LITTLE_ENDIAN)
            val info = MediaCodec.BufferInfo()
            var idx = 0
            var talk = false
            var pts = 0L
            while (running) {
                var got = 0
                while (got < frame && running) {
                    val n = rec.read(pcm, got, frame - got)
                    if (n <= 0) break
                    got += n
                }
                if (got < frame) continue
                if (gate.loud(gate.level(pcm))) talk = true
                val inIx = enc.dequeueInputBuffer(10_000)
                if (inIx >= 0) {
                    bytes.clear(); bytes.asShortBuffer().put(pcm)
                    val buf = enc.getInputBuffer(inIx)!!
                    buf.clear(); buf.put(bytes.array(), 0, frame * 2)
                    enc.queueInputBuffer(inIx, 0, frame * 2, pts, 0)
                    pts += 20_000
                }
                while (true) {
                    val outIx = enc.dequeueOutputBuffer(info, 0)
                    if (outIx < 0) break
                    if (info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG == 0 && info.size > 0) {
                        val out = enc.getOutputBuffer(outIx)!!
                        val pkt = ByteArray(3 + info.size)
                        pkt[0] = (idx and 0xff).toByte(); pkt[1] = ((idx shr 8) and 0xff).toByte(); pkt[2] = 0
                        out.position(info.offset); out.get(pkt, 3, info.size)
                        idx = (idx + 1) and 0xffff
                        packets++
                        batcher.add(pkt, System.currentTimeMillis())?.let { b -> gate.offer(b, talk).forEach(put); talk = false }
                    }
                    enc.releaseOutputBuffer(outIx, false)
                }
            }
            batcher.cut()?.let { b -> gate.offer(b, talk).forEach(put) }
            gate.reset()
        } catch (e: Exception) {
            problem = "The phone mic stopped: ${e.message}"
        } finally {
            try { rec?.stop() } catch (e: Exception) { }
            rec?.release()
            try { enc?.stop() } catch (e: Exception) { }
            enc?.release()
            running = false
        }
    }
}
