package com.arctop.seamless.phone.home

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import com.arctop.seamless.phone.api.OwnerApi
import com.arctop.seamless.phone.api.Queue
import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.api.Review
import com.arctop.seamless.phone.api.Row
import com.arctop.seamless.phone.api.Why
import com.arctop.seamless.phone.work.Beside
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.conflate
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.time.Instant

/**
 * Everything this app has read from the server, in memory and nowhere else: no file, no saved state, no cache.
 *
 * What it holds is shown as current only while [fresh]: the stream of wakes is held and the last reading succeeded.
 * Otherwise the screens say from when it is.
 */
class Shelf(
    private val api: OwnerApi,
    /** How often a list that is followed is read again without a wake. */
    private val again: Long = AGAIN_MILLIS,
    private val clock: () -> Long = System::currentTimeMillis,
) {
    var queue: Queue? by mutableStateOf(null)
        private set

    /** The entries of the review, while its screen is open. */
    var review: Review? by mutableStateOf(null)
        private set

    /** When [queue] was read, by this phone's clock. */
    var readAt: Long by mutableLongStateOf(0L)
        private set

    /** How many times the list was read: what a screen that shows one item reads its item again by. */
    var readings: Int by mutableIntStateOf(0)
        private set

    /** The stream of wakes is held. */
    var live: Boolean by mutableStateOf(false)
        private set

    var reading: Boolean by mutableStateOf(false)
        private set

    /** Why the last reading failed, or null. */
    var failed: Why? by mutableStateOf(null)
        private set

    /** Something was dropped or decided here since the last reading: the count is the server's, and may be behind. */
    private var behind: Boolean by mutableStateOf(false)

    /** Until when the server pauses this phone's decisions and unlocks, as it said so in a refusal; empty for not. */
    var pausedUntil: String by mutableStateOf("")
        private set

    /** The items whose own reading failed, and why. */
    val unreadable = mutableStateMapOf<String, Why>()

    val fresh: Boolean get() = live && failed == null && !behind && queue != null

    /** What the Work and Diary tabs have read: it is dropped where this drops its own. */
    var beside: Beside? = null

    private val one = Mutex()
    private var backgroundSince = 0L

    /**
     * The locked projects this process opened with a touch and has not dropped since. A project is open on this phone
     * only while it stands here: what the server still counts as unlocked beyond these is not shown again without a
     * new touch, and its unlock is ended there as soon as the server can be reached.
     */
    private val touched = mutableSetOf<String>()
    private val toEnd = mutableSetOf<String>()

    /**
     * How often everything was dropped, and how often something of a locked project was. An answer that was asked for
     * before the last time belongs to a standing that is over, and is not kept.
     */
    private var drops = 0
    private var closings = 0

    /** The owner opened this project with a touch, now. */
    fun openedHere(project: String) {
        touched += project
        toEnd -= project
    }

    /** The server was told that this project's unlock is over. */
    fun ended(project: String) {
        toEnd -= project
    }

    /** Ends, on the server, the unlocks this phone dropped. It tries once for each; what fails is tried at the next reading. */
    suspend fun endDropped() {
        for (project in toEnd.toList()) {
            try {
                api.lockAgain(project)
                toEnd -= project
            } catch (e: Refusal) {
                // Already over there: nothing is left to end.
                if (e.why == Why.Gone) toEnd -= project
            }
        }
    }

    /** The list without what an unlock lets in that this process did not open, or has dropped: such a project is locked here. */
    private fun mine(fresh: Queue): Queue {
        val others = fresh.open.filter { it.project !in touched }
        if (others.isEmpty()) return fresh
        val names = others.map { it.project }.toSet()
        toEnd += names
        return Queue(
            fresh.count,
            fresh.rows.filterNot { it is Row.Whole && it.through in names },
            fresh.reduced,
            (fresh.locked + names).distinct().sorted(),
            fresh.open - others.toSet(),
            fresh.cursor,
        )
    }

    /** Reads the queue again. A failure leaves what was read, and says so. */
    suspend fun refresh() {
        one.withLock {
            reading = true
            val at = drops
            try {
                endDropped()
                val read = api.queue()
                // Everything was dropped while this was asked for: the answer is of a standing that is over.
                if (at != drops) return@withLock
                queue = kept(mine(read))
                beside?.keepOnly(queue?.open.orEmpty().map { it.project }.toSet())
                endDropped()
                readings++
                readAt = clock()
                failed = null
                behind = false
            } catch (e: Refusal) {
                if (at == drops) failed = e.why
            } finally {
                reading = false
            }
        }
    }

    /**
     * The list as it was just read, with what an item's own reading added kept beside every item that is still the
     * same one (the same sealed bytes). The list has the sealed items alone: without this a screen that shows an item
     * would lose its facts and its detail at every wake. An item that changed, or left, keeps nothing.
     */
    private fun kept(fresh: Queue): Queue {
        val read = queue?.rows.orEmpty().filterIsInstance<Row.Whole>().filter { it.read }.associateBy { it.item.id }
        if (read.isEmpty()) return fresh
        return Queue(
            fresh.count,
            fresh.rows.map { row ->
                val old = (row as? Row.Whole)?.let { read[it.item.id] }
                if (row is Row.Whole && old != null && old.item.hash == row.item.hash) {
                    Row.Whole(row.item, row.through, true, old.facts, old.detail, old.reports, old.choices, old.page, old.reportsMore, old.advisory)
                } else {
                    row
                }
            },
            fresh.reduced, fresh.locked, fresh.open, fresh.cursor,
        )
    }

    suspend fun readReview() {
        val at = drops to closings
        val read = try {
            api.review()
        } catch (e: Refusal) {
            if (at.first == drops) failed = e.why
            null
        }
        // What was dropped while this was asked for stays dropped.
        if (at == drops to closings) review = read
    }

    fun closeReview() {
        review = null
    }

    /**
     * Reads, then holds the stream of wakes from where the list stood and reads again at each one, until cancelled.
     * A wake tells of what begins to wait on the owner. What leaves the list, and the reviews (proposals, mishaps),
     * which nobody waits for, wake nobody: for those the list is read again every [again] too.
     * When the server ends the stream (the session's time, an unlock's end) another is opened, after a new reading.
     */
    suspend fun follow() {
        var wait = 1_000L
        while (true) {
            try {
                refresh()
                if (failed == null) {
                    live = true
                    wait = 1_000L
                    coroutineScope {
                        val anew = launch {
                            while (true) {
                                delay(again)
                                refresh()
                            }
                        }
                        api.wakes(queue?.cursor.orEmpty()).conflate().collect { refresh() }
                        anew.cancel()
                    }
                }
            } catch (e: Refusal) {
                failed = e.why
            } finally {
                live = false
            }
            delay(wait)
            wait = (wait * 2).coerceAtMost(30_000L)
        }
    }

    /** Reads one item for itself: its facts, its detail, what is offered for its choices. */
    suspend fun read(id: String) {
        val at = drops
        try {
            val row = api.one(id)
            if (at != drops) return
            unreadable.remove(id)
            if (row is Row.Whole) put(row, moved = this.row(id)?.item?.hash != row.item.hash) else remove(listOf(id))
        } catch (e: Refusal) {
            if (at != drops) return
            if (e.why == Why.Gone) remove(listOf(id)) else unreadable[id] = e.why
        }
    }

    /** The server said that this phone decides nothing until then. */
    fun paused(until: String) {
        pausedUntil = until
    }

    /** Drops what an unlock that has run out let in. Call it now and then while the app is in view. */
    fun tick() {
        val now = clock()
        val ended = queue?.open.orEmpty().filter { over(it.until, now) }
        for (project in ended) dropLocked(project.project)
        if (pausedUntil.isNotEmpty() && over(pausedUntil, now)) pausedUntil = ""
    }

    /** The app left the screen. */
    fun background() {
        backgroundSince = clock()
    }

    /** The app is back. After five minutes away nothing of a locked project is left. */
    fun foreground() {
        if (backgroundSince != 0L && clock() - backgroundSince >= AWAY_MILLIS) dropLocked()
        backgroundSince = 0L
    }

    /** Still away after five minutes: the same, without waiting for the return. */
    suspend fun stillAway() {
        if (backgroundSince != 0L && clock() - backgroundSince >= AWAY_MILLIS) {
            dropLocked()
            endDropped()
        }
    }

    /**
     * Drops everything read through an unlock of [project], or of any project, and counts the project as locked on this
     * phone from now on: it takes a new touch to see it again. The server's unlock is ended by [endDropped].
     */
    fun dropLocked(project: String? = null) {
        beside?.keepOnly(queue?.open.orEmpty().map { it.project }.filter { project != null && it != project }.toSet())
        closings++
        val closing = if (project == null) touched.toSet() else setOf(project).intersect(touched)
        touched -= closing
        toEnd += closing
        val was = queue ?: return
        val gone = { through: String -> through.isNotEmpty() && (project == null || through == project) }
        val leaving = was.open.filter { gone(it.project) }
        queue = Queue(
            count = was.count,
            rows = was.rows.filterNot { it is Row.Whole && gone(it.through) },
            reduced = was.reduced,
            locked = (was.locked + leaving.map { it.project }).distinct().sorted(),
            open = was.open - leaving.toSet(),
            cursor = was.cursor,
        )
        review = null
        behind = true
    }

    /**
     * Drops everything: the app locked, or the phone is no longer paired. It hands back the projects whose unlock the
     * server may still count: the ones opened here, and the ones it was not told of yet. Nothing here remembers them
     * afterwards, so whoever drops tells the server ([com.arctop.seamless.phone.lock.AppLock.desk]).
     */
    fun dropAll(): Set<String> {
        val open = touched + toEnd
        beside?.dropAll()
        drops++
        touched.clear()
        toEnd.clear()
        queue = null
        review = null
        readAt = 0L
        failed = null
        behind = false
        pausedUntil = ""
        unreadable.clear()
        return open
    }

    fun row(id: String): Row.Whole? = queue?.rows?.firstOrNull { it is Row.Whole && it.item.id == id } as? Row.Whole

    /** Puts an item as it is now in the place of the one that was shown. */
    fun replace(fresh: Row.Whole) = put(fresh, moved = true)

    /** @param moved the item is another than the list had: the list, and its count, are behind. */
    private fun put(fresh: Row.Whole, moved: Boolean) {
        val was = queue ?: return
        queue = Queue(
            was.count, was.rows.map { if (it is Row.Whole && it.item.id == fresh.item.id) fresh else it },
            was.reduced, was.locked, was.open, was.cursor,
        )
        if (moved) behind = true
    }

    /** These no longer wait: decided here, or gone. */
    fun remove(ids: Collection<String>) {
        val was = queue ?: return
        queue = Queue(
            was.count, was.rows.filterNot { it is Row.Whole && it.item.id in ids },
            was.reduced, was.locked, was.open, was.cursor,
        )
        behind = true
    }

    companion object {
        const val AWAY_MILLIS: Long = 5 * 60 * 1000L
        const val AGAIN_MILLIS: Long = 2 * 60 * 1000L

        /** Whether a time the server stated is past. A time that cannot be read is past. */
        fun over(time: String, now: Long): Boolean = try {
            Instant.parse(time).toEpochMilli() <= now
        } catch (_: java.time.format.DateTimeParseException) {
            true
        }
    }
}
