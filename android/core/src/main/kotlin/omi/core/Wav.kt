package omi.core

/** WAV files and the end of a spoken question, for the phone's own microphone. */
object Wav {
    /** 16-bit mono PCM as a WAV file. */
    fun of(pcm: ShortArray, rate: Int): ByteArray {
        val data = pcm.size * 2
        val out = ByteArray(44 + data)
        fun str(at: Int, s: String) = s.forEachIndexed { i, c -> out[at + i] = c.code.toByte() }
        fun i32(at: Int, v: Int) { for (k in 0..3) out[at + k] = (v shr (8 * k)).toByte() }
        fun i16(at: Int, v: Int) { out[at] = v.toByte(); out[at + 1] = (v shr 8).toByte() }
        str(0, "RIFF"); i32(4, 36 + data); str(8, "WAVE"); str(12, "fmt ")
        i32(16, 16); i16(20, 1); i16(22, 1); i32(24, rate); i32(28, rate * 2); i16(32, 2); i16(34, 16)
        str(36, "data"); i32(40, data)
        for (i in pcm.indices) i16(44 + 2 * i, pcm[i].toInt())
        return out
    }

    fun rms(buf: ShortArray, n: Int): Double {
        if (n <= 0) return 0.0
        var s = 0.0
        for (i in 0 until n) s += buf[i].toDouble() * buf[i]
        return Math.sqrt(s / n)
    }

    /**
     * Ender watches 100 ms blocks: once speech has started, 1.5 s of quiet
     * ends the question; nothing said in 8 s ends it too. Like the server's.
     */
    class Ender(private val blockMs: Int = 100) {
        private var blocks = 0
        private var lastVoice = -1
        private var floor = Double.MAX_VALUE
        var heard = false
            private set

        /** Adds a block; true when the question is over. */
        fun add(buf: ShortArray, n: Int): Boolean {
            val level = rms(buf, n)
            floor = minOf(floor, maxOf(level, 1.0))
            if (level > maxOf(300.0, 3 * floor)) { heard = true; lastVoice = blocks }
            blocks++
            return if (!heard) blocks * blockMs >= 8000 else (blocks - 1 - lastVoice) * blockMs >= 1500
        }
    }
}
