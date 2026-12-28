package com.arctop.seamless.phone.work

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Times
import com.arctop.seamless.phone.ui.CopyId
import com.arctop.seamless.phone.ui.Foreign
import com.arctop.seamless.phone.ui.Glyph
import com.arctop.seamless.phone.ui.Heading
import com.arctop.seamless.phone.ui.Label
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.Option
import com.arctop.seamless.phone.ui.Panel
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Type
import com.arctop.seamless.phone.ui.iso

private val PLANS = listOf("needs_you" to "needs you", "in_progress" to "in progress", "stalled" to "stalled", "ready" to "ready")
private val TASKS = listOf(
    "in_progress" to "in progress", "lapsed" to "with a lapsed claim", "unclaimed" to "that nobody holds", "ready" to "ready",
    "blocked" to "blocked", "waiting" to "waiting", "proposed" to "to approve",
)

/** The windows of the shipped plans, as the server names them, and their words. */
private val WINDOWS = listOf("24h" to "Day", "7d" to "Week", "30d" to "Month", "all" to "All")
private val SINCE = mapOf("24h" to "in the last 24 hours", "7d" to "in the last 7 days", "30d" to "in the last 30 days", "all" to "so far")

/** The longest title that stands whole in a list. Its own page shows all of it. */
internal const val TITLE = 140

/**
 * The Work tab: the plans still open, the tasks outside a plan, or what shipped, in the server's order and groups,
 * of every project or of one. It is for reading: nothing here writes, and no line for a terminal is built.
 */
@Composable
fun WorkScreen(desk: Desk, now: Long, started: Boolean) {
    val reads = desk.reads
    when (reads.view) {
        View.Tasks -> PageList(
            desk, TasksOf(reads.scope), now, started, "work", "the tasks",
            head = { page, again -> Head(desk, page, page.answer?.projects, page.answer?.locked, again) },
        ) { page, answer ->
            taskRows(desk, answer, now)
            tail(desk, TasksOf(reads.scope), page, answer.next)
            leftOut(desk, answer.locked.takeIf { reads.scope == null }.orEmpty(), answer.unlocked, "The tasks of these are left out above.")
        }
        else -> {
            val question = BoardOf(reads.scope, if (reads.view == View.Shipped) reads.window else "")
            PageList(
                desk, question, now, started, "work", "the board",
                head = { page, again -> Head(desk, page, page.answer?.projects, page.answer?.locked, again) },
            ) { page, answer ->
                planRows(desk, answer, reads.view == View.Shipped, now)
                tail(desk, question, page, answer.next)
                leftOut(desk, answer.locked.takeIf { reads.scope == null }.orEmpty(), answer.unlocked, "The plans of these are left out above.")
            }
        }
    }
}

@Composable
private fun Head(desk: Desk, page: Page<*>, projects: List<ProjectCount>?, locked: List<String>?, again: () -> Unit) {
    val reads = desk.reads
    Column(verticalArrangement = Arrangement.spacedBy(Space.m)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Heading("Work", Modifier.weight(1f))
            Again(page, "the board", again)
        }
        Scope(desk, projects.orEmpty(), locked.orEmpty())
        Segments(View.entries.map { it to it.word }, reads.view) { reads.view = it }
        if (reads.view == View.Shipped) Segments(WINDOWS, reads.window) { reads.window = it }
    }
}

/** Which project the tab is about. It opens to the menu the server's answer brings. */
@Composable
private fun Scope(desk: Desk, projects: List<ProjectCount>, locked: List<String>) {
    val reads = desk.reads
    val palette = LocalPalette.current
    var choosing by remember { mutableStateOf(false) }
    val shape = RoundedCornerShape(Space.radius)
    Row(
        Modifier.fillMaxWidth().defaultMinSize(minHeight = Space.target).clip(shape).background(palette.card, shape)
            .border(1.dp, palette.borderStrong, shape)
            .clickable(role = Role.Button, onClickLabel = if (choosing) "Close the list of projects" else "Choose a project") { choosing = !choosing }
            .semantics {
                testTag = "scope"
                stateDescription = if (choosing) "Open" else "Closed"
            }
            .padding(horizontal = Space.l, vertical = Space.m),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Say("In ", style = Type.body)
        val scope = reads.scope
        if (scope.isNullOrEmpty()) {
            Say(if (scope == null) "all projects" else "the global scope", Modifier.weight(1f), Type.strong)
        } else {
            Foreign(scope, Modifier.weight(1f), Type.strong)
        }
        Glyph(R.drawable.ic_chevron, palette.muted, Modifier.rotate(if (choosing) 270f else 90f))
    }
    if (!choosing) return
    val choose = { project: String? ->
        reads.scope = project
        choosing = false
    }
    Option("All projects", reads.scope == null, { choose(null) }, tag = "scope all")
    // The scope that is chosen stays in the menu, also when the list has nothing of it.
    val named = projects.map { it.project }
    for (one in projects) {
        val name = one.project
        Option(
            name.ifEmpty { "The global scope" }, reads.scope == name, { choose(name) }, tag = "scope $name", foreign = name.isNotEmpty(),
            note = one.count.toString() + if (reads.view == View.Tasks) " unfinished" else if (one.count == 1) " plan" else " plans",
        )
    }
    for (name in locked.filter { it !in named }) {
        Option(name, reads.scope == name, { choose(name) }, tag = "scope $name", foreign = true, note = "Locked")
    }
}

/** A few words of which one is chosen. */
@Composable
internal fun <T> Segments(all: List<Pair<T, String>>, chosen: T, onChoose: (T) -> Unit) {
    val palette = LocalPalette.current
    val shape = RoundedCornerShape(Space.radius)
    Row(Modifier.fillMaxWidth().background(palette.surface2, shape).padding(3.dp)) {
        for ((one, word) in all) {
            val on = one == chosen
            val inner = RoundedCornerShape(11.dp)
            Box(
                Modifier.weight(1f).defaultMinSize(minHeight = Space.target).clip(inner)
                    .background(if (on) (if (palette.dark) palette.surface3 else palette.surface) else Color.Transparent, inner)
                    .border(1.dp, if (on) palette.borderStrong else Color.Transparent, inner)
                    .selectable(on, role = Role.Tab) { onChoose(one) }
                    .semantics { testTag = "see $word" }
                    .padding(horizontal = 2.dp, vertical = Space.s),
                contentAlignment = Alignment.Center,
            ) {
                Say(
                    word,
                    style = Type.small.copy(
                        color = if (on) palette.ink else palette.muted, textAlign = TextAlign.Center,
                        fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal,
                    ),
                )
            }
        }
    }
}

/** A label over what follows it, with what it holds said beside it. */
internal fun LazyListScope.heading(key: String, text: String, beside: String = "") {
    item(key = "head $key") {
        Row(Modifier.padding(top = Space.xl, bottom = Space.s), verticalAlignment = Alignment.CenterVertically) {
            Label(text, Modifier.weight(1f))
            if (beside.isNotEmpty()) Say(beside, style = Type.small)
        }
    }
}

private fun LazyListScope.planRows(desk: Desk, answer: Plans, shipped: Boolean, now: Long) {
    val window = desk.reads.window
    if (answer.rows.isEmpty()) {
        item(key = "empty") {
            Nothing(if (shipped) "Nothing shipped ${SINCE[window].orEmpty()}." else "No plan is open.",
                "A plan appears here once an agent writes its first step.")
        }
        return
    }
    item(key = "counts") {
        val words = if (shipped) {
            some(answer.counts["shipped"] ?: 0, "plan", "plans") + " shipped " + SINCE[window].orEmpty() +
                if (window == "all") "" else ", ${answer.counts["shipped_all"] ?: 0} in all"
        } else {
            tallied(answer.counts, PLANS)
        }
        Say(words, Modifier.padding(top = Space.m, bottom = if (shipped) Space.m else 0.dp).semantics { testTag = "counts" })
    }
    var group = ""
    for (row in answer.rows) {
        if (row.state != group) {
            group = row.state
            if (!shipped) heading("plans ${row.key}", planGroup(group))
        }
        item(key = "plan ${row.key}") { PlanCard(desk, row, now) { desk.go(Place.Plan(row.project, row.plan)) } }
    }
}

@Composable
private fun PlanCard(desk: Desk, row: PlanRow, now: Long, onOpen: () -> Unit) {
    val palette = LocalPalette.current
    Card("plan ${row.plan}", "Open the plan", onOpen) {
        Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
            Label(iso(scopeName(row.project)), Modifier.weight(1f))
            Say(Times.waited(row.updated, now), style = Type.small)
        }
        Foreign(row.title, style = Type.strong, fold = TITLE)
        Foreign(
            row.lead,
            style = Type.small.copy(
                color = when (row.state) {
                    "needs_you" -> palette.wait
                    "ready" -> palette.ok
                    else -> palette.ink2
                },
            ),
        )
        val facts = listOf(
            if (row.steps.total == 0) "no steps yet" else "${row.steps.done} of ${row.steps.total} done",
            if (row.steps.inProgress > 0) "${row.steps.inProgress} in progress" else "",
            if (row.stalledDays > 0) "not moved for ${some(row.stalledDays, "day", "days")}" else "",
            if (row.status.isEmpty()) "" else "from plan mode, " + iso(row.status),
        )
        Say(facts.filter { it.isNotEmpty() }.joinToString(", "), style = Type.small)
        if (row.steps.total > 0) Progress(row.steps.done.toFloat() / row.steps.total)
        CopyId("plan:" + row.plan, "the plan's tag", whole = true)
        ToItem(desk, row.item)
    }
}

/** How much of a plan is done, as a line; the words over it say the same. */
@Composable
private fun Progress(share: Float) {
    val palette = LocalPalette.current
    Box(Modifier.padding(vertical = Space.xs).fillMaxWidth().height(4.dp).clip(CircleShape).background(palette.surface3)) {
        Box(Modifier.fillMaxWidth(share.coerceIn(0f, 1f)).height(4.dp).background(palette.ok, CircleShape))
    }
}

private fun LazyListScope.taskRows(desk: Desk, answer: Tasks, now: Long) {
    if (answer.rows.isEmpty()) {
        item(key = "empty") { Nothing("No task waits outside a plan.", "The steps of a plan are on the plan's own page.") }
        return
    }
    item(key = "counts") {
        Say(tallied(answer.counts, TASKS).ifEmpty { "None unfinished" }, Modifier.padding(top = Space.m).semantics { testTag = "counts" })
    }
    var group = ""
    for (row in answer.rows) {
        if (row.group != group) {
            group = row.group
            heading("tasks ${row.id}", taskGroup(group))
        }
        item(key = "task ${row.id}") { TaskCard(desk, row, now, desk.reads.scope == null) { desk.go(Place.Task(row.id)) } }
    }
}

@Composable
private fun TaskCard(desk: Desk, row: TaskRow, now: Long, named: Boolean, onOpen: () -> Unit) {
    val onOwner = row.group == "needs" || row.group == "proposed"
    Card("task ${row.id}", "Open the task", onOpen) {
        Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
            Label((if (row.kindIsGate) "Gate, " else "") + iso(row.word.text), Modifier.weight(1f), inkOf(row.word, onOwner))
            Say(Times.waited(row.closed.ifEmpty { row.updated }, now), style = Type.small)
        }
        Foreign(row.title, style = Type.strong, fold = TITLE)
        val gate = row.gate?.takeIf { it.open }
        if (gate != null) Say("Waits on ${whom(gate.who)}: ${brief(gate.decision.ifEmpty { gate.what })}", style = Type.small)
        if (row.blockedBy.isNotEmpty()) Say("Needs " + row.blockedBy.joinToString(", ") { needed(it, row.project) }, style = Type.small)
        if (row.lockedBlockers.isNotEmpty()) Say("Held by " + lockedIn(row.lockedBlockers), style = Type.small)
        val facts = listOf(
            if (named) iso(scopeName(row.project)) else "",
            if (row.plan.isEmpty()) "" else "plan " + iso(row.plan),
            heldBy(row.holder, row.claimLive, row.lease, now),
        ).filter { it.isNotEmpty() }
        if (facts.isNotEmpty()) Say(facts.joinToString(", "), style = Type.small)
        CopyId(row.id, "the task's id")
        ToItem(desk, row.item)
    }
}

internal fun whom(who: String): String = if (who == OWNER) "you" else iso(who)

/** Something that opens. The whole of it is one target; an id in it is another. */
@Composable
internal fun Card(
    tag: String,
    opens: String,
    onOpen: () -> Unit,
    line: Color = LocalPalette.current.border,
    content: @Composable ColumnScope.() -> Unit,
) {
    val palette = LocalPalette.current
    val shape = RoundedCornerShape(Space.radius)
    Column(
        Modifier.padding(bottom = Space.m).fillMaxWidth().clip(shape).background(palette.card, shape).border(1.dp, line, shape)
            .clickable(role = Role.Button, onClickLabel = opens, onClick = onOpen)
            .semantics(mergeDescendants = true) { testTag = tag }
            .padding(start = Space.l, end = Space.l, top = Space.l, bottom = Space.s),
        verticalArrangement = Arrangement.spacedBy(Space.xs),
        content = content,
    )
}

/** Nothing is there, and what would be. */
@Composable
internal fun Nothing(what: String, more: String) {
    Panel(Modifier.padding(top = Space.xl).semantics(mergeDescendants = true) { testTag = "empty" }) {
        Say(what, style = Type.strong)
        Say(more)
    }
}

/** The locked projects: what of them is not here, and what is only while they are open. */
internal fun LazyListScope.leftOut(desk: Desk, locked: List<String>, unlocked: List<String>, words: String) {
    if (locked.isEmpty() && unlocked.isEmpty()) return
    heading("locked", "Locked projects")
    if (unlocked.isNotEmpty()) {
        item(key = "unlocked") {
            Say(
                "Open on this phone: ${unlocked.joinToString(", ") { iso(it) }}. What was read with that is dropped when it locks.",
                Modifier.padding(bottom = Space.m).semantics { testTag = "unlocked" }, Type.small,
            )
        }
    }
    if (locked.isEmpty()) return
    item(key = "left-out") { Say(words, Modifier.padding(bottom = Space.m), Type.small) }
    for (name in locked.distinct()) item(key = "locked $name") { LockedProject(desk, name, Modifier.padding(bottom = Space.m)) }
}
