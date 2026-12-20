package omi.app

import android.app.AlarmManager
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.Build
import org.json.JSONObject
import java.time.LocalDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter

/**
 * Reminders: a to-do Omi heard with a time ("remind me to do the dishes tonight"
 * comes back with due "2026-12-19 19:00") rings on this phone at that time, even
 * offline. The same item is on the ALLGlance calendar, where Home Assistant can
 * remind the house too. Timed ALLGlance tasks from anywhere else ring here too.
 * Done, dismissed or moved to-dos lose or move their alarm on the next sync.
 */
object Reminders {
    private val fmt: DateTimeFormatter = DateTimeFormatter.ofPattern("yyyy-MM-dd HH:mm")

    /** When a due string carries a time: epoch ms in the phone's zone, else null. */
    fun at(due: String, zone: ZoneId = ZoneId.systemDefault()): Long? = try {
        if (!Regex("""^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$""").matches(due.trim())) null
        else LocalDateTime.parse(due.trim(), fmt).atZone(zone).toInstant().toEpochMilli()
    } catch (e: Exception) { null }

    /** One alarm: Omi's own to-do ("omi:12") or an ALLGlance task ("ag:dayglance:abc"). */
    data class Alarm(val key: String, val at: Long, val text: String)

    /**
     * Fetches Omi's to-dos and the ALLGlance tasks, then sets, moves or cancels
     * each alarm. ALLGlance tasks with a time ring too, wherever they came from
     * (Home Assistant, a kiosk, ALLGlance's page), when "Ring for ALLGlance" is on.
     * A task moved or ticked off over there moves or drops its alarm here. Never throws.
     */
    fun sync(ctx: Context) {
        val s = Settings(ctx)
        if (!s.paired) return
        val srv = Server({ s.server }, { s.key })
        val now = System.currentTimeMillis()
        val want = mutableMapOf<String, Alarm>()
        val linked = mutableSetOf<String>() // ALLGlance tasks an Omi to-do already rings for
        try {
            val r = srv.call("GET", "/api/v1/actions")
            if (r.code != 200) return // can't tell what's wanted: leave the alarms as they are
            val a = JSONObject(r.body).getJSONArray("actions")
            for (i in 0 until a.length()) {
                val j = a.getJSONObject(i)
                val ref = j.optString("ref")
                if (ref.isNotEmpty()) linked += ref
                val status = j.optString("status")
                if (status != "new" && status != "added") continue
                val t = at(j.optString("due")) ?: continue
                if (t > now - 60_000) want["omi:" + j.getLong("id")] = Alarm("omi:" + j.getLong("id"), t, j.getString("text"))
            }
            if (s.ringAllglance) {
                val g = srv.call("GET", "/api/v1/allglance/tasks")
                val tasks = if (g.code == 200) JSONObject(g.body).optJSONArray("tasks") else null
                if (tasks == null) { // ALLGlance didn't answer: keep its alarms as they were
                    for (k in s.reminderKeys) if (k.startsWith("ag:")) s.reminderAlarm(k)?.let { if (it.at > now - 60_000) want[k] = it }
                } else for (i in 0 until tasks.length()) {
                    val x = tasks.getJSONObject(i)
                    val ref = x.optString("source") + ":" + x.optString("id")
                    if (ref in linked || x.optBoolean("completed") || x.optBoolean("all_day")) continue
                    val t = at(x.optString("due_date").take(10) + " " + x.optString("start_time")) ?: continue
                    if (t > now - 60_000) want["ag:$ref"] = Alarm("ag:$ref", t, x.optString("title"))
                }
            }
        } catch (e: Exception) { return }
        val am = ctx.getSystemService(AlarmManager::class.java)
        for (k in s.reminderKeys - want.keys) am.cancel(pending(ctx, k, ""))
        for (v in want.values) {
            val pi = pending(ctx, v.key, v.text)
            val exact = Build.VERSION.SDK_INT < 31 || am.canScheduleExactAlarms()
            if (exact) am.setExactAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, v.at, pi)
            else am.setAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, v.at, pi)
        }
        s.saveReminders(want.values)
    }

    private fun code(key: String) = REQ + (key.hashCode() and 0xFFFFF)

    private fun pending(ctx: Context, key: String, text: String): PendingIntent =
        PendingIntent.getBroadcast(ctx, code(key),
            Intent(ctx, ReminderReceiver::class.java).setAction(RING).putExtra("key", key).putExtra("text", text),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)

    fun ring(ctx: Context, key: String, text: String) {
        val nm = ctx.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "Reminders", NotificationManager.IMPORTANCE_HIGH))
        val open = PendingIntent.getActivity(ctx, 5, Intent(ctx, MainActivity::class.java).putExtra("tab", 1), PendingIntent.FLAG_IMMUTABLE)
        val done = PendingIntent.getBroadcast(ctx, code(key) + DONE_OFFSET,
            Intent(ctx, ReminderReceiver::class.java).setAction(DONE).putExtra("key", key),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val n = android.app.Notification.Builder(ctx, CHANNEL)
            .setContentTitle("Reminder")
            .setContentText(text)
            .setStyle(android.app.Notification.BigTextStyle().bigText(text))
            .setSmallIcon(android.R.drawable.ic_popup_reminder)
            .setCategory(android.app.Notification.CATEGORY_REMINDER)
            .setContentIntent(open)
            .addAction(android.app.Notification.Action.Builder(null, "Done", done).build())
            .setAutoCancel(true)
            .build()
        nm.notify(note(key), n)
    }

    const val CHANNEL = "reminders"
    const val RING = "omi.reminder.RING"
    const val DONE = "omi.reminder.DONE"
    private const val REQ = 0x1000000
    private const val DONE_OFFSET = 0x200000
    fun note(key: String) = 0x2000000 + (key.hashCode() and 0xFFFFF)

    /** The Todo a key stands for, to tick it off from the notification. */
    fun todo(key: String): Todo? = when {
        key.startsWith("omi:") -> Todo("omi", key.removePrefix("omi:"), "", "", "")
        key.startsWith("ag:") -> key.removePrefix("ag:").split(":", limit = 2).takeIf { it.size == 2 }?.let { Todo("ag", it[1], it[0], "", "") }
        else -> null
    }
}

/** Rings a reminder, or ticks it off from the notification's Done button. */
class ReminderReceiver : BroadcastReceiver() {
    override fun onReceive(ctx: Context, intent: Intent) {
        val key = intent.getStringExtra("key").orEmpty()
        val todo = Reminders.todo(key) ?: return
        when (intent.action) {
            Reminders.RING -> Reminders.ring(ctx, key, intent.getStringExtra("text").orEmpty().ifEmpty { "Something you asked Omi to remind you of" })
            Reminders.DONE -> {
                ctx.getSystemService(NotificationManager::class.java).cancel(Reminders.note(key))
                val done = goAsync()
                Thread {
                    try { Todos.done(ctx, todo); TodoWidget.refresh(ctx) } finally { done.finish() }
                }.start()
            }
        }
    }
}
