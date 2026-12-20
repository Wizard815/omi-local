package omi.app

import android.content.Context

/** What the app remembers: the server, its device key, the chosen pendant. */
class Settings(ctx: Context) {
    private val p = ctx.getSharedPreferences("omi", Context.MODE_PRIVATE)

    var server: String
        get() = p.getString("server", "") ?: ""
        set(v) = p.edit().putString("server", v.trim().trimEnd('/')).apply()
    var key: String
        get() = p.getString("key", "") ?: ""
        set(v) = p.edit().putString("key", v).apply()
    var person: String
        get() = p.getString("person", "") ?: ""
        set(v) = p.edit().putString("person", v).apply()
    var pendant: String // Bluetooth address
        get() = p.getString("pendant", "") ?: ""
        set(v) = p.edit().putString("pendant", v).apply()
    var pendantName: String
        get() = p.getString("pendant_name", "") ?: ""
        set(v) = p.edit().putString("pendant_name", v).apply()
    var listening: Boolean
        get() = p.getBoolean("listening", true)
        set(v) = p.edit().putBoolean("listening", v).apply()
    var phoneName: String
        get() = p.getString("phone_name", "") ?: ""
        set(v) = p.edit().putString("phone_name", v).apply()
    var phoneMic: Boolean // record with the phone's mic while the pendant is away
        get() = p.getBoolean("phone_mic", false)
        set(v) = p.edit().putBoolean("phone_mic", v).apply()
    var lastTodo: Long // newest to-do already noticed
        get() = p.getLong("last_todo", 0)
        set(v) = p.edit().putLong("last_todo", v).apply()
    var ringAllglance: Boolean // timed ALLGlance tasks from anywhere ring on this phone too
        get() = p.getBoolean("ring_allglance", true)
        set(v) = p.edit().putBoolean("ring_allglance", v).apply()
    /** The alarms set now (key -> time and words), kept so a reboot or a down ALLGlance doesn't lose them. */
    val reminderKeys: Set<String>
        get() = reminders().keys
    fun reminderAlarm(key: String): Reminders.Alarm? = reminders()[key]
    private fun reminders(): Map<String, Reminders.Alarm> = try {
        val o = org.json.JSONObject(p.getString("reminders", "{}") ?: "{}")
        o.keys().asSequence().associateWith { k -> o.getJSONObject(k).let { Reminders.Alarm(k, it.getLong("at"), it.optString("text")) } }
    } catch (e: Exception) { emptyMap() }
    fun saveReminders(list: Collection<Reminders.Alarm>) {
        val o = org.json.JSONObject()
        for (a in list) o.put(a.key, org.json.JSONObject().put("at", a.at).put("text", a.text))
        p.edit().putString("reminders", o.toString()).apply()
    }
    var todoNotes: Boolean // a notification when Omi hears a to-do
        get() = p.getBoolean("todo_notes", true)
        set(v) = p.edit().putBoolean("todo_notes", v).apply()
    var skipSilence: Boolean // keep room noise on the phone (saves mobile data)
        get() = p.getBoolean("skip_silence", true)
        set(v) = p.edit().putBoolean("skip_silence", v).apply()
    var wifiOnly: Boolean // on mobile data, audio waits on the phone for Wi-Fi (questions still go)
        get() = p.getBoolean("wifi_only", true)
        set(v) = p.edit().putBoolean("wifi_only", v).apply()
    var speakAnswers: Boolean
        get() = p.getBoolean("speak", true)
        set(v) = p.edit().putBoolean("speak", v).apply()
    // Pendant settings: -1 / unset means "leave the pendant's own".
    var muted: Boolean
        get() = p.getBoolean("muted", false)
        set(v) = p.edit().putBoolean("muted", v).apply()
    var light: Int
        get() = p.getInt("light", -1)
        set(v) = p.edit().putInt("light", v).apply()
    var gain: Int
        get() = p.getInt("gain", -1)
        set(v) = p.edit().putInt("gain", v).apply()
    var buzz: Boolean
        get() = p.getBoolean("buzz", true)
        set(v) = p.edit().putBoolean("buzz", v).apply()
    var pausedLight: Int
        get() = p.getInt("paused_light", 5)
        set(v) = p.edit().putInt("paused_light", v).apply()
    var doubleTap: String // "pause" or "moment", from the server
        get() = p.getString("double_tap", "pause") ?: "pause"
        set(v) = p.edit().putString("double_tap", v).apply()
    var lastAsk: Long
        get() = p.getLong("last_ask", 0)
        set(v) = p.edit().putLong("last_ask", v).apply()

    /** The batch counter survives restarts: the server skips numbers it has seen. */
    @Synchronized
    fun nextSeq(): Long {
        val n = maxOf(p.getLong("seq", 0) + 1, System.currentTimeMillis())
        p.edit().putLong("seq", n).commit()
        return n
    }

    val paired get() = server.isNotEmpty() && key.isNotEmpty()

    /** The device id the server knows this pendant by. */
    val deviceId get() = if (pendant.isEmpty()) "" else "omi-" + pendant.replace(":", "").lowercase()
}
