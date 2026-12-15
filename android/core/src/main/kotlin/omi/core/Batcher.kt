package omi.core

import java.io.ByteArrayOutputStream

/** One upload: raw packets, each a 2-byte little-endian length and the bytes. */
class Batch(val seq: Long, val start: Long, val codec: Int, val body: ByteArray, val packets: Int)

/**
 * Batcher gathers the pendant's audio notifications and cuts a batch every
 * [everyMs] (or when it reaches [maxBytes]). The batch's start is the phone
 * time the first packet came; the server keeps its own clock from there.
 */
class Batcher(
    private val nextSeq: () -> Long,
    private val everyMs: Long = 2000,
    private val maxBytes: Int = 64 * 1024,
) {
    private var buf = ByteArrayOutputStream()
    private var start = 0L
    private var count = 0
    var codec = 21

    /** Adds a packet that came at [now]; returns a batch when one is due. */
    @Synchronized
    fun add(packet: ByteArray, now: Long): Batch? {
        if (packet.isEmpty() || packet.size > 512) return null
        if (count == 0) start = now
        buf.write(packet.size and 0xff)
        buf.write((packet.size shr 8) and 0xff)
        buf.write(packet)
        count++
        return if (now - start >= everyMs || buf.size() >= maxBytes) cut() else null
    }

    /** Cuts what is waiting (the pendant went away, or the app is closing). */
    @Synchronized
    fun cut(): Batch? {
        if (count == 0) return null
        val b = Batch(nextSeq(), start, codec, buf.toByteArray(), count)
        buf = ByteArrayOutputStream()
        count = 0
        return b
    }
}
