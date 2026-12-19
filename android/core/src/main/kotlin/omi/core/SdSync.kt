package omi.core

import java.io.ByteArrayOutputStream
import java.util.UUID

/**
 * The stock CV1 firmware (3.0.21) keeps audio on its SD card while no phone
 * is connected: a ring of 444-byte records (UTC second + Opus frames). The
 * phone asks for what is unread, gets it as notifications on the control
 * characteristic, and spools the records for the server's /api/v1/sd.
 *
 * The pendant frees records as they reach the phone, so every record is
 * spooled straight away (in chunks of [perChunk]).
 */
object Sd {
    val SERVICE: UUID = UUID.fromString("30295780-4301-eabd-2904-2849adfeae43")
    val CONTROL: UUID = UUID.fromString("30295781-4301-eabd-2904-2849adfeae43")
    const val RECORD = 444

    const val CMD_STOP = 0x03
    const val CMD_INFO = 0x10
    const val CMD_READ = 0x11

    const val N_ACK = 0x01
    const val N_INFO = 0x02
    const val N_DATA = 0x03
    const val N_DONE = 0x04
    const val N_BEGIN = 0x05

    fun info() = byteArrayOf(CMD_INFO.toByte())
    fun read(seq: Long) = byteArrayOf(CMD_READ.toByte()) + be64(seq)
    fun stop() = byteArrayOf(CMD_STOP.toByte())

    fun be64(v: Long) = ByteArray(8) { i -> (v shr (56 - 8 * i)).toByte() }
    fun getBe(b: ByteArray, at: Int, n: Int): Long {
        var v = 0L
        for (i in 0 until n) v = (v shl 8) or (b[at + i].toLong() and 0xff)
        return v
    }
}

class SdSync(
    private val write: (ByteArray) -> Unit,
    private val put: (Batch) -> Unit,
    private val perChunk: Int = 64,
) {
    var codec = 21
    var unread = 0L
        private set
    var got = 0L
        private set
    var problem = ""
        private set
    var reading = false
        private set

    private var seq = 0L // ring number of the next record to arrive
    private var chunkSeq = 0L
    private var chunkCount = 0
    private val chunk = ByteArrayOutputStream()
    private val part = ByteArrayOutputStream()

    /** Asks the pendant what it has (after notifications are on). */
    fun start() {
        problem = ""
        write(Sd.info())
    }

    fun onNotify(v: ByteArray) {
        if (v.isEmpty()) return
        when (v[0].toInt() and 0xff) {
            Sd.N_INFO -> if (v.size >= 31) {
                val read = Sd.getBe(v, 1, 8)
                val wrote = Sd.getBe(v, 9, 8)
                val size = Sd.getBe(v, 29, 2).toInt()
                unread = maxOf(0L, wrote - read)
                if (size != Sd.RECORD) {
                    problem = "This pendant's SD records are $size bytes; Omi knows ${Sd.RECORD}"
                } else if (unread > 0 && !reading) {
                    reading = true
                    write(Sd.read(read))
                }
            }
            Sd.N_BEGIN -> if (v.size >= 9) {
                seq = Sd.getBe(v, 1, 8)
                part.reset()
                reading = true
            }
            Sd.N_DATA -> {
                part.write(v, 1, v.size - 1)
                val all = part.toByteArray()
                var at = 0
                while (all.size - at >= Sd.RECORD) {
                    add(all, at)
                    at += Sd.RECORD
                }
                part.reset()
                part.write(all, at, all.size - at)
            }
            Sd.N_DONE -> {
                cut()
                part.reset()
                reading = false
                unread = 0
                if (v.size >= 2 && v[1].toInt() != 0) problem = "The pendant stopped sending its SD card (code ${v[1]})"
            }
            Sd.N_ACK -> if (v.size >= 2 && v[1].toInt() != 0) {
                reading = false
                problem = "The pendant's SD card answered code ${v[1]}"
            }
        }
    }

    /** The pendant went away mid-read: keep what came. */
    fun lost() {
        cut()
        part.reset()
        reading = false
    }

    private fun add(b: ByteArray, at: Int) {
        if (chunkCount == 0) chunkSeq = seq
        chunk.write(b, at, Sd.RECORD)
        chunkCount++
        seq++
        got++
        if (chunkCount >= perChunk) cut()
    }

    private fun cut() {
        if (chunkCount == 0) return
        put(Batch(chunkSeq, 0, codec, chunk.toByteArray(), chunkCount))
        chunk.reset()
        chunkCount = 0
    }
}
