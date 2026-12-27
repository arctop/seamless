package com.arctop.seamless.phone.wake

import android.util.AtomicFile
import com.arctop.seamless.phone.net.Members
import com.arctop.seamless.phone.net.body
import java.io.File
import java.io.IOException

/** What this phone keeps of being told, for one pairing. */
internal data class Kept(
    /** The device id of the pairing it belongs to. */
    val device: String = "",
    val on: Boolean = false,
    /** The push service the owner chose ([Service.id]); empty to look every 15 minutes. */
    val service: String = "",
    /** The registration with it: its name, new each time, and the server's key it was asked for. Empty for none. */
    val registration: String = "",
    val serverKey: String = "",
    /** This registration's own keys (PhoneKeys): the public half as the server is told it, and the private one. */
    val keys: PushKeys = PushKeys("", ""),
    val private: String = "",
    /** Where the service wants this phone woken; empty until it said. Whoever holds it may be able to wake the phone. */
    val endpoint: String = "",
    /** The server took [endpoint] with [keys]. */
    val registered: Boolean = false,
    /** The server may hold a registration this phone no longer wants, and was not told yet. */
    val forget: Boolean = false,
    /** The newest wake row the owner had the chance to see: in the app's list, or by a look. */
    val mark: String = "",
    /** The last wakes that came, so that none is shown twice. */
    val seen: List<String> = emptyList(),
    /** How many wakes could not be read, and how many came too late to show. */
    val unread: Int = 0,
    val late: Int = 0,
) {
    /** The same choice with no registration behind it: the next step makes one, with a name and keys of its own. */
    fun without(): Kept = copy(registration = "", serverKey = "", keys = PushKeys("", ""), private = "", endpoint = "", registered = false)

    /** Without the endpoint and the keys: it may end up in a log. */
    override fun toString(): String = "Kept(on=$on, service=$service, registered=$registered, forget=$forget)"
}

/**
 * The file of it, in the folder no backup takes. It is replaced whole or not at all. One that cannot be read is as good
 * as none: notifications are off until the owner turns them on again, which makes everything in it new.
 */
internal class KeptFile(directory: File) {
    private val file = AtomicFile(File(directory, NAME))

    fun read(): Kept = try {
        val all = Members(file.readFully())
        fun text(name: String) = all.need(name, 4096)
        fun yes(name: String) = when (text(name)) {
            "yes" -> true
            "no" -> false
            else -> throw IOException("neither yes nor no")
        }
        if (all.names != NAMES || text("v") != "1") throw IOException("another form")
        Kept(
            text("device"), yes("on"), text("service"), text("registration"), text("server_key"),
            PushKeys(text("p256dh"), text("auth")), text("private"), text("endpoint"), yes("registered"), yes("forget"),
            text("mark"), text("seen").split(' ').filter { it.isNotEmpty() }, text("unread").toInt(), text("late").toInt(),
        )
    } catch (_: Exception) {
        Kept()
    }

    /** Throws [IOException] when the disk does not take it: what was there stays. */
    fun write(kept: Kept) {
        if (kept == Kept()) {
            file.delete()
            return
        }
        fun yes(value: Boolean) = if (value) "yes" else "no"
        val text = body(
            "v" to "1", "device" to kept.device, "on" to yes(kept.on), "service" to kept.service,
            "registration" to kept.registration, "server_key" to kept.serverKey, "p256dh" to kept.keys.p256dh,
            "auth" to kept.keys.auth, "private" to kept.private, "endpoint" to kept.endpoint,
            "registered" to yes(kept.registered), "forget" to yes(kept.forget), "mark" to kept.mark,
            "seen" to kept.seen.joinToString(" "), "unread" to kept.unread.toString(), "late" to kept.late.toString(),
        )
        val out = file.startWrite()
        try {
            out.write(text)
            file.finishWrite(out)
        } catch (e: IOException) {
            file.failWrite(out)
            throw e
        }
    }

    internal companion object {
        const val NAME = "wakes.json"
        private val NAMES = setOf(
            "v", "device", "on", "service", "registration", "server_key", "p256dh", "auth", "private", "endpoint",
            "registered", "forget", "mark", "seen", "unread", "late",
        )
    }
}
