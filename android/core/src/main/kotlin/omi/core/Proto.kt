package omi.core

import java.util.UUID

/** The stock Omi firmware's Bluetooth layout (see the server's internal/omi). */
object Proto {
    val SERVICE_AUDIO: UUID = UUID.fromString("19b10000-e8f2-537e-4f6c-d104768a1214")
    val AUDIO_DATA: UUID = UUID.fromString("19b10001-e8f2-537e-4f6c-d104768a1214")
    val AUDIO_CODEC: UUID = UUID.fromString("19b10002-e8f2-537e-4f6c-d104768a1214")
    val SERVICE_BUTTON: UUID = UUID.fromString("23ba7924-0000-1000-7450-346eac492e92")
    val BUTTON: UUID = UUID.fromString("23ba7925-0000-1000-7450-346eac492e92")
    val SERVICE_BATTERY: UUID = UUID.fromString("0000180f-0000-1000-8000-00805f9b34fb")
    val BATTERY_LEVEL: UUID = UUID.fromString("00002a19-0000-1000-8000-00805f9b34fb")
    val SERVICE_INFO: UUID = UUID.fromString("0000180a-0000-1000-8000-00805f9b34fb")
    val MODEL: UUID = UUID.fromString("00002a24-0000-1000-8000-00805f9b34fb")
    val FIRMWARE: UUID = UUID.fromString("00002a26-0000-1000-8000-00805f9b34fb")
    val SERVICE_TIME: UUID = UUID.fromString("19b10030-e8f2-537e-4f6c-d104768a1214")
    val TIME_WRITE: UUID = UUID.fromString("19b10031-e8f2-537e-4f6c-d104768a1214")
    val SERVICE_SETTINGS: UUID = UUID.fromString("19b10010-e8f2-537e-4f6c-d104768a1214")
    val LIGHT: UUID = UUID.fromString("19b10011-e8f2-537e-4f6c-d104768a1214") // LED brightness, 1 byte 0-100
    val GAIN: UUID = UUID.fromString("19b10012-e8f2-537e-4f6c-d104768a1214") // mic gain, 1 byte 0-8
    val MUTE: UUID = UUID.fromString("19b10015-e8f2-537e-4f6c-d104768a1214") // 1 byte, 1 = muted
    val SERVICE_HAPTIC: UUID = UUID.fromString("cab1ab95-2ea5-4f4d-bb56-874b72cfc984")
    val HAPTIC: UUID = UUID.fromString("cab1ab96-2ea5-4f4d-bb56-874b72cfc984") // 1 = 100 ms, 2 = 300 ms, 3 = 500 ms
    val CCCD: UUID = UUID.fromString("00002902-0000-1000-8000-00805f9b34fb")

    const val BUTTON_TAP = 1
    const val BUTTON_DOUBLE = 2
    const val BUTTON_LONG = 3
    const val BUTTON_PRESS = 4
    const val BUTTON_RELEASE = 5

    /** The time sync write: unix seconds, 4 bytes little-endian. */
    fun timeSync(unixSeconds: Long): ByteArray {
        val s = unixSeconds.toInt()
        return byteArrayOf(s.toByte(), (s shr 8).toByte(), (s shr 16).toByte(), (s shr 24).toByte())
    }

    /** One-byte setting writes, kept in the firmware's ranges. */
    fun light(v: Int) = byteArrayOf(v.coerceIn(0, 100).toByte())
    fun gain(v: Int) = byteArrayOf(v.coerceIn(0, 8).toByte())
    fun mute(on: Boolean) = byteArrayOf(if (on) 1 else 0)
    fun buzz(ms: Int) = byteArrayOf(if (ms <= 100) 1 else if (ms <= 300) 2 else 3)

    /** A one-byte read as 0-255, or -1 when empty. */
    fun byteValue(v: ByteArray): Int = if (v.isEmpty()) -1 else v[0].toInt() and 0xff

    /** The first byte of a button notification (some firmware sends 4 bytes). */
    fun buttonCode(value: ByteArray): Int = if (value.isEmpty()) 0 else value[0].toInt() and 0xff
}
