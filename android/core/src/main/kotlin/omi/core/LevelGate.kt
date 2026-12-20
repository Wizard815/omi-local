package omi.core

/**
 * LevelGate is the phone mic's silence gate. The phone's own Opus encoder may
 * run at a fixed bitrate, so frame sizes say nothing; this gate looks at the
 * loudness of the microphone's samples instead. A batch is talk when one of
 * its 20 ms frames is well above the room's quiet level. The batch before
 * talk and [after] batches after it go too, so words aren't clipped.
 */
class LevelGate(private val after: Int = 2) {
    private var floor = -1.0 // the room's quiet level (RMS), learned slowly
    private var held: Batch? = null
    private var tail = 0
    var dropped = 0L
        private set

    /** The RMS of one frame of 16-bit samples. */
    fun level(pcm: ShortArray, n: Int = pcm.size): Double {
        if (n == 0) return 0.0
        var sum = 0.0
        for (i in 0 until n) { val v = pcm[i].toDouble(); sum += v * v }
        return Math.sqrt(sum / n)
    }

    /** True when a frame at this level is talk; it also learns the quiet level. */
    fun loud(rms: Double): Boolean {
        if (floor < 0) floor = rms
        // the floor falls fast and rises slowly, so speech doesn't become "quiet"
        floor = if (rms < floor) floor * 0.9 + rms * 0.1 else floor * 0.999 + rms * 0.001
        return rms > maxOf(floor * 3.0, 200.0)
    }

    /** The batches to keep: none, the batch, or the held one and the batch. */
    fun offer(b: Batch, talk: Boolean): List<Batch> = when {
        talk -> { tail = after; val out = listOfNotNull(held, b); held = null; out }
        tail > 0 -> { tail--; listOf(b) }
        else -> { if (held != null) dropped++; held = b; emptyList() }
    }

    fun reset() { if (held != null) dropped++; held = null; tail = 0 }
}
