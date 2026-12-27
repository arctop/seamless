package com.arctop.seamless.phone.wake

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.ui.Label
import com.arctop.seamless.phone.ui.Notice as Remark
import com.arctop.seamless.phone.ui.Option
import com.arctop.seamless.phone.ui.Panel
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Ticked
import com.arctop.seamless.phone.ui.Type

internal const val LOOKS = "this phone looks every 15 minutes, which can miss a request."

private fun name(service: Service): String = if (service.kind == Service.Kind.Google) "Google's push" else service.name

/** How this phone is told now, in one or two sentences. */
internal fun wayWords(told: Told): String {
    val service = told.service
    return when {
        !told.on -> "Off. This phone does not tell you when something waits."
        service == null -> "On: $LOOKS"
        told.ready -> "On, through ${name(service)}."
        else -> when (told.hitch) {
            null -> "Asking ${name(service)} for an address to be woken at."
            Hitch.Server -> "The server could not be told of ${name(service)} yet."
            Hitch.NoPushes -> "The server sends no pushes through ${name(service)}."
            Hitch.Host -> "The server does not send to the host of ${name(service)}. You list it in the server's config file (phones, push_hosts)."
            Hitch.Service -> "${name(service)} gave no address to be woken at."
        } + " Until then $LOOKS"
    }
}

/** What others learn of it. */
internal fun learnedWords(service: Service?): String {
    if (service == null) return "Only your server is asked, and nobody else learns of it."
    val who = if (service.kind == Service.Kind.Google) "Google" else "The server behind ${service.name}"
    return "$who learns that this phone is woken, when and how often, and from which address and under which key your server sends, and " +
        "can tie that address to this phone's account. It does not learn what waits: a wake-up is encrypted for this phone, always of one size, and holds " +
        "only a kind, an id and a time."
}

/** "This phone": whether, and how, it says that something waits. */
@Composable
fun Notifications(demo: Boolean) {
    if (demo) {
        // The switch as it is, over nothing: no permission is asked for, and nobody is told anything.
        var told by remember { mutableStateOf(DEMO) }
        NotificationPart(
            told, onOn = { told = told.copy(on = true, ready = it != null, service = it) },
            onOff = { told = told.copy(on = false, ready = false, service = null) }, onSettings = {},
            remark = "Demo: this switch changes nothing. No permission is asked for, and no push service is told.",
        )
        return
    }
    val wakes = Wakes.here ?: return
    val told by wakes.told.collectAsState()
    val context = LocalContext.current
    // What was pressed while Android asks for its permission.
    var wanted: Service? by remember { mutableStateOf(null) }
    val permission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (granted) wakes.turnOn(wanted) else wakes.refusedPermission()
    }
    NotificationPart(
        told,
        onOn = { service ->
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
                context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
            ) {
                wanted = service
                permission.launch(Manifest.permission.POST_NOTIFICATIONS)
            } else {
                wakes.turnOn(service)
            }
        },
        onOff = wakes::turnOff,
        onSettings = { settings(context) },
    )
}

private val DEMO = Told(
    services = listOf(Service(Service.Kind.Google, "example.google", ""), Service(Service.Kind.Distributor, "example.distributor", "Example distributor")),
)

/** Android's own page of this app's notifications. */
private fun settings(context: Context) {
    try {
        context.startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName))
    } catch (_: ActivityNotFoundException) {
        // A phone without that page: the words above say where to look.
    }
}

@Composable
internal fun NotificationPart(told: Told, onOn: (Service?) -> Unit, onOff: () -> Unit, onSettings: () -> Unit, remark: String = "") {
    // While it is off: the way it will take, the first one offered until the owner chooses another.
    var way: Service? by remember(told.services) { mutableStateOf(told.services.firstOrNull()) }
    val chosen = if (told.on) told.service else way
    val choose = { service: Service? -> if (told.on) onOn(service) else way = service }
    Column(Modifier.semantics { testTag = "notifications" }, verticalArrangement = Arrangement.spacedBy(Space.m)) {
        Label("Notifications")
        Panel {
            Ticked(told.on, { if (it) onOn(chosen) else onOff() }, tag = "notify") {
                Say("Tell me when something waits", style = Type.strong)
                Say(wayWords(told), Modifier.semantics { testTag = "notify-way" }, Type.small)
            }
            if (remark.isNotEmpty()) Say(remark, style = Type.small)
            if (told.blocked) {
                Remark(
                    "Android does not let this app show notifications, so nothing will be seen. You change that in the phone's settings, " +
                        "on this app's page, under Notifications.",
                    icon = R.drawable.ic_warning, tag = "notify-blocked",
                )
                Press("Open the phone's settings", onSettings, Modifier.fillMaxWidth(), tag = "notify-settings")
            }
            if (told.services.isNotEmpty() || told.service != null) {
                Label("How")
                // Chosen, and gone from this phone since: it is still what is chosen.
                for (service in (told.services + listOfNotNull(told.service)).distinctBy { it.id }) {
                    val google = service.kind == Service.Kind.Google
                    Option(
                        name(service), chosen?.id == service.id, { choose(service) },
                        note = if (google) "Wakes this phone at once, through Google Play services." else "Wakes this phone at once, through an app on it that you chose.",
                        tag = "notify-by " + service.id, foreign = !google,
                    )
                }
                Option("Look every 15 minutes", chosen == null, { choose(null) }, note = "Asks no push service. Can miss a request.", tag = "notify-by look")
            }
            Say(learnedWords(chosen), Modifier.semantics { testTag = "notify-learned" }, Type.small)
            if (chosen == null) {
                Say(
                    "A request waits 15 minutes, and Android often lets this phone look later than that: when it lies still, when the app was " +
                        "not opened for days, and after a restart, until you open the app.",
                    Modifier.semantics { testTag = "notify-look" }, Type.small,
                )
            }
            Say("A notification says only that something waits, never what. Nothing is decided from it.", style = Type.small)
            if (told.unread > 0) {
                Say("Wake-ups this app could not read, and did not show: ${told.unread}.", Modifier.semantics { testTag = "notify-unread" }, Type.small)
            }
            if (told.late > 0) {
                Say(
                    "Wake-ups that came more than 15 minutes late, and were not shown: ${told.late}. This phone's clock may be wrong.",
                    Modifier.semantics { testTag = "notify-late" }, Type.small,
                )
            }
        }
    }
}
