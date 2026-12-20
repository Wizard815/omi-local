package omi.app

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** Picks the pendant up again after the phone restarts, if it was listening, and sets the reminder alarms again (a restart clears them). */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(ctx: Context, intent: Intent) {
        if (intent.action != Intent.ACTION_BOOT_COMPLETED) return
        val s = Settings(ctx)
        if (s.paired && s.pendant.isNotEmpty() && s.listening) PendantService.start(ctx)
        if (s.paired) {
            val done = goAsync()
            Thread { try { Reminders.sync(ctx) } finally { done.finish() } }.start()
        }
    }
}
