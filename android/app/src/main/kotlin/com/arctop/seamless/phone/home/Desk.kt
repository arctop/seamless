package com.arctop.seamless.phone.home

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import com.arctop.seamless.phone.api.LinkApi
import com.arctop.seamless.phone.api.OwnerApi
import com.arctop.seamless.phone.decide.Decider
import com.arctop.seamless.phone.decide.Deciding
import com.arctop.seamless.phone.decide.Unlocking
import com.arctop.seamless.phone.demo.DemoApi
import com.arctop.seamless.phone.demo.DemoDeciding
import com.arctop.seamless.phone.demo.DemoUnlocking
import com.arctop.seamless.phone.decide.Stage
import com.arctop.seamless.phone.decide.Turn
import com.arctop.seamless.phone.decide.Unlocker
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.Server
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Upkeep
import com.arctop.seamless.phone.work.Reads
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.DateTimeParseException

/** Where the owner is in the app. Nothing of it is saved: a new process starts at Home. */
sealed interface Place {
    data class Decide(val id: String) : Place

    /** This phone: its server, its key, what it unlocked, and the way to unpair it. */
    data object ThisPhone : Place

    /** The proposed tasks, to approve several with one signature. */
    data object Batch : Place

    /** The entries of the review of proposals. */
    data object Review : Place

    /** A plan of the Work tab, by its project ("" for the global scope) and its slug. */
    data class Plan(val project: String, val slug: String) : Place

    data class Task(val id: String) : Place

    /** What stands where something of a locked project stood, once that is locked again: its name, and no more. */
    data class Shut(val project: String) : Place
}

enum class Tab(val word: String) { Home("Home"), Work("Work"), Diary("Diary") }

/**
 * Everything the screens hold, in memory, for as long as the process lives and the pairing stands. A new process has
 * a new one, with nothing in it.
 *
 * There are two ways to make one, and no third. [paired] is the real thing: the checked connection and the approver
 * key. [demo] has neither: it is built without a link and without a key, so nothing in it can reach a server or sign.
 */
class Desk private constructor(
    val api: OwnerApi,
    /** Made-up items, no server, no key. Every screen of it says "Demo". */
    val demo: Boolean,
    /** The paired server, from the phone's own storage; null when there is none. */
    val server: () -> Server?,
    val clock: () -> Long,
    val scope: CoroutineScope,
    /** The link this desk was made for; null in the demo. Only to tell one pairing's desk from another's. */
    val link: Link?,
    /** The pairing's upkeep, where the pairing half has one; null in the demo. */
    val upkeep: Upkeep?,
    /**
     * The approver key's fingerprint, as the server's terminal shows it; null for none, and in the demo. It is asked
     * for as the page is drawn: a desk is made before the pairing is read from the disk, and outlives it.
     */
    val approverKey: () -> String?,
    hands: (Shelf, Stage) -> Pair<Deciding, Unlocking>,
) {
    val shelf = Shelf(api, clock = clock)
    val stage = Stage()
    val decider: Deciding
    val unlocker: Unlocking

    init {
        val (decider, unlocker) = hands(shelf, stage)
        this.decider = decider
        this.unlocker = unlocker
    }

    var tab: Tab by mutableStateOf(Tab.Home)

    /** The places above the tabs, the last one in view. */
    val places = mutableStateListOf<Place>()

    /** What the Work and Diary tabs have read. It drops where [shelf] drops. */
    val reads = Reads(api, shelf, places, clock).also { shelf.beside = it }

    fun go(place: Place) {
        decider.reset()
        places += place
    }

    fun back() {
        decider.reset()
        if (places.isNotEmpty()) places.removeAt(places.lastIndex)
    }

    /**
     * Leaves a list that decides several at once. The item it was opened from may have been decided with it: its page
     * would only say that it is gone, as if somebody else had decided it.
     */
    fun leaveList() {
        back()
        val under = places.lastOrNull() as? Place.Decide ?: return
        if (shelf.row(under.id) == null) back()
    }

    /**
     * Drops everything that was read, and returns to Home: the app locked, or the pairing ended. It hands back the
     * projects whose unlock the server may still count ([Shelf.dropAll]).
     */
    fun dropAll(): Set<String> {
        val open = shelf.dropAll()
        stage.clear()
        decider.reset()
        unlocker.reset()
        places.clear()
        tab = Tab.Home
        return open
    }

    companion object {
        private fun mainScope(): CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)

        /** The desk of a paired phone. */
        fun paired(
            link: Link,
            approver: Approver,
            api: OwnerApi = LinkApi(link),
            clock: () -> Long = System::currentTimeMillis,
            scope: CoroutineScope = mainScope(),
            upkeep: Upkeep? = null,
        ): Desk {
            val server = { (link.standing.value as? Standing.Paired)?.server }
            return Desk(api, false, server, clock, scope, link, upkeep, { approver.fingerprint }) { shelf, stage ->
                // One prompt at a time: a decision and the opening of a project share the turn.
                val turn = Turn()
                Decider(api, approver, server, shelf, stage, turn) to Unlocker(api, approver, server, shelf, turn)
            }
        }

        /** The demo's desk: made-up items, and decisions that go nowhere. It takes no link and no key. */
        fun demo(scope: CoroutineScope = mainScope()): Desk {
            val api = DemoApi()
            return Desk(api, true, { null }, { DemoApi.NOW }, scope, null, null, { null }) { shelf, stage ->
                DemoDeciding(api, shelf, stage) to DemoUnlocking(api, shelf)
            }
        }
    }
}

/** Times as the owner reads them. Every deadline is the server's; these are for reading alone. */
object Times {
    private val clock = DateTimeFormatter.ofPattern("HH:mm")
    private val day = DateTimeFormatter.ofPattern("d MMM, HH:mm")
    private val whole = DateTimeFormatter.ofPattern("d MMM yyyy, HH:mm:ss zzz")

    fun instant(text: String): Instant? = try {
        if (text.isEmpty()) null else Instant.parse(text)
    } catch (_: DateTimeParseException) {
        null
    }

    /** "4m", "2h", "8d": how long, in one unit. */
    fun span(millis: Long): String {
        val minutes = millis / 60_000
        return when {
            minutes < 1 -> "now"
            minutes < 60 -> "${minutes}m"
            minutes < 48 * 60 -> "${minutes / 60}h"
            else -> "${minutes / (24 * 60)}d"
        }
    }

    /** How long something has waited since [since], or empty when the time cannot be read. */
    fun waited(since: String, now: Long): String = instant(since)?.let { span((now - it.toEpochMilli()).coerceAtLeast(0)) }.orEmpty()

    /** What is left until [until]: "9m left", or that it ran out. Empty when the time cannot be read. */
    fun left(until: String, now: Long): String {
        val end = instant(until) ?: return ""
        val millis = end.toEpochMilli() - now
        return if (millis <= 0) "ran out" else if (millis < 60_000) "under 1m left" else span(millis) + " left"
    }

    fun ofDay(millis: Long, zone: ZoneId = ZoneId.systemDefault()): String = clock.format(Instant.ofEpochMilli(millis).atZone(zone))

    /** A time with its date, its seconds and the zone it is told in: this phone's. */
    fun whole(instant: Instant, zone: ZoneId = ZoneId.systemDefault()): String = whole.format(instant.atZone(zone))

    /** A time the server stated, in this phone's zone. As it was written, when it cannot be read. */
    fun local(text: String, zone: ZoneId = ZoneId.systemDefault()): String = instant(text)?.let { day.format(it.atZone(zone)) } ?: text
}
