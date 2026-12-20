package omi.core

/** What the server said to one upload. */
data class Reply(val code: Int, val body: String)

/** The HTTP side, swapped in tests. Throws on a network failure. */
fun interface Poster {
    fun post(path: String, body: ByteArray, contentType: String): Reply
}

/**
 * Uploader sends the spool oldest first. A batch leaves the spool only when
 * the server took it (200) or can never take it (400, 409, 413: a bad batch
 * would block the queue forever). A 401 or a network failure stops the round
 * and keeps everything for the next one.
 */
class Uploader(
    private val spool: Spool,
    private val poster: Poster,
    private val kind: String = "audio", // "sd" for SD card records
    private val device: () -> String,
) {
    var lastError: String = ""
        private set
    var sent: Long = 0
        private set

    /** Sends what it can; returns true when the spool is empty. */
    fun round(): Boolean {
        while (true) {
            val b = spool.oldest() ?: return true
            val path = "/api/v1/$kind?device=${enc(device())}&seq=${b.seq}&start=${b.start}&codec=${b.codec}"
            val r = try {
                poster.post(path, b.body, "application/octet-stream")
            } catch (e: Exception) {
                lastError = "Omi server isn't answering: ${e.message}"
                return false
            }
            when (r.code) {
                200 -> { spool.remove(b.seq); sent++; lastError = "" }
                400, 409, 413 -> { spool.remove(b.seq); lastError = "The server refused a batch: ${r.body.take(200)}" }
                401 -> { lastError = "The server doesn't know this phone any more. Pair it again"; return false }
                else -> { lastError = "The server said ${r.code}"; return false }
            }
        }
    }

    private fun enc(s: String) = java.net.URLEncoder.encode(s, "UTF-8")
}
