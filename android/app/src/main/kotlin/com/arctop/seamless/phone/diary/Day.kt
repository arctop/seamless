package com.arctop.seamless.phone.diary

import com.arctop.seamless.phone.api.OwnerApi
import com.arctop.seamless.phone.api.Reading
import com.arctop.seamless.phone.work.Answered
import com.arctop.seamless.phone.work.Question
import com.arctop.seamless.phone.work.each
import com.arctop.seamless.phone.work.int
import com.arctop.seamless.phone.work.numbers
import com.arctop.seamless.phone.work.one
import com.arctop.seamless.phone.work.sure
import com.arctop.seamless.phone.work.whole
import java.time.Duration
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
)

class Kept(val item: Ref, val isNew: Boolean, val at: String)

class Moment(val kind: String, val at: String, val text: String, val ref: Ref?, val session: Ref?)

class Agent(val harness: String, val model: String, val account: String, val use: Use)

class ProjectDay(val label: String, val use: Use)

class Day(
    /** The local day, as the server names it. */
    val day: String,
    val start: String,
    val end: String,
    val hours: Int,
    /** It is still under way: every number is so far. */
    val today: Boolean,
    val earlier: String,
    /** Empty for today: there is nothing after it. */
    val later: String,
    val headline: String,
    val character: String,
    val characterRule: String,
    val use: Use,
    val facts: Map<String, Int>,
    val spotlight: List<Thread>,
    val also: List<Thread>,
    val short: Use,
    val kept: List<Kept>,
    val moments: List<Moment>,
    val agents: List<Agent>,
    val projects: List<ProjectDay>,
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

private fun thread(of: Reading) = Thread(
    key = of.text(of.sure("key")),
    isPlan = of.text(of.sure("kind")) == "plan",
    label = of.text(of.sure("label")),
    project = of.text(of.sure("project")),
    plan = of.text("plan"),
    shipped = of.flag("shipped"),
    start = of.one("start", ::count),
    end = of.one("end", ::count),
    moved = of.each(of.sure("moved")) {
        Move(
            ref(it.obj(it.sure("task"))), it.text("from"), it.text(it.sure("to")), it.text(it.sure("at")),
            it.flag("created"), it.flag("claimed"), it.flag("closed"),
        )
    },
    sessions = of.each(of.sure("sessions")) {
        SessionDay(
            ref(it.obj(it.sure("session"))), it.text("harness"), it.text("model"), it.text("account"), it.text("about"), it.text("flag"),
            use(it.obj(it.sure("use"))),
        )
    },
    use = use(of.obj(of.sure("use"))),
    kept = of.each(of.sure("kept"), ::ref),
    commits = of.each(of.sure("commits"), ::ref),
    pinned = of.flag("pinned"),
)

internal fun dayOf(of: Reading) = Day(
    day = of.text(of.sure("day")),
    start = of.text(of.sure("start")),
    end = of.text(of.sure("end")),
    hours = of.int(of.sure("hours")),
    today = of.flag(of.sure("today")),
    earlier = of.text(of.sure("earlier")),
    // Never past today, whatever else the answer says.
    later = if (of.flag("today")) "" else of.text("later"),
    headline = of.text(of.sure("headline")),
    character = of.text(of.sure("character")),
    characterRule = of.text("character_rule"),
    use = use(of.obj(of.sure("use"))),
    facts = of.numbers("facts"),
    spotlight = of.each(of.sure("spotlight"), ::thread),
    also = of.each(of.sure("also"), ::thread),
    short = use(of.obj(of.sure("short"))),
    kept = of.each(of.sure("kept")) { Kept(ref(it.obj(it.sure("item"))), it.flag("new"), it.text(it.sure("at"))) },
    moments = of.each(of.sure("moments")) {
        Moment(it.text(it.sure("kind")), it.text("at"), it.text(it.sure("text")), it.one("ref", ::ref), it.one("session", ::ref))
    },
    agents = of.each(of.sure("agents")) { Agent(it.text("harness"), it.text("model"), it.text("account"), use(it.obj(it.sure("use")))) },
    projects = of.each(of.sure("projects")) { ProjectDay(it.text(it.sure("label")), use(it.obj(it.sure("use")))) },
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
 * The clock the day was kept by, which is the server's: the phone's own zone where that has the same two midnights,
 * else the distance from UTC the day began with.
 */
internal fun zoneOf(day: Day, phone: ZoneId = ZoneId.systemDefault()): ZoneId {
    val date = dateOf(day.day) ?: return phone
    val (start, end) = try {
        Instant.parse(day.start) to Instant.parse(day.end)
    } catch (_: DateTimeParseException) {
        return phone
    }
    if (date.atStartOfDay(phone).toInstant() == start && date.plusDays(1).atStartOfDay(phone).toInstant() == end) return phone
    val ahead = Duration.between(start, date.atStartOfDay(ZoneOffset.UTC).toInstant()).seconds
    return if (ahead in -64_800..64_800) ZoneOffset.ofTotalSeconds(ahead.toInt()) else phone
}
