package com.arctop.seamless.phone.home

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Velocity
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.api.Queue
import com.arctop.seamless.phone.api.Row as Waiting
import com.arctop.seamless.phone.api.Why
import com.arctop.seamless.phone.core.iso
import com.arctop.seamless.phone.decide.Phase
import com.arctop.seamless.phone.decide.Step
import com.arctop.seamless.phone.decide.Stop
import com.arctop.seamless.phone.decide.Words
import com.arctop.seamless.phone.decide.sheetOf
import com.arctop.seamless.phone.decide.stopWords
import com.arctop.seamless.phone.decide.timeWords
import com.arctop.seamless.phone.pair.keptOffLocalNetwork
import com.arctop.seamless.phone.pair.rememberLocalNetwork
import com.arctop.seamless.phone.ui.Foreign
import com.arctop.seamless.phone.ui.Glyph
import com.arctop.seamless.phone.ui.Heading
import com.arctop.seamless.phone.ui.Label
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.Notice
import com.arctop.seamless.phone.ui.Panel
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Spread
import com.arctop.seamless.phone.ui.Tone
import com.arctop.seamless.phone.ui.Type
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch

/**
 * What one row of Home says: who asks, what for, and how long it has waited or has left. All from the sealed bytes,
 * and all of it the app's text with the handed values set apart: drawn as it is.
 */
data class RowWords(val kind: String, val title: String, val sub: String, val time: String)

fun rowWords(row: Waiting.Whole, now: Long): RowWords {
    val item = row.item
    // A long title is shortened here, and says by how much; the item's own screen shows all of it.
    val sheet = sheetOf(row, fold = 140)
    fun line(name: String): String = item.evidence.firstOrNull { it.name == name }?.value.orEmpty()
    val what = when (item.kind) {
        // The list has the item alone. What an approval would open is in the request's facts, which its own screen reads.
        "access" -> when (line("request")) {
            "lock" -> "asks to open its lock"
            "grant" -> "asks to reach it from " + iso(line("from_project").ifEmpty { "the global scope" })
            "move" -> "asks to move into it"
            else -> iso(line("request"))
        }
        "gates" -> line("holds_count").let { if (it.isEmpty()) "" else "holds " + iso(it) }
        "step-approval", "claims-lapsed" -> line("plan").let { if (it.isEmpty()) "" else "plan " + iso(it) }
        "warrant-signature" -> "signed on the console's page"
        "device-pairing" -> line("device").let { if (it == "key") "a key device" else if (it == "relay") "a relay" else iso(it) }
        "mishaps", "proposals" -> line("count").let { if (it.isEmpty()) "" else iso(it) + " to review" }
        else -> ""
    }
    val project = if (item.project.isEmpty() || (item.kind == "access" && item.title == item.project)) "" else iso(item.project)
    return RowWords(
        kind = sheet.kindWord,
        title = sheet.title,
        sub = listOf(sheet.who, project, what).filter { it.isNotEmpty() }.joinToString(", "),
        time = timeWords(row, now).removePrefix("waiting "),
    )
}

/**
 * Home: what waits on the owner, in the server's order and with the server's count, from one call.
 *
 * The rows are drawn from sealed bytes alone. The count is the number the server sent with them: the phone never
 * counts, so it and the desk cannot disagree.
 */
@Composable
fun HomeScreen(
    desk: Desk,
    now: Long,
    modifier: Modifier = Modifier,
    keptOff: () -> Boolean = LocalContext.current.let { { keptOffLocalNetwork(it) } },
) {
    val shelf = desk.shelf
    val queue = shelf.queue
    val palette = LocalPalette.current
    var pull by remember { mutableFloatStateOf(0f) }
    val threshold = with(LocalDensity.current) { 72.dp.toPx() }
    val refresh = { desk.scope.launch { shelf.refresh() } }
    // A pull at the top of the list reads it again. The same is one press on the button beside the title.
    val pulling = remember(threshold) {
        object : NestedScrollConnection {
            override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
                if (source == NestedScrollSource.UserInput && available.y > 0) pull += available.y / 2
                return Offset.Zero
            }

            override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
                if (pull <= 0f || available.y >= 0) return Offset.Zero
                pull = (pull + available.y).coerceAtLeast(0f)
                return Offset(0f, available.y)
            }

            override suspend fun onPreFling(available: Velocity): Velocity {
                if (pull >= threshold) refresh()
                pull = 0f
                return Velocity.Zero
            }
        }
    }
    LazyColumn(
        modifier.fillMaxSize().nestedScroll(pulling).semantics { testTag = "home" },
        contentPadding = PaddingValues(horizontal = 20.dp, vertical = Space.l),
        verticalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        item(key = "head") {
            Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
                if (pull > 0f) {
                    Say(if (pull >= threshold) "Let go to read it again" else "Pull to read it again", style = Type.small)
                    Box(Modifier.height(with(LocalDensity.current) { (pull / 2).toDp() }))
                }
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Heading("Home", Modifier.weight(1f))
                    Box(
                        Modifier.size(Space.target).clip(CircleShape)
                            .clickable(role = Role.Button, onClickLabel = "Read the list again") { refresh() }
                            .semantics {
                                contentDescription = "Read the list again"
                                testTag = "refresh"
                            },
                        contentAlignment = Alignment.Center,
                    ) { Glyph(R.drawable.ic_refresh, if (shelf.reading) palette.faint else palette.ink2, size = 22.dp) }
                    Box(
                        Modifier.size(Space.target).clip(CircleShape)
                            .clickable(role = Role.Button, onClickLabel = "This phone") { desk.go(Place.ThisPhone) }
                            .semantics {
                                contentDescription = "This phone"
                                testTag = "this-phone-open"
                            },
                        contentAlignment = Alignment.Center,
                    ) { Glyph(R.drawable.ic_phone, palette.ink2, size = 22.dp) }
                }
                // What is wrong with the pairing, a renewed certificate, an update that is due: before anything that waits.
                UpkeepLines(desk.upkeep) { desk.go(Place.ThisPhone) }
                Freshness(shelf, queue, now)
                if (shelf.failed == Why.Offline && keptOff()) KeptOff(keptOff, desk.scope) { shelf.refresh() }
            }
        }
        if (queue == null) return@LazyColumn
        if (shelf.pausedUntil.isNotEmpty()) {
            item(key = "paused") {
                Notice(stopWords(Stop.Paused, until = Times.local(shelf.pausedUntil)), icon = R.drawable.ic_warning, tag = "paused")
            }
        }
        val whole = queue.rows.filterIsInstance<Waiting.Whole>()
        val unread = queue.rows.count { it is Waiting.Unread }
        val blocking = whole.filter { it.item.blocks }
        val reviews = whole.filter { !it.item.blocks }
        if (queue.rows.isEmpty() && queue.reduced.isEmpty()) {
            item(key = "empty") { Empty(shelf.fresh) }
        }
        if (blocking.isNotEmpty() || unread > 0) item(key = "waiting") { Label("Waiting on you", Modifier.padding(top = Space.s)) }
        items(blocking, key = { it.item.id }) { row -> ItemRow(row, now) { desk.go(Place.Decide(row.item.id)) } }
        if (unread > 0) {
            item(key = "unread") {
                Panel(Modifier.semantics { testTag = "unread" }) {
                    Label(if (unread == 1) "One more waits" else "$unread more wait", color = palette.wait)
                    Say("In a form this app does not read, so it shows nothing of it and signs nothing. A newer server may have sent it. Decide it at the desk.")
                }
            }
        }
        if (queue.locked.isNotEmpty() || queue.open.isNotEmpty() || queue.reduced.isNotEmpty()) {
            item(key = "locked") { Locked(desk, queue, now) }
        }
        if (reviews.isNotEmpty()) {
            item(key = "reviews") {
                Row(Modifier.padding(top = Space.s), verticalAlignment = Alignment.CenterVertically) {
                    Label("Housekeeping", Modifier.weight(1f))
                    Say("never counted above", style = Type.small)
                }
            }
        }
        items(reviews, key = { it.item.id }) { row -> ItemRow(row, now) { desk.go(Place.Decide(row.item.id)) } }
    }
}

/** The count, and whether what is listed is as the server has it now. */
@Composable
private fun Freshness(shelf: Shelf, queue: Queue?, now: Long) {
    val palette = LocalPalette.current
    if (queue != null) {
        Row(Modifier.semantics(mergeDescendants = true) { testTag = "count" }, verticalAlignment = Alignment.CenterVertically) {
            Say(queue.count.toString(), style = Type.strong.copy(color = if (queue.count > 0) palette.count else palette.ink2))
            Say(if (queue.count == 1) " waits on you" else " wait on you", Modifier.weight(1f), Type.body)
            if (shelf.fresh) {
                Box(Modifier.size(8.dp).background(palette.ok, CircleShape))
                Say("  Live", style = Type.small)
            }
        }
    }
    val failed = shelf.failed
    when {
        queue == null && failed == null -> Say("Reading what waits.", style = Type.body)
        queue == null -> Notice(readingFailed(failed), icon = R.drawable.ic_warning, tag = "failed")
        failed != null -> Notice(
            readingFailed(failed) + " What is listed was read at ${Times.ofDay(shelf.readAt)}, ${ago(now - shelf.readAt)}.",
            icon = R.drawable.ic_clock, tag = "stale",
        )
        !shelf.fresh -> Notice(
            "Not live. What is listed was read at ${Times.ofDay(shelf.readAt)}; it may have changed since.",
            icon = R.drawable.ic_clock, tag = "stale",
        )
    }
}

/**
 * Android keeps the app off the network the phone is on (Android 17 and later), which a server at home is on: a
 * connection there only times out. Said where the list could not be read, with the way to allow it. This leaves the
 * screen as soon as it is allowed, so what follows runs in a [scope] that stays.
 */
@Composable
private fun KeptOff(keptOff: () -> Boolean, scope: CoroutineScope, then: suspend () -> Unit) {
    val allowed = rememberLocalNetwork(keptOff)
    Notice(
        "Android keeps this app off the network this phone is on, so it cannot reach a server there. Allow it below. " +
            "If Android does not ask, allow it in this app's page of Android's settings.",
        icon = R.drawable.ic_warning, tag = "kept-off",
    )
    Press("Allow the local network", {
        scope.launch {
            allowed()
            then()
        }
    }, Modifier.fillMaxWidth(), tag = "allow-network")
}

private fun ago(millis: Long): String = Times.span(millis).let { if (it == "now") "just now" else "$it ago" }

private fun readingFailed(why: Why?): String = when (why) {
    Why.Offline -> "No connection to the server."
    Why.Certificate -> "The server's certificate changed."
    Why.NotPaired -> "This phone is not paired any more."
    Why.Answer -> "The server answered in a form this app does not read."
    else -> "The server could not be read."
}

/** One thing that waits. The whole row is one target, and reads as one sentence. */
@Composable
private fun ItemRow(row: Waiting.Whole, now: Long, onOpen: () -> Unit) {
    val palette = LocalPalette.current
    val words = remember(row.item.hash, row.facts?.hash, now / 60_000) { rowWords(row, now) }
    val shape = RoundedCornerShape(Space.radius)
    Column(
        Modifier.fillMaxWidth().defaultMinSize(minHeight = 72.dp).clip(shape).background(palette.surface, shape)
            .border(1.dp, palette.borderStrong, shape)
            .clickable(role = Role.Button, onClickLabel = "Read and decide", onClick = onOpen)
            .semantics(mergeDescendants = true) { testTag = "row " + row.item.id }
            .padding(Space.l),
        verticalArrangement = Arrangement.spacedBy(Space.xs),
    ) {
        Spread(first = { Label(words.kind, it, palette.wait) }) {
            if (words.time.isNotEmpty()) Say(words.time, style = Type.small.copy(fontWeight = FontWeight.SemiBold))
        }
        Say(words.title, style = Type.strong)
        if (words.sub.isNotEmpty()) Say(words.sub, style = Type.small)
    }
}

/** The locked projects, by name: the ones this phone opened, with their time left, and the ones it did not. */
@Composable
private fun Locked(desk: Desk, queue: Queue, now: Long) {
    val palette = LocalPalette.current
    val unlocker = desk.unlocker
    Column(verticalArrangement = Arrangement.spacedBy(Space.m)) {
        Label("Locked projects", Modifier.padding(top = Space.s))
        val phase = unlocker.phase
        if (phase is Phase.Stopped) {
            Notice(
                stopWords(phase.why, phase.detail, phase.until).replace("signed", "opened").replace("decided", "opened"),
                ink = palette.danger, fill = palette.dangerSoft, icon = R.drawable.ic_warning, tag = "unlock-stopped",
            )
        }
        if (phase is Phase.Working) {
            Notice(
                if (phase.step == Step.Touch) "Waiting for your fingerprint to open ${iso(unlocker.project)}." else "Talking to the server.",
                ink = palette.brand, fill = palette.brandSoft, tag = "unlock-working",
            )
        }
        for (open in queue.open) {
            Panel(Modifier.semantics { testTag = "open " + open.project }, line = palette.ok) {
                Spread(
                    first = { place ->
                        Row(place, horizontalArrangement = Arrangement.spacedBy(Space.s), verticalAlignment = Alignment.CenterVertically) {
                            Glyph(R.drawable.ic_lock_open, palette.ok)
                            Foreign(open.project, Modifier.weight(1f), Type.strong)
                        }
                    },
                ) { Say(Times.left(open.until, now), style = Type.small) }
                Say("Open on this phone. What you read of it is kept in memory only, and dropped when it locks.", style = Type.small)
                Press("Lock again", { desk.scope.launch { unlocker.lockAgain(open.project) } }, Modifier.fillMaxWidth(), tag = "lock " + open.project, icon = R.drawable.ic_lock)
            }
        }
        for (name in queue.locked) {
            Panel(Modifier.semantics { testTag = "locked $name" }) {
                Row(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalAlignment = Alignment.CenterVertically) {
                    Glyph(R.drawable.ic_lock, palette.muted)
                    Foreign(name, Modifier.weight(1f), Type.strong)
                }
                Press(
                    "Open", { desk.scope.launch { unlocker.open(name) } }, Modifier.fillMaxWidth(), Tone.Plain,
                    enabled = phase !is Phase.Working, tag = "unlock $name", icon = R.drawable.ic_fingerprint,
                )
            }
        }
        if (queue.reduced.isNotEmpty()) {
            val kinds = queue.reduced.groupingBy { it.kind }.eachCount().map { (kind, count) -> Words.counted(kind, count) }.joinToString(", ")
            val oldest = queue.reduced.mapNotNull { Times.instant(it.at) }.minOrNull()
            Say(
                (if (queue.reduced.size == 1) "One thing waits" else "${queue.reduced.size} things wait") + " inside locked projects: $kinds" +
                    (oldest?.let { ", the oldest for ${Times.span(now - it.toEpochMilli())}" }.orEmpty()) +
                    ". No more is told until one is opened.",
                Modifier.semantics { testTag = "reduced" }, Type.small,
            )
        }
    }
}

/** Nothing waits. Worth a look all the same: this is the state the owner hopes for. */
@Composable
private fun Empty(fresh: Boolean) {
    val palette = LocalPalette.current
    Column(
        Modifier.fillMaxWidth().padding(vertical = 48.dp).semantics(mergeDescendants = true) { testTag = "empty" },
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        Box(
            Modifier.size(132.dp).drawBehind {
                drawCircle(Brush.radialGradient(listOf(palette.brand.copy(alpha = 0.28f), Color.Transparent)))
                drawCircle(palette.ok.copy(alpha = 0.9f), radius = 5.dp.toPx())
                drawCircle(palette.ok.copy(alpha = 0.25f), radius = 22.dp.toPx(), style = androidx.compose.ui.graphics.drawscope.Stroke(1.dp.toPx()))
                drawCircle(palette.brand.copy(alpha = 0.18f), radius = 44.dp.toPx(), style = androidx.compose.ui.graphics.drawscope.Stroke(1.dp.toPx()))
            },
        )
        Heading("Nothing waits on you", style = Type.section)
        Say(
            if (fresh) "No agent is stopped and no plan is held. What needs you appears here by itself." else "As far as this phone knows.",
            style = Type.body.copy(textAlign = androidx.compose.ui.text.style.TextAlign.Center),
        )
    }
}
