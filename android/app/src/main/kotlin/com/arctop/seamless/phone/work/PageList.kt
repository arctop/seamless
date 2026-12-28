package com.arctop.seamless.phone.work

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.unit.Velocity
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.api.Why
import com.arctop.seamless.phone.decide.Phase
import com.arctop.seamless.phone.decide.Step as Doing
import com.arctop.seamless.phone.decide.stopWords
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.Times
import com.arctop.seamless.phone.ui.Foreign
import com.arctop.seamless.phone.ui.Glyph
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.Notice
import com.arctop.seamless.phone.ui.Panel
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Tone
import com.arctop.seamless.phone.ui.Type
import com.arctop.seamless.phone.ui.disc
import com.arctop.seamless.phone.ui.iso
import kotlinx.coroutines.launch

/** Why something could not be read, in one sentence. [what] is what was asked for, as in "the plan". */
internal fun unread(e: Refusal, what: String): String = when {
    e.reason == "feature_off" -> "The Diary is off on this server."
    e.why == Why.Gone -> "This phone cannot read $what: it is gone, or in a locked project."
    e.why == Why.Offline -> "No connection to the server."
    e.why == Why.Certificate -> "The server's certificate changed."
    e.why == Why.NotPaired -> "This phone is not paired any more."
    e.why == Why.Answer -> "The server answered in a form this app does not read."
    e.why == Why.Limit -> "The server takes no more requests from this phone for a moment."
    e.why == Why.Server -> "The server failed, or ran out of time."
    else -> "The server could not be read."
}

/**
 * One page of what the server holds, read when it is opened, when the app comes back, when a lock opens or closes,
 * at a pull, and at a press on the button the head draws. It says from when it is, always: only Home is live.
 *
 * @param what what is read, for a sentence: "the board".
 * @param head the first lines, which stand there in every state; its argument reads the page again.
 * @param body the lines of the answer. They bring their own distances.
 */
@Composable
internal fun <T : Answered> PageList(
    desk: Desk,
    question: Question<T>,
    now: Long,
    started: Boolean,
    tag: String,
    what: String,
    modifier: Modifier = Modifier,
    head: @Composable (page: Page<T>, again: () -> Unit) -> Unit,
    body: LazyListScope.(page: Page<T>, answer: T) -> Unit,
) {
    val page = desk.reads.page(question)
    val open = desk.shelf.queue?.open.orEmpty().map { it.project }
    LaunchedEffect(page, open, started) { if (started) desk.reads.read(question) }
    val again: () -> Unit = { desk.scope.launch { desk.reads.read(question) } }
    val pull = rememberPull(again)
    LazyColumn(
        modifier.fillMaxSize().nestedScroll(pull).semantics { testTag = tag },
        state = page.list,
        contentPadding = PaddingValues(horizontal = 20.dp, vertical = Space.l),
    ) {
        item(key = "head") {
            Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
                if (pull.pulled > 0f) {
                    Say(if (pull.enough) "Let go to read it again" else "Pull to read it again", style = Type.small)
                    Box(Modifier.height(with(LocalDensity.current) { (pull.pulled / 2).toDp() }))
                }
                head(page, again)
                Reading(desk, page, question.project, now, what, again)
            }
        }
        page.answer?.let { body(page, it) }
    }
}

/** "4m ago", or "just now". */
internal fun ago(millis: Long): String = if (millis < 60_000) "just now" else Times.span(millis) + " ago"

/** From when it is, or why there is nothing. */
@Composable
private fun Reading(desk: Desk, page: Page<*>, project: String?, now: Long, what: String, again: () -> Unit) {
    val failed = page.failed
    when {
        page.answer != null && failed == null -> Say("Read at ${Times.ofDay(page.readAt)}", Modifier.semantics { testTag = "read-at" }, Type.small)
        page.answer != null && failed != null -> Notice(
            unread(failed, what) + " What is shown was read at ${Times.ofDay(page.readAt)}, ${ago(now - page.readAt)}.",
            icon = R.drawable.ic_clock, tag = "stale",
        )
        failed == null -> Say("Reading $what.", Modifier.semantics { testTag = "reading" })
        failed.reason == "locked" && !project.isNullOrEmpty() -> LockedProject(desk, project)
        failed.reason == "feature_off" -> Say(unread(failed, what), Modifier.semantics { testTag = "off" })
        else -> {
            Notice(unread(failed, what), icon = R.drawable.ic_warning, tag = "failed")
            Press("Try again", again, Modifier.fillMaxWidth(), enabled = !page.reading, tag = "try-again")
        }
    }
}

/** The end of a list: the next page, read when it comes into view, or why it is not there. */
internal fun <T : Answered> LazyListScope.tail(desk: Desk, question: Question<T>, page: Page<T>, next: String) {
    val stuck = page.stuck
    if (next.isEmpty()) return
    item(key = "tail") {
        Column(Modifier.padding(top = Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
            when {
                stuck == null -> {
                    LaunchedEffect(page, next) { desk.reads.more(question) }
                    Say("Reading more.", Modifier.semantics { testTag = "more" }, Type.small)
                }
                // The row the next page starts after has left the list.
                stuck.reason == "cursor" -> {
                    Notice("The list changed while you read it. What is above may be out of date.", icon = R.drawable.ic_clock, tag = "list-changed")
                    Press("Read it from the start", {
                        desk.scope.launch {
                            desk.reads.read(question)
                            page.list.scrollToItem(0)
                        }
                    }, Modifier.fillMaxWidth(), tag = "read-anew")
                }
                else -> {
                    Notice("The rest is not read. " + unread(stuck, "the list"), icon = R.drawable.ic_warning, tag = "stuck")
                    Press("Read on", { page.stuck = null }, Modifier.fillMaxWidth(), tag = "read-on")
                }
            }
        }
    }
}

/** A locked project, by its name and nothing else, and the way to open it on this phone that Home has. */
@Composable
internal fun LockedProject(desk: Desk, name: String, modifier: Modifier = Modifier) {
    val palette = LocalPalette.current
    val unlocker = desk.unlocker
    val phase = unlocker.phase
    val known = desk.shelf.queue?.locked?.contains(name) == true
    // Home's list is what says that a project is locked. It may be older than the lock.
    LaunchedEffect(name, known) { if (!known) desk.shelf.refresh() }
    Panel(modifier.semantics { testTag = "locked $name" }) {
        Row(horizontalArrangement = Arrangement.spacedBy(Space.s), verticalAlignment = Alignment.CenterVertically) {
            Glyph(R.drawable.ic_lock, palette.muted)
            Foreign(name, Modifier.weight(1f), Type.strong)
        }
        Say("Locked. Nothing in it is shown until you open it on this phone.", style = Type.small)
        if (!known) {
            Say(
                if (desk.shelf.failed == null) "Reading whether it can be opened here." else
                    "Home's list could not be read, and without it nothing is opened here.",
                style = Type.small,
            )
        }
        if (unlocker.project == name && phase is Phase.Stopped) {
            Notice(
                stopWords(phase.why, phase.detail, phase.until).replace("signed", "opened").replace("decided", "opened"),
                ink = palette.danger, fill = palette.dangerSoft, icon = R.drawable.ic_warning, tag = "unlock-stopped",
            )
        }
        if (unlocker.project == name && phase is Phase.Working) {
            Notice(
                if (phase.step == Doing.Touch) "Waiting for your fingerprint to open ${iso(name)}." else "Talking to the server.",
                ink = palette.brand, fill = palette.brandSoft, tag = "unlock-working",
            )
        }
        Press(
            "Open", { desk.scope.launch { unlocker.open(name) } }, Modifier.fillMaxWidth(), Tone.Plain,
            enabled = known && phase !is Phase.Working, tag = "unlock $name", icon = R.drawable.ic_fingerprint,
        )
    }
}

/** The button beside a title that reads the page again. The same is a pull at the top. */
@Composable
internal fun Again(page: Page<*>, what: String, again: () -> Unit) {
    val palette = LocalPalette.current
    Box(
        Modifier.size(Space.target).clip(CircleShape)
            .clickable(role = Role.Button, onClickLabel = "Read $what again", onClick = again)
            .semantics {
                contentDescription = "Read $what again"
                testTag = "refresh"
            }
            .disc(),
        contentAlignment = Alignment.Center,
    ) { Glyph(R.drawable.ic_refresh, if (page.reading) palette.faint else palette.ink2) }
}

/** A pull at the top of a list. */
internal class Pull(private val threshold: Float) : NestedScrollConnection {
    var act: () -> Unit = {}
    var pulled: Float by mutableFloatStateOf(0f)
        private set
    val enough: Boolean get() = pulled >= threshold

    override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
        if (source == NestedScrollSource.UserInput && available.y > 0) pulled += available.y / 2
        return Offset.Zero
    }

    override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
        if (pulled <= 0f || available.y >= 0) return Offset.Zero
        pulled = (pulled + available.y).coerceAtLeast(0f)
        return Offset(0f, available.y)
    }

    override suspend fun onPreFling(available: Velocity): Velocity {
        if (enough) act()
        pulled = 0f
        return Velocity.Zero
    }
}

@Composable
private fun rememberPull(act: () -> Unit): Pull {
    val threshold = with(LocalDensity.current) { 72.dp.toPx() }
    return remember(threshold) { Pull(threshold) }.also { it.act = act }
}
