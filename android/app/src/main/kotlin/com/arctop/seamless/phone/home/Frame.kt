package com.arctop.seamless.phone.home

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.consumeWindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.arctop.seamless.phone.CertificateScreen
import com.arctop.seamless.phone.NotPairedScreen
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.WaitingScreen
import com.arctop.seamless.phone.decide.BatchScreen
import com.arctop.seamless.phone.decide.DecisionScreen
import com.arctop.seamless.phone.decide.OutcomeScreen
import com.arctop.seamless.phone.decide.ReviewScreen
import com.arctop.seamless.phone.diary.DiaryScreen
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Upkeep
import com.arctop.seamless.phone.ui.Glyph
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.PhoneTheme
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Tone
import com.arctop.seamless.phone.ui.Type
import com.arctop.seamless.phone.ui.dawn
import com.arctop.seamless.phone.work.WorkPlace
import com.arctop.seamless.phone.work.WorkScreen
import kotlinx.coroutines.delay

/**
 * The app's frame: what is drawn for each standing of the phone, and the three tabs of a paired one.
 *
 * @param desk what a paired phone holds; null until the two halves are there.
 * @param look the demo's desk while the owner looks around: drawn only on a phone that is not paired.
 * @param started the app is in view: only then is the server's stream held.
 * @param onPair starts the pairing half's scanner, when there is one.
 * @param onPage opens a page of the console in the browser, by its path.
 * @param upkeep what is wrong with the pairing, for a phone that is not paired because of it.
 */
@Composable
fun PhoneFrame(
    standing: Standing,
    desk: Desk?,
    look: Desk?,
    started: Boolean,
    onPair: (() -> Unit)?,
    onPage: (String) -> Unit,
    onDemo: () -> Unit,
    onLeave: () -> Unit,
    upkeep: Upkeep? = null,
) {
    PhoneTheme {
        Box(Modifier.fillMaxSize().background(LocalPalette.current.paper).dawn()) {
            when (standing) {
                // The disk is being read, or the approver key checked: nothing is drawn yet, least of all something old.
                Standing.Starting -> {}
                is Standing.NotPaired -> if (look != null && look.demo) {
                    Column(Modifier.fillMaxSize()) {
                        DemoBar(onLeave)
                        Box(Modifier.weight(1f).consumeWindowInsets(WindowInsets.safeDrawing.only(WindowInsetsSides.Top))) {
                            Paired(look, started, null) { }
                        }
                    }
                } else {
                    NotPairedScreen(standing.why, onPair, onDemo, upkeep)
                }
                is Standing.Waiting -> WaitingScreen(standing)
                is Standing.OtherCertificate -> CertificateScreen(standing.server.url, onPair)
                // A desk made for the demo is never drawn for a paired phone.
                is Standing.Paired -> if (desk != null && !desk.demo) Paired(desk, started, onPair, onPage)
            }
        }
    }
}

/** Stands on every screen of the demo. */
@Composable
private fun DemoBar(onLeave: () -> Unit) {
    val palette = LocalPalette.current
    Row(
        Modifier.fillMaxWidth().background(palette.waitSoft)
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))
            .padding(start = 20.dp, end = Space.s).semantics { testTag = "demo-bar" },
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f).padding(vertical = Space.s)) {
            Say("Demo", style = Type.strong.copy(color = palette.wait))
            Say("Made-up items. No server, no key: nothing is sent.", style = Type.small.copy(color = palette.ink))
        }
        Press("Leave", onLeave, tone = Tone.Quiet, tag = "leave-demo", minHeight = Space.target)
    }
}

@Composable
private fun Paired(desk: Desk, started: Boolean, onPair: (() -> Unit)?, onPage: (String) -> Unit) {
    var now by remember { mutableLongStateOf(desk.clock()) }
    // The stream is held only while the app is in view; a return reads everything again before it is live.
    LaunchedEffect(desk, started) { if (started) desk.shelf.follow() }
    LaunchedEffect(desk, started) {
        while (started) {
            now = desk.clock()
            desk.shelf.tick()
            delay(15_000)
        }
    }
    val place = desk.places.lastOrNull()
    BackHandler(enabled = place != null) { if (place == Place.Batch || place == Place.Review) desk.leaveList() else desk.back() }
    val row = (place as? Place.Decide)?.let { desk.shelf.row(it.id) }
    val review = if (place == Place.Review) desk.shelf.row("proposals:review") else null
    when {
        // Nothing is read yet (a start that opens at a place): nothing is drawn until there is something to draw it from.
        place != null && place != Place.ThisPhone && desk.shelf.queue == null && desk.shelf.failed == null -> {}
        place is Place.Decide && row != null -> DecisionScreen(
            row, desk, now, onBack = desk::back, onPage = onPage,
            onBatch = { desk.go(Place.Batch) }, onReview = { desk.go(Place.Review) },
        )
        place == Place.ThisPhone -> ThisPhoneScreen(desk, now, desk::back, onPair)
        place == Place.Batch -> BatchScreen(desk, desk::leaveList)
        place == Place.Review && review != null -> ReviewScreen(review, desk, desk::back)
        // The item left the shelf: decided, withdrawn, locked again. The screen says what became of it, and keeps nothing of it.
        place is Place.Decide -> OutcomeScreen(desk, desk::back)
        // So does the review, when its last entry was decided.
        place == Place.Review -> OutcomeScreen(desk, desk::leaveList)
        else -> {
            // A place whose item is gone (decided, withdrawn, locked again) has nothing to show: back to the tabs.
            // A plan and a task are read inside the tabs.
            val inside = place?.takeIf { it is Place.Plan || it is Place.Task || it is Place.Shut }
            if (place != null && inside == null) LaunchedEffect(place) { desk.back() }
            Column(Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))) {
                Box(Modifier.weight(1f).fillMaxWidth()) {
                    if (inside != null) WorkPlace(inside, desk, now, started) else when (desk.tab) {
                        Tab.Home -> HomeScreen(desk, now)
                        Tab.Work -> WorkScreen(desk, now, started)
                        Tab.Diary -> DiaryScreen(desk, now, started)
                    }
                }
                Tabs(desk.tab, desk.shelf.queue?.count ?: 0) {
                    desk.places.clear()
                    desk.tab = it
                }
            }
        }
    }
}

@Composable
private fun Tabs(current: Tab, count: Int, onChoose: (Tab) -> Unit) {
    val palette = LocalPalette.current
    Column(Modifier.fillMaxWidth().background(palette.surface)) {
        Box(Modifier.fillMaxWidth().height(1.dp).background(palette.border))
        Row(Modifier.fillMaxWidth().windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom))) {
            for (tab in Tab.entries) {
                val chosen = tab == current
                val color = if (chosen) palette.brand else palette.muted
                Column(
                    Modifier.weight(1f).defaultMinSize(minHeight = 64.dp)
                        .selectable(chosen, role = Role.Tab) { onChoose(tab) }
                        .semantics { testTag = "tab " + tab.word }
                        .padding(vertical = Space.s),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(2.dp, Alignment.CenterVertically),
                ) {
                    Box {
                        Box(
                            Modifier.width(56.dp).height(32.dp).background(if (chosen) palette.brandSoft else Color.Transparent, CircleShape),
                            contentAlignment = Alignment.Center,
                        ) {
                            Glyph(
                                when (tab) {
                                    Tab.Home -> R.drawable.ic_home
                                    Tab.Work -> R.drawable.ic_work
                                    Tab.Diary -> R.drawable.ic_diary
                                },
                                color, size = 22.dp,
                            )
                        }
                        // Beside the icon at every text size, never over it.
                        if (tab == Tab.Home && count > 0) {
                            Say(
                                count.toString(),
                                Modifier.offset(x = 38.dp).background(palette.surface, CircleShape)
                                    .background(palette.countSoft, CircleShape).padding(horizontal = 6.dp),
                                Type.small.copy(color = palette.count, fontWeight = FontWeight.SemiBold, fontSize = 13.sp, lineHeight = 18.sp),
                            )
                        }
                    }
                    Say(tab.word, style = Type.small.copy(color = color, fontSize = 13.sp, lineHeight = 18.sp, fontWeight = if (chosen) FontWeight.SemiBold else FontWeight.Normal))
                }
            }
        }
    }
}
