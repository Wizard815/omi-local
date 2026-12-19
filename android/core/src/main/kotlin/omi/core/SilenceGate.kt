package omi.core

/**
 * SilenceGate keeps mobile data for talk: batches that are only room noise
 * stay on the phone and are dropped. The pendant's Opus is variable bitrate,
 * so quiet frames come out smaller than speech; the gate learns the room's
 * quiet frame size and lets a batch through when enough frames are bigger.
 * One quiet batch before speech and [after] quiet batches after it go too,
 * so words aren't clipped.
 */
class SilenceGate(
    private val minLoud: Double = 0.05, // share of loud frames that makes a batch talk
    private val after: Int = 2,
) {
    private val sizes = ArrayDeque<Int>() // recent frame sizes, for the quiet floor
    private var held: Batch? = null
    private var tail = 0
    var dropped = 0L
        private set

    /** The batches to keep, in order (none, the batch, or the held one and the batch). */
    fun offer(b: Batch): List<Batch> {
        val frames = frameSizes(b.body)
        if (frames.isEmpty()) return listOf(b)
        // Learn the room first and send everything meanwhile. Learning isn't talk,
        // so it doesn't start the after-talk countdown.
        val learning = sizes.size < 150
        frames.forEach { sizes.addLast(it); if (sizes.size > 1500) sizes.removeFirst() } // about 30 s
        if (learning) { val out = listOfNotNull(held, b); held = null; return out }
        val floor = sizes.sorted()[sizes.size / 10]
        val loud = frames.count { it > floor * 1.6 + 6 }
        val talk = loud >= frames.size * minLoud
        return when {
            talk -> { tail = after; val out = listOfNotNull(held, b); held = null; out }
            tail > 0 -> { tail--; listOf(b) }
            else -> { if (held != null) dropped++; held = b; emptyList() }
        }
    }

    /** Whatever is held when the pendant goes away is quiet: let it go. */
    fun reset() { if (held != null) dropped++; held = null; tail = 0 }

    companion object {
        /** Sizes of the packets in a batch body (2-byte little-endian length, then bytes). */
        fun frameSizes(body: ByteArray): List<Int> {
            val out = mutableListOf<Int>()
            var at = 0
            while (at + 2 <= body.size) {
                val n = (body[at].toInt() and 0xff) or ((body[at + 1].toInt() and 0xff) shl 8)
                at += 2 + n
                if (at > body.size) break
                out += n - 3 // the 3-byte packet header isn't audio
            }
            return out
        }
    }
}
