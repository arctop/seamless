package com.arctop.seamless.phone

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.home.UpkeepLines
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Upkeep
import com.arctop.seamless.phone.ui.Foreign
import com.arctop.seamless.phone.ui.Heading
import com.arctop.seamless.phone.ui.Label
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.Mark
import com.arctop.seamless.phone.ui.Notice
import com.arctop.seamless.phone.ui.PhoneTheme
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Tone
import com.arctop.seamless.phone.ui.Type

// What a phone draws while it belongs to no server, waits for one, or no longer trusts the one it has. None of these
// screens holds anything a server said of the owner's work.

/** One calm page: the mark, what is so, and what can be done about it. */
@Composable
private fun Alone(tag: String, content: @Composable () -> Unit) {
    PhoneTheme {
        Box(Modifier.fillMaxSize().safeDrawingPadding().semantics { testTag = tag }, contentAlignment = Alignment.Center) {
            Column(
                Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 20.dp, vertical = Space.xl).widthIn(max = 480.dp).fillMaxWidth(),
                verticalArrangement = Arrangement.spacedBy(Space.m),
            ) {
                Mark(Modifier.padding(bottom = Space.s), size = 64.dp)
                content()
                Say(stringResource(R.string.app_name) + " " + BuildConfig.VERSION_NAME, Modifier.padding(top = Space.s), Type.small)
            }
        }
    }
}

/** Why a pairing ended, in words; null when there was none. */
internal fun endedWords(why: Ended?): String? = when (why) {
    null -> null
    Ended.Revoked -> "This phone was revoked on the server. It holds nothing of it any more."
    Ended.KeyEnded -> "A fingerprint or a face was added on this phone, so Android ended its approver key for good. The phone unpaired itself."
    Ended.Unpaired -> "You unpaired this phone."
    Ended.NotApproved -> "The pairing was not approved in time, or it was denied at the server's terminal."
}

/** All there is to see on a phone that belongs to no server. */
@Composable
fun NotPairedScreen(why: Ended? = null, onPair: (() -> Unit)? = null, onDemo: (() -> Unit)? = null, upkeep: Upkeep? = null) {
    Alone("not-paired") {
        Heading(stringResource(R.string.not_paired_title))
        // What went wrong with a pairing this phone had, and that the app may be too old for its server.
        UpkeepLines(upkeep)
        endedWords(why)?.let { Notice(it, tag = "ended") }
        Say(stringResource(R.string.not_paired_text))
        if (onPair != null) Press("Scan the server's code", onPair, Modifier.fillMaxWidth(), Tone.Primary, tag = "pair")
        // The one way into the demo, and it is here alone: a phone that is paired, or waits to be, has no demo.
        if (onDemo != null) Press("Look around with made-up items", onDemo, Modifier.fillMaxWidth(), tag = "demo")
    }
}

/** The phone asked, and waits for the one step in a terminal on the server. Everything shown is this phone's own. */
@Composable
fun WaitingScreen(standing: Standing.Waiting) {
    Alone("waiting") {
        Heading("Waiting for the server's terminal")
        Say("On the server, run seamlessd devices phone, and approve this phone when its name, code and both fingerprints are the ones below.")
        Label("Name")
        Foreign(standing.name, style = Type.strong)
        Label("Code")
        Foreign(standing.code, Modifier.semantics { testTag = "code" }, Type.mono.copy(color = LocalPalette.current.ink))
        Label("Transport key")
        Foreign(standing.transport, style = Type.mono)
        Label("Approver key")
        Foreign(standing.approver, style = Type.mono)
        Label("Server")
        Foreign(standing.server, style = Type.mono)
        Say("Nothing is shown and nothing is decided until the terminal says yes.", style = Type.small)
    }
}

/** The server shows another certificate than the one this phone holds it to. */
@Composable
fun CertificateScreen(server: String, onPair: (() -> Unit)? = null) {
    Alone("certificate") {
        Heading("The server's certificate changed")
        Notice("This phone shows nothing and signs nothing until you scan the server's code again.", tag = "certificate-why")
        Say("Scanning it again updates what this phone holds the server to. Its keys stay enrolled.")
        Label("Server")
        Foreign(server, style = Type.mono)
        if (onPair != null) {
            Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
                Press("Scan the server's code again", onPair, Modifier.fillMaxWidth(), Tone.Primary, tag = "pair")
            }
        }
    }
}
