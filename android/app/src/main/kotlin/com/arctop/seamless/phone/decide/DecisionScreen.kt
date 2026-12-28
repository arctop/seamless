package com.arctop.seamless.phone.decide

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.api.Row as Waiting
import com.arctop.seamless.phone.core.Facts
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.Refused
import com.arctop.seamless.phone.core.Wording
import com.arctop.seamless.phone.core.iso
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.Times
import com.arctop.seamless.phone.ui.Chip
import com.arctop.seamless.phone.ui.Field
import com.arctop.seamless.phone.ui.Foreign
import com.arctop.seamless.phone.ui.Glyph
import com.arctop.seamless.phone.ui.Hairline
import com.arctop.seamless.phone.ui.Heading
import com.arctop.seamless.phone.ui.Label
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.Notice
import com.arctop.seamless.phone.ui.Option
import com.arctop.seamless.phone.ui.Panel
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Spread
import com.arctop.seamless.phone.ui.Tile
import com.arctop.seamless.phone.ui.Tone
import com.arctop.seamless.phone.ui.Type
import com.arctop.seamless.phone.ui.dawn
import com.arctop.seamless.phone.ui.disc
import com.arctop.seamless.phone.ui.grouped
import com.arctop.seamless.phone.ui.kindIcon
import com.arctop.seamless.phone.ui.outsideAscii
import kotlinx.coroutines.launch

/** What the owner chose on one screen. It lives as long as the screen shows this very item, and no longer. */
internal class Chosen(duration: String?) {
    var access: String? by mutableStateOf(null)
    var duration: String? by mutableStateOf(duration)
    var note: String by mutableStateOf("")
    var counterpart: String? by mutableStateOf(null)
    var release: String? by mutableStateOf(null)
}

/** The members a decision takes, from what was chosen; or what is still to choose, in words. */
internal fun paramsOf(row: Waiting.Whole, decision: String, chosen: Chosen): Pair<Map<String, Json>?, String> {
    val item = row.item
    fun text(value: String) = Json.Text(value)
    return when (item.kind to decision) {
        "access" to "approve" -> {
            val facts = row.facts ?: return null to "The request's facts are not read yet."
            // A kind of request this app does not know is not approved from it.
            if (facts.kind !in ACCESS_KINDS) return null to "This phone does not know this kind of request. Decide it at the desk."
            // Where the facts offer a choice the owner makes it: nothing stands in for a press.
            val access = if (facts.accessChoices.isEmpty()) facts.access else chosen.access ?: return null to "Choose the access first."
            // A move that opens no lock is for good: there is no time to choose, and the message says "session".
            val duration = if (forGood(facts)) "session" else chosen.duration ?: return null to "Choose for how long first."
            mapOf("access" to text(access), "duration" to text(duration)) to ""
        }
        "gates" to "clear" -> mapOf("note" to text(chosen.note)) to ""
        "board-conversation" to "open" -> {
            val counterpart = chosen.counterpart ?: return null to "Choose who it talks with first."
            val duration = chosen.duration ?: return null to "Choose for how long first."
            val release = if (converse(row)) "no" else chosen.release ?: return null to "Choose whether content may cross first."
            mapOf("counterpart" to text(counterpart), "duration" to text(duration), "release" to text(release)) to ""
        }
        "mishaps" to "mark-reviewed" -> {
            // The mark takes every report up to a time with it. Older ones that this phone was not sent would go unread.
            val unsent = unsent(row)
            if (unsent > 0) return null to unlisted(unsent)
            // The newest report that is shown: everything up to it is what the owner marks.
            val through = row.reports.maxOfOrNull { it.at }.orEmpty()
            if (through.isEmpty()) null to "No report is listed here to mark through. Review them at the desk." else mapOf("through" to text(through)) to ""
        }
        else -> emptyMap<String, Json>() to ""
    }
}

/** The older reports this phone was not sent: as the server says beside the item, and as the sealed item counts them. */
private fun unsent(row: Waiting.Whole): Int = maxOf(row.reportsMore, (line(row, "count").toIntOrNull() ?: 0) - row.reports.size)

private fun unlisted(count: Int): String =
    if (count == 1) "One older report is not listed on this phone. Review them at the desk." else "$count older reports are not listed on this phone. Review them at the desk."

private fun line(row: Waiting.Whole, name: String): String = try {
    row.item.line(name)?.value.orEmpty()
} catch (_: Refused) {
    ""
}

private fun converse(row: Waiting.Whole): Boolean = line(row, "reach") == "converse"

/** A move that opens no lock: it does not end, so no time is chosen for it. */
internal fun forGood(facts: Facts): Boolean = facts.kind == "move" && !facts.locked

/** The duration words offered: the server's, where it named some this app knows; this app's own list otherwise. */
private fun durations(row: Waiting.Whole, own: List<String>): List<String> =
    row.choices?.durations.orEmpty().filter { it in setOf("session", "1h", "2h", "4h") }.ifEmpty { own }

/** The sessions a conversation may be opened with: the one the requester suggested, from the signed lines, first. */
internal fun counterparts(row: Waiting.Whole): List<Triple<String, String, Boolean>> {
    val out = mutableListOf<Triple<String, String, Boolean>>()
    val suggested = line(row, "suggested")
    if (suggested.isNotEmpty()) out += Triple(suggested, line(row, "suggested_name").ifEmpty { suggested }, true)
    for (one in row.choices?.counterparts.orEmpty()) {
        if (one.session.isNotEmpty() && out.none { it.first == one.session }) out += Triple(one.session, one.name.ifEmpty { one.session }, false)
    }
    return out
}

/** What is left of an item that ends by itself; empty for one that waits as long as it takes. */
internal fun endsIn(row: Waiting.Whole, now: Long): String =
    Times.left(row.facts?.expiresAt ?: row.item.evidence.firstOrNull { it.name == "expires" }?.at.orEmpty(), now)

/** How long it has waited, or what is left of it. */
internal fun timeWords(row: Waiting.Whole, now: Long): String {
    return endsIn(row, now).ifEmpty { Times.waited(row.item.since, now).let { if (it.isEmpty()) "" else "waiting $it" } }
}

/**
 * One item, and the owner's decision on it.
 *
 * The screen reads downward in the order the owner should: what waits and who asks; then "What you sign", with the
 * warnings before anybody's words; then what is not signed, set apart; then the choices; and only then, at the end of
 * the page, the decisions. Nothing floats above the text, so the decisions are reached by reading to them.
 *
 * @param onPage opens a page of the console in the browser, by its path.
 */
@Composable
fun DecisionScreen(
    row: Waiting.Whole,
    desk: Desk,
    now: Long,
    onBack: () -> Unit,
    onPage: (String) -> Unit,
    onBatch: () -> Unit,
    onReview: () -> Unit,
) {
    val item = row.item
    // Made anew for every reading of the item: the row of the list, and then the item read for itself.
    val sheet = remember(row) { sheetOf(row) }
    val chosen = remember(item.hash, row.facts?.hash) { Chosen(if (item.kind == "access") "session" else null) }
    val scroll = rememberScrollState()
    // The item is on the stage for as long as this screen draws it: only then can it be decided.
    DisposableEffect(item.id, item.hash) {
        desk.stage.put(item)
        onDispose { desk.stage.take(item) }
    }
    // Another version of the item is read from its top, and the screen says what is different in it.
    var before by remember(item.id) { mutableStateOf<Sheet?>(null) }
    var moved by remember(item.id) { mutableStateOf("") }
    LaunchedEffect(item.hash) { scroll.scrollTo(0) }
    LaunchedEffect(item.hash, row.facts?.hash, row.read) {
        // Compared once the item was read for itself: a request's sheet is made of its facts.
        if (!row.read) return@LaunchedEffect
        val was = before
        if (was != null) {
            val differs = changes(was, sheet)
            if (was.hash != sheet.hash || differs.isNotEmpty()) moved = differs.joinToString(", ").ifEmpty { "something this screen does not show" }
        }
        before = sheet
    }
    // The list has the sealed item alone. Its facts, its detail and what is offered for its choices are read for it:
    // when the screen opens, and again after every reading of the list, so that the live detail is not older than the list.
    LaunchedEffect(item.id, item.hash, desk.shelf.readings) { desk.shelf.read(item.id) }

    Column(
        Modifier.fillMaxSize().background(LocalPalette.current.paper).dawn().safeDrawingPadding().verticalScroll(scroll)
            .padding(horizontal = 20.dp).padding(bottom = Space.xl).semantics { testTag = "decision" },
        verticalArrangement = Arrangement.spacedBy(Space.l),
    ) {
        TopBar(onBack, sheet.kindWord, kindIcon(item.kind), timeWords(row, now), ends = endsIn(row, now).isNotEmpty())
        Column(verticalArrangement = Arrangement.spacedBy(Space.xs)) {
            // The title and the asker are the app's sentences, with the handed values in them set apart (Sheet).
            Say(sheet.title, Modifier.semantics { testTag = "title" }, Type.title)
            if (sheet.who.isNotEmpty()) Say("Asked by " + sheet.who, style = Type.small)
            if (sheet.whoOdd) Chip("The asker's name holds characters outside plain ASCII", LocalPalette.current.wait, LocalPalette.current.waitSoft)
        }
        if (!desk.shelf.fresh) {
            Notice(
                "Read at ${Times.ofDay(desk.shelf.readAt)}, and not live since. The server checks it again when you decide.",
                icon = R.drawable.ic_clock, tag = "stale",
            )
        }
        if (moved.isNotEmpty()) {
            Notice(
                "This changed while you had it open: $moved. It is shown as it is now. Read it again before you decide.",
                icon = R.drawable.ic_warning, tag = "changed-here",
            )
        }
        // A request is drawn from its facts, which say what an approval opens. The item's own lines say what the agent
        // asked for: until the facts are here nothing of the request stands under "What you sign".
        val factless = item.kind == "access" && row.facts == null
        if (factless && row.read) {
            Notice(
                "The server sent no facts for this request. What stands below is what the agent asked for, not what an approval opens. " +
                    "It can be denied here; approve it at the desk.",
                ink = LocalPalette.current.danger, fill = LocalPalette.current.dangerSoft, icon = R.drawable.ic_warning, tag = "factless",
            )
        }
        if (!factless || row.read) {
            SignedPanel(sheet)
            UnsignedPanel(sheet, row.through)
        }
        if (row.advisory) {
            Notice(
                "This server runs without peer_auth, so an approval is advisory: any process that holds the server's key can approve this too.",
                icon = R.drawable.ic_warning, tag = "advisory",
            )
        }
        val unreadable = desk.shelf.unreadable[item.id]
        when {
            // Nothing is decided on half a reading: the facts and the detail come first.
            !row.read && unreadable == null -> Notice("Reading the rest of it from the server.", ink = LocalPalette.current.brand, fill = LocalPalette.current.brandSoft, tag = "reading")
            !row.read -> {
                Notice("The rest of it could not be read from the server, so nothing can be decided here now.", icon = R.drawable.ic_warning, tag = "unread")
                Press("Try again", { desk.scope.launch { desk.shelf.read(item.id) } }, Modifier.fillMaxWidth(), tag = "retry")
                Press("Not now", onBack, Modifier.fillMaxWidth(), tag = "not-now", minHeight = 64.dp)
            }
            item.kind == "proposals" -> Press("Read the entries", onReview, Modifier.fillMaxWidth(), Tone.Primary, tag = "entries")
            else -> {
                Choices(row, chosen)
                Actions(row, sheet, chosen, desk, onBack, onPage)
                if (item.kind == "step-approval") {
                    Press("Approve several tasks with one signature", onBatch, Modifier.fillMaxWidth(), Tone.Quiet, tag = "batch")
                }
            }
        }
    }
}

/** The way back, and what kind of thing the page is about. */
@Composable
internal fun TopBar(onBack: () -> Unit, label: String = "", icon: Int? = null, time: String = "", ends: Boolean = false) {
    val palette = LocalPalette.current
    Row(
        Modifier.fillMaxWidth().padding(top = Space.s), verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        Box(
            Modifier.size(Space.target).clip(CircleShape)
                .clickable(role = Role.Button, onClickLabel = "Back", onClick = onBack)
                .semantics {
                    contentDescription = "Back"
                    testTag = "back"
                }
                .disc(),
            contentAlignment = Alignment.Center,
        ) { Glyph(R.drawable.ic_back, palette.ink) }
        Spread(
            Modifier.weight(1f),
            first = {
                Row(it, horizontalArrangement = Arrangement.spacedBy(Space.s), verticalAlignment = Alignment.CenterVertically) {
                    if (icon != null) Glyph(icon, palette.wait)
                    Say(label, style = Type.strong.copy(color = palette.wait))
                }
            },
        ) {
            if (ends) Chip(time, palette.wait, palette.waitSoft) else if (time.isNotEmpty()) Say(time, style = Type.small)
        }
    }
}

/** What the signature covers: drawn from the sealed bytes and the request's facts, and from nothing else. */
@Composable
private fun SignedPanel(sheet: Sheet) {
    val palette = LocalPalette.current
    Panel(Modifier.semantics { testTag = "signed" }, line = palette.brand.copy(alpha = 0.6f)) {
        Row(horizontalArrangement = Arrangement.spacedBy(Space.m), verticalAlignment = Alignment.CenterVertically) {
            Tile(R.drawable.ic_fingerprint, palette.brand, palette.brandSoft, size = 36.dp)
            Heading("What you sign", Modifier.weight(1f), Type.section.copy(fontSize = 20.sp, lineHeight = 26.sp))
        }
        // Warnings stand before anybody's words. Their text is the server's and may be worded anew: shown, never matched.
        for (warning in sheet.warnings) {
            Notice(warning.text, icon = R.drawable.ic_warning, tag = "warning " + warning.code, foreign = true)
        }
        for (said in sheet.said) SaidBlock(said)
        sheet.compare?.let { compare ->
            Column(verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                Say(compare.label, style = Type.small)
                Foreign(
                    if (compare.value.length == 64) compare.value.chunked(4).joinToString(" ") else compare.value,
                    Modifier.semantics { testTag = "compare" },
                    Type.mono.copy(color = palette.ink, fontSize = 18.sp, lineHeight = 28.sp),
                )
            }
        }
        StatedRows(sheet.signed)
        if (sheet.reported.isNotEmpty()) {
            Hairline()
            Say("The agent's own report. In the signed part, and checked by nobody:", style = Type.small)
            StatedRows(sheet.reported)
        }
        if (sheet.held.isNotEmpty() || sheet.heldSaid.isNotEmpty()) {
            Hairline()
            Say("Read from the server just now, and held by this phone to a digest in the signed part:", style = Type.small)
            for (said in sheet.heldSaid) SaidBlock(said)
            StatedRows(sheet.held)
        }
        Hairline()
        Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Say("Item hash, which every decision binds", style = Type.small)
            Say(grouped(sheet.hash), Modifier.semantics { testTag = "hash" }, Type.mono)
        }
    }
}

/** Somebody's own words: set as a quotation, and never taken for the app's or the server's. */
@Composable
private fun SaidBlock(said: Said) {
    val palette = LocalPalette.current
    Column(verticalArrangement = Arrangement.spacedBy(Space.xs)) {
        Say(said.label, style = Type.small)
        Row(Modifier.height(IntrinsicSize.Min).padding(vertical = 2.dp)) {
            Box(Modifier.width(3.dp).fillMaxHeight().background(palette.wait, CircleShape))
            Spacer(Modifier.width(Space.m))
            val place = Modifier.weight(1f)
            when {
                said.text.isNotEmpty() ->
                    Foreign(said.text, place.semantics { testTag = "said " + said.label }, Type.body.copy(color = palette.ink, fontSize = 17.sp, lineHeight = 25.sp), lines = true)
                said.altered -> Say("It held hidden characters alone, and nothing to read.", place)
                else -> Say("Nothing was said.", place)
            }
        }
        if (said.cut) Chip("There is more than is shown here", palette.wait, palette.waitSoft)
        if (said.altered && said.text.isNotEmpty()) Chip("Hidden characters were dropped from this text", palette.wait, palette.waitSoft)
        if (said.differs) Chip("Shown on one line: the stored text has line breaks or other spacing", palette.wait, palette.waitSoft)
    }
}

/** Facts one under the other, a hairline between two, and over a part of them what it is about. */
@Composable
private fun StatedRows(all: List<Stated>) {
    if (all.isEmpty()) return
    Column {
        all.forEachIndexed { i, stated ->
            if (stated.part.isNotEmpty()) Label(stated.part, Modifier.padding(top = Space.l, bottom = 2.dp)) else if (i > 0) Hairline()
            StatedRow(stated)
        }
    }
}

/**
 * One fact: its name, and beside it the value. A long value has the whole width under its name, and so has every one
 * where the text is set large.
 */
@Composable
private fun StatedRow(stated: Stated) {
    val place = Modifier.fillMaxWidth().semantics(mergeDescendants = true) { }.padding(vertical = 9.dp)
    val long = stated.value.length > 96 || stated.values.any { it.length > 48 }
    if (LocalDensity.current.fontScale <= 1.3f && !long) {
        Row(place, horizontalArrangement = Arrangement.spacedBy(Space.m)) {
            Say(stated.label, Modifier.weight(0.38f).padding(top = 1.dp), Type.small)
            Column(Modifier.weight(0.62f), verticalArrangement = Arrangement.spacedBy(2.dp)) { StatedValue(stated) }
        }
    } else {
        Column(place, verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Say(stated.label, style = Type.small)
            StatedValue(stated)
        }
    }
}

@Composable
private fun StatedValue(stated: Stated) {
    val palette = LocalPalette.current
    val style = if (stated.mono) Type.mono.copy(color = palette.ink) else Type.body.copy(color = palette.ink, lineHeight = 22.sp)
    val time = if (stated.time) Times.instant(stated.value) else null
    when {
        stated.value.isEmpty() -> {}
        // A time is read off this phone's clock, with the form it is written and signed in under it.
        time != null -> {
            Say(Times.whole(time), style = style)
            Foreign(stated.value, style = Type.mono.copy(fontSize = 12.sp, lineHeight = 16.sp, color = palette.muted))
        }
        stated.own -> Say(stated.value, style = style)
        stated.mono && stated.value.startsWith("sha256:") -> Foreign(grouped(stated.value), style = style)
        else -> Foreign(stated.value, style = style)
    }
    for (value in stated.values) {
        Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
            Say("-", style = style.copy(color = palette.faint))
            Foreign(value, Modifier.weight(1f), style)
        }
    }
    if (stated.value.isEmpty() && stated.values.isEmpty()) Say("none", style = style.copy(color = palette.faint))
    if (stated.cut) Chip("There is more than is shown here", palette.wait, palette.waitSoft)
    if (stated.plain && (outsideAscii(stated.value) || stated.values.any(::outsideAscii))) {
        Chip("Holds characters outside plain ASCII", palette.wait, palette.waitSoft)
    }
}

/** What the answer says beside the signed part. It looks different on purpose. */
@Composable
private fun UnsignedPanel(sheet: Sheet, through: String) {
    if (sheet.unsigned.isEmpty() && sheet.unsignedSaid.isEmpty() && sheet.mismatched.isEmpty() && through.isEmpty()) return
    val palette = LocalPalette.current
    val line = palette.faint
    Column(
        Modifier.fillMaxWidth()
            .drawBehind {
                val dash = PathEffect.dashPathEffect(floatArrayOf(6.dp.toPx(), 5.dp.toPx()))
                drawRoundRect(line, cornerRadius = CornerRadius(Space.block.toPx()), style = Stroke(1.dp.toPx(), pathEffect = dash))
            }
            .padding(Space.l).semantics { testTag = "unsigned" },
        verticalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        Heading("Not signed", style = Type.section.copy(fontSize = 20.sp, lineHeight = 26.sp))
        Say("The server's live detail. No signature covers it: it may change, and your decision does not bind it.", style = Type.small)
        if (through.isNotEmpty()) Say("Read through your unlock of ${iso(through)}. Kept in memory only, and dropped when it ends.", style = Type.small)
        for (name in sheet.mismatched) {
            Notice(
                "$name, as the server sends it now, does not match the digest in the signed part. Do not rely on it.",
                ink = palette.danger, fill = palette.dangerSoft, icon = R.drawable.ic_warning, tag = "mismatch",
            )
        }
        for (said in sheet.unsignedSaid) SaidBlock(said)
        StatedRows(sheet.unsigned)
    }
}

/** One thing for the owner to choose or to write, and what it is. */
@Composable
private fun Choice(label: String, content: @Composable ColumnScope.() -> Unit) {
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(Space.s)) {
        Heading(label, style = Type.strong.copy(fontSize = 17.sp))
        content()
    }
}

@Composable
private fun ColumnScope.Choices(row: Waiting.Whole, chosen: Chosen) {
    val item = row.item
    val facts: Facts? = row.facts
    if (facts != null && item.offers("approve") && facts.kind !in ACCESS_KINDS) {
        Notice("This phone does not know this kind of request, and does not approve it. Decide it at the desk.", icon = R.drawable.ic_warning, tag = "unknown-kind")
    }
    if (facts != null && item.offers("approve") && facts.kind in ACCESS_KINDS) {
        if (facts.accessChoices.isNotEmpty()) {
            Choice("If you approve: which access") {
                for (access in facts.accessChoices) {
                    Option(Wording.access(access), chosen.access == access, { chosen.access = access }, tag = "access $access")
                }
            }
        }
        if (forGood(facts)) {
            Notice("If you approve, this move is for good. It does not end, and there is no time to choose.", icon = R.drawable.ic_warning, tag = "for-good")
        } else {
            Choice("If you approve: for how long") {
                if (facts.kind == "move") {
                    Notice("The time you choose is that of the opened lock alone. The move itself is for good.", icon = R.drawable.ic_warning, tag = "for-good")
                }
                for (duration in durations(row, listOf("session", "1h", "4h"))) {
                    Option(Wording.duration(duration), chosen.duration == duration, { chosen.duration = duration }, tag = "duration $duration")
                }
            }
        }
    }
    if (item.kind == "gates") {
        Choice("Your answer") {
            Say("The waiting agent reads this when it wakes. It may be left empty.", style = Type.small)
            Field(chosen.note, { chosen.note = it }, "Write your answer", tag = "note")
        }
    }
    if (item.kind == "board-conversation" && item.offers("open")) {
        Choice("If you open it: with whom") {
            val all = counterparts(row)
            if (all.isEmpty()) Say("The server named no session to talk with. Open this one at the desk.", style = Type.small)
            for ((id, name, suggested) in all) {
                Option(
                    name, chosen.counterpart == id, { chosen.counterpart = id }, foreign = true,
                    note = if (suggested) "Suggested by the requester, in the signed part" else "You sign its id: ${iso(id)}. The name is from the server's live list, not signed",
                    tag = "counterpart $id",
                )
            }
        }
        Choice("For how long") {
            val asked = line(row, "duration")
            for (duration in durations(row, if (converse(row)) listOf("session", "1h", "2h") else listOf("session", "1h", "2h", "4h"))) {
                Option(
                    Wording.duration(duration), chosen.duration == duration, { chosen.duration = duration },
                    note = if (duration == asked) "What the requester asked for" else "", tag = "duration $duration",
                )
            }
        }
        if (converse(row)) {
            Say("Content does not cross: a conversation of this reach never has a release.", style = Type.small)
        } else {
            Choice("May content cross the fence") {
                Option("No, words only", chosen.release == "no", { chosen.release = "no" }, tag = "release no")
                Option("Yes, content may cross", chosen.release == "yes", { chosen.release = "yes" }, tag = "release yes")
            }
        }
    }
    if (item.kind == "mishaps") {
        val through = row.reports.maxOfOrNull { it.at }.orEmpty()
        if (through.isNotEmpty() && unsent(row) == 0) {
            Say("Marks every report up to the newest one listed above as reviewed: the one of ${Times.local(through).let(::iso)}.", style = Type.body)
            // The mark is one time for the whole server: it takes what this phone may not read with it.
            Say(
                "That covers reports this phone does not list: the ones in a locked project that is not open here.",
                Modifier.semantics { testTag = "marks-more" }, Type.small,
            )
        }
    }
}

/** What became of a decision: in the server's fixed names, which no signature covers, and said so. */
@Composable
private fun DonePanel(phase: Phase.Done) {
    val palette = LocalPalette.current
    Panel(Modifier.semantics { testTag = "done" }, line = palette.ok, fill = palette.okSoft) {
        if (phase.sent) {
            Heading(phase.label + ": done", style = Type.section)
            Say("Signed by this phone's key, and recorded on the server with this phone's name.", style = Type.body)
        } else {
            Heading("Demo: nothing was sent", style = Type.section)
            Say("Nothing was signed either. On a paired phone the system asks for your fingerprint here, and names what is signed.", style = Type.body)
        }
        if (phase.result.isNotEmpty()) {
            Say("The server says (not signed):", style = Type.small)
            for ((name, value) in phase.result) if (value.isNotEmpty()) Say(Words.result(name, value), style = Type.body)
        }
    }
}

/** A decision under way, or one that stopped, in words. */
@Composable
private fun Progress(phase: Phase) {
    val palette = LocalPalette.current
    if (phase is Phase.Stopped) {
        val bad = phase.why !in setOf(Stop.Cancelled)
        Notice(
            stopWords(phase.why, phase.detail, phase.until.let { if (it.isEmpty()) it else Times.local(it) }),
            ink = if (bad) palette.danger else palette.wait,
            fill = if (bad) palette.dangerSoft else palette.waitSoft,
            icon = R.drawable.ic_warning, tag = "stopped",
        )
        if (phase.why == Stop.AnswerDiffers || phase.why == Stop.NotOffered) Say(phase.detail, style = Type.small)
    }
    if (phase is Phase.Working) {
        Notice(
            when (phase.step) {
                Step.Asking -> "Asking the server for this decision's ticket."
                Step.Touch -> "Waiting for your fingerprint. The prompt names what is signed."
                Step.Sending -> "Signed. Sending it to the server."
            },
            ink = palette.brand, fill = palette.brandSoft, tag = "working",
        )
    }
}

/**
 * What is left of a decision screen whose item is no longer on the shelf: it was decided (here or somewhere else),
 * withdrawn, or its project locked again. Nothing of the item is kept to draw it with: only what became of the
 * decision, in the app's and the server's fixed words.
 */
@Composable
fun OutcomeScreen(desk: Desk, onBack: () -> Unit) {
    val phase = desk.decider.phase
    Column(
        Modifier.fillMaxSize().background(LocalPalette.current.paper).dawn().safeDrawingPadding().verticalScroll(rememberScrollState())
            .padding(horizontal = 20.dp).padding(bottom = Space.xl).semantics { testTag = "outcome" },
        verticalArrangement = Arrangement.spacedBy(Space.l),
    ) {
        TopBar(onBack, "Decision")
        when (phase) {
            is Phase.Done -> DonePanel(phase)
            Phase.Idle -> Notice(
                "This is no longer in view on this phone. It was decided or withdrawn somewhere else, or its project locked again.",
                icon = R.drawable.ic_clock, tag = "gone",
            )
            else -> Progress(phase)
        }
        if (phase !is Phase.Working) Press("Back to Home", onBack, Modifier.fillMaxWidth(), Tone.Primary, tag = "home")
    }
}

/**
 * The path of the console's page for a decision this phone does not make: the one the server names for the item when
 * it is a plain path under /console/, the kind's own page otherwise. The origin is never the answer's: it is the one
 * this phone paired with.
 */
internal fun pageOf(row: Waiting.Whole): String {
    val named = row.page
    val plain = named.startsWith("/console/") && named.all { it.code in 0x21..0x7e } && "//" !in named && ".." !in named && '\\' !in named
    return when {
        plain -> named
        row.item.kind == "warrant-signature" -> "/console/warrants/" + row.item.thing.filter { it.isLetterOrDigit() }
        row.item.kind == "device-pairing" -> "/console/devices"
        else -> "/console"
    }
}

@Composable
private fun ColumnScope.Actions(
    row: Waiting.Whole,
    sheet: Sheet,
    chosen: Chosen,
    desk: Desk,
    onBack: () -> Unit,
    onPage: (String) -> Unit,
) {
    val palette = LocalPalette.current
    val decider = desk.decider
    val phase = decider.phase
    if (phase is Phase.Done) {
        DonePanel(phase)
        Press("Back to Home", onBack, Modifier.fillMaxWidth(), Tone.Primary, tag = "home")
        return
    }
    Progress(phase)
    val signs = sheet.acts.filter { it.signs }
    val pages = sheet.acts.filter { !it.signs }
    Column(verticalArrangement = Arrangement.spacedBy(Space.xs)) {
        Heading(if (signs.isEmpty()) "Decided elsewhere" else "Your decision", style = Type.section)
        if (signs.isNotEmpty()) {
            Say((if (signs.size == 1) "It is" else "Each one is") + " signed with your fingerprint. The prompt names it before you touch.", style = Type.small)
        }
    }
    // The decision that says no stands first and apart; the two are never one above the other at arm's length of a
    // slip, and neither is made by the press alone: each opens the system's prompt, which names it.
    val wide = LocalDensity.current.fontScale <= 1.3f && signs.size == 2
    val ordered = signs.sortedBy { !it.negative }
    val buttons: @Composable (Modifier) -> Unit = { modifier ->
        for (act in ordered) {
            val (params, _) = paramsOf(row, act.decision, chosen)
            Press(
                act.label,
                {
                    if (params != null) desk.scope.launch { decider.decide(Ask(listOf(row), act.decision, params)) }
                },
                modifier,
                if (act.negative) Tone.Danger else Tone.Primary,
                // One prompt at a time: not while a project is being opened either.
                enabled = params != null && !decider.working && desk.unlocker.phase !is Phase.Working,
                tag = "act " + act.decision,
                icon = R.drawable.ic_fingerprint,
                minHeight = 64.dp,
            )
        }
    }
    if (wide) {
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.xl)) { buttons(Modifier.weight(1f)) }
    } else {
        Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(Space.xl)) { buttons(Modifier.fillMaxWidth()) }
    }
    // What is still to choose before a decision can be pressed, under both of them.
    for (missing in ordered.map { paramsOf(row, it.decision, chosen).second }.filter { it.isNotEmpty() }.distinct()) {
        Say(missing, Modifier.semantics { testTag = "missing" }, Type.small)
    }
    for (act in pages) {
        Say(
            if (row.item.kind == "device-pairing") {
                "Another phone's pairing is approved at the server's terminal, never from a phone."
            } else {
                "${act.label}: a phone does not sign this. It is decided on the console's page, with a passkey, in the browser."
            },
            style = Type.body,
        )
        if (desk.demo) Say("Demo: no page is opened.", style = Type.small)
        Press(
            "Open the console's page in the browser", { onPage(pageOf(row)) }, Modifier.fillMaxWidth(),
            enabled = !desk.demo, tag = "page " + act.decision, icon = R.drawable.ic_external,
        )
    }
    Press("Not now", onBack, Modifier.fillMaxWidth().widthIn(min = Space.target), Tone.Quiet, tag = "not-now", minHeight = 64.dp)
}
