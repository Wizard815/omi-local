package omi.core

import java.io.File

/**
 * Spool keeps batches on the phone until the server has them, so nothing is
 * lost on the road. One file per batch, named seq_start_codec.bin, sent oldest
 * first. When it grows past [maxBytes] the oldest batches go first.
 */
class Spool(private val dir: File, private val maxBytes: Long = 500L * 1024 * 1024) {
    init {
        dir.mkdirs()
    }

    @Synchronized
    fun put(b: Batch) {
        val tmp = File(dir, "${b.seq}.tmp")
        tmp.writeBytes(b.body)
        tmp.renameTo(File(dir, "${b.seq}_${b.start}_${b.codec}.bin"))
        trim()
    }

    /** Batches waiting, oldest first. */
    @Synchronized
    fun waiting(): List<Batch> = files().mapNotNull { read(it) }

    @Synchronized
    fun oldest(): Batch? = files().firstOrNull()?.let { read(it) }

    @Synchronized
    fun remove(seq: Long) {
        files().filter { it.name.startsWith("${seq}_") }.forEach { it.delete() }
    }

    @Synchronized
    fun bytes(): Long = files().sumOf { it.length() }

    @Synchronized
    fun count(): Int = files().size

    private fun files(): List<File> =
        (dir.listFiles { f -> f.name.endsWith(".bin") } ?: emptyArray())
            .sortedBy { it.name.substringBefore('_').toLongOrNull() ?: Long.MAX_VALUE }

    private fun read(f: File): Batch? {
        val p = f.name.removeSuffix(".bin").split('_')
        if (p.size != 3) return null
        val seq = p[0].toLongOrNull() ?: return null
        val body = try { f.readBytes() } catch (e: Exception) { return null }
        return Batch(seq, p[1].toLongOrNull() ?: 0, p[2].toIntOrNull() ?: 21, body, -1)
    }

    private fun trim() {
        var total = bytes()
        for (f in files()) {
            if (total <= maxBytes) break
            total -= f.length()
            f.delete()
        }
    }
}
