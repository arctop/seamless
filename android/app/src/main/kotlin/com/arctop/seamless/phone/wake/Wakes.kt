package com.arctop.seamless.phone.wake

import android.app.Activity
import android.app.Application
import android.os.Bundle
import com.arctop.seamless.phone.BuildConfig
import com.arctop.seamless.phone.Held
import com.arctop.seamless.phone.api.Reading
import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.Refused
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.NoReply
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.net.body
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withTimeoutOrNull
import java.io.IOException
import java.security.SecureRandom

/** Why the push service the owner chose does not wake this phone yet. */
enum class Hitch {
    /** The server gave no answer, or none that says yes. It is asked again. */
    Server,

    /** The server sends no pushes, or none by this kind of service. */
    NoPushes,

    /** The server does not send to this service's host. */
    Host,

    /** The push service is gone from this phone, or gave no endpoint. */
    Service,
}

/** Being told, as "This phone" shows it. */
data class Told(
    val on: Boolean = false,
    /** The push service in use; null to look every 15 minutes. While it is off: null. */
    val service: Service? = null,
    /** What this phone can be woken by, in the order this build offers it. */
    val services: List<Service> = emptyList(),
    /** The server holds this phone's registration: it is woken. Until then it looks every 15 minutes. */
    val ready: Boolean = false,
    val hitch: Hitch? = null,
    /** Android does not show what this app posts, or the owner has just refused it. */
    val blocked: Boolean = false,
    val unread: Int = 0,
    val late: Int = 0,
)

/**
 * Being told that something waits: the switch, the registration behind it, and what becomes of each push.
 *
 * It is off until the owner turns it on, and belongs to one pairing: it ends with it. Everything it sends goes over
 * [link] and so to the paired server; what the push service is asked goes through [waker]. One step at a time stands
 * toward the server ([one]). A step that failed is taken again after a pause that grows while the app is in view, and
 * by the job while it is not.
 */
class Wakes internal constructor(
    private val link: Link,
    private val waker: Waker,
    private val notice: Notice,
    private val file: KeptFile,
    private val alarm: Alarm,
    internal val scope: CoroutineScope,
    /** The Play build offers Google's push first, the free one an app the owner chose. */
    private val googleFirst: Boolean,
    /** The newest wake row behind the list the app shows, or empty: what the owner has seen. */
    private val shown: () -> String,
    private val now: () -> Long = System::currentTimeMillis,
    private val rest: suspend (Long) -> Unit = { delay(it) },
) {
    private val one = Mutex()
    private val lock = Any()

    @Volatile
    private var kept: Kept = file.read()

    @Volatile
    private var inView = false

    @Volatile
    private var hitch: Hitch? = null

    @Volatile
    private var denied = false

    @Volatile
    private var services: List<Service> = emptyList()

    @Volatile
    private var pause = FIRST_PAUSE

    /** Counts what may ask for another step: the owner's switch, a return to the app, a change of the standing. */
    @Volatile
    private var turn = 0
    private var stepping = false

    @Volatile
    private var nap: Job? = null

    private val state = MutableStateFlow(Told())
    val told: StateFlow<Told> get() = state

    init {
        services = offered()
        publish()
        scope.launch { link.standing.collect(::stands) }
    }

    // -----------------------------------------------------------------------------------------------------------------
    // The owner's switch.

    /** Turns notifications on, by [service] or by looking (null). Android's permission has been asked for by now. */
    fun turnOn(service: Service?) {
        val device = (link.standing.value as? Standing.Paired)?.server?.device ?: return
        denied = false
        notice.prepare()
        val old = kept
        if (!old.on || old.device != device || old.service != service?.id.orEmpty()) {
            leave(old)
            hitch = null
            change {
                Kept(
                    device, on = true, service = service?.id.orEmpty(),
                    // A new registration takes the old one's place at the server; to look, there is to be none.
                    forget = service == null && (it.forget || it.service.isNotEmpty()),
                    mark = it.mark, seen = it.seen, unread = it.unread, late = it.late,
                )
            }
        }
        again()
    }

    fun turnOff() {
        leave(kept)
        hitch = null
        change { Kept(it.device, forget = it.forget || it.service.isNotEmpty()) }
        notice.clear()
        again()
    }

    /** The owner refused Android's permission. */
    fun refusedPermission() {
        denied = true
        publish()
    }

    // -----------------------------------------------------------------------------------------------------------------
    // The app, and the pairing.

    /** The app came into view: what was posted is seen, and the registration is looked at. */
    fun foreground() {
        inView = true
        notice.clear()
        services = offered()
        if (notice.allowed()) denied = false
        publish()
        again()
    }

    /** The app left the view. What its list showed is no news to a later look. */
    fun background() {
        inView = false
        // A step under way is finished; the pause before another one is not waited for.
        nap?.cancel()
        saw(shown())
        plan()
    }

    /** The owner had the list before them as far as this. The app's lock says it too, as it drops the list. */
    fun saw(seen: String) {
        if (kept.on && seen > kept.mark) change { it.copy(mark = maxOf(it.mark, seen)) }
    }

    private fun stands(standing: Standing) {
        val device = when (standing) {
            is Standing.Paired -> standing.server.device
            is Standing.OtherCertificate -> standing.server.device
            else -> null
        }
        // A pairing that ended says why. One that cannot be read just now does not, and ends nothing.
        val ended = standing is Standing.NotPaired && standing.why != null
        if (ended || (device != null && kept.device.isNotEmpty() && kept.device != device)) drop()
        if (standing !is Standing.Starting) {
            if (device == null) notice.clear()
            plan()
            // Out of view the job does it: a push that starts the process asks the server for nothing.
            if (device != null && inView) again()
        }
    }

    /** Forgets everything here. The server forgets the registration with the phone. */
    private fun drop() {
        leave(kept)
        hitch = null
        denied = false
        change { Kept() }
    }

    // -----------------------------------------------------------------------------------------------------------------
    // What the push service says (Waker). Each call names the registration it is about: another one is no news.

    /** The service wakes this phone at [url], for messages encrypted with [keys]. It may say another one at any time. */
    fun endpoint(registration: String, url: String, keys: PushKeys) {
        if (!mine(registration)) return
        change {
            if (it.registration != registration || (it.endpoint == url && it.keys == keys)) it
            else it.copy(endpoint = url, keys = keys, registered = false)
        }
        plan()
        // Now, in view or not: until the server knows, nothing wakes this phone. If it fails, the loop or the job goes on.
        scope.launch {
            settle()
            plan()
        }
    }

    /** The service gives no endpoint. It is asked again after a pause, or by the job. */
    fun refused(registration: String) {
        if (mine(registration)) fail(Hitch.Service)
    }

    /** The service ended the registration by itself. */
    fun gone(registration: String) {
        if (!mine(registration)) return
        change { if (it.registration == registration) it.without() else it }
        plan()
        // After a pause, and out of view by the job: a service that ends each registration at once is not asked at once.
        if (inView) follow(rested = false)
    }

    /** A push as the server encrypted it. */
    fun sealed(registration: String, body: ByteArray) {
        val kept = kept
        if (mine(registration)) take(PhoneKeys.of(kept.private, kept.keys)?.open(body))
    }

    /** A push somebody else has decrypted, with this registration's own keys. */
    fun opened(registration: String, message: ByteArray) {
        if (mine(registration)) take(message)
    }

    private fun mine(registration: String): Boolean = kept.on && registration.isNotEmpty() && registration == kept.registration

    private fun take(message: ByteArray?) {
        val wake = message?.let(Wake::read)
        val fresh = synchronized(lock) {
            if (wake == null) {
                change { it.copy(unread = (it.unread + 1).coerceAtMost(MOST_COUNTED)) }
                return
            }
            if (wake.id in kept.seen) return
            val late = now() - wake.at.toEpochMilli() > WORTH
            change {
                it.copy(
                    seen = (it.seen + wake.id).takeLast(MOST_SEEN),
                    late = if (late) (it.late + 1).coerceAtMost(MOST_COUNTED) else it.late,
                )
            }
            !late
        }
        if (fresh) tell()
    }

    /** Posts the notification. In view the app shows its own list, and no pairing has nothing to tell. */
    private fun tell() {
        val standing = link.standing.value
        if (!inView && standing !is Standing.NotPaired && standing !is Standing.Waiting) notice.post()
    }

    // -----------------------------------------------------------------------------------------------------------------
    // The registration.

    /** Takes the next step now, and begins again with a short pause: the owner did something, or the app is back. */
    private fun again() {
        pause = FIRST_PAUSE
        synchronized(lock) { turn++ }
        plan()
        nap?.cancel()
        follow()
    }

    /** Steps on until nothing is left to do, with a pause that doubles. While the app is not in view: one step. */
    private fun follow(rested: Boolean = true) {
        if (!inView) {
            scope.launch {
                settle()
                plan()
            }
            return
        }
        synchronized(lock) {
            if (stepping) return
            stepping = true
        }
        scope.launch { steps(rested) }
    }

    private suspend fun steps(rested: Boolean) {
        var go = rested
        while (true) {
            val began = turn
            val over = go && inView && settle()
            go = true
            // It ends out of view, and when nothing is left to do and nothing new was asked for meanwhile.
            val end = synchronized(lock) { (!inView || (over && turn == began)).also { if (it) stepping = false } }
            if (end) break
            if (turn != began) continue
            val wait = pause
            pause = (pause * 2).coerceAtMost(LONGEST_PAUSE)
            coroutineScope {
                val sleep = launch { rest(wait) }
                nap = sleep
                sleep.join()
            }
        }
        plan()
    }

    /** One step toward what the owner chose. True when there is nothing left to do for now. */
    private suspend fun settle(): Boolean = one.withLock {
        val server = (link.standing.value as? Standing.Paired)?.server ?: return true
        if (kept.device != server.device) return true
        if (kept.forget) {
            val reply = ask { link.delete(PUSH) } ?: return false
            // 404: a server that sends no pushes holds none.
            if (reply.status !in 200..299 && reply.status != 404) return fail(Hitch.Server)
            change { it.copy(forget = false) }
        }
        if (!kept.on || kept.service.isEmpty()) return done()
        val service = services.firstOrNull { it.id == kept.service } ?: return fail(Hitch.Service, over = true)

        val reply = ask { link.get(PUSH) } ?: return false
        if (reply.status == 404) return fail(Hitch.NoPushes, over = true)
        val held = held(reply) ?: return fail(Hitch.Server)
        if (service.kind.word !in held.kinds) return fail(Hitch.NoPushes, over = true)
        val before = kept
        // What the server says of its registration is about this one only once it took it. None there now: the push
        // service said that the endpoint is gone. To register again: it refuses the server's key at that endpoint.
        val spent = before.registered && (held.kind.isEmpty() || held.outcome == REGISTER_AGAIN)
        if (spent || before.serverKey != held.key) renew(before, held.key)
        // The owner turned it off, or chose another way, a moment ago.
        if (!kept.on || kept.service != service.id) return false
        // Asked, and asked again with the same name while there is no answer.
        if (kept.endpoint.isEmpty()) {
            try {
                waker.ask(service, kept.registration, kept.serverKey, kept.keys)
            } catch (_: RuntimeException) {
                return fail(Hitch.Service)
            }
        }
        val asked = kept
        if (asked.endpoint.isEmpty()) return false
        if (asked.registered && held.kind == service.kind.word && held.host == host(asked.endpoint)) return done()

        val answer = ask {
            link.post(
                PUSH,
                body("auth" to asked.keys.auth, "endpoint" to asked.endpoint, "kind" to service.kind.word, "p256dh" to asked.keys.p256dh),
            )
        } ?: return false
        when {
            answer.status in 200..299 -> {
                change { if (it.registration == asked.registration && it.endpoint == asked.endpoint && it.keys == asked.keys) it.copy(registered = true) else it }
                done()
            }
            answer.status == 404 -> fail(Hitch.NoPushes, over = true)
            // The server's word about this endpoint does not change by asking again.
            answer.status in 400..499 && answer.status != 401 && answer.status != 429 -> fail(
                when (reason(answer)) {
                    "host" -> Hitch.Host
                    "kind" -> Hitch.NoPushes
                    else -> Hitch.Service
                },
                over = true,
            )
            else -> fail(Hitch.Server)
        }
    }

    /** A new registration: a name and keys of its own. The old endpoint is given back first. */
    private fun renew(old: Kept, serverKey: String) {
        leave(old)
        val keys = PhoneKeys.make()
        val name = ByteArray(8).also(SecureRandom()::nextBytes).joinToString("") { "%02x".format(it) }
        change {
            if (!it.on || it.service != old.service) it
            else it.without().copy(registration = name, serverKey = serverKey, keys = keys.public, private = keys.kept)
        }
    }

    private fun leave(old: Kept) {
        try {
            if (old.registration.isNotEmpty()) waker.leave(old.registration)
        } catch (_: RuntimeException) {
            // Its endpoint may live on. What comes for it names a registration this phone no longer has.
        }
    }

    private fun done(): Boolean {
        hitch = null
        publish()
        return true
    }

    private fun fail(why: Hitch, over: Boolean = false): Boolean {
        hitch = why
        publish()
        return over
    }

    private suspend fun ask(what: suspend () -> Reply): Reply? = try {
        what()
    } catch (_: NoReply) {
        fail(Hitch.Server)
        null
    }

    /** What the server holds of this phone, and what it takes. */
    private class AtServer(val kind: String, val host: String, val outcome: String, val key: String, val kinds: List<String>)

    private fun held(reply: Reply): AtServer? = if (reply.status != 200) null else try {
        val all = Reading(Json.parse(reply.body))
        val registration = all.obj("registration")
        AtServer(registration.text("kind"), registration.text("host"), all.obj("last").text("outcome"), all.text("public_key"), all.texts("kinds"))
            .takeIf { it.key.isNotEmpty() }
    } catch (_: Refused) {
        null
    } catch (_: Refusal) {
        null
    }

    private fun reason(reply: Reply): String = try {
        Reading(Json.parse(reply.body)).textOrEmpty("reason")
    } catch (_: Refused) {
        ""
    } catch (_: Refusal) {
        ""
    }

    private fun host(endpoint: String): String = endpoint.removePrefix("https://").takeWhile { it != '/' && it != '?' }

    // -----------------------------------------------------------------------------------------------------------------
    // The job.

    /** Asks for the job there has to be: none without a pairing, and none for a phone that is told nothing. */
    private fun plan() {
        val standing = link.standing.value
        if (standing == Standing.Starting) return
        val paired = standing is Standing.Paired || standing is Standing.OtherCertificate
        val kept = kept
        when {
            !paired || (!kept.on && !kept.forget) -> alarm.stop()
            // It is woken. Twice a day it asks whether the server still holds the registration it can be woken by.
            kept.registered && !kept.forget -> alarm.every(CHECK)
            else -> alarm.every(LOOK)
        }
    }

    /** The job's turn: the registration's next step, and a look for as long as nothing else wakes this phone. */
    internal suspend fun due() {
        // A process that has just started knows its pairing only when the disk and the keystore have answered.
        withTimeoutOrNull(START) { link.standing.first { it != Standing.Starting } }
        settle()
        if (kept.on && !kept.registered && link.standing.value is Standing.Paired) look()
        plan()
    }

    /**
     * Asks the server what waits: the first page of the list with one row, the least that says the wake rows. Only
     * their ids are read. The one row is dropped unread, and the server's lock keeps what a locked project holds.
     */
    private suspend fun look() {
        val reply = ask { link.get(LOOK_PATH) } ?: return
        if (reply.status != 200) return
        val before = kept
        val (cursor, waiting) = try {
            val wake = Reading(Json.parse(reply.body)).obj("wake")
            wake.text("cursor") to wake.list("waiting").map { Reading(it) }.filter { it.text("kind") in Wake.KINDS }.map { it.text("id") }
        } catch (_: Refused) {
            return
        } catch (_: Refusal) {
            return
        }
        // The rows' ids are ULIDs, and the cursor is the newest: a later one is greater.
        val news = waiting.any { it > before.mark && it !in before.seen }
        change { if (it.on) it.copy(mark = maxOf(it.mark, cursor)) else it }
        if (news && kept.on) tell()
    }

    // -----------------------------------------------------------------------------------------------------------------

    private fun offered(): List<Service> =
        waker.services().sortedBy { (it.kind == Service.Kind.Google) != googleFirst }

    /** Changes what is kept, on the disk first. A disk that takes nothing leaves the change to this process alone. */
    private fun change(next: (Kept) -> Kept) {
        synchronized(lock) {
            val changed = next(kept)
            if (changed != kept) {
                try {
                    file.write(changed)
                } catch (_: IOException) {
                }
                kept = changed
            }
            publish()
        }
    }

    private fun publish() = synchronized(lock) {
        val kept = kept
        state.value = Told(
            on = kept.on,
            service = services.firstOrNull { kept.on && it.id == kept.service }
                // Chosen, and gone from this phone since: it is named by what is left of it.
                ?: if (kept.on && kept.service.isNotEmpty()) Service(Service.Kind.Distributor, kept.service, kept.service) else null,
            services = services, ready = kept.registered, hitch = hitch,
            blocked = denied || (kept.on && !notice.allowed()),
            unread = kept.unread, late = kept.late,
        )
    }

    companion object {
        private const val PUSH = "push"
        private const val LOOK_PATH = "needs?limit=1"
        private const val REGISTER_AGAIN = "register-again"

        /** A wake older than this is not shown: an access request waits as long. */
        internal const val WORTH = 15 * 60_000L

        /** The least period Android takes for a job. */
        internal const val LOOK = 15 * 60_000L
        internal const val CHECK = 12 * 60 * 60_000L
        internal const val FIRST_PAUSE = 5_000L
        internal const val LONGEST_PAUSE = 5 * 60_000L
        private const val START = 20_000L
        private const val MOST_SEEN = 32
        private const val MOST_COUNTED = 9_999

        /** The one there is, for what Android starts by itself: the job, and the push library's receiver. */
        @Volatile
        var here: Wakes? = null
            internal set

        /** Makes it when the app starts, and tells it whenever the app comes into view and leaves it. */
        internal fun start(application: Application, link: Link): Wakes = Wakes(
            link, NoWaker, Notice(application), KeptFile(application.noBackupFilesDir), Alarm(application),
            CoroutineScope(SupervisorJob() + Dispatchers.Default), BuildConfig.FLAVOR == "play",
            shown = { Held.desk?.shelf?.queue?.cursor.orEmpty() },
        ).also { wakes ->
            here = wakes
            application.registerActivityLifecycleCallbacks(object : Application.ActivityLifecycleCallbacks {
                private var started = 0

                override fun onActivityStarted(activity: Activity) {
                    if (started++ == 0) wakes.foreground()
                }

                override fun onActivityStopped(activity: Activity) {
                    if (--started == 0) wakes.background()
                }

                override fun onActivityCreated(activity: Activity, state: Bundle?) = Unit
                override fun onActivityResumed(activity: Activity) = Unit
                override fun onActivityPaused(activity: Activity) = Unit
                override fun onActivitySaveInstanceState(activity: Activity, state: Bundle) = Unit
                override fun onActivityDestroyed(activity: Activity) = Unit
            })
        }
    }
}
