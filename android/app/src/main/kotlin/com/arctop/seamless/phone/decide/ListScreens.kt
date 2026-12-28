package com.arctop.seamless.phone.decide

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.api.Row as Waiting
import com.arctop.seamless.phone.core.Decisions
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.iso
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.ui.Chip
import com.arctop.seamless.phone.ui.Foreign
import com.arctop.seamless.phone.ui.Hairline
import com.arctop.seamless.phone.ui.Heading
import com.arctop.seamless.phone.ui.Label
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.Notice
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Ticked
import com.arctop.seamless.phone.ui.Tone
import com.arctop.seamless.phone.ui.Type
import com.arctop.seamless.phone.ui.dawn
import com.arctop.seamless.phone.ui.grouped
import com.arctop.seamless.phone.ui.kindIcon
import kotlinx.coroutines.launch

// One signature over several things: proposed tasks (up to 200) and the review's entries (up to 50). The rule of both
// screens: a thing can be ticked only after its last line has stood on the screen, and the signature names the ticked
// things and no other. There is no "all" that reaches past what was read; "tick the ones read" ticks those.

/**
 * What of a list has been read, and what of it is ticked.
 *
 * @param most the most one signature takes.
 */
class Picking(private val most: Int) {
    private val read = mutableStateMapOf<String, Boolean>()
    private val ticked = mutableStateMapOf<String, Boolean>()

    val readCount: Int get() = read.size
    val picked: List<String> get() = ticked.keys.sorted()

    fun isRead(id: String): Boolean = id in read

    fun isTicked(id: String): Boolean = id in ticked

    /** Its last line stood on the screen. */
    fun sawEnd(id: String) {
        read[id] = true
    }

    /** Ticks or unticks. Refused, saying nothing, for a thing that was not read, and past the most. */
    fun tick(id: String, on: Boolean) {
        if (!on) {
            ticked.remove(id)
        } else if (id in read && ticked.size < most) {
            ticked[id] = true
        }
    }

    /** Ticks what was read, in the order of the ids, up to the most. Never anything else. */
    fun tickRead() {
        for (id in read.keys.sorted()) tick(id, true)
    }

    /** Forgets everything that is not in [ids] any more. */
    fun keep(ids: Set<String>) {
        for (id in read.keys.toList()) if (id !in ids) read.remove(id)
        for (id in ticked.keys.toList()) if (id !in ids) ticked.remove(id)
    }
}

/** Marks each keyed row as read once its lower edge has been inside the list's view. */
@Composable
private fun WatchEnds(state: LazyListState, onEnd: (String) -> Unit) {
    // The list may be read after the screen is first drawn: the newest rows are the ones that are marked.
    val mark by rememberUpdatedState(onEnd)
    LaunchedEffect(state) {
        snapshotFlow { state.layoutInfo }.collect { info ->
            val end = info.viewportEndOffset - info.afterContentPadding
            for (one in info.visibleItemsInfo) {
                val key = one.key as? String ?: continue
                if (key.startsWith(ROW) && one.offset + one.size <= end) mark(key.removePrefix(ROW))
            }
        }
    }
}

private const val ROW = "row "

/** Whether a list may show a task to tick: only one whose own screen would draw no mark ([Sheet.marks]). */
internal fun listsWhole(row: Waiting.Whole): Boolean = sheetOf(row).marks.isEmpty()

/** The proposed tasks that wait, to approve several with one signature. */
@Composable
fun BatchScreen(desk: Desk, onBack: () -> Unit) {
    val rows = desk.shelf.queue?.rows.orEmpty().filterIsInstance<Waiting.Whole>()
        .filter { it.item.kind == "step-approval" }.sortedBy { it.item.id }
    val picking = remember { Picking(Decisions.APPROVALS_MAX) }
    val state = rememberLazyListState()
    val byId = rows.associateBy { it.item.id }
    // A task is whole here when nothing has to be marked on it: the sealed line has its text as it is stored, or the
    // whole text was read from the server and holds to the digest in the sealed line, and no name in it looks odd.
    val whole = remember(rows) { rows.filter(::listsWhole).map { it.item.id }.toSet() }
    LaunchedEffect(byId.keys) { picking.keep(byId.keys) }
    DisposableEffect(Unit) { onDispose { desk.stage.clear() } }
    WatchEnds(state) { id ->
        byId[id]?.takeIf { id in whole }?.let {
            picking.sawEnd(id)
            desk.stage.put(it.item)
        }
    }
    val palette = LocalPalette.current
    Column(Modifier.fillMaxSize().background(palette.paper).dawn().safeDrawingPadding().semantics { testTag = "batch" }) {
        LazyColumn(
            Modifier.weight(1f).fillMaxWidth(), state,
            contentPadding = PaddingValues(horizontal = 20.dp),
            verticalArrangement = Arrangement.spacedBy(Space.m),
        ) {
            item(key = "head") {
                Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
                    TopBar(onBack, "Proposed tasks", kindIcon("step-approval"))
                    Heading("Approve proposed tasks")
                    Say("A task can be ticked once you have read it to its end. One signature approves the ticked tasks and no other.")
                }
            }
            items(rows, key = { ROW + it.item.id }) { row ->
                val id = row.item.id
                val sheet = remember(row) { sheetOf(row) }
                // A text the row has only a part of is read whole from the server, once the row comes into view.
                if (id !in whole) LaunchedEffect(id, row.item.hash) { if (!row.read) desk.shelf.read(id) }
                Ticked(
                    picking.isTicked(id), { picking.tick(id, it) },
                    Modifier.semantics { testTag = "task $id" }, enabled = picking.isRead(id),
                ) {
                    Say(sheet.title, style = Type.strong)
                    Say(listOf(iso(sheet.project), sheet.who).joinToString(", "), style = Type.small)
                    for (said in sheet.heldSaid.ifEmpty { sheet.said }) {
                        Label(said.label)
                        Foreign(said.text, style = Type.body, lines = true)
                    }
                    if (id !in whole) {
                        val reading = !row.read && desk.shelf.unreadable[id] == null
                        if (!reading) Marks(sheet.marks)
                        Chip(
                            if (reading) "Reading its whole text" else "Approve it on its own screen",
                            palette.wait, palette.waitSoft, Modifier.semantics { testTag = "not-whole $id" },
                        )
                    }
                    for (stated in sheet.signed.filter { it.label != "Project" }) {
                        val value = if (stated.mono) grouped(stated.value) else stated.value
                        Say(stated.label + ": " + (listOf(value) + stated.values).filter { it.isNotEmpty() }.joinToString(", ") { iso(it) }, style = Type.small)
                    }
                    if (id in whole && !picking.isRead(id)) Say("Read it to its end to tick it.", style = Type.small.copy(color = palette.faint))
                    Hairline()
                }
            }
        }
        Bar(desk) {
            val picked = picking.picked
            Say("${picked.size} ticked, ${picking.readCount} of ${rows.size} read", Modifier.semantics { testTag = "tally" }, Type.small)
            Press(
                "Tick the ${picking.readCount} read so far", { picking.tickRead() }, Modifier.fillMaxWidth(),
                enabled = picking.readCount > 0 && !desk.decider.working, tag = "tick-read",
            )
            Press(
                if (picked.size == 1) "Approve 1 task" else "Approve ${picked.size} tasks",
                { desk.scope.launch { desk.decider.decide(Ask(picked.mapNotNull { byId[it] }, "approve")) } },
                Modifier.fillMaxWidth(), Tone.Primary, enabled = picked.isNotEmpty() && !desk.decider.working,
                tag = "act approve", icon = R.drawable.ic_fingerprint,
            )
        }
    }
}

/** The entries of the review of proposals: each with all of its payload, to apply or to dismiss. */
@Composable
fun ReviewScreen(row: Waiting.Whole, desk: Desk, onBack: () -> Unit) {
    val review = desk.shelf.review
    val entries = review?.entries.orEmpty().sortedBy { it.id }
    val picking = remember { Picking(Decisions.ENTRIES_MAX) }
    val state = rememberLazyListState()
    val byId = entries.associateBy { it.id }
    // Read anew whenever the review itself is another one: what was read of the one before is dropped with it, below.
    LaunchedEffect(row.item.hash) { desk.shelf.readReview() }
    LaunchedEffect(byId.keys) { picking.keep(byId.keys) }
    DisposableEffect(row.item.hash) {
        desk.stage.put(row.item)
        onDispose {
            desk.stage.clear()
            desk.shelf.closeReview()
        }
    }
    WatchEnds(state) { id ->
        byId[id]?.let {
            picking.sawEnd(id)
            desk.stage.put(it)
        }
    }
    val palette = LocalPalette.current
    val ask = { decision: String ->
        val picked = picking.picked
        desk.scope.launch {
            desk.decider.decide(Ask(listOf(row), decision, mapOf("entries" to Json.Arr(picked.map { Json.Text(it) })), entries))
            if (desk.decider.phase is Phase.Done || (desk.decider.phase as? Phase.Stopped)?.why == Stop.Changed) desk.shelf.readReview()
        }
    }
    Column(Modifier.fillMaxSize().background(palette.paper).dawn().safeDrawingPadding().semantics { testTag = "review" }) {
        LazyColumn(
            Modifier.weight(1f).fillMaxWidth(), state,
            contentPadding = PaddingValues(horizontal = 20.dp),
            verticalArrangement = Arrangement.spacedBy(Space.m),
        ) {
            item(key = "head") {
                Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
                    TopBar(onBack, "Gardener proposals", kindIcon("proposals"))
                    Heading("Review the proposals")
                    Say("An entry can be ticked once you have read it to its end. One signature applies or dismisses the ticked entries and no other.")
                    if (review == null) Say("Reading the entries.", style = Type.small)
                    if (review != null && entries.isEmpty()) Say("No entry waits.", style = Type.body)
                    if (review != null && review.unread > 0) {
                        Notice("${review.unread} entries are in a form this app does not read. Review those at the desk.", tag = "unread")
                    }
                    if (review != null && review.more) Notice("There are more entries than are listed here. They come after these.")
                }
            }
            items(entries, key = { ROW + it.id }) { entry ->
                Ticked(
                    picking.isTicked(entry.id), { picking.tick(entry.id, it) },
                    Modifier.semantics { testTag = "entry ${entry.id}" }, enabled = picking.isRead(entry.id),
                ) {
                    Say(Words.plainly(entry.kind), style = Type.strong)
                    // Every member of the payload is shown, whether this app knows it or not: its name as words, and its
                    // value as it is, each set apart.
                    for ((name, value) in flat("", entry.payload)) {
                        Say(Words.plainly(name) + ": " + iso(value), Modifier.semantics { testTag = "payload" }, Type.body)
                    }
                    Say("Proposed " + iso(entry.created) + ", sum " + grouped(entry.sum.text, 2), style = Type.small)
                    if (!picking.isRead(entry.id)) Say("Read it to its end to tick it.", style = Type.small.copy(color = palette.faint))
                    Hairline()
                }
            }
        }
        Bar(desk) {
            val picked = picking.picked
            val idle = picked.isNotEmpty() && !desk.decider.working
            Say("${picked.size} ticked, ${picking.readCount} of ${entries.size} read", Modifier.semantics { testTag = "tally" }, Type.small)
            Press(
                "Tick the ${picking.readCount} read so far", { picking.tickRead() }, Modifier.fillMaxWidth(),
                enabled = picking.readCount > 0 && !desk.decider.working, tag = "tick-read",
            )
            val wide = LocalDensity.current.fontScale <= 1.3f
            val two: @Composable (Modifier) -> Unit = { modifier ->
                Press("Dismiss ${picked.size}", { ask("dismiss") }, modifier, Tone.Danger, idle, "act dismiss", R.drawable.ic_fingerprint)
                Press("Apply ${picked.size}", { ask("apply") }, modifier, Tone.Primary, idle, "act apply", R.drawable.ic_fingerprint)
            }
            if (wide) {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.xl)) { two(Modifier.weight(1f)) }
            } else {
                Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(Space.l)) { two(Modifier.fillMaxWidth()) }
            }
        }
    }
}

/** The foot of a list: what became of the last press, and the presses. It stands under the list, never over it. */
@Composable
private fun Bar(desk: Desk, content: @Composable () -> Unit) {
    val palette = LocalPalette.current
    Column(
        Modifier.fillMaxWidth().background(palette.surface).padding(horizontal = 20.dp, vertical = Space.m),
        verticalArrangement = Arrangement.spacedBy(Space.s),
    ) {
        when (val phase = desk.decider.phase) {
            is Phase.Done -> Notice(
                if (phase.sent) phase.label + ": done. Signed by this phone's key." else "Demo: nothing was sent, and nothing was signed.",
                ink = palette.ok, fill = palette.okSoft, tag = "done",
            )
            is Phase.Stopped -> Notice(
                stopWords(phase.why, phase.detail, phase.until), ink = palette.danger, fill = palette.dangerSoft,
                icon = R.drawable.ic_warning, tag = "stopped",
            )
            is Phase.Working -> Notice(
                if (phase.step == Step.Touch) "Waiting for your fingerprint." else "Talking to the server.",
                ink = palette.brand, fill = palette.brandSoft, tag = "working",
            )
            Phase.Idle -> {}
        }
        content()
    }
}

/** Every member of a payload as a line, nested ones by their path. */
internal fun flat(prefix: String, value: Json): List<Pair<String, String>> = when (value) {
    is Json.Obj -> value.members.flatMap { (name, one) -> flat(if (prefix.isEmpty()) name else "$prefix.$name", one) }
        .ifEmpty { listOf(prefix to "{}") }
    is Json.Arr ->
        if (value.values.all { it !is Json.Obj && it !is Json.Arr }) {
            listOf(prefix to value.values.joinToString(", ") { scalar(it) }.ifEmpty { "none" })
        } else {
            value.values.flatMapIndexed { i, one -> flat("$prefix[$i]", one) }
        }
    else -> listOf(prefix to scalar(value))
}

private fun scalar(value: Json): String = when (value) {
    is Json.Text -> value.value
    is Json.Num -> value.literal
    is Json.Bool -> if (value.value) "yes" else "no"
    Json.Null -> "none"
    else -> ""
}
