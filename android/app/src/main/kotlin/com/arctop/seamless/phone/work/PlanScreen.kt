package com.arctop.seamless.phone.work

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Tab
import com.arctop.seamless.phone.home.Times
import com.arctop.seamless.phone.ui.CopyId
import com.arctop.seamless.phone.ui.Foreign
import com.arctop.seamless.phone.ui.Glyph
import com.arctop.seamless.phone.ui.Hairline
import com.arctop.seamless.phone.ui.Label
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.Notice
import com.arctop.seamless.phone.ui.Panel
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Tone
import com.arctop.seamless.phone.ui.Type
import com.arctop.seamless.phone.ui.iso

/** What is read inside the tabs, above the board: a plan, a task, or that a project is locked again. */
@Composable
fun WorkPlace(place: Place, desk: Desk, now: Long, started: Boolean) {
    when (place) {
        is Place.Plan -> PlanScreen(desk, PlanOf(place.project, place.slug), now, started)
        is Place.Task -> TaskScreen(desk, TaskOf(place.id), now, started)
        is Place.Shut -> ShutScreen(desk, place.project)
        else -> {}
    }
}

/** The bar of a page: the way back, where it belongs, and the button that reads it again. */
@Composable
internal fun Bar(desk: Desk, page: Page<*>?, label: String, what: String, again: () -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Box(
            Modifier.size(Space.target)
                .clickable(role = Role.Button, onClickLabel = "Back", onClick = desk::back)
                .semantics {
                    contentDescription = "Back"
                    testTag = "back"
                },
            contentAlignment = Alignment.CenterStart,
        ) { Glyph(R.drawable.ic_back, LocalPalette.current.ink) }
        Label(label, Modifier.weight(1f))
        if (page != null) Again(page, what, again)
    }
}

/** Something of this project stood here, and it is locked again: nothing of that is left but the project's name. */
@Composable
private fun ShutScreen(desk: Desk, project: String) {
    Column(Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = Space.l), verticalArrangement = Arrangement.spacedBy(Space.m)) {
        Bar(desk, null, "Locked again", "", {})
        if (desk.shelf.queue?.open.orEmpty().any { it.project == project }) {
            Say("It is open again on this phone.", style = Type.strong)
            Press("Show its plans", {
                desk.places.clear()
                desk.tab = Tab.Work
                desk.reads.view = View.Plans
                desk.reads.scope = project
            }, Modifier.fillMaxWidth(), tag = "show-plans")
        } else {
            Say("What you were reading was dropped when the project locked.")
            LockedProject(desk, project)
        }
    }
}

/** The steps drawn of a long column before it is unfolded. */
private const val SHOWN = 6

/**
 * One plan: its sentence, its steps in the server's columns, and what waits for what, as lists. The narrative is
 * somebody's words, below everything the server computed.
 */
@Composable
private fun PlanScreen(desk: Desk, question: PlanOf, now: Long, started: Boolean) {
    PageList(
        desk, question, now, started, "plan", "the plan",
        head = { page, again ->
            Bar(desk, page, iso(scopeName(question.project)), "the plan", again)
            page.answer?.let { Head(desk, page, it) }
        },
    ) { page, plan ->
        val graph = plan.graph
        for (lane in plan.lanes) lane(desk, page, lane, graph?.start.orEmpty(), plan.row.project, now)
        if (graph != null) dependencies(desk, page, plan, graph)
        if (plan.body.isNotEmpty()) said("narrative", "What the plan's note says", plan.body, plan.bodyCut, page)
        attached(plan)
        if (plan.unlocked.isNotEmpty()) leftOut(desk, emptyList(), plan.unlocked, "")
    }
}

@Composable
private fun Head(desk: Desk, page: Page<Plan>, plan: Plan) {
    val palette = LocalPalette.current
    val row = plan.row
    Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
        Foreign(row.title, Modifier.semantics { heading() }, Type.title)
        val ink = when (row.state) {
            "needs_you" -> palette.wait
            "ready" -> palette.ok
            else -> palette.ink2
        }
        Foreign(row.lead, Modifier.semantics { testTag = "sentence" }, Type.strong.copy(color = ink))
        if (row.rest.isNotEmpty()) LongText(page, "rest", row.rest)
        if (plan.lead.isNotEmpty()) LongText(page, "lead", plan.lead)
        val steps = row.steps
        val facts = listOf(
            planGroup(row.state),
            if (steps.total == 0) "no steps yet" else "${steps.done} of ${steps.total} steps closed",
            if (steps.dropped > 0) "${steps.dropped} of them dropped" else "",
            if (steps.gatesOpen > 0) some(steps.gatesOpen, "open gate", "open gates") else "",
            if (row.stalledDays > 0) "not moved for ${some(row.stalledDays, "day", "days")}" else "",
            if (row.source == "capture") "from plan mode" + if (row.status.isEmpty()) "" else ", " + iso(row.status) else "",
            "last moved " + Times.local(row.updated),
        )
        Say(facts.filter { it.isNotEmpty() }.joinToString(", ") + ".", style = Type.small)
        if (plan.pace.isNotEmpty()) Foreign(plan.pace, style = Type.small)
        CopyId("plan:" + row.plan, "the plan's tag", whole = true)
        if (row.canApprove) {
            val item = desk.waits(row.item)
            Notice(
                "This plan waits for your approval." +
                    if (item == null) " Home's list does not have it now: read that again, or approve it on the console." else "",
                tag = "approval",
            )
            if (item != null) Press("Read and decide", { desk.go(Place.Decide(item.item.id)) }, Modifier.fillMaxWidth(), Tone.Primary,
                tag = "decide ${item.item.id}")
        }
    }
}

private fun LazyListScope.lane(desk: Desk, page: Page<*>, lane: Lane, start: List<String>, project: String, now: Long) {
    if (lane.steps.isEmpty()) return
    val name = "lane ${lane.key}"
    val done = lane.key == "done"
    val can = lane.steps.count { it.id in start }
    heading(name, lane(lane.key), if (can > 0) "$can can start" else if (done) "${lane.steps.size}" else "")
    val whole = page.unfolded[name] == true
    // What is done is history: it stands folded. A long column shows its first steps.
    val most = if (done) 0 else SHOWN
    val shown = if (whole || !done && lane.steps.size <= SHOWN + 1) lane.steps else lane.steps.take(most)
    for (step in shown) item(key = "$name ${step.id}") { StepCard(desk, step, project, now) }
    if (shown.size < lane.steps.size || whole) {
        item(key = "$name fold") {
            val left = lane.steps.size - most
            Press(
                if (whole) "Fold them again" else if (done) "Show ${some(left, "closed step", "closed steps")}" else "Show $left more steps",
                { page.unfolded[name] = !whole }, Modifier.fillMaxWidth(), Tone.Quiet, tag = "$name fold", minHeight = Space.target,
            )
        }
    }
}

@Composable
private fun StepCard(desk: Desk, step: Step, project: String, now: Long) {
    val palette = LocalPalette.current
    val onOwner = step.waits.any { it.who == OWNER }
    Card("step ${step.id}", "Open the step", { desk.go(Place.Task(step.id)) }, if (step.claimable) palette.ok else palette.borderStrong) {
        Label((if (step.gate) "Gate, " else "") + iso(step.word.text), color = inkOf(step.word, onOwner))
        Foreign(step.title, style = Type.strong, fold = TITLE)
        for (wait in step.waits) Say("Waits on ${whom(wait.who)}: ${brief(wait.decision.ifEmpty { wait.what })}", style = Type.small)
        if (step.blockedBy.isNotEmpty()) {
            Say(
                "Needs " + step.blockedBy.joinToString(", ") { needed(it, project) } +
                    if (step.blockedByMore > 0) ", and ${step.blockedByMore} more" else "",
                style = Type.small,
            )
        }
        if (step.lockedBlockers.isNotEmpty()) Say("Held by " + lockedIn(step.lockedBlockers), style = Type.small)
        val facts = listOf(
            heldBy(step.holder, step.claimLive, step.lease, now),
            if (step.unblocks > 0) (if (step.gate) "holds " else "unblocks ") + step.unblocks else "",
            if (step.closed.isEmpty()) "" else "closed " + Times.local(step.closed),
        ).filter { it.isNotEmpty() }
        if (facts.isNotEmpty()) Say(facts.joinToString(", "), style = Type.small)
        CopyId(step.id, "the step's id")
        ToItem(desk, step.item)
    }
}

/** The way from a card to what waits of it on Home, where the decision is made. Nothing is drawn when nothing does. */
@Composable
internal fun ToItem(desk: Desk, item: String) {
    val waiting = desk.waits(item) ?: return
    Press("Read and decide", { desk.go(Place.Decide(waiting.item.id)) }, Modifier.fillMaxWidth().padding(bottom = Space.s),
        tag = "decide ${waiting.item.id}", minHeight = Space.target)
}

/** The plan's dependency facts, in words: what waits for what, what can go side by side, and the longest chain. */
private fun LazyListScope.dependencies(desk: Desk, page: Page<*>, plan: Plan, graph: Graph) {
    val refs = buildMap {
        for (step in plan.lanes.flatMap { it.steps }) put(step.id, TaskRef(step.id, step.title, "", "", step.status, step.word, step.gate))
        for (other in graph.outside) putIfAbsent(other.id, other)
    }
    val steps = plan.lanes.flatMap { it.steps }.map { it.id }.toSet()
    // The server sends every dependency it read. What is closed holds nothing any more.
    val waits = graph.edges.filter { refs[it.task]?.finished != true && refs[it.dependsOn]?.finished != true }.groupBy({ it.task }, { it.dependsOn })
    if (waits.isEmpty() && graph.start.size < 2 && graph.cycle.isEmpty()) return
    heading("facts", "What waits for what")
    if (graph.cycle.isNotEmpty()) {
        item(key = "cycle") {
            Notice(
                "These steps wait for each other in a circle, so none of them can start: ${graph.cycle.joinToString(", ") { named(refs, it) }}.",
                Modifier.padding(bottom = Space.m), icon = R.drawable.ic_warning, tag = "cycle",
            )
        }
    }
    if (graph.start.size > 1) {
        item(key = "apart") {
            Panel(Modifier.padding(bottom = Space.m).semantics { testTag = "apart" }) {
                Label("Side by side")
                if (graph.apart.size > 1) {
                    Say("No dependency between these ${graph.apart.size}. It says nothing about the files they touch.")
                    for (id in graph.apart) Named(desk, refs, id)
                }
                for ((first, then) in graph.paths) Say("${named(refs, then)} depends on ${named(refs, first)}, along a longer way.",
                    style = Type.small)
            }
        }
    }
    if (graph.longestChain.size > 1) {
        item(key = "chain") {
            Panel(Modifier.padding(bottom = Space.m).semantics { testTag = "chain" }) {
                Label("The longest chain, ${graph.longestChain.size} steps")
                Say("One after the other: nothing makes the plan shorter than this.", style = Type.small)
                graph.longestChain.forEachIndexed { i, id -> Named(desk, refs, id, "${i + 1}.") }
            }
        }
    }
    if (waits.isEmpty()) return
    val whole = page.unfolded["waits"] == true
    val all = waits.entries.toList()
    val shown = if (whole || all.size <= SHOWN + 1) all else all.take(SHOWN)
    for ((task, needs) in shown) {
        item(key = "waits $task") {
            Panel(Modifier.padding(bottom = Space.m).semantics { testTag = "waits $task" }) {
                Named(desk, refs, task)
                if (task !in steps) Say("Not a step of this plan.", style = Type.small)
                Hairline()
                Label("Waits for")
                for (id in needs.distinct()) Named(desk, refs, id)
            }
        }
    }
    if (all.size > SHOWN + 1) {
        item(key = "waits fold") {
            Press(
                if (whole) "Fold them again" else "Show ${all.size - SHOWN} more steps that wait",
                { page.unfolded["waits"] = !whole }, Modifier.fillMaxWidth(), Tone.Quiet, tag = "waits fold", minHeight = Space.target,
            )
        }
    }
}

/** A task by its title; one the answer only names by its id, by that. */
private fun named(refs: Map<String, TaskRef>, id: String): String = brief(refs[id]?.title ?: id, 80)

@Composable
private fun Named(desk: Desk, refs: Map<String, TaskRef>, id: String, before: String = "") {
    val ref = refs[id]
    TaskLine(desk, ref ?: TaskRef(id, id, "", "", "", null, false), before)
}

/** A task as one line that opens it: its title, its state, and where it is when that is elsewhere. */
@Composable
internal fun TaskLine(desk: Desk, ref: TaskRef, before: String = "") {
    val palette = LocalPalette.current
    Row(
        Modifier.fillMaxWidth().defaultMinSize(minHeight = Space.target)
            .clickable(role = Role.Button, onClickLabel = "Open the task") { desk.go(Place.Task(ref.id)) }
            .semantics(mergeDescendants = true) { testTag = "to ${ref.id}" }
            .padding(vertical = Space.xs),
        horizontalArrangement = Arrangement.spacedBy(Space.s), verticalAlignment = Alignment.CenterVertically,
    ) {
        if (before.isNotEmpty()) Say(before, style = Type.strong.copy(color = palette.muted))
        Column(Modifier.weight(1f)) {
            Foreign(ref.title, style = Type.body.copy(color = palette.ink), fold = TITLE)
            val where = listOf(
                if (ref.gate) "gate" else "",
                // The server words a state where it can, and names the stored one everywhere.
                ref.word?.let { iso(it.text) } ?: if (ref.status.isEmpty()) "" else iso(ref.status.replace('_', ' ')),
                elsewhere(ref),
                if (ref.plan.isEmpty()) "" else "plan " + iso(ref.plan),
            ).filter { it.isNotEmpty() }
            if (where.isNotEmpty()) Say(where.joinToString(", "), style = Type.small)
        }
        Glyph(R.drawable.ic_chevron, palette.faint, size = Space.l)
    }
}

private fun LazyListScope.attached(plan: Plan) {
    if (plan.row.note.isEmpty() && plan.attached.isEmpty()) return
    heading("notes", "Notes")
    item(key = "notes") {
        Panel {
            if (plan.row.note.isNotEmpty()) {
                Say("The plan's own note", style = Type.body.copy(color = LocalPalette.current.ink))
                CopyId(plan.row.note, "the note's id")
            }
            for (note in plan.attached) {
                Foreign(note.title, style = Type.body.copy(color = LocalPalette.current.ink), fold = TITLE)
                Say((if (note.agent) "from a planning agent, " else "") + "changed " + Times.local(note.updated), style = Type.small)
                CopyId(note.id, "the note's id")
            }
        }
    }
}
