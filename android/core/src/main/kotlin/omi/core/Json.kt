package omi.core

/** Tiny JSON helpers, so core needs no libraries. */
object Json {
    fun str(s: String): String {
        val b = StringBuilder("\"")
        for (c in s) {
            when (c) {
                '"' -> b.append("\\\"")
                '\\' -> b.append("\\\\")
                '\n' -> b.append("\\n")
                '\r' -> b.append("\\r")
                '\t' -> b.append("\\t")
                else -> if (c < ' ') b.append(String.format("\\u%04x", c.code)) else b.append(c)
            }
        }
        return b.append('"').toString()
    }

    /** One event for POST /api/v1/events. */
    fun button(code: Int, at: Long) = """{"type":"button","code":$code,"at":$at}"""
    fun battery(level: Int) = """{"type":"battery","level":$level}"""
    fun info(name: String, model: String, firmware: String, codec: Int) =
        """{"type":"info","name":${str(name)},"model":${str(model)},"firmware":${str(firmware)},"codec":$codec}"""
    const val STOPPED = """{"type":"stopped"}"""

    fun events(device: String, events: List<String>) = """{"device":${str(device)},"events":[${events.joinToString(",")}]}"""
}
