package com.arctop.seamless.phone.pair

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.colorResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Trouble
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * Pairing, from the server's line to the paired phone, and the two things that follow from a pairing: the
 * certificate that changed, and unpairing. It draws what [pairer] says and decides nothing itself.
 *
 * [scanner] reads the line with the camera where the phone has one; without it the line is typed or pasted. What it
 * reads is put where a typed line stands, and goes no further than that until the owner presses on.
 * [suggested] is a name to start from. [keptOff] says whether Android keeps this app off the phone's network. [done]
 * is called when the owner leaves a finished pairing.
 */
@Composable
fun PairFlow(
    pairer: Pairer,
    scanner: Scanner?,
    suggested: String,
    keptOff: () -> Boolean = LocalContext.current.let { { keptOffLocalNetwork(it) } },
    done: () -> Unit,
) {
    val standing by pairer.standing.collectAsState()
    val trouble by pairer.trouble.collectAsState()
    // Whether this pairing was one that the system's authorities vouched for while these screens stood: a scan can
    // end that and hold the phone to one exact certificate, which it then says.
    var vouched by rememberSaveable { mutableStateOf(false) }
    LaunchedEffect(standing) {
        when (val now = standing) {
            is Standing.Paired -> if (!now.server.pinned) vouched = true
            is Standing.OtherCertificate -> if (!now.server.pinned) vouched = true
            is Standing.NotPaired, is Standing.Waiting -> vouched = false
            Standing.Starting -> Unit
        }
    }
    Box(
        modifier = Modifier.fillMaxSize().background(colorResource(R.color.paper)).safeDrawingPadding(),
        contentAlignment = Alignment.Center,
    ) {
        val panel = RoundedCornerShape(16.dp)
        Column(
            modifier = Modifier
                .verticalScroll(rememberScrollState())
                .padding(20.dp)
                .widthIn(max = 480.dp)
                .fillMaxWidth()
                .background(colorResource(R.color.surface), panel)
                .border(1.dp, colorResource(R.color.border_strong), panel)
                .padding(24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            when (val now = standing) {
                Standing.Starting -> Unit
                is Standing.NotPaired -> Enter(pairer, scanner, suggested, keptOff, now.why, trouble)
                is Standing.Waiting -> Waiting(pairer, now)
                is Standing.Paired -> Paired(pairer, scanner, keptOff, now, trouble, vouched && now.server.pinned, done)
                is Standing.OtherCertificate -> Rescan(
                    pairer, scanner, keptOff,
                    before = {
                        Title(stringResource(R.string.other_title))
                        Warning(stringResource(R.string.other_text))
                        Words(stringResource(if (scanner != null) R.string.other_more_scan else R.string.other_more, now.server.url))
                    },
                    after = { Unpair(pairer) },
                )
            }
        }
    }
}

@Composable
private fun Enter(pairer: Pairer, scanner: Scanner?, suggested: String, keptOff: () -> Boolean, why: Ended?, trouble: Trouble?) {
    var line by rememberSaveable { mutableStateOf("") }
    var name by rememberSaveable { mutableStateOf(suggested) }
    var busy by remember { mutableStateOf(false) }
    var failure by remember { mutableStateOf<Failure?>(null) }
    var badLine by remember { mutableStateOf(false) }
    var fitted by remember { mutableStateOf(false) }
    // A turn of the screen while the phone is held up to the code does not end the scan.
    var scanning by rememberSaveable { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val allowed = rememberLocalNetwork(keptOff)

    if (scanning && scanner != null) {
        Scanning(
            scanner,
            read = {
                line = it
                badLine = false
                scanning = false
            },
            close = { scanning = false },
        )
        return
    }
    Title(stringResource(R.string.pair_title))
    when (why) {
        Ended.Revoked -> Warning(stringResource(R.string.ended_revoked))
        Ended.KeyEnded -> Warning(stringResource(R.string.ended_key))
        Ended.Unpaired -> Warning(stringResource(R.string.ended_unpaired))
        Ended.NotApproved -> Warning(stringResource(R.string.ended_not_approved))
        null -> Unit
    }
    when (trouble) {
        Trouble.Unreadable -> {
            Warning(stringResource(R.string.trouble_unreadable))
            Act(pairer, stringResource(R.string.trouble_unreadable_go), "set-aside") { forget() }
            return
        }
        Trouble.NoKeystore -> {
            Warning(stringResource(R.string.trouble_keystore))
            return
        }
        Trouble.KeysMissing -> Warning(stringResource(R.string.trouble_keys))
        Trouble.NotKnown, null -> Unit
    }
    Words(stringResource(if (scanner != null) R.string.pair_intro_scan else R.string.pair_intro))
    Field(stringResource(R.string.pair_code_label), line, "line", mono = true) {
        line = it
        badLine = false
    }
    Names(line)
    if (scanner != null) Button(stringResource(R.string.pair_scan), "scan", quiet = true) { scanning = true }
    Field(stringResource(R.string.pair_name_label), name, "name") {
        // The server takes a name of a few signs only: what is typed is made to fit, and the line below says why.
        name = fitName(it)
        fitted = name != it
    }
    if (fitted) Warning(stringResource(R.string.pair_name_fitted)) else Small(stringResource(R.string.pair_name_rule))
    if (badLine) Warning(stringResource(R.string.pair_bad_line))
    failure?.let { Warning(words(it)) }
    if (failure == Failure.Offline && keptOff()) Warning(stringResource(R.string.fail_local_network))
    if (busy) {
        Words(stringResource(R.string.pair_working))
    } else {
        Button(stringResource(R.string.pair_continue), "continue") {
            val code = try {
                PairingText.parse(line)
            } catch (_: PairingText.Refused) {
                badLine = true
                return@Button
            }
            if (!pairer.validName(name)) {
                failure = Failure.Name
                return@Button
            }
            busy = true
            failure = null
            scope.launch {
                try {
                    allowed()
                    failure = pairer.pair(code, name)
                } finally {
                    busy = false
                }
            }
        }
    }
}

@Composable
private fun Waiting(pairer: Pairer, now: Standing.Waiting) {
    var offline by remember { mutableStateOf(false) }
    // While this is on the screen, the server is asked every few seconds whether the step was taken.
    LaunchedEffect(now.code) {
        while (true) {
            offline = pairer.look() == Failure.Offline
            delay(3000)
        }
    }
    Title(stringResource(R.string.wait_title))
    Words(stringResource(R.string.wait_text))
    Fact(stringResource(R.string.wait_name), now.name, "wait-name")
    Fact(stringResource(R.string.wait_code), now.code, "wait-code")
    Fact(stringResource(R.string.wait_transport), now.transport, "wait-transport")
    Fact(stringResource(R.string.wait_approver), now.approver, "wait-approver")
    Fact(stringResource(R.string.wait_server), now.server, "wait-server")
    if (offline) Warning(stringResource(R.string.wait_offline))
    Small(stringResource(R.string.wait_note))
    Act(pairer, stringResource(R.string.wait_again), "again", quiet = true) { forget() }
}

/**
 * A paired phone. The server's code can be scanned again from here whatever the pairing's standing ("This phone"
 * leads here for that): the pairing stays as it is until the server at the scanned certificate lists this phone, its
 * credential and both keys. None of these is a secret, so what the owner trusts is the code, and the screen says so:
 * it is taken from the owner's own server. The scan is never the way out of the pairing.
 */
@Composable
private fun Paired(
    pairer: Pairer,
    scanner: Scanner?,
    keptOff: () -> Boolean,
    now: Standing.Paired,
    trouble: Trouble?,
    newlyPinned: Boolean,
    done: () -> Unit,
) {
    var again by rememberSaveable { mutableStateOf(false) }
    if (again) {
        Rescan(
            pairer, scanner, keptOff,
            before = {
                Title(stringResource(R.string.again_title))
                Words(stringResource(if (scanner != null) R.string.again_text_scan else R.string.again_text, now.server.url))
            },
            after = { Button(stringResource(R.string.again_back), "again-back", quiet = true) { again = false } },
            stood = { again = false },
        )
        return
    }
    Title(stringResource(R.string.paired_title))
    Words(stringResource(R.string.paired_text, now.server.url, now.server.name))
    if (newlyPinned) Warning(stringResource(R.string.paired_pinned))
    if (trouble == Trouble.NotKnown) Warning(stringResource(R.string.trouble_unknown))
    if (pairer.needsUpdate.collectAsState().value) Warning(stringResource(R.string.fail_version))
    Button(stringResource(R.string.paired_done), "done", onClick = done)
    Button(stringResource(R.string.again_title), "scan-again", quiet = true) { again = true }
    Unpair(pairer)
}

/** The server's code, typed or scanned again, between what the screen says [before] and what it offers [after]. */
@Composable
private fun Rescan(
    pairer: Pairer,
    scanner: Scanner?,
    keptOff: () -> Boolean,
    before: @Composable () -> Unit,
    after: @Composable () -> Unit,
    stood: () -> Unit = {},
) {
    var line by rememberSaveable { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var failure by remember { mutableStateOf<Failure?>(null) }
    var badLine by remember { mutableStateOf(false) }
    var scanning by rememberSaveable { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val allowed = rememberLocalNetwork(keptOff)
    if (scanning && scanner != null) {
        Scanning(
            scanner,
            read = {
                line = it
                badLine = false
                scanning = false
            },
            close = { scanning = false },
        )
        return
    }
    before()
    Field(stringResource(R.string.pair_code_label), line, "line", mono = true) {
        line = it
        badLine = false
    }
    Names(line)
    if (scanner != null) Button(stringResource(R.string.pair_scan), "scan", quiet = true) { scanning = true }
    if (badLine) Warning(stringResource(R.string.pair_bad_line))
    failure?.let { Warning(words(it)) }
    if (failure == Failure.Offline && keptOff()) Warning(stringResource(R.string.fail_local_network))
    if (!busy) {
        Button(stringResource(R.string.pair_continue), "continue") {
            val code = try {
                PairingText.parse(line)
            } catch (_: PairingText.Refused) {
                badLine = true
                return@Button
            }
            busy = true
            failure = null
            scope.launch {
                try {
                    allowed()
                    failure = pairer.rescan(code)
                    if (failure == null) stood()
                } finally {
                    busy = false
                }
            }
        }
    }
    after()
}

/** The server that a whole pairing [line] names, as an address one can read; nothing while the line is not one. */
@Composable
private fun Names(line: String) {
    val url = remember(line) {
        try {
            PairingText.parse(line).origin.url
        } catch (_: PairingText.Refused) {
            null
        }
    }
    if (url != null) Fact(stringResource(R.string.pair_names), url, "line-server")
}

/**
 * The camera in place of the form, until it has read a pairing text ([read]) or the owner would rather type
 * ([close]). What the scanner hands over is judged here as a typed line is, by the same judge, and by nothing else.
 * A pairing text is put where the typed line stands, in the server's one spelling and with no space around it that
 * could push it out of sight; the owner still presses on, and the press
 * judges it again. Any other text is not shown, goes nowhere, and the scanner reads on.
 */
@Composable
private fun Scanning(scanner: Scanner, read: (String) -> Unit, close: () -> Unit) {
    var stray by remember { mutableStateOf(false) }
    Title(stringResource(R.string.scan_title))
    Words(stringResource(R.string.scan_text))
    scanner.Scan { text ->
        val pairing = try {
            PairingText.parse(text)
        } catch (_: PairingText.Refused) {
            null
        }
        if (pairing != null) read(pairing.text) else stray = true
    }
    if (stray) Warning(stringResource(R.string.scan_stray))
    Button(stringResource(R.string.scan_type_instead), "type-instead", quiet = true, onClick = close)
}

/**
 * Unpairing ends the pairing on this phone at once, and pairing again takes the step in a terminal on the server: one
 * press says so and unpairs nothing, the second does it.
 */
@Composable
private fun Unpair(pairer: Pairer) {
    var asked by remember { mutableStateOf(false) }
    if (!asked) {
        Button(stringResource(R.string.paired_unpair), "unpair", quiet = true) { asked = true }
        return
    }
    Warning(stringResource(R.string.unpair_sure))
    Button(stringResource(R.string.unpair_no), "unpair-no") { asked = false }
    Act(pairer, stringResource(R.string.unpair_yes), "unpair-yes", quiet = true) { unpair() }
}

@Composable
private fun words(failure: Failure): String = stringResource(
    when (failure) {
        Failure.Name -> R.string.fail_name
        Failure.Offline -> R.string.fail_offline
        Failure.OtherCertificate -> R.string.fail_other_certificate
        Failure.CertificateDates -> R.string.fail_dates
        Failure.Connection -> R.string.fail_connection
        Failure.Hardware -> R.string.fail_hardware
        Failure.NoBiometric -> R.string.fail_no_biometric
        Failure.Cancelled -> R.string.fail_cancelled
        Failure.LockedOut -> R.string.fail_locked_out
        Failure.NoPhones -> R.string.fail_no_phones
        Failure.Version -> R.string.fail_version
        Failure.Limit -> R.string.fail_limit
        Failure.Refused -> R.string.fail_refused
        Failure.Paired -> R.string.fail_paired
        Failure.OtherServer -> R.string.fail_other_server
        Failure.NotKnown -> R.string.fail_not_known
        Failure.NotPaired -> R.string.fail_not_paired
        Failure.Unreadable -> R.string.trouble_unreadable
    },
)

// ---------------------------------------------------------------------------------------------------------------------
// The few shapes these screens are made of, in the skeleton's colors.

@Composable
private fun Title(text: String) = BasicText(
    text = text,
    modifier = Modifier.semantics { heading() },
    style = TextStyle(color = colorResource(R.color.ink), fontSize = 28.sp, lineHeight = 34.sp),
)

@Composable
private fun Words(text: String) = BasicText(
    text = text,
    style = TextStyle(color = colorResource(R.color.ink_2), fontSize = 16.sp, lineHeight = 24.sp),
)

@Composable
private fun Small(text: String) = BasicText(
    text = text,
    style = TextStyle(color = colorResource(R.color.muted), fontSize = 13.sp, lineHeight = 19.sp),
)

@Composable
internal fun Warning(text: String) = BasicText(
    text = text,
    modifier = Modifier
        .fillMaxWidth()
        .border(1.dp, colorResource(R.color.border_strong), RoundedCornerShape(10.dp))
        .padding(12.dp)
        .testTag("warning"),
    style = TextStyle(color = colorResource(R.color.ink), fontSize = 15.sp, lineHeight = 22.sp, fontWeight = FontWeight.Medium),
)

@Composable
private fun Fact(label: String, value: String, tag: String) = Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
    Small(label)
    BasicText(
        text = value,
        modifier = Modifier.testTag(tag),
        style = TextStyle(color = colorResource(R.color.ink), fontSize = 18.sp, lineHeight = 26.sp, fontFamily = FontFamily.Monospace),
    )
}

@Composable
private fun Field(label: String, value: String, tag: String, mono: Boolean = false, change: (String) -> Unit) =
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Small(label)
        BasicTextField(
            value = value,
            onValueChange = change,
            modifier = Modifier
                .fillMaxWidth()
                .border(1.dp, colorResource(R.color.border_strong), RoundedCornerShape(10.dp))
                .padding(12.dp)
                .testTag(tag),
            textStyle = TextStyle(
                color = colorResource(R.color.ink), fontSize = 16.sp, lineHeight = 22.sp,
                fontFamily = if (mono) FontFamily.Monospace else FontFamily.Default,
            ),
            // What is typed here is an address and a name: nothing to correct, and nothing for a keyboard to learn.
            keyboardOptions = KeyboardOptions(
                capitalization = KeyboardCapitalization.None, autoCorrectEnabled = false, keyboardType = KeyboardType.Ascii,
            ),
            cursorBrush = SolidColor(colorResource(R.color.brand)),
        )
    }

@Composable
internal fun Button(text: String, tag: String, quiet: Boolean = false, onClick: () -> Unit) {
    val shape = RoundedCornerShape(10.dp)
    val color = colorResource(R.color.brand)
    BasicText(
        text = text,
        modifier = Modifier
            .fillMaxWidth()
            .then(if (quiet) Modifier.border(1.dp, color, shape) else Modifier.background(color, shape))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 14.dp)
            .testTag(tag),
        style = TextStyle(
            color = if (quiet) color else colorResource(R.color.surface), fontSize = 16.sp, fontWeight = FontWeight.Medium,
        ),
    )
}

/** A button for one thing the pairing half does. */
@Composable
private fun Act(pairer: Pairer, text: String, tag: String, quiet: Boolean = false, act: suspend Pairer.() -> Unit) {
    val scope = rememberCoroutineScope()
    Button(text, tag, quiet) { scope.launch { pairer.act() } }
}
