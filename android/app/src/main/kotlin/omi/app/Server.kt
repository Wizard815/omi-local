package omi.app

import omi.core.Json
import omi.core.Poster
import omi.core.Reply
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL

/** The Omi server's phone API, with this phone's device key. */
class Server(private val base: () -> String, private val key: () -> String) : Poster {

    override fun post(path: String, body: ByteArray, contentType: String): Reply = call("POST", path, body, contentType)

    fun call(method: String, path: String, body: ByteArray? = null, contentType: String = "application/json", auth: Boolean = true): Reply {
        val c = URL(base() + path).openConnection() as HttpURLConnection
        c.requestMethod = method
        c.connectTimeout = 10_000
        c.readTimeout = 60_000
        if (auth) c.setRequestProperty("Authorization", "Bearer " + key())
        if (body != null) {
            c.doOutput = true
            c.setRequestProperty("Content-Type", contentType)
            c.outputStream.use { it.write(body) }
        }
        val code = c.responseCode
        val text = (if (code in 200..299) c.inputStream else c.errorStream)?.bufferedReader()?.use { it.readText() } ?: ""
        c.disconnect()
        return Reply(code, text)
    }

    fun events(device: String, events: List<String>): Reply =
        call("POST", "/api/v1/events", Json.events(device, events).toByteArray())

    companion object {
        /** Trades a pairing code from the Omi page for this phone's device key. */
        fun pair(server: String, code: String, name: String): Pair<String, String> {
            val s = Server({ server.trim().trimEnd('/') }, { "" })
            val r = s.call("POST", "/api/v1/pair", """{"code":${Json.str(code.trim())},"name":${Json.str(name)}}""".toByteArray(), auth = false)
            val j = JSONObject(r.body.ifEmpty { "{}" })
            if (r.code != 200) throw Exception(j.optString("error", "The server said ${r.code}"))
            return j.getString("key") to j.optString("person")
        }

        /** Signs in with the person's Omi login and gets this phone's key (and the pendant it used last). */
        fun pairLogin(server: String, name: String, password: String, device: String): JSONObject {
            val s = Server({ server.trim().trimEnd('/') }, { "" })
            val body = JSONObject().put("name", name.trim()).put("password", password).put("device", device).toString().toByteArray()
            val r = s.call("POST", "/api/v1/pair-login", body, auth = false)
            val j = JSONObject(r.body.ifEmpty { "{}" })
            if (r.code != 200) throw Exception(j.optString("error", "The server said ${r.code}"))
            return j
        }

        fun error(r: Reply): String = try { JSONObject(r.body).optString("error", "HTTP ${r.code}") } catch (e: Exception) { "HTTP ${r.code}" }
    }
}
