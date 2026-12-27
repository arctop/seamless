package com.arctop.seamless.phone.work

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import com.arctop.seamless.phone.api.Row as Waiting
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Tab
import com.arctop.seamless.phone.home.Times
import com.arctop.seamless.phone.ui.CopyId
import com.arctop.seamless.phone.ui.Foreign
import com.arctop.seamless.phone.ui.Label
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.Notice
import com.arctop.seamless.phone.ui.Panel
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Tone
import com.arctop.seamless.phone.ui.Type
import com.arctop.seamless.phone.ui.copies
import com.arctop.seamless.phone.ui.iso

/** One task: its state, its gate, what it waits for and what waits for it, its text, and what happened to it. */
@Composable
internal fun TaskScreen(desk: Desk, question: TaskOf, now: Long, started: Boolean) {
    PageList(
        desk, question, now, started, "task", "the task",
        head = { page, again ->
            Bar(desk, page, page.answer?.let { iso(scopeName(it.project)) } ?: "Task", "the task", again)
            page.answer?.let { Head(desk, it, now) }
        },
    ) { page, task ->
        task.gate?.let { gate -> item(key = "gate") { GatePanel(page, gate) } }
        said("body", "What the agent wrote", task.body, task.bodyCut, page)
        refs(desk, "waits", "Waits for", task.dependsOn, task.lockedBlockers, "Nothing: no other task holds it.")
        refs(desk, "holds", "Waits for this", task.blocks, emptyList(), "Nothing waits for it.")
        history(page, task)
        if (task.unlocked.isNotEmpty()) leftOut(desk, emptyList(), task.unlocked, "")
    }
}

@Composable
private fun Head(desk: Desk, task: Task, now: Long) {
    val item = desk.waits(task.item)
    val open = task.gate?.takeIf { it.open }
    Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
        Label((if (task.kindIsGate) "Gate, " else "") + iso(task.word.text), color = inkOf(task.word, open?.who == OWNER || task.item.isNotEmpty()))
        Foreign(task.title, Modifier.semantics { heading() }, Type.title)
        val facts = listOf(
            heldBy(task.holder, task.claimLive, task.lease, now),
            "created " + Times.local(task.created),
            if (task.closed.isEmpty()) "changed " + Times.local(task.updated) else "closed " + Times.local(task.closed),
        )
        Say(facts.filter { it.isNotEmpty() }.joinToString(", ") + ".", style = Type.small)
        CopyId(task.id, "the task's id", whole = true)
        if (item != null) Decide(desk, item) else if (task.item.isNotEmpty()) {
            Notice("It waited on you when this was read. Home's list does not have it now.", tag = "waiting")
        }
        if (task.plan.isNotEmpty()) {
            Press("Open its plan, " + iso(task.plan), { desk.go(Place.Plan(task.project, task.plan)) }, Modifier.fillMaxWidth(),
                tag = "its-plan", minHeight = Space.target)
        } else {
            Press("Show the work of " + iso(scopeName(task.project)), {
                desk.places.clear()
                desk.tab = Tab.Work
                desk.reads.scope = task.project
            }, Modifier.fillMaxWidth(), tag = "its-project", minHeight = Space.target)
        }
        val creator = task.creator
        if (creator != null) By("Created by", creator)
        if (task.holder != null) By("Claimed by", task.holder)
        if (task.account.isNotEmpty()) Say("Written by the restricted account ${iso(task.account)}.", style = Type.small)
        if (task.filed.isNotEmpty()) Foreign(task.filed, style = Type.small)
    }
}

@Composable
private fun By(what: String, session: Session) {
    Row(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalAlignment = Alignment.CenterVertically) {
        Say(what, style = Type.small)
        Column(Modifier.weight(1f)) { SessionId(session.name, session.id) }
    }
}

/** A session by the name agents call it by, which copies. One that is no name but words stands above its id. */
@Composable
internal fun SessionId(name: String, id: String) {
    if (copies(name)) {
        CopyId(name, "the session's name", whole = true)
        return
    }
    if (name.isNotEmpty()) Foreign(name, style = Type.small)
    if (id.isNotEmpty()) CopyId(id, "the session's id")
}

/** It waits on the owner, and Home's list has it: the way to the screen that decides it. This one never does. */
@Composable
private fun Decide(desk: Desk, item: Waiting.Whole) {
    Notice(
        when (item.item.kind) {
            "gates" -> "It waits on you."
            "step-approval" -> "It waits for your approval: no agent may claim it before."
            "claims-lapsed" -> "Its claim ran out."
            else -> "It is in progress and nobody holds it."
        },
        tag = "waiting",
    )
    Press("Read and decide", { desk.go(Place.Decide(item.item.id)) }, Modifier.fillMaxWidth(), Tone.Primary, tag = "decide ${item.item.id}")
}

@Composable
private fun GatePanel(page: Page<*>, gate: Gate) {
    val palette = LocalPalette.current
    Panel(
        Modifier.padding(top = Space.l).semantics { testTag = "gate" },
        line = if (gate.open && gate.who == OWNER) palette.wait else palette.borderStrong,
    ) {
        Label(if (gate.open) "Its gate waits on ${whom(gate.who)}" else "Its gate was handled",
            color = if (gate.open && gate.who == OWNER) palette.wait else palette.muted)
        if (gate.decision.isNotEmpty()) {
            Say("The question", style = Type.small)
            LongText(page, "gate question", gate.decision, Type.strong)
        }
        Say(if (gate.open) "What must happen" else "What had to happen", style = Type.small)
        LongText(page, "gate what", gate.what)
        if (gate.readyWhen.isNotEmpty()) {
            Say("Handled when", style = Type.small)
            LongText(page, "gate when", gate.readyWhen)
        }
        if (gate.clearedAt.isNotEmpty()) Say("Handled ${Times.local(gate.clearedAt)}.", style = Type.small)
        if (gate.note.isNotEmpty()) {
            Say("The note left on it", style = Type.small)
            LongText(page, "gate note", gate.note)
        }
    }
}

private fun LazyListScope.refs(desk: Desk, key: String, label: String, refs: List<TaskRef>, locked: List<String>, none: String) {
    val open = refs.count { !it.finished }
    val count = when (open) {
        0 -> if (refs.isEmpty()) "" else "all closed"
        refs.size -> "$open open"
        else -> "$open of ${refs.size} open"
    }
    heading(key, label, count)
    item(key = key) {
        Panel(Modifier.semantics { testTag = key }) {
            if (refs.isEmpty() && locked.isEmpty()) Say(none, style = Type.small)
            for (ref in refs) TaskLine(desk, ref)
            if (locked.isNotEmpty()) Say("Also " + lockedIn(locked) + ".", style = Type.small)
        }
    }
}

/** The events drawn before a long history is unfolded: the last ones, which say how it stands. */
private const val LAST = 8

private fun LazyListScope.history(page: Page<*>, task: Task) {
    heading("history", "What happened")
    val whole = page.unfolded["history"] == true
    val left = if (whole || task.history.size <= LAST + 1) 0 else task.history.size - LAST
    item(key = "history") {
        Panel(Modifier.semantics { testTag = "history" }) {
            if (task.historyMore) Say("Older events are on the console.", style = Type.small)
            if (task.history.isEmpty()) Say("Nothing is recorded.", style = Type.small)
            if (left > 0) {
                Press(
                    "Show ${some(left, "earlier event", "earlier events")}", { page.unfolded["history"] = true },
                    Modifier.fillMaxWidth(), Tone.Quiet, tag = "history fold", minHeight = Space.target,
                )
            }
            for (one in task.history.drop(left)) {
                Column(Modifier.semantics(mergeDescendants = true) { }) {
                    val by = if (one.byOwner) "by you" else one.who?.let { "by " + iso(it.name) }.orEmpty()
                    val times = if (one.times > 1) "${one.times} times" else ""
                    Say(listOf(iso(one.verb), by, times).filter { it.isNotEmpty() }.joinToString(" "),
                        style = Type.body.copy(color = LocalPalette.current.ink))
                    Say(Times.local(one.at), style = Type.small)
                }
            }
        }
    }
}
