package omi.app

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.view.View
import android.widget.RemoteViews
import org.json.JSONObject

/** One open to-do: Omi's own (kind "omi") or an ALLGlance task (kind "ag"). */
data class Todo(val kind: String, val id: String, val source: String, val text: String, val due: String)

/**
 * Todos is the phone's task list: Omi's to-dos not yet in ALLGlance, then
 * the person's open ALLGlance tasks (which include the ones Omi sent). Ticks
 * and new to-dos go to the Omi server, which passes them to ALLGlance.
 */
object Todos {
    class Result(val items: List<Todo>, val problem: String)

    private fun server(ctx: Context): Server { val s = Settings(ctx); return Server({ s.server }, { s.key }) }

    fun load(ctx: Context): Result {
        if (!Settings(ctx).paired) return Result(emptyList(), "Pair the app first")
        val out = mutableListOf<Todo>()
        var problem = ""
        try {
            val srv = server(ctx)
            val r = srv.call("GET", "/api/v1/actions?status=new")
            if (r.code == 200) {
                val a = JSONObject(r.body).getJSONArray("actions")
                for (i in 0 until a.length()) {
                    val j = a.getJSONObject(i)
                    out += Todo("omi", j.getLong("id").toString(), "", j.getString("text"), j.optString("due"))
                }
            } else problem = Server.error(r)
            val g = srv.call("GET", "/api/v1/allglance/tasks")
            if (g.code == 200) {
                val j = JSONObject(g.body)
                if (j.optString("error").isNotEmpty()) problem = j.getString("error")
                val t = j.getJSONArray("tasks")
                for (i in 0 until t.length()) {
                    val x = t.getJSONObject(i)
                    out += Todo("ag", x.getString("id"), x.getString("source"), x.getString("title"),
                        (x.optString("due_date").take(10) + " " + x.optString("start_time").takeIf { !x.optBoolean("all_day") && x.optString("due_date").isNotEmpty() }.orEmpty().let { if (it == "null") "" else it }).trim())
                }
            }
        } catch (e: Exception) {
            problem = "The Omi server isn't answering. Check the phone's connection."
        }
        // dated ones first, soonest first; then the rest
        return Result(out.sortedWith(compareBy({ it.due.isEmpty() }, { it.due })), problem)
    }

    /** Ticks one off; "" when it worked, else what went wrong. */
    fun done(ctx: Context, t: Todo): String = try {
        val r = if (t.kind == "omi") server(ctx).call("POST", "/api/v1/actions/${t.id}", """{"do":"done"}""".toByteArray())
        else server(ctx).call("POST", "/api/v1/allglance/tasks/${t.source}/${t.id}", """{"done":true}""".toByteArray())
        if (r.code == 200) { Reminders.sync(ctx); "" } else Server.error(r)
    } catch (e: Exception) { "The Omi server isn't answering." }

    /** Adds one typed on the phone; "" when it worked. */
    fun add(ctx: Context, text: String, due: String = ""): String = try {
        val body = JSONObject().put("text", text).put("due", due).toString().toByteArray()
        val r = server(ctx).call("POST", "/api/v1/todos", body)
        if (r.code == 200) {
            val s = Settings(ctx)
            s.lastTodo = maxOf(s.lastTodo, JSONObject(r.body).optLong("id")) // no "new to-do" note for your own
            Reminders.sync(ctx)
            ""
        } else Server.error(r)
    } catch (e: Exception) { "The Omi server isn't answering." }

    /** A phone notification for to-dos Omi heard since the last look. */
    fun notifyNew(ctx: Context) {
        val s = Settings(ctx)
        if (!s.paired) return
        val r = try { server(ctx).call("GET", "/api/v1/actions?status=new") } catch (e: Exception) { return }
        if (r.code != 200) return
        val a = JSONObject(r.body).getJSONArray("actions")
        var top = s.lastTodo
        val fresh = mutableListOf<String>()
        for (i in 0 until a.length()) {
            val j = a.getJSONObject(i)
            val id = j.getLong("id")
            if (id > s.lastTodo) fresh += j.getString("text")
            top = maxOf(top, id)
        }
        val first = s.lastTodo == 0L
        s.lastTodo = top
        if (first || fresh.isEmpty() || !s.todoNotes) return // the first look only learns what's there
        val nm = ctx.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "New to-dos", NotificationManager.IMPORTANCE_DEFAULT))
        val open = PendingIntent.getActivity(ctx, 3, Intent(ctx, MainActivity::class.java).putExtra("tab", 1), PendingIntent.FLAG_IMMUTABLE)
        val n = android.app.Notification.Builder(ctx, CHANNEL)
            .setContentTitle(if (fresh.size == 1) "Omi heard a to-do" else "Omi heard ${fresh.size} to-dos")
            .setContentText(fresh.joinToString(" · "))
            .setStyle(android.app.Notification.BigTextStyle().bigText(fresh.joinToString("\n")))
            .setSmallIcon(android.R.drawable.checkbox_on_background)
            .setContentIntent(open)
            .setAutoCancel(true)
            .build()
        nm.notify(2, n)
        TodoWidget.refresh(ctx)
    }

    const val CHANNEL = "todos"
}

/** The to-do widget: the first five open to-dos, each with a Done button. */
class TodoWidget : AppWidgetProvider() {
    override fun onUpdate(ctx: Context, mgr: AppWidgetManager, ids: IntArray) {
        val done = goAsync()
        Thread { try { draw(ctx, Todos.load(ctx)) } finally { done.finish() } }.start()
    }

    override fun onReceive(ctx: Context, intent: Intent) {
        if (intent.action != DONE) return super.onReceive(ctx, intent)
        val t = Todo(intent.getStringExtra("kind") ?: return, intent.getStringExtra("id") ?: return,
            intent.getStringExtra("source") ?: "", "", "")
        val done = goAsync()
        Thread {
            try {
                val err = Todos.done(ctx, t)
                draw(ctx, Todos.load(ctx), if (err.isEmpty()) "Done" else err)
            } finally { done.finish() }
        }.start()
    }

    companion object {
        const val DONE = "omi.todo.DONE"
        private val rows = listOf(R.id.t_row0, R.id.t_row1, R.id.t_row2, R.id.t_row3, R.id.t_row4)
        private val texts = listOf(R.id.t_text0, R.id.t_text1, R.id.t_text2, R.id.t_text3, R.id.t_text4)
        private val buttons = listOf(R.id.t_done0, R.id.t_done1, R.id.t_done2, R.id.t_done3, R.id.t_done4)

        fun refresh(ctx: Context) {
            val mgr = AppWidgetManager.getInstance(ctx)
            if (mgr.getAppWidgetIds(ComponentName(ctx, TodoWidget::class.java)).isEmpty()) return
            draw(ctx, Todos.load(ctx))
        }

        private fun draw(ctx: Context, r: Todos.Result, note: String = "") {
            val v = RemoteViews(ctx.packageName, R.layout.todo_widget)
            val head = when {
                note.isNotEmpty() -> note
                r.problem.isNotEmpty() && r.items.isEmpty() -> r.problem
                r.items.isEmpty() -> "Nothing to do"
                else -> "${r.items.size} to do"
            }
            v.setTextViewText(R.id.t_head, head)
            for (i in rows.indices) {
                val t = r.items.getOrNull(i)
                if (t == null) { v.setViewVisibility(rows[i], View.GONE); continue }
                v.setViewVisibility(rows[i], View.VISIBLE)
                v.setTextViewText(texts[i], t.text + if (t.due.isNotEmpty()) "  (${t.due})" else "")
                v.setContentDescription(buttons[i], "Done: ${t.text}")
                val tick = Intent(ctx, TodoWidget::class.java).setAction(DONE)
                    .putExtra("kind", t.kind).putExtra("id", t.id).putExtra("source", t.source)
                v.setOnClickPendingIntent(buttons[i], PendingIntent.getBroadcast(ctx, 100 + i, tick,
                    PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
            }
            val open = PendingIntent.getActivity(ctx, 4, Intent(ctx, MainActivity::class.java).putExtra("tab", 1), PendingIntent.FLAG_IMMUTABLE)
            v.setOnClickPendingIntent(R.id.t_head, open)
            AppWidgetManager.getInstance(ctx).updateAppWidget(ComponentName(ctx, TodoWidget::class.java), v)
        }
    }
}
