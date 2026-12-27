package com.arctop.seamless.phone.lock

import android.app.Application
import android.os.SystemClock
import androidx.activity.ComponentActivity
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.Snapshot
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import com.arctop.seamless.phone.api.LinkApi
import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.core.Signing
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.NoReply
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.link.Signed
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Upkeep
import com.arctop.seamless.phone.wake.Wakes
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.launch
import java.io.IOException

/**
 * The app lock: on a paired phone nothing of the owner's work is drawn, read or signed until whoever holds the phone
 * passed Android's own prompt. On by default; the owner turns it off on "This phone".
 *
 * It is shut in a new process, and shuts when the app goes out of view: when no activity of the app is started any
 * more (onStop). There is no grace time on top. What Android puts over the app without hiding it does not stop it: its
 * prompt for a finger, its question for a permission, the notification shade. The one thing that hides the app and is
 * part of using it is the console's page the app itself opened in the browser: see [page].
 *
 * Opening it approves nothing: [Door] holds no key and hands back no signature. And a decision's touch opens nothing:
 * nothing but [open] does, which only the answer to this lock's own prompt calls.
 *
 * Everything here runs on the main thread.
 */
class AppLock internal constructor(
    val link: Link,
    private val choice: ChoiceFile,
    private val door: Door,
    /** Counts while the phone sleeps, and no date moves it. */
    private val now: () -> Long,
    private val scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate),
) {
    /** The pairing, by its device id, for which the owner turned the lock off. Null: it is on. */
    private var offFor: String? by mutableStateOf(choice.read())

    /** Nobody opened the app since it started, was out of view, or was paired. */
    private var shut: Boolean by mutableStateOf(true)

    /** What the prompt said when it did not open. */
    internal var said: Knock? by mutableStateOf(null)
        private set

    /** The same, for the prompt before the lock is turned off. */
    internal var saidOfTurningOff: Knock? by mutableStateOf(null)
        private set

    /** The disk did not take the choice. */
    internal var notKept: Boolean by mutableStateOf(false)
        private set

    /** Counts the returns to the app: each shows the prompt once by itself. */
    internal var visit: Int by mutableIntStateOf(0)
        private set

    /** Lasts as long as the app stays open: what began in it ends with it. */
    private var opening = Job()
    private var started = 0
    private var asked = false
    private var asking: Job? = null
    private var turningOff: Job? = null
    private var pageEnds = 0L
    private var pageWait: Job? = null
    private var drop: () -> Unit = {}

    init {
        scope.launch {
            link.standing.collect { standing ->
                if (device(standing) != null || standing == Standing.Starting) return@collect
                // No pairing: the next one starts shut, and with the lock on. A pairing that ended says why; a phone
                // whose keystore gives no answer for now says nothing, and may be the same paired phone in a moment.
                shut()
                // The next pairing's prompt shows by itself too, though the app never went out of view.
                asked = false
                if ((standing as? Standing.NotPaired)?.why != null) turnedOn()
            }
        }
    }

    /** The lock is on for the pairing this phone has. */
    val on: Boolean get() = offFor == null || offFor != device(link.standing.value)

    /**
     * Nothing may be drawn but the lock screen. A phone that is not paired, or waits for the terminal, has nothing to
     * hide; one whose server shows another certificate is paired all the same.
     */
    fun closed(standing: Standing = link.standing.value): Boolean {
        val device = device(standing) ?: return false
        return shut && offFor != device
    }

    private fun device(standing: Standing): String? = when (standing) {
        is Standing.Paired -> standing.server.device
        is Standing.OtherCertificate -> standing.server.device
        is Standing.NotPaired, is Standing.Waiting, Standing.Starting -> null
    }

    // -----------------------------------------------------------------------------------------------------------------
    // Coming and going.

    /** Follows an activity of the app from its creation on. A turn of the screen is no leaving. */
    fun watch(activity: ComponentActivity) {
        activity.lifecycle.addObserver(
            LifecycleEventObserver { _, event ->
                when (event) {
                    Lifecycle.Event.ON_START -> appeared()
                    Lifecycle.Event.ON_STOP -> disappeared(turning = activity.isChangingConfigurations)
                    else -> Unit
                }
            },
        )
    }

    /** An activity is in view again. This comes before its first frame, so a time that ran out shuts the app in time. */
    internal fun appeared() {
        if (started++ > 0) return
        pageWait?.cancel()
        if (pageEnds != 0L && now() >= pageEnds) shut()
        pageEnds = 0L
        visit++
    }

    internal fun disappeared(turning: Boolean) {
        // The app's other activity took over, or the same one is made again for a turned screen.
        if (--started > 0 || turning) return
        asked = false
        asking?.cancel()
        val left = pageEnds - now()
        if (left <= 0) return shut()
        pageWait = scope.launch {
            delay(left)
            if (started == 0) shut()
        }
    }

    /**
     * The app opened a page of the owner's console in the browser (a warrant, to read and to sign there). The owner
     * comes back from it to the item they left, so the app stays open for [PAGE_MILLIS] from the press, and for this
     * alone. What is in front meanwhile is the console itself, signed in as the owner: it shows no less than the app.
     */
    fun page() {
        pageEnds = now() + PAGE_MILLIS
    }

    /**
     * Shuts the app, all in one step: what is drawn from here on is nothing of the owner's ([BehindLock]), what was
     * read is gone, and a prompt that stands for a decision is taken away with nothing signed.
     */
    private fun shut() {
        if (shut || !on) {
            shut = true
            return
        }
        shut = true
        val was = opening
        opening = Job()
        was.cancel()
        drop()
        // What is on the screen is told now, not with the next frame.
        Snapshot.sendApplyNotifications()
    }

    // -----------------------------------------------------------------------------------------------------------------
    // The prompt.

    /** The lock screen is there: the prompt shows by itself, once a visit. Whoever turned it away has the button. */
    internal fun greet(title: String, text: String) {
        if (!asked) ask(title, text)
    }

    /** Shows the prompt. One that may still stand is taken away first, so a lost answer strands nobody. */
    internal fun ask(title: String, text: String) {
        if (started == 0 || !closed()) return
        val device = device(link.standing.value)
        asked = true
        said = null
        asking?.cancel()
        asking = scope.launch {
            val answer = door.knock(title, text)
            // An answer to a prompt from before the app went out of view, or for another pairing, opens nothing.
            currentCoroutineContext().ensureActive()
            if (device(link.standing.value) != device) return@launch
            if (answer == Knock.Opened) open() else said = answer
        }
    }

    private fun open() {
        said = null
        shut = false
    }

    // -----------------------------------------------------------------------------------------------------------------
    // Off and on.

    /** Turns the lock off for this pairing, once the prompt was passed. */
    internal fun turnOff(title: String, text: String) {
        val device = device(link.standing.value) ?: return
        if (closed()) return
        saidOfTurningOff = null
        notKept = false
        turningOff?.cancel()
        turningOff = scope.launch {
            val answer = whileOpen { door.knock(title, text) } ?: return@launch
            currentCoroutineContext().ensureActive()
            if (device(link.standing.value) != device) return@launch
            if (answer != Knock.Opened) {
                saidOfTurningOff = answer
                return@launch
            }
            // Some forty bytes, once, on a press: written here and now, and only what is written is off.
            try {
                choice.write(device)
                offFor = device
            } catch (_: IOException) {
                notKept = true
            }
        }
    }

    /** Turns the lock on. It takes no touch, and the app stays open until it is left. */
    internal fun turnOn() {
        if (!on) shut = false
        turnedOn()
    }

    private fun turnedOn() {
        turningOff?.cancel()
        saidOfTurningOff = null
        offFor = null
        notKept = !choice.forget()
    }

    // -----------------------------------------------------------------------------------------------------------------
    // What stands behind the lock.

    /**
     * The desk of the paired phone: everything it reads and signs goes through this lock, and is dropped by it. [seen]
     * is told how far its list went just before that: what the owner had before them is no news to a later look.
     */
    fun desk(approver: Approver, upkeep: Upkeep?, seen: (String) -> Unit = { Wakes.here?.saw(it) }): Desk =
        Desk.paired(link, behind(approver), api = LinkApi(behind(link)), scope = scope, upkeep = upkeep).also { desk ->
            // The one thing a shut app still asks the server: to end what this phone had open. It goes over the
            // connection itself, since the one behind the lock asks nothing from here on; it takes access away and
            // gives none, and its answer is read by nobody.
            val ends = LinkApi(link)
            drop = {
                desk.shelf.queue?.cursor?.let(seen)
                val open = desk.dropAll()
                if (open.isNotEmpty()) {
                    scope.launch {
                        for (project in open) {
                            try {
                                ends.lockAgain(project)
                            } catch (_: Refusal) {
                                // Not reached, or over there already. What lives on ends at the next visit
                                // (Shelf.refresh), or at its time.
                            }
                        }
                    }
                }
            }
        }

    /**
     * The approver key, while the app is open. Shut, it signs nothing and shows no prompt; a prompt that stands when
     * the app shuts is taken away; and a signature that comes in that moment is thrown away, not used.
     */
    internal fun behind(approver: Approver): Approver = object : Approver {
        override val fingerprint: String? get() = approver.fingerprint

        override suspend fun sign(what: Signing): Signed = whileOpen { approver.sign(what) } ?: Signed.Cancelled
    }

    /**
     * The connection, while the app is open. Shut, it asks the server nothing. What was asked before is not called
     * back (it may be the end of an unlock), but its answer is not let in.
     */
    internal fun behind(link: Link): Link = object : Link {
        override val standing: StateFlow<Standing> get() = link.standing

        override suspend fun get(path: String): Reply = answer { link.get(path) }

        override suspend fun post(path: String, body: ByteArray): Reply = answer { link.post(path, body) }

        override suspend fun delete(path: String): Reply = answer { link.delete(path) }

        override fun lines(path: String): Flow<String> = flow {
            val here = entered()
            link.lines(path).collect { line ->
                stillIn(here)
                emit(line)
            }
        }
    }

    /**
     * Nothing passes: the app is shut, or the start is not through. Until it is, nobody knows whether this phone is
     * paired and with which choice, so [closed] cannot say yet; what is let through then would run once the start is
     * over, behind a lock nobody opened.
     */
    private fun barred(): Boolean = closed() || link.standing.value == Standing.Starting

    private fun entered(): Job = if (barred()) throw NoReply(NoReply.Why.Closed) else opening

    private fun stillIn(here: Job) {
        if (!here.isActive) throw NoReply(NoReply.Why.Closed)
    }

    private suspend fun answer(ask: suspend () -> Reply): Reply {
        val here = entered()
        return ask().also { stillIn(here) }
    }

    /** Runs [block] while the app is open and stops it when it shuts: null when it was shut, or shut meanwhile. */
    private suspend fun <T : Any> whileOpen(block: suspend () -> T): T? {
        if (barred()) return null
        val here = opening
        return coroutineScope {
            val work = async(start = CoroutineStart.UNDISPATCHED) { block() }
            val end = here.invokeOnCompletion { work.cancel() }
            try {
                work.await().takeIf { here.isActive }
            } catch (_: CancellationException) {
                // Its own caller went away, or the app was shut: only the second is an answer.
                currentCoroutineContext().ensureActive()
                null
            } finally {
                end.dispose()
            }
        }
    }

    companion object {
        /** How long the app stays open behind a console page that it opened itself, from the press on. */
        const val PAGE_MILLIS: Long = 2 * 60 * 1000L
    }
}

/** The process's one lock, over the process's one link. A new process has a new one, and it is shut. */
internal object Locks {
    private var made: AppLock? = null

    /** What a lock is made of. Only a test puts another prompt and another clock here. */
    var make: (Application, Link) -> AppLock = ::real

    fun of(application: Application, link: Link): AppLock =
        made?.takeIf { it.link === link } ?: make(application, link).also { made = it }

    fun real(application: Application, link: Link): AppLock =
        AppLock(link, ChoiceFile(application.noBackupFilesDir), AndroidDoor(application), SystemClock::elapsedRealtime)

    /** What a new process has: none yet. */
    fun forget() {
        made = null
    }
}
