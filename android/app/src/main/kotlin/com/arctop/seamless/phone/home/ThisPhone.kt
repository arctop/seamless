package com.arctop.seamless.phone.home

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.decide.TopBar
import com.arctop.seamless.phone.link.Trouble
import com.arctop.seamless.phone.link.Upkeep
import com.arctop.seamless.phone.lock.LockSwitch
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
import com.arctop.seamless.phone.ui.dawn
import com.arctop.seamless.phone.wake.Notifications
import kotlinx.coroutines.launch

/** What is wrong with this phone's pairing, in words that say what the owner can do about it. */
internal fun troubleWords(trouble: Trouble): String = when (trouble) {
    Trouble.Unreadable -> "This phone's pairing record cannot be read. Nothing was deleted. The phone may still be listed on " +
        "the server's Devices page, where it can be revoked. Pairing again sets the old record and its keys aside."
    Trouble.KeysMissing -> "This phone is not paired: it holds no keys for the pairing its record names. If it is still " +
        "listed on the server's Devices page, revoke it there."
    Trouble.NotKnown -> "The server does not know this phone: it refuses its signature, and every request fails. " +
        "Unpair it under This phone, and pair again."
    Trouble.NoKeystore -> "Android's keystore gave no answer when the app started, so the app shows nothing for now. " +
        "Close it and open it again, or restart the phone."
}

internal const val NEEDS_UPDATE = "This app needs an update to go on working with the server."

/** What the pairing's upkeep has to say, as the lines that stand above a list. */
@Composable
internal fun UpkeepLines(upkeep: Upkeep?, onThisPhone: (() -> Unit)? = null) {
    if (upkeep == null) return
    val palette = LocalPalette.current
    val trouble by upkeep.trouble.collectAsState()
    val renewed by upkeep.certificateRenewed.collectAsState()
    val update by upkeep.needsUpdate.collectAsState()
    trouble?.let { Notice(troubleWords(it), ink = palette.danger, fill = palette.dangerSoft, icon = R.drawable.ic_warning, tag = "trouble") }
    if (update) Notice(NEEDS_UPDATE, icon = R.drawable.ic_warning, tag = "needs-update")
    if (renewed && onThisPhone != null) {
        Notice("The server's certificate was renewed. This phone says more.", icon = R.drawable.ic_lock, tag = "renewed")
    }
    if (onThisPhone != null && (trouble != null || renewed)) {
        Press("This phone", onThisPhone, Modifier.fillMaxWidth(), tag = "this-phone-line", icon = R.drawable.ic_phone)
    }
}

/**
 * This phone: which server it belongs to and under what name, the key that signs its decisions, what it has unlocked,
 * and the way out of the pairing. Everything here is the phone's own record; nothing of it is an answer of the server
 * except the unlocks, which are the shelf's.
 */
@Composable
fun ThisPhoneScreen(desk: Desk, now: Long, onBack: () -> Unit, onPair: (() -> Unit)? = null) {
    val palette = LocalPalette.current
    val server = desk.server()
    val upkeep = desk.upkeep
    var confirm by remember { mutableStateOf(false) }
    var unpairing by remember { mutableStateOf(false) }
    // The renewal is told once, here: it stays on this visit, and is marked as seen while it stands.
    val renewed = remember(upkeep) { upkeep?.certificateRenewed?.value == true }
    LaunchedEffect(upkeep, renewed) { if (renewed) upkeep?.renewalSeen() }
    Column(
        Modifier.fillMaxSize().background(palette.paper).dawn().safeDrawingPadding().verticalScroll(rememberScrollState())
            .padding(horizontal = 20.dp).padding(bottom = Space.xl).semantics { testTag = "this-phone" },
        verticalArrangement = Arrangement.spacedBy(Space.l),
    ) {
        TopBar(onBack)
        Heading("This phone")
        UpkeepLines(upkeep)
        if (renewed) {
            Notice(
                "The server's certificate was renewed. The system's authorities vouch for the new one, so this phone took it and remembers it. This is said once.",
                icon = R.drawable.ic_lock, tag = "renewed-here",
            )
        }
        if (server == null) {
            Panel(Modifier.semantics { testTag = "this-phone-demo" }) {
                Say("Demo: this phone is paired with no server.", style = Type.strong)
                Say("On a paired phone this screen names the server and the phone, shows the fingerprint of the key that signs, lists what is unlocked, and unpairs the phone.")
            }
            Notifications(demo = true)
            Licenses()
            return@Column
        }
        Panel(Modifier.semantics { testTag = "pairing" }) {
            Label("Server")
            Foreign(server.url, Modifier.semantics { testTag = "server" }, Type.mono.copy(color = palette.ink))
            Say(
                if (server.pinned) "Held to one exact certificate: the one of the code you scanned." else "The system's authorities vouch for its certificate.",
                style = Type.small,
            )
            Label("Paired as")
            Foreign(server.name, Modifier.semantics { testTag = "name" }, Type.strong)
            // Both fingerprints, one under the other in one face, in the words the server's terminal uses for them.
            Label("This phone's keys")
            val transport: @Composable () -> Unit = {
                Foreign(server.fingerprint, Modifier.semantics { testTag = "transport-key" }, Type.mono.copy(color = palette.ink))
            }
            val approver: @Composable () -> Unit = {
                val key = remember(server) { desk.approverKey() }
                if (key.isNullOrEmpty()) {
                    Say("none on this phone", Modifier.semantics { testTag = "approver-key" }, Type.small)
                } else {
                    Foreign(key, Modifier.semantics { testTag = "approver-key" }, Type.mono.copy(color = palette.ink))
                }
            }
            if (LocalDensity.current.fontScale <= 1.3f) {
                // As the terminal prints them: the two names in one column, the two fingerprints in the next. Each stands
                // beside its own name also where a narrow screen breaks it in two.
                val column = Modifier.width(with(LocalDensity.current) { 112.sp.toDp() })
                Column(verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                    Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                        Say("transport key", column, Type.mono)
                        transport()
                    }
                    Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                        Say("approver key", column, Type.mono)
                        approver()
                    }
                }
            } else {
                // At a very large text size each fingerprint stands whole under its name.
                Say("transport key", style = Type.mono)
                transport()
                Say("approver key", style = Type.mono)
                approver()
            }
            Say("The server's terminal shows the same two for this phone (seamlessd devices). The approver key signs your decisions; the transport key holds the connection.", style = Type.small)
            Label("Its ids on the server")
            Say("device", style = Type.small)
            Foreign(server.device, style = Type.mono)
            Say("approver credential", style = Type.small)
            Foreign(server.credential, style = Type.mono)
        }

        LockSwitch()

        Label("Unlocked on this phone")
        val open = desk.shelf.queue?.open.orEmpty()
        if (open.isEmpty()) Say("Nothing is unlocked.", Modifier.semantics { testTag = "nothing-unlocked" })
        for (one in open) {
            Panel(Modifier.semantics { testTag = "open " + one.project }, line = palette.ok) {
                Spread(
                    first = { place ->
                        Row(place, horizontalArrangement = Arrangement.spacedBy(Space.s), verticalAlignment = Alignment.CenterVertically) {
                            Glyph(R.drawable.ic_lock_open, palette.ok)
                            Foreign(one.project, Modifier.weight(1f), Type.strong)
                        }
                    },
                ) { Say(Times.left(one.until, now), style = Type.small) }
                Press("Lock again", { desk.scope.launch { desk.unlocker.lockAgain(one.project) } }, Modifier.fillMaxWidth(), tag = "lock " + one.project, icon = R.drawable.ic_lock)
            }
        }

        if (onPair != null && !desk.demo) {
            // In every standing of a paired phone, not only when the certificate differs: a server that moves to
            // another certificate is followed from here, without unpairing first.
            Label("The server's code")
            Say("When the server shows another certificate than the one this phone holds, scan its code again. This phone stays paired as it is until the server at the new certificate knows it.", style = Type.small)
            Press("Scan the server's code again", onPair, Modifier.fillMaxWidth(), tag = "scan-again")
        }

        Notifications(demo = false)

        Label("Unpair")
        if (upkeep == null) {
            Say("This build has no way to unpair from here. Revoke the phone on the server's Devices page.", style = Type.small)
        } else if (!confirm) {
            Press("Unpair this phone", { confirm = true }, Modifier.fillMaxWidth(), Tone.Plain, tag = "unpair")
        } else {
            Panel(Modifier.semantics { testTag = "unpair-confirm" }, line = palette.danger, fill = palette.dangerSoft) {
                Say("Unpair this phone?", style = Type.strong)
                Say("It ends at once, here: this phone's session is dropped, its approver key is deleted, and everything it read or unlocked is gone from it. It can sign nothing afterwards.")
                Say("The server is told as soon as it can be reached. Until then its Devices page still lists the phone.")
                Say("Pairing again takes the step in a terminal on the server.")
                Press(
                    "Unpair", {
                        unpairing = true
                        desk.scope.launch { upkeep.unpair() }
                    },
                    Modifier.fillMaxWidth(), Tone.Danger, enabled = !unpairing, tag = "unpair-yes", minHeight = 64.dp,
                )
                Press("Keep it paired", { confirm = false }, Modifier.fillMaxWidth(), enabled = !unpairing, tag = "unpair-no", minHeight = 64.dp)
            }
        }

        Licenses()
    }
}

/** What the app is made of and under which terms. The text is in the app, and is read when somebody asks for it. */
@Composable
private fun Licenses() {
    var shown by remember { mutableStateOf(false) }
    Label("Licenses")
    Press(if (shown) "Hide the licenses" else "Show the licenses", { shown = !shown }, Modifier.fillMaxWidth(), tag = "licenses")
    if (shown) {
        val resources = LocalResources.current
        val text = remember(resources) { resources.openRawResource(R.raw.licenses).bufferedReader().use { it.readText() } }
        Say(text, Modifier.semantics { testTag = "licenses-text" }, Type.small)
    }
}
