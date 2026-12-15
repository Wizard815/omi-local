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
        }, { "omi pendant" })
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
        val up = Uploader(s, { _, _, _ -> Reply(401, "") }, { "p" })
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
}
