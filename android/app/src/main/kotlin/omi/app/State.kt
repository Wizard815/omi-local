package omi.app

import kotlinx.coroutines.flow.MutableStateFlow

/** What the screen shows; the service writes it. */
data class Status(
    val pendant: String = "Not connected",
    val connected: Boolean = false,
    val battery: Int = -1,
    val codec: Int = 0,
    val firmware: String = "",
    val packets: Long = 0,
    val waiting: Int = 0,
    val sent: Long = 0,
    val sdUnread: Long = 0, // SD card records the pendant still holds
    val sdGot: Long = 0, // SD card records read this session
    val sdWaiting: Int = 0, // SD card chunks waiting on the phone
    val skipped: Long = 0, // quiet batches not sent
    val phoneMic: Boolean = false, // the phone's mic is recording
    val visible: Boolean = false, // the Omi screen is open: poll fast
    val problem: String = "",
    val live: List<String> = emptyList(),
    val answer: String = "",
    val muted: Boolean = false,
    val light: Int = -1, // as the pendant reported it
    val gain: Int = -1,
    val marked: Boolean = false,
    val hasSettings: Boolean = false, // the firmware offers mute/light/gain
    val hasHaptic: Boolean = false,
    val found: List<Pair<String, String>> = emptyList(), // address to name, while finding
)

object AppState {
    val status = MutableStateFlow(Status())
    fun update(f: (Status) -> Status) { status.value = f(status.value) }
}
