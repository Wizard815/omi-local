package omi.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.nio.file.Files

class CoreTest {
    private var seq = 0L
    private fun batcher() = Batcher({ ++seq }, everyMs = 1000)

    @Test fun batcherCutsByTimeAndFramesPackets() {
        val b = batcher()
        assertNull(b.add(byteArrayOf(1, 2, 3), 1000))
        assertNull(b.add(byteArrayOf(4), 1500))
        val out = b.add(byteArrayOf(5, 6), 2000)!!
        assertEquals(1L, out.seq)
        assertEquals(1000L, out.start)
        assertEquals(3, out.packets)
        assertEquals(listOf<Byte>(3, 0, 1, 2, 3, 1, 0, 4, 2, 0, 5, 6), out.body.toList())
        assertNull(b.cut())
    }

    @Test fun spoolKeepsOrderAndTrims() {
        val dir = Files.createTempDirectory("spool").toFile()
        val s = Spool(dir, maxBytes = 25)
        for (i in 1..3L) s.put(Batch(i, 1000 * i, 21, ByteArray(10), 1))
        assertEquals(2, s.count()) // the oldest went to stay under 25 bytes
        assertEquals(2L, s.oldest()!!.seq)
        s.remove(2)
        assertEquals(3L, s.oldest()!!.seq)
        assertEquals(3000L, s.oldest()!!.start)
    }

    @Test fun uploaderKeepsWhatTheServerDidNotTake() {
        val dir = Files.createTempDirectory("spool").toFile()
        val s = Spool(dir)
        for (i in 1..3L) s.put(Batch(i, i, 21, byteArrayOf(1, 0, 9), 1))
        val paths = mutableListOf<String>()
        var down = true
        val up = Uploader(s, { p, _, _ ->
            if (down) throw java.io.IOException("no route")
            paths += p
            if (p.contains("seq=2")) Reply(400, "bad") else Reply(200, "{}")
        }, device = { "omi pendant" })
        assertTrue(!up.round())
        assertEquals(3, s.count())
        down = false
        assertTrue(up.round())
        assertEquals(0, s.count())
        assertEquals(2L, up.sent)
        assertTrue(paths[0].startsWith("/api/v1/audio?device=omi+pendant&seq=1&start=1&codec=21"))
    }

    @Test fun uploaderStopsOnUnknownKey() {
        val s = Spool(Files.createTempDirectory("spool").toFile())
        s.put(Batch(1, 1, 21, byteArrayOf(1, 0, 9), 1))
        val up = Uploader(s, { _, _, _ -> Reply(401, "") }, device = { "p" })
        assertTrue(!up.round())
        assertEquals(1, s.count())
        assertTrue(up.lastError.contains("Pair"))
    }

    @Test fun protoAndJson() {
        assertEquals(listOf<Byte>(0x10, 0x32, 0x54, 0x76), Proto.timeSync(0x76543210).toList())
        assertEquals(3, Proto.buttonCode(byteArrayOf(3, 0, 0, 0)))
        assertEquals("""{"device":"a\"b","events":[{"type":"battery","level":5}]}""", Json.events("a\"b", listOf(Json.battery(5))))
    }

    @Test fun pendantSettingsStayInRange() {
        assertEquals(100, Proto.byteValue(Proto.light(250)))
        assertEquals(0, Proto.byteValue(Proto.light(-3)))
        assertEquals(8, Proto.byteValue(Proto.gain(12)))
        assertEquals(1, Proto.byteValue(Proto.mute(true)))
        assertEquals(2, Proto.byteValue(Proto.buzz(300)))
        assertEquals(-1, Proto.byteValue(ByteArray(0)))
    }

    @Test fun wavAndQuestionEnd() {
        val w = Wav.of(shortArrayOf(1, -1), 16000)
        assertEquals(48, w.size)
        assertEquals("RIFF", String(w, 0, 4))
        val loud = ShortArray(1600) { if (it % 2 == 0) 3000 else -3000 }
        val quiet = ShortArray(1600) { 20 }
        val e = Wav.Ender()
        assertTrue(!e.add(quiet, 1600))
        repeat(10) { assertTrue(!e.add(loud, 1600)) }
        repeat(14) { assertTrue(!e.add(quiet, 1600)) }
        assertTrue(e.add(quiet, 1600)) // 1.5 s of quiet after speech
        val silent = Wav.Ender()
        var ended = false
        repeat(80) { ended = silent.add(quiet, 1600) }
        assertTrue(ended && !silent.heard)
    }

    @Test fun sdSyncAsksReadsAndSpoolsWholeRecords() {
        val writes = mutableListOf<ByteArray>()
        val out = mutableListOf<Batch>()
        val sd = SdSync({ writes += it }, { out += it }, perChunk = 2)
        sd.start()
        assertEquals(listOf<Byte>(0x10), writes[0].toList())
        // info: read 7, write 10, capacity, dropped, record size 444
        val info = ByteArray(31)
        info[0] = 0x02
        Sd.be64(7).copyInto(info, 1)
        Sd.be64(10).copyInto(info, 9)
        info[29] = (444 shr 8).toByte(); info[30] = (444 and 0xff).toByte()
        sd.onNotify(info)
        assertEquals(3L, sd.unread)
        assertEquals((listOf<Byte>(0x11) + Sd.be64(7).toList()), writes[1].toList())
        val begin = ByteArray(13); begin[0] = 0x05; Sd.be64(7).copyInto(begin, 1)
        sd.onNotify(begin)
        // three records split across notifications of 200 bytes
        val all = ByteArray(3 * 444) { (it % 251).toByte() }
        var at = 0
        while (at < all.size) {
            val n = minOf(200, all.size - at)
            sd.onNotify(byteArrayOf(0x03) + all.copyOfRange(at, at + n))
            at += n
        }
        assertEquals(1, out.size) // two records cut a chunk
        assertEquals(7L, out[0].seq)
        assertEquals(888, out[0].body.size)
        val done = ByteArray(10); done[0] = 0x04
        sd.onNotify(done)
        assertEquals(2, out.size)
        assertEquals(9L, out[1].seq)
        assertEquals(all.copyOfRange(888, 1332).toList(), out[1].body.toList())
        assertEquals(3L, sd.got)
        assertEquals("", sd.problem)
    }

    private fun batchOf(seq: Long, sizes: List<Int>): Batch {
        val out = java.io.ByteArrayOutputStream()
        for (n in sizes) { out.write((n + 3) and 0xff); out.write(((n + 3) shr 8) and 0xff); out.write(ByteArray(n + 3)) }
        return Batch(seq, seq * 2000, 21, out.toByteArray(), sizes.size)
    }

    @Test fun silenceGateDropsQuietButKeepsTheEdgesOfTalk() {
        val g = SilenceGate()
        var seq = 0L
        val quiet = List(100) { 12 + it % 3 }
        val talk = List(100) { if (it % 2 == 0) 70 else 13 }
        repeat(2) { assertEquals(1, g.offer(batchOf(++seq, quiet)).size) } // still learning the room
        repeat(5) { assertEquals(0, g.offer(batchOf(++seq, quiet)).size) } // quiet: dropped
        val out = g.offer(batchOf(++seq, talk))
        assertEquals(listOf(7L, 8L), out.map { it.seq }) // the quiet batch before talk goes too
        assertEquals(1, g.offer(batchOf(++seq, quiet)).size) // and two after
        assertEquals(1, g.offer(batchOf(++seq, quiet)).size)
        assertEquals(0, g.offer(batchOf(++seq, quiet)).size)
        assertTrue(g.dropped >= 4)
    }

    @Test fun levelGateSendsTalkAndItsEdgesOnly() {
        val g = LevelGate()
        val quiet = ShortArray(320) { (if (it % 2 == 0) 40 else -40).toShort() }
        val talk = ShortArray(320) { (if (it % 2 == 0) 4000 else -4000).toShort() }
        repeat(50) { assertEquals(false, g.loud(g.level(quiet))) }
        assertEquals(true, g.loud(g.level(talk)))
        val b = { n: Long -> Batch(n, n * 2000, 21, ByteArray(4), 1) }
        assertEquals(0, g.offer(b(1), false).size)
        assertEquals(0, g.offer(b(2), false).size)
        assertEquals(listOf(2L, 3L), g.offer(b(3), true).map { it.seq })
        assertEquals(1, g.offer(b(4), false).size)
        assertEquals(1, g.offer(b(5), false).size)
        assertEquals(0, g.offer(b(6), false).size)
        assertEquals(1L, g.dropped)
    }
}
