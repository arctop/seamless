package com.arctop.seamless.phone.work

import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import com.arctop.seamless.phone.api.OwnerApi
import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.api.Why
import com.arctop.seamless.phone.diary.Day
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Shelf
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

/** What else is in memory of the server's answers, beside Home's list. Shelf calls it where it drops its own. */
interface Beside {
    /** The locked projects this phone has open now, as Home's list has them: what was read through any other one goes. */
    fun keepOnly(open: Set<String>)

    /** The app locked, or the pairing ended. */
    fun dropAll()
}

/** One question to the owner API, and with it one page of the Work tab or of the Diary. */
interface Question<T : Answered> {
    /** [held] is what the phone has of it now: a list that was read on to its third page is read again as long. */
    suspend fun ask(api: OwnerApi, held: T?): T

    /** [held] with the page after it. */
    suspend fun more(api: OwnerApi, held: T): T = held

    /** The project it is about, where it is about one: the one a lock would close. Null for none, "" for the global scope. */
    val project: String? get() = null
}

private const val PAGE = 50

/** The most rows the server puts on one page. */
private const val MOST = 200

private fun again(rows: Int?): Int = (rows ?: 0).coerceIn(PAGE, MOST)

/** @param shipped empty for the plans still open, else the shipped ones of this window: 24h, 7d, 30d or all. */
data class BoardOf(override val project: String?, val shipped: String = "") : Question<Plans> {
    override suspend fun ask(api: OwnerApi, held: Plans?) = api.plans(project, shipped, "", again(held?.rows?.size))

    override suspend fun more(api: OwnerApi, held: Plans) = held.with(api.plans(project, shipped, held.next, PAGE))
}

data class PlanOf(override val project: String, val slug: String) : Question<Plan> {
    override suspend fun ask(api: OwnerApi, held: Plan?) = api.plan(project, slug)
}

data class TasksOf(override val project: String?) : Question<Tasks> {
    override suspend fun ask(api: OwnerApi, held: Tasks?) = api.tasks(project, "", again(held?.rows?.size))

    override suspend fun more(api: OwnerApi, held: Tasks) = held.with(api.tasks(project, held.next, PAGE))
}

data class TaskOf(val id: String) : Question<Task> {
    override suspend fun ask(api: OwnerApi, held: Task?) = api.task(id)
}

/** What the phone holds of one question: the answer, from when it is, and what became of the last reading. */
class Page<T : Answered> internal constructor() {
    var answer: T? by mutableStateOf(null)
        internal set

    /** When [answer] was read, by this phone's clock. */
    var readAt: Long by mutableLongStateOf(0L)
        internal set
    var reading: Boolean by mutableStateOf(false)
        internal set

    /** Why the last reading failed; null when it did not. */
    var failed: Refusal? by mutableStateOf(null)
        internal set

    /** Why the next page could not be read; null lets it be read. */
    var stuck: Refusal? by mutableStateOf(null)
        internal set

    /** Where the owner is in it, and what they unfolded: in memory, like the rest, so that a way back finds it. */
    val list = LazyListState()
    val unfolded = mutableStateMapOf<String, Boolean>()

    internal val one = Mutex()
}

/** What the Work tab lists. */
enum class View(val word: String) { Plans("Plans"), Tasks("Tasks"), Shipped("Shipped") }

/**
 * Everything the Work tab and the Diary have read, in memory and nowhere else: no file, no saved state.
 *
 * An answer says which locked projects were open to this phone when it was read. It is kept only as long as Home's
 * list has every one of them open: when one locks, runs out or is dropped after five minutes away, the whole answer
 * goes, and so does each place that names something of that project.
 */
class Reads(
    private val api: OwnerApi,
    private val shelf: Shelf,
    private val places: MutableList<Place>,
    private val clock: () -> Long,
) : Beside {
    /** The last pages looked at: the oldest look makes room. */
    private val pages = object : LinkedHashMap<Question<*>, Page<*>>(16, 0.75f, true) {
        override fun removeEldestEntry(eldest: Map.Entry<Question<*>, Page<*>>): Boolean = size > KEPT
    }
    private var open: Set<String> = emptySet()

    /** What the Work tab shows: the scope (null for every project, "" for the global one), the list, and since when shipped. */
    var scope: String? by mutableStateOf(null)
    var view: View by mutableStateOf(View.Plans)
    var window: String by mutableStateOf("7d")

    /** The Diary's day; "" for today. */
    var day: String by mutableStateOf("")

    /** The newest day the server has called today; "" while none is known. */
    var today: String by mutableStateOf("")

    /**
     * The first day the server has anything recorded of, as the newest answer held here has it; "" while none names one.
     * A locked project that is open may be what has it, so it is not kept beside the answers: it goes with them.
     */
    val first: String
        get() {
            drops
            return pages.values.mapNotNull { page -> (page.answer as? Day)?.first?.takeIf { it.isNotEmpty() }?.let { page.readAt to it } }
                .maxByOrNull { it.first }?.second.orEmpty()
        }

    /** How often everything was dropped: an answer that was on its way when it was is not kept. */
    private var era = 0

    /** Moves when a page is dropped: the screen that draws it then asks for its page anew, and reads that. */
    private var drops: Int by mutableIntStateOf(0)

    @Suppress("UNCHECKED_CAST") // A question's page is made here alone, for that question.
    fun <T : Answered> page(question: Question<T>): Page<T> {
        drops
        return pages.getOrPut(question) { Page<T>() } as Page<T>
    }

    /** Reads it again. A failure leaves what was read, and says so; a refusal of the thing itself does not. */
    suspend fun <T : Answered> read(question: Question<T>) {
        val page = page(question)
        page.one.withLock {
            val from = era
            page.reading = true
            try {
                val answer = kept { question.ask(api, page.answer) }
                if (from != era) return
                page.answer = answer
                page.readAt = clock()
                page.failed = null
                page.stuck = null
            } catch (e: Refusal) {
                if (from != era) return
                page.failed = e
                // The thing itself was refused: it is gone, or its project is locked. What was read of it goes too.
                if (e.why == Why.Gone) page.answer = null
            } finally {
                page.reading = false
            }
        }
    }

    /** Reads the page after what is there. */
    suspend fun <T : Answered> more(question: Question<T>) {
        val page = page(question)
        val before = page.answer ?: return
        page.one.withLock {
            // The list was read anew, or dropped, while this waited.
            if (page.answer !== before) return
            val from = era
            try {
                val longer = kept { question.more(api, before) }
                if (from == era && page.answer === before) page.answer = longer
            } catch (e: Refusal) {
                if (from == era) page.stuck = e
            }
        }
    }

    /**
     * An answer that may be kept. One that was read through an unlock Home's list does not have open is no such: the
     * list is read first, because it alone says until when; then the question is asked again.
     */
    private suspend fun <T : Answered> kept(ask: suspend () -> T): T {
        repeat(2) {
            val answer = ask()
            if (openNow().containsAll(answer.unlocked)) return answer
            shelf.refresh()
            shelf.failed?.let { throw Refusal(it) }
            if (openNow().containsAll(answer.unlocked)) return answer
        }
        throw Refusal(Why.Server)
    }

    private fun openNow(): Set<String> = shelf.queue?.open.orEmpty().map { it.project }.toSet()

    /** The project a place is in, as far as this phone was told. */
    private fun projectOf(place: Place): String? = when (place) {
        is Place.Plan -> place.project
        is Place.Task -> (pages[TaskOf(place.id)]?.answer as? Task)?.project
        else -> null
    }

    override fun keepOnly(open: Set<String>) {
        val shut = this.open - open
        this.open = open
        // A place may name something of a project that is shut now (a plan's slug): it goes, and leaves the project's name.
        val told = mutableSetOf<String>()
        for (i in places.indices.reversed()) {
            val project = projectOf(places[i])?.takeIf { it in shut } ?: continue
            if (told.add(project)) places[i] = Place.Shut(project) else places.removeAt(i)
        }
        for ((question, page) in pages.entries.toList()) {
            if (question.project !in shut && open.containsAll(page.answer?.unlocked.orEmpty())) continue
            pages.remove(question)
            page.answer = null
            drops++
        }
    }

    override fun dropAll() {
        era++
        for (page in pages.values) page.answer = null
        pages.clear()
        drops++
        open = emptySet()
        scope = null
        view = View.Plans
        window = "7d"
        day = ""
        today = ""
    }

    companion object {
        /** How many pages are held at most. */
        const val KEPT = 40
    }
}
