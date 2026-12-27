package com.arctop.seamless.phone.diary

import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.draggable
import androidx.compose.foundation.gestures.rememberDraggableState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Times
import com.arctop.seamless.phone.ui.Chip
import com.arctop.seamless.phone.ui.CopyId
import com.arctop.seamless.phone.ui.Foreign
import com.arctop.seamless.phone.ui.Glyph
import com.arctop.seamless.phone.ui.Heading
import com.arctop.seamless.phone.ui.Label
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.Panel
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Tone
import com.arctop.seamless.phone.ui.Type
import com.arctop.seamless.phone.ui.iso
import com.arctop.seamless.phone.work.Again
import com.arctop.seamless.phone.work.LongText
import com.arctop.seamless.phone.work.Nothing
import com.arctop.seamless.phone.work.Page
import com.arctop.seamless.phone.work.PageList
import com.arctop.seamless.phone.work.SessionId
import com.arctop.seamless.phone.work.heading
import com.arctop.seamless.phone.work.leftOut
import com.arctop.seamless.phone.work.scopeName
import com.arctop.seamless.phone.work.some
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import kotlin.math.abs

private val WEEKDAY = DateTimeFormatter.ofPattern("EEEE", Locale.US)
private val DATE = DateTimeFormatter.ofPattern("d MMMM yyyy", Locale.US)
private val SHORT = DateTimeFormatter.ofPattern("EEE d MMM", Locale.US)
private val CLOCK = DateTimeFormatter.ofPattern("HH:mm", Locale.US)

/** The days beside the one in view, as days the server can be asked for. "" where there is none, or none is known. */
internal class Near(val earlier: String, val later: String)

/**
 * The day before and the day after [asked]. The answer says them. Where there is none (it is on its way, or could not
 * be read) they are counted from the date, and never past the newest day the server has called [today].
 *
 * Going back ends at the [first] day anything is recorded of. While the server has named none, it does not end.
 */
internal fun beside(asked: String, answer: Day?, today: String, first: String): Near {
    val date = dateOf(answer?.day ?: asked)
    val begins = begins(date, answer?.first.orEmpty().ifEmpty { first })
    if (answer != null) return Near(if (begins) "" else answer.earlier, answer.later)
    if (date == null) return Near("", "")
    val newest = dateOf(today)
    val next = date.plusDays(1)
    return Near(if (begins) "" else date.minusDays(1).toString(), if (newest != null && !next.isAfter(newest)) next.toString() else "")
}

/** Whether nothing is recorded of any day before [date]. */
internal fun begins(date: LocalDate?, first: String): Boolean = dateOf(first)?.let { date != null && !date.isAfter(it) } ?: false

/**
 * The Diary: one local day of the server, as it answers it. Two controls and a swipe go to the days beside it, never
 * past today.
 */
@Composable
fun DiaryScreen(desk: Desk, now: Long, started: Boolean) {
    val reads = desk.reads
    val question = DayOf(reads.day)
    val held = reads.page(question).answer
    LaunchedEffect(held) { if (held != null && held.today) reads.today = held.day }
    val near by rememberUpdatedState(beside(reads.day, held, reads.today, reads.first))
    var pulled by remember { mutableFloatStateOf(0f) }
    val far = with(LocalDensity.current) { 88.dp.toPx() }
    PageList(
        desk, question, now, started, "diary", "the day",
        Modifier
            .draggable(
                rememberDraggableState { pulled += it }, Orientation.Horizontal,
                onDragStarted = { pulled = 0f },
                onDragStopped = { speed ->
                    val way = turned(pulled, speed, far)
                    pulled = 0f
                    val to = if (way < 0) near.earlier else if (way > 0) near.later else ""
                    if (to.isNotEmpty()) reads.day = to
                },
            )
            // The page follows the finger, and hardly does where there is no day to go to.
            .graphicsLayer {
                val open = if (pulled > 0) near.earlier.isNotEmpty() else near.later.isNotEmpty()
                translationX = pulled * if (open) 0.5f else 0.1f
                alpha = 1f - (abs(translationX) / size.width.coerceAtLeast(1f)).coerceAtMost(0.5f)
            },
        head = { page, again -> Head(desk, page, near, again) },
    ) { page, day ->
        val clock = DayClock.of(day)
        if (day.quiet) {
            item(key = "quiet") { Nothing("A quiet day.", "No session, task or item was recorded" + if (day.today) " yet." else ".") }
        } else {
            figures(day, clock)
            threads(desk, page, "work", "What was worked on", day.spotlight, clock)
            threads(desk, page, "also", "Also that day", day.also, clock)
            shortSessions(page, day)
            closed(desk, page, day, clock)
            moments(page, day, clock)
            kept(page, day, clock)
            uses(page, "agents", "Agents", day.agents.map { named(it.harness, it.model, it.account).ifEmpty { "Not named" } to it.use })
            uses(page, "projects", "Projects", day.projects.map { iso(it.label) to it.use })
        }
        leftOut(desk, day.locked, day.unlocked, "The work in these is not part of this page.")
    }
}

@Composable
private fun Head(desk: Desk, page: Page<Day>, near: Near, again: () -> Unit) {
    val palette = LocalPalette.current
    val reads = desk.reads
    val day = page.answer
    val date = dateOf(day?.day ?: reads.day)
    Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Turn("Earlier", near.earlier, back = true) { reads.day = near.earlier }
            Box(Modifier.weight(1f))
            Again(page, "the day", again)
            Box(Modifier.weight(1f))
            Turn("Later", near.later, back = false) { reads.day = near.later }
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            Label(date?.format(WEEKDAY) ?: "The Diary", Modifier.weight(1f))
            if (day != null && day.today) Say("today, so far", style = Type.small.copy(color = palette.ok))
        }
        Heading(date?.format(DATE) ?: "Today", Modifier.semantics { testTag = "date" })
        if (begins(date, day?.first.orEmpty().ifEmpty { reads.first })) {
            Say("Nothing is recorded of any day before this one.", Modifier.semantics { testTag = "first-day" }, Type.small)
        }
        if (reads.day.isNotEmpty() && day?.today != true) {
            Press("Back to today", { reads.day = "" }, tone = Tone.Quiet, tag = "to-today", minHeight = Space.target)
        }
        if (day != null) {
            Foreign(day.headline, Modifier.semantics { testTag = "headline" }, Type.section)
            if (day.character.isNotEmpty()) {
                Chip(iso(day.character), palette.brand, palette.brandSoft, Modifier.padding(top = Space.xs))
                if (day.characterRule.isNotEmpty()) Foreign(day.characterRule, style = Type.small)
            }
        }
    }
}

/**
 * Which way a swipe turned the page: back in time (-1) for one to the right, as a page turned back is, on (1) for one
 * to the left, and 0 for one that did neither. It goes [far], or it is a short one that is quick and all one way.
 *
 * @param speed how fast it went when the finger left, in the same measure a second.
 */
internal fun turned(pulled: Float, speed: Float, far: Float): Int = when {
    abs(pulled) >= far && pulled * speed >= -far * far -> if (pulled > 0) -1 else 1
    abs(pulled) >= far / 4 && abs(speed) >= far * 8 && pulled * speed > 0 -> if (pulled > 0) -1 else 1
    else -> 0
}

/** One of the two controls that turn the page. It names the day it goes to. */
@Composable
private fun Turn(word: String, to: String, back: Boolean, onTurn: () -> Unit) {
    val palette = LocalPalette.current
    val on = to.isNotEmpty()
    val named = dateOf(to)?.format(SHORT) ?: word
    Row(
        Modifier.defaultMinSize(minWidth = 64.dp, minHeight = Space.target).clip(CircleShape)
            .clickable(enabled = on, role = Role.Button, onClickLabel = "Show that day", onClick = onTurn)
            .semantics(mergeDescendants = true) {
                contentDescription = if (on) "$word, $named" else if (back) "No earlier day" else "No later day: this is the newest"
                testTag = if (back) "earlier" else "later"
            },
        horizontalArrangement = Arrangement.spacedBy(Space.xs), verticalAlignment = Alignment.CenterVertically,
    ) {
        val color = if (on) palette.brand else palette.faint
        if (back) Glyph(R.drawable.ic_chevron, color, Modifier.rotate(180f))
        Say(if (on) named else word, style = Type.small.copy(color = color))
        if (!back) Glyph(R.drawable.ic_chevron, color)
    }
}

/** "1h 20m", "35m", "under 1m". */
internal fun lasted(seconds: Long): String {
    val minutes = (seconds + 30) / 60
    return when {
        minutes == 0L -> if (seconds > 0) "under 1m" else "0m"
        minutes < 60 -> "${minutes}m"
        minutes % 60 == 0L -> "${minutes / 60}h"
        else -> "${minutes / 60}h ${minutes % 60}m"
    }
}

/** "950", "12.4k", "1.2M", "3B": one digit after the point, and none for nothing. */
internal fun compact(count: Long): String {
    if (count < 1000) return count.toString()
    var value = count.toDouble()
    for (unit in listOf("k", "M", "B")) {
        value /= 1000
        val tenths = Math.round(value * 10)
        if (tenths < 10_000 || unit == "B") return (tenths / 10).toString() + (if (tenths % 10 == 0L) "" else "." + tenths % 10) + unit
    }
    return count.toString()
}

/** What work took, as the desk leads with it: busy time first. @param unreported how many sessions the tokens leave out. */
private fun took(use: Use, unreported: Int = 0): String =
    "${lasted(use.busySeconds)} busy, ${lasted(use.agentMinutes * 60)} of agent time, ${compact(use.tokens)} model tokens" +
        if (unreported > 0) " (without ${some(unreported, "session", "sessions")} that left no token record)" else ""

/** What one session took. Where its busy time or its tokens were not recorded, it says so in their place. */
internal fun took(one: SessionDay): String {
    val use = one.use
    val agent = lasted(use.agentMinutes * 60) + " of agent time"
    return listOf(
        if (one.busyFromAgent) "$agent, busy time not recorded" else "${lasted(use.busySeconds)} busy, $agent",
        if (one.unreported) "no token record" else "${compact(use.tokens)} model tokens",
    ).joinToString(", ")
}

/** The day's counts this app has words for. The server may say more. */
private val COUNTS = listOf(
    Triple("plans_shipped", "plan shipped", "plans shipped"),
    Triple("tasks_closed", "task closed", "tasks closed"),
    Triple("tasks_created", "task created", "tasks created"),
    Triple("plans_drafted", "plan drafted", "plans drafted"),
    Triple("kept", "item kept", "items kept"),
    Triple("projects", "project", "projects"),
    Triple("unreported", "session without a token record", "sessions without a token record"),
)

private fun LazyListScope.figures(day: Day, clock: DayClock?) {
    item(key = "figures") {
        Panel(Modifier.padding(top = Space.l).semantics { testTag = "figures" }) {
            Label(if (day.today) "What the day took, so far" else "What the day took")
            Figure("Busy time", lasted(day.use.busySeconds))
            Figure("Agent time", lasted(day.use.agentMinutes * 60))
            Figure("Model tokens", compact(day.use.tokens))
            Figure("Sessions", (day.facts["sessions"] ?: day.use.sessions).toString())
            val counts = COUNTS.mapNotNull { (key, one, more) -> day.facts[key]?.takeIf { it > 0 }?.let { some(it, one, more) } }
            if (counts.isNotEmpty()) Say(counts.joinToString(", ") + ".", Modifier.semantics { testTag = "facts" })
            if (day.hours != 24) Say("The clock changed: this day has ${day.hours} hours.", style = Type.small)
            if (clock == null) Say("Times are by this phone's clock.", style = Type.small) else if (!clock.isThePhones(day, ZoneId.systemDefault())) {
                Say("Times are the server's.", style = Type.small)
            }
        }
    }
}

@Composable
private fun Figure(name: String, value: String) {
    Row(Modifier.fillMaxWidth().semantics(mergeDescendants = true) { }, horizontalArrangement = Arrangement.spacedBy(Space.m)) {
        Say(name, Modifier.weight(1f))
        Say(value, style = Type.strong)
    }
}

/** How many entries of a list stand there before it is unfolded. */
private const val SHOWN = 4

/** [all], or its first ones; whether it folds at all, and the press that opens or closes it. */
@Composable
private fun <T> Folded(page: Page<*>, name: String, all: List<T>, one: String, more: String, draw: @Composable (T) -> Unit) {
    val whole = page.unfolded[name] == true
    val folds = all.size > SHOWN + 1
    for (it in if (whole || !folds) all else all.take(SHOWN)) draw(it)
    if (folds) {
        Press(
            if (whole) "Fold them again" else "Show ${some(all.size - SHOWN, one, more)}", { page.unfolded[name] = !whole },
            Modifier.fillMaxWidth(), Tone.Quiet, tag = "$name fold", minHeight = Space.target,
        )
    }
}

private fun LazyListScope.threads(desk: Desk, page: Page<*>, name: String, label: String, all: List<Thread>, clock: DayClock?) {
    if (all.isEmpty()) return
    heading(name, label)
    all.forEachIndexed { i, thread -> item(key = "$name $i") { ThreadPanel(desk, page, "$name $i", thread, clock) } }
}

@Composable
private fun ThreadPanel(desk: Desk, page: Page<*>, name: String, thread: Thread, clock: DayClock?) {
    val palette = LocalPalette.current
    Panel(Modifier.padding(bottom = Space.m).semantics { testTag = "thread ${thread.key}" }) {
        Label(if (thread.isPlan) "Plan, " + iso(scopeName(thread.project)) else "Project")
        Foreign(thread.label, style = Type.strong, fold = 140)
        val end = thread.end
        if (end != null) {
            val start = thread.start
            Say(
                if (start == null || start.closed == end.closed) "${end.closed} of ${end.total} steps closed" else
                    "${end.closed} of ${end.total} steps closed, ${start.closed} at the day's start",
            )
        }
        if (thread.shipped) Say("Shipped: its last open step closed as done.", style = Type.strong.copy(color = palette.ok))
        if (thread.pinned) Say("You flagged a session in it.", style = Type.small)
        if (thread.moved.isNotEmpty()) {
            Label("Tasks")
            Folded(page, "$name moved", thread.moved, "more task", "more tasks") { MoveLine(desk, it, "moved", clock) }
        }
        if (thread.sessions.isNotEmpty()) {
            Label("Sessions")
            Folded(page, "$name sessions", thread.sessions, "more session", "more sessions") { SessionLines(it) }
        }
        if (thread.kept.isNotEmpty()) {
            Label("Kept")
            Folded(page, "$name kept", thread.kept, "more item", "more items") { RefLines(it, it.project != thread.project) }
        }
        if (thread.commits.isNotEmpty()) {
            Label("Commits")
            Folded(page, "$name commits", thread.commits, "more commit", "more commits") { RefLines(it, false) }
        }
        Say("In all " + took(thread.use, thread.unreported) + ".", style = Type.small)
        if (thread.shared > 0) {
            Say(some(thread.shared, "session is", "sessions are") + " in other work too, and counted in full in each.", style = Type.small)
        }
        if (thread.isPlan && thread.plan.isNotEmpty()) {
            Press("Open the plan", { desk.go(Place.Plan(thread.project, thread.plan)) }, Modifier.fillMaxWidth(),
                tag = "plan ${thread.plan}", minHeight = Space.target)
        }
    }
}

/** A task that changed on the day, and how. It opens the task, where that is still there. */
@Composable
private fun MoveLine(desk: Desk, move: Move, tag: String, clock: DayClock?) {
    val palette = LocalPalette.current
    val opens = move.task.resolved && move.task.kind == "task"
    val status = { text: String -> iso(text.replace('_', ' ')) }
    Row(
        Modifier.fillMaxWidth().defaultMinSize(minHeight = Space.target)
            .then(
                if (opens) Modifier.clickable(role = Role.Button, onClickLabel = "Open the task") { desk.go(Place.Task(move.task.id)) } else Modifier,
            )
            .semantics(mergeDescendants = true) { testTag = "$tag ${move.task.id}" },
        horizontalArrangement = Arrangement.spacedBy(Space.s), verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Foreign(move.task.title, style = Type.body.copy(color = palette.ink), fold = 140)
            Say(
                when {
                    move.created && move.from.isEmpty() -> "created, now ${status(move.to)}"
                    move.from.isEmpty() || move.from == move.to -> status(move.to) + if (move.claimed) ", claimed on the day" else ""
                    else -> "${status(move.from)}, then ${status(move.to)}"
                } + ", " + at(move.at, clock),
                style = Type.small.copy(color = if (move.closed) palette.ok else palette.muted),
            )
        }
        if (opens) Glyph(R.drawable.ic_chevron, palette.faint, size = Space.l)
    }
}

@Composable
private fun SessionLines(one: SessionDay) {
    Column(Modifier.fillMaxWidth()) {
        if (one.about.isNotEmpty()) Foreign(one.about, style = Type.body.copy(color = LocalPalette.current.ink), fold = 200)
        val facts = listOf(
            named(one.harness, one.model), took(one), if (one.shared) "in other work too" else "", if (one.account.isEmpty()) "" else "account " + iso(one.account),
            if (one.flag.isEmpty()) "" else "you flagged it " + iso(one.flag),
        )
        Say(facts.filter { it.isNotEmpty() }.joinToString(", "), style = Type.small)
        SessionId(one.session.title, one.session.id)
    }
}

/** How many a list of the day has, with what the server left out because it is longer than an answer may be. */
private fun Day.counted(name: String, list: List<*>): String = (list.size + (more[name] ?: 0)).toString()

/** Says what was left out of a list. */
@Composable
private fun LeftOut(day: Day, name: String) {
    val count = day.more[name] ?: 0
    if (count > 0) Say("$count more on the console.", style = Type.small)
}

/** The sessions that are in no thread: together, and each. */
private fun LazyListScope.shortSessions(page: Page<*>, day: Day) {
    if (day.short.sessions == 0 && day.shortSessions.isEmpty()) return
    heading("short", "Short sessions", day.short.sessions.toString())
    item(key = "short") {
        Panel(Modifier.semantics { testTag = "short" }) {
            Say("In all " + took(day.short) + ".", style = Type.small)
            Folded(page, "short", day.shortSessions, "more session", "more sessions") { SessionLines(it) }
            LeftOut(day, "short_sessions")
        }
    }
}

/** Every task that closed on the day, whatever work it was part of. */
private fun LazyListScope.closed(desk: Desk, page: Page<*>, day: Day, clock: DayClock?) {
    if (day.closed.isEmpty()) return
    heading("closed", "Tasks closed", day.counted("tasks_closed", day.closed))
    item(key = "closed") {
        Panel(Modifier.semantics { testTag = "closed" }) {
            Folded(page, "closed", day.closed, "more task", "more tasks") { MoveLine(desk, it, "closed", clock) }
            LeftOut(day, "tasks_closed")
        }
    }
}

private val KINDS = setOf("memory", "note", "trial", "commit", "task", "plan", "project")

/** Something the day names, with its id to copy. */
@Composable
private fun RefLines(ref: Ref, named: Boolean, more: String = "") {
    Column(Modifier.fillMaxWidth()) {
        val commit = ref.kind == "commit"
        if (!commit || ref.title != ref.id) Foreign(ref.title, style = Type.body.copy(color = LocalPalette.current.ink), fold = 200)
        val facts = listOf(
            if (commit) "" else iso(ref.kind), more, if (named) "in " + iso(scopeName(ref.project)) else "",
            if (ref.resolved) "" else "no longer there",
        ).filter { it.isNotEmpty() }
        if (facts.isNotEmpty()) Say(facts.joinToString(", "), style = Type.small)
        CopyId(ref.id, if (ref.kind in KINDS) "the ${ref.kind}'s id" else "the id")
    }
}

/** Handed names in a row, each set apart, without the empty ones. */
private fun named(vararg names: String): String = names.filter { it.isNotEmpty() }.joinToString(", ") { iso(it) }

/** A time of the day, by the clock the day was kept by; by this phone's when the server does not say which that is. */
private fun at(time: String, clock: DayClock?): String =
    Times.instant(time)?.let { CLOCK.format(it.atZone(clock?.at(it) ?: ZoneId.systemDefault())) } ?: iso(time)

private fun LazyListScope.kept(page: Page<*>, day: Day, clock: DayClock?) {
    heading("kept", "Kept", if (day.kept.isEmpty()) "" else day.counted("kept", day.kept))
    item(key = "kept") {
        Panel(Modifier.semantics { testTag = "kept" }) {
            if (day.kept.isEmpty()) Say("Nothing was written down.", style = Type.small)
            Folded(page, "kept", day.kept, "more item", "more items") {
                RefLines(it.item, true, (if (it.isNew) "new, " else "changed, ") + at(it.at, clock))
            }
            LeftOut(day, "kept")
        }
    }
}

private fun LazyListScope.moments(page: Page<*>, day: Day, clock: DayClock?) {
    if (day.moments.isEmpty()) return
    heading("moments", "Moments", day.counted("moments", day.moments))
    item(key = "moments") {
        Panel(Modifier.semantics { testTag = "moments" }) {
            Folded(page, "moments", day.moments, "more moment", "more moments") { MomentLines(page, "moment ${day.moments.indexOf(it)}", it, clock) }
            LeftOut(day, "moments")
        }
    }
}

@Composable
private fun MomentLines(page: Page<*>, name: String, one: Moment, clock: DayClock?) {
    val palette = LocalPalette.current
    Column(Modifier.fillMaxWidth()) {
        val word = when (one.kind) {
            "shipped" -> "Shipped"
            "commit" -> "Commit"
            "flag" -> "You flagged a session"
            "mishap" -> "Mishap"
            else -> iso(one.kind)
        }
        Label(
            word + if (one.at.isEmpty()) "" else ", " + at(one.at, clock),
            color = when (one.kind) {
                "shipped" -> palette.ok
                "mishap" -> palette.danger
                else -> palette.muted
            },
        )
        LongText(page, name, one.text, Type.body.copy(color = palette.ink))
        val session = one.session
        if (session != null) SessionId(session.title, session.id)
        val ref = one.ref
        if (one.kind == "commit" && ref != null) CopyId(ref.id, "the commit's id")
    }
}

private fun LazyListScope.uses(page: Page<*>, name: String, label: String, all: List<Pair<String, Use>>) {
    if (all.isEmpty()) return
    heading(name, label)
    item(key = name) {
        Panel(Modifier.semantics { testTag = name }) {
            Folded(page, name, all, "more", "more") { (who, use) ->
                Column(Modifier.fillMaxWidth().semantics(mergeDescendants = true) { }) {
                    Say(who, style = Type.body.copy(color = LocalPalette.current.ink))
                    Say(took(use) + if (use.sessions > 0) ", " + some(use.sessions, "session", "sessions") else "", style = Type.small)
                }
            }
        }
    }
}
