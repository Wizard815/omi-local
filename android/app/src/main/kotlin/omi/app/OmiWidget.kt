package omi.app

import android.app.PendingIntent
import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.widget.RemoteViews
import org.json.JSONObject

/**
 * The home screen widget: today at a glance from GET /api/v1/glance (the
 * day's title, conversations, the next to-do and plan), the pendant's state,
 * and a Mark button that starts or ends a marked talk.
 */
class OmiWidget : AppWidgetProvider() {

    override fun onUpdate(ctx: Context, mgr: AppWidgetManager, ids: IntArray) {
        val done = goAsync()
        Thread { try { draw(ctx, fetch(ctx)) } finally { done.finish() } }.start()
    }

    override fun onReceive(ctx: Context, intent: Intent) {
        if (intent.action != MARK) return super.onReceive(ctx, intent)
        val done = goAsync()
        Thread {
            try {
                val s = Settings(ctx)
                val note = if (!s.paired) "Pair the app first" else try {
                    val r = Server({ s.server }, { s.key }).call("POST", "/api/v1/mark", ByteArray(0))
                    if (r.code != 200) Server.error(r)
                    else if (JSONObject(r.body).optBoolean("marked")) "Marked talk started" else "Marked talk ended"
                } catch (e: Exception) { "The Omi server isn't answering" }
                draw(ctx, fetch(ctx), note)
            } finally { done.finish() }
        }.start()
    }

    companion object {
        const val MARK = "omi.widget.MARK"

        /** Redraws every Omi widget (called by the service about once a minute). */
        fun refresh(ctx: Context) {
            val mgr = AppWidgetManager.getInstance(ctx)
            if (mgr.getAppWidgetIds(ComponentName(ctx, OmiWidget::class.java)).isEmpty()) return
            draw(ctx, fetch(ctx))
        }

        private fun fetch(ctx: Context): JSONObject? {
            val s = Settings(ctx)
            if (!s.paired) return null
            return try {
                val r = Server({ s.server }, { s.key }).call("GET", "/api/v1/glance")
                if (r.code == 200) JSONObject(r.body) else null
            } catch (e: Exception) { null }
        }

        private fun draw(ctx: Context, g: JSONObject?, note: String = "") {
            val st = AppState.status.value
            val v = RemoteViews(ctx.packageName, R.layout.widget)
            val pendant = when {
                !Settings(ctx).paired -> "Not paired"
                st.connected && st.muted -> "Pendant muted"
                st.connected -> "Listening" + if (st.battery >= 0) " · ${st.battery}%" else ""
                else -> "Pendant not connected"
            }
            v.setTextViewText(R.id.w_status, pendant)
            if (g == null) {
                v.setTextViewText(R.id.w_title, if (Settings(ctx).paired) "Omi isn't answering" else "Open Omi to pair")
                v.setTextViewText(R.id.w_line1, "")
                v.setTextViewText(R.id.w_line2, note)
            } else {
                val marked = g.optBoolean("marked")
                v.setTextViewText(R.id.w_title, g.optString("day_title").ifEmpty { g.optString("last_title").ifEmpty { "Nothing summed up yet today" } })
                v.setTextViewText(R.id.w_line1, "${g.optInt("conversations")} conversations · ${g.optInt("todos")} to do" + if (marked) " · marked talk on" else "")
                val next = listOf(g.optString("next_event").let { if (it.isEmpty()) "" else "Next: $it" },
                    g.optString("next_todo").let { if (it.isEmpty()) "" else "To do: $it" }).filter { it.isNotEmpty() }
                v.setTextViewText(R.id.w_line2, note.ifEmpty { next.joinToString("\n") })
                v.setTextViewText(R.id.w_mark, if (marked) "End mark" else "Mark")
            }
            val open = PendingIntent.getActivity(ctx, 0, Intent(ctx, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
            v.setOnClickPendingIntent(R.id.w_root, open)
            val mark = PendingIntent.getBroadcast(ctx, 1, Intent(ctx, OmiWidget::class.java).setAction(MARK), PendingIntent.FLAG_IMMUTABLE)
            v.setOnClickPendingIntent(R.id.w_mark, mark)
            val mgr = AppWidgetManager.getInstance(ctx)
            mgr.updateAppWidget(ComponentName(ctx, OmiWidget::class.java), v)
        }
    }
}
