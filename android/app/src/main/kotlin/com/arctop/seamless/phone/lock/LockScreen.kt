package com.arctop.seamless.phone.lock

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.ui.Glyph
import com.arctop.seamless.phone.ui.Heading
import com.arctop.seamless.phone.ui.Label
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.Notice
import com.arctop.seamless.phone.ui.OnSeam
import com.arctop.seamless.phone.ui.PhoneTheme
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Ticked
import com.arctop.seamless.phone.ui.Tone
import com.arctop.seamless.phone.ui.Type
import com.arctop.seamless.phone.ui.seam

/** The lock the screens stand behind; null where there is none (the demo, a debug build's scene). */
internal val LocalAppLock = staticCompositionLocalOf<AppLock?> { null }

/**
 * Draws [content], or the lock screen in its place. While the app is shut the content is not composed at all, so
 * nothing of it is held, laid out or read out. And because the app shuts between two compositions, the content is
 * asked once more at each drawing: a frame that is drawn after the app shut, before the screens were made anew, is
 * the empty page.
 */
@Composable
internal fun BehindLock(lock: AppLock?, standing: Standing, content: @Composable () -> Unit) {
    if (lock == null) return content()
    if (lock.closed(standing)) return LockScreen(lock)
    CompositionLocalProvider(LocalAppLock provides lock) {
        Box(Modifier.fillMaxSize().drawWithContent { if (!lock.closed()) drawContent() }) { content() }
    }
}

/** Why the prompt did not open; null where the lock screen itself says enough. */
@Composable
private fun words(said: Knock?): String? = when (said) {
    null, Knock.Opened, Knock.TurnedAway -> null
    Knock.LockedOut -> stringResource(R.string.lock_locked_out)
    Knock.Barred -> stringResource(R.string.lock_barred)
    Knock.NoneEnrolled -> stringResource(R.string.lock_none_enrolled)
    Knock.NoReader -> stringResource(R.string.lock_no_reader)
}

/** The whole of what a locked phone shows: that it is locked, and the way in. No server, no name, no number. */
@Composable
private fun LockScreen(lock: AppLock) {
    val title = stringResource(R.string.lock_prompt_title)
    val text = stringResource(R.string.lock_prompt_text)
    LaunchedEffect(lock, lock.visit) { lock.greet(title, text) }
    PhoneTheme {
        val palette = LocalPalette.current
        Column(Modifier.fillMaxSize().background(palette.paper).semantics { testTag = "lock-screen" }) {
            // The mark, from edge to edge: it gives way to the words where a small phone or large text needs the room.
            Box(Modifier.fillMaxWidth().weight(1f).seam(at = 0.5f, lean = 56.dp, stitch = 5.dp), contentAlignment = Alignment.Center) {
                Box(Modifier.size(96.dp).background(OnSeam, CircleShape), contentAlignment = Alignment.Center) {
                    Glyph(R.drawable.ic_lock, palette.far, size = 40.dp)
                }
            }
            Column(
                Modifier.fillMaxWidth().verticalScroll(rememberScrollState())
                    .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal))
                    .padding(horizontal = 20.dp).padding(top = 28.dp, bottom = Space.xl)
                    .wrapContentWidth().widthIn(max = 480.dp).fillMaxWidth(),
                horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(Space.m),
            ) {
                Heading(stringResource(R.string.lock_title), style = Type.title.copy(textAlign = TextAlign.Center))
                Say(stringResource(R.string.lock_text), style = Type.body.copy(textAlign = TextAlign.Center))
                words(lock.said)?.let { Notice(it, icon = R.drawable.ic_warning, tag = "lock-said") }
                Press(
                    stringResource(R.string.lock_open), { lock.ask(title, text) }, Modifier.padding(top = Space.m).fillMaxWidth(), Tone.Primary,
                    tag = "lock-open", icon = R.drawable.ic_fingerprint, minHeight = 64.dp,
                )
            }
        }
    }
}

/** The switch on "This phone". Turning it off asks for a touch first; turning it on does not. */
@Composable
internal fun LockSwitch() {
    val lock = LocalAppLock.current ?: return
    val title = stringResource(R.string.lock_off_title)
    val text = stringResource(R.string.lock_off_text)
    Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
        Label(stringResource(R.string.lock_label))
        Ticked(lock.on, { on -> if (on) lock.turnOn() else lock.turnOff(title, text) }, tag = "lock-switch") {
            Say(stringResource(R.string.lock_switch), style = Type.strong)
            Say(stringResource(R.string.lock_meaning), style = Type.small)
        }
        words(lock.saidOfTurningOff)?.let { Notice(it, icon = R.drawable.ic_warning, tag = "lock-off-said") }
        if (lock.notKept) Notice(stringResource(R.string.lock_not_kept), icon = R.drawable.ic_warning, tag = "lock-not-kept")
    }
}
