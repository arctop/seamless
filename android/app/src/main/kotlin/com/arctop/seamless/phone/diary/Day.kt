package com.arctop.seamless.phone.diary

import com.arctop.seamless.phone.api.OwnerApi
import com.arctop.seamless.phone.api.Reading
import com.arctop.seamless.phone.home.Times
import com.arctop.seamless.phone.work.Answered
import com.arctop.seamless.phone.work.Question
import com.arctop.seamless.phone.work.counted
import com.arctop.seamless.phone.work.each
import com.arctop.seamless.phone.work.int
import com.arctop.seamless.phone.work.numbers
import com.arctop.seamless.phone.work.one
import com.arctop.seamless.phone.work.sure
import com.arctop.seamless.phone.work.whole
import java.time.DateTimeException
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.ZoneOffset
import java.time.format.DateTimeParseException

// One local day of the Diary, as the owner API answers it: for reading, and covered by no signature. It is read by the
// rules of work/Answers.kt.

/** What work took: busy time, agent time, model tokens, and how many sessions where that is said. */
class Use(val busySeconds: Long, val agentMinutes: Long, val tokens: Long, val sessions: Int)

/** A plan's steps at one moment. */
class Count(val closed: Int, val total: Int)

/** Something the day names. */
class Ref(
    val kind: String,
    val id: String,
    val title: String,
    val project: String,
    /** False when the thing is gone, or hidden from this phone. */
    val resolved: Boolean,
    val status: String,
)

/** A task that changed on the day. */
class Move(val task: Ref, val from: String, val to: String, val at: String, val created: Boolean, val claimed: Boolean, val closed: Boolean)

class SessionDay(
    val session: Ref,
    val harness: String,
    val model: String,
    val account: String,
    val about: String,
    /** The owner's verdict; empty for none. */
    val flag: String,
    val use: Use,
    /** It has no token record at all: its tokens are not known, which is not the same as none. */
    val unreported: Boolean = false,
    /** No busy time was recorded, and its agent time stands in for it. */
    val busyFromAgent: Boolean = false,
    /** It is in more than one thread, and counts in full in each. */
    val shared: Boolean = false,
)

/** One plan's or one project's work on the day. */
class Thread(
    val key: String,
    val isPlan: Boolean,
    val label: String,
    val project: String,
    val plan: String,
    val shipped: Boolean,
    val start: Count?,
    val end: Count?,
    val moved: List<Move>,
    val sessions: List<SessionDay>,
    val use: Use,
    val kept: List<Ref>,
    val commits: List<Ref>,
    val pinned: Boolean,
    /** How many of its sessions are in another thread too, and how many have no token record. */
    val shared: Int = 0,
    val unreported: Int = 0,
)

class Kept(val item: Ref, val isNew: Boolean, val at: String)

class Moment(val kind: String, val at: String, val text: String, val ref: Ref?, val session: Ref?)

class Agent(val harness: String, val model: String, val account: String, val use: Use)

class ProjectDay(val label: String, val use: Use)

/** The server's clock moving, on the day it does: the instant, and how far it is ahead of UTC from then on, in seconds. */
class ClockChange(val at: String, val ahead: Int)

class Day(
    /** The local day, as the server names it. */
    val day: String,
    val start: String,
    val end: String,
    val hours: Int,
    /** How far the server's clock is ahead of UTC when the day starts, in seconds; null when the server does not say. */
    val ahead: Int?,
    val clockChange: ClockChange?,
    /** It is still under way: every number is so far. */
    val today: Boolean,
    val earlier: String,
    /** Empty for today: there is nothing after it. */
    val later: String,
    /** The first day anything is recorded of, as this phone may read it; empty when the server names none. */
    val first: String,
    val headline: String,
    val character: String,
    val characterRule: String,
    val use: Use,
    val facts: Map<String, Int>,
    val spotlight: List<Thread>,
    val also: List<Thread>,
    /** The short sessions, which are in no thread: what they took together, and each of them. */
    val short: Use,
    val shortSessions: List<SessionDay>,
    /** Every task that closed on the day. Each is among what moved in its thread too. */
    val closed: List<Move>,
    val kept: List<Kept>,
    val moments: List<Moment>,
    val agents: List<Agent>,
    val projects: List<ProjectDay>,
    /** How many entries the server left out of a list, by the name it gives the list. */
    val more: Map<String, Int>,
    val locked: List<String>,
    override val unlocked: List<String>,
) : Answered {
    /** Nothing was recorded. */
    val quiet: Boolean
        get() = spotlight.isEmpty() && also.isEmpty() && kept.isEmpty() && moments.isEmpty() && use.sessions == 0 && short.sessions == 0
}

/** What the Diary asks: one day, or today for "". */
data class DayOf(val day: String) : Question<Day> {
    override suspend fun ask(api: OwnerApi, held: Day?): Day = api.diary(day)
}

/** A distance from UTC. One that no clock shows stays one ([DayClock]). */
private fun Long.toSeconds(): Int = coerceIn(Int.MIN_VALUE.toLong(), Int.MAX_VALUE.toLong()).toInt()

private fun use(of: Reading) = Use(
    of.whole(of.sure("busy_seconds")), of.whole(of.sure("agent_minutes")), of.whole(of.sure("tokens")), of.int("sessions"),
)

private fun count(of: Reading) = Count(of.int(of.sure("closed")), of.int(of.sure("total")))

private fun ref(of: Reading) = Ref(
    kind = of.text(of.sure("kind")),
    id = of.text(of.sure("id")),
    title = of.text(of.sure("title")),
    project = of.text(of.sure("project")),
    resolved = of.flag(of.sure("resolved")),
    status = of.text("status"),
)

private fun move(of: Reading) = Move(
    ref(of.obj(of.sure("task"))), of.text("from"), of.text(of.sure("to")), of.text(of.sure("at")),
    of.flag("created"), of.flag("claimed"), of.flag("closed"),
)

private fun session(of: Reading) = SessionDay(
    ref(of.obj(of.sure("session"))), of.text("harness"), of.text("model"), of.text("account"), of.text("about"), of.text("flag"),
    use(of.obj(of.sure("use"))), of.flag("unreported"), of.flag("busy_from_agent"), of.flag("shared"),
)

private fun thread(of: Reading) = Thread(
    key = of.text(of.sure("key")),
    isPlan = of.text(of.sure("kind")) == "plan",
    label = of.text(of.sure("label")),
    project = of.text(of.sure("project")),
    plan = of.text("plan"),
    shipped = of.flag("shipped"),
    start = of.one("start", ::count),
    end = of.one("end", ::count),
    moved = of.each(of.sure("moved"), ::move),
    sessions = of.each(of.sure("sessions"), ::session),
    use = use(of.obj(of.sure("use"))),
    kept = of.each(of.sure("kept"), ::ref),
    commits = of.each(of.sure("commits"), ::ref),
    pinned = of.flag("pinned"),
    shared = of.int("shared"),
    unreported = of.int("unreported"),
)

internal fun dayOf(of: Reading) = Day(
    day = of.text(of.sure("day")),
    start = of.text(of.sure("start")),
    end = of.text(of.sure("end")),
    hours = of.int(of.sure("hours")),
    ahead = if (of.has("utc_offset")) of.whole("utc_offset").toSeconds() else null,
    clockChange = of.one("clock_change") { ClockChange(it.text(it.sure("at")), it.whole(it.sure("utc_offset")).toSeconds()) },
    today = of.flag(of.sure("today")),
    earlier = of.text(of.sure("earlier")),
    // Never past today, whatever else the answer says.
    later = if (of.flag("today")) "" else of.text("later"),
    first = of.text("first"),
    headline = of.text(of.sure("headline")),
    character = of.text(of.sure("character")),
    characterRule = of.text("character_rule"),
    use = use(of.obj(of.sure("use"))),
    facts = of.numbers("facts"),
    spotlight = of.each(of.sure("spotlight"), ::thread),
    also = of.each(of.sure("also"), ::thread),
    short = use(of.obj(of.sure("short"))),
    shortSessions = of.each("short_sessions", ::session),
    closed = of.each("tasks_closed", ::move),
    kept = of.each(of.sure("kept")) { Kept(ref(it.obj(it.sure("item"))), it.flag("new"), it.text(it.sure("at"))) },
    moments = of.each(of.sure("moments")) {
        Moment(it.text(it.sure("kind")), it.text("at"), it.text(it.sure("text")), it.one("ref", ::ref), it.one("session", ::ref))
    },
    agents = of.each(of.sure("agents")) { Agent(it.text("harness"), it.text("model"), it.text("account"), use(it.obj(it.sure("use")))) },
    projects = of.each(of.sure("projects")) { ProjectDay(it.text(it.sure("label")), use(it.obj(it.sure("use")))) },
    more = of.one("more", ::counted).orEmpty(),
    locked = of.texts(of.sure("locked")),
    unlocked = of.texts(of.sure("unlocked")),
)

/** A day the server names, or null when it is none. */
internal fun dateOf(day: String): LocalDate? = try {
    LocalDate.parse(day)
} catch (_: DateTimeParseException) {
    null
}

/**
 * The clock a day is told by: the server's, which kept it. It is one distance from UTC, and on the day the server's
 * clock moves another one from that instant on.
 */
internal class DayClock private constructor(private val ahead: ZoneOffset, private val change: Instant?, private val then: ZoneOffset) {
    fun at(time: Instant): ZoneOffset = if (change == null || time < change) ahead else then

    /** Whether the phone's own clock shows the day the same: at its start, at its end, and where the server's moves. */
    fun isThePhones(day: Day, phone: ZoneId): Boolean {
        val ends = listOfNotNull(instant(day.start), change, instant(day.end)?.minusMillis(1))
        return ends.all { phone.rules.getOffset(it) == at(it) }
    }

    companion object {
        /** Null when the server does not say, or says what no clock shows: the times are then told by the phone's clock. */
        fun of(day: Day): DayClock? {
            val ahead = offset(day.ahead ?: return null) ?: return null
            val change = day.clockChange ?: return DayClock(ahead, null, ahead)
            return DayClock(ahead, instant(change.at) ?: return null, offset(change.ahead) ?: return null)
        }

        private fun offset(seconds: Int): ZoneOffset? = try {
            ZoneOffset.ofTotalSeconds(seconds)
        } catch (_: DateTimeException) {
            null
        }

        private fun instant(text: String): Instant? = Times.instant(text)
    }
}
