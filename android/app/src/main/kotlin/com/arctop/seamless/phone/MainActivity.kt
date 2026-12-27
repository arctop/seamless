package com.arctop.seamless.phone

import android.content.ActivityNotFoundException
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.Build
import android.os.Bundle
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.core.content.ContextCompat
import androidx.core.net.toUri
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.PhoneFrame
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Shelf
import com.arctop.seamless.phone.home.Tab
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Upkeep
import com.arctop.seamless.phone.lock.AppLock
import com.arctop.seamless.phone.lock.BehindLock
import com.arctop.seamless.phone.lock.Locks
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * What the pairing half hands the screens: the checked connection, the approver key, and the way to its scanner.
 * It sets them before the activity draws. While there is no link the app draws "Not paired", and nothing else.
 */
object Halves {
    @Volatile
    var link: Link? = null

    @Volatile
    var approver: Approver? = null

    /** Starts the scanner of the server's code. */
    @Volatile
    var pair: (() -> Unit)? = null

    /** The pairing's upkeep: what is wrong with it, what changed under it, and the way to unpair. */
    @Volatile
    var upkeep: Upkeep? = null
}

/**
 * A scene of a debug build (src/debug): the two halves over a server in memory, and where to open the app, so that
 * every screen can be looked at. A release has none (src/release).
 */
class Parts(
    val link: Link?,
    val approver: Approver?,
    val clock: () -> Long = System::currentTimeMillis,
    val open: List<Place> = emptyList(),
    val tab: Tab = Tab.Home,
    /** Start in the demo every build has, as a press on the not-paired screen does. */
    val look: Boolean = false,
    val upkeep: Upkeep? = null,
    /** Locked projects the scene shows as opened by a touch in this process. */
    val opened: List<String> = emptyList(),
)

/** What the process holds of a paired server, across a turn of the screen. A new process has nothing. */
internal object Held {
    var desk: Desk? = null
}

/** The app's one activity, and the only thing in it another app can start. A start carries nothing that decides. */
class MainActivity : ComponentActivity() {
    private var started by mutableStateOf(false)
    internal var desk: Desk? = null
        private set

    /** Before everything a paired phone shows. Null without a pairing half: then there is nothing to lock. */
    private var lock: AppLock? = null

    /** The demo's desk, while the owner looks around on a phone that is not paired. It holds no link and no key. */
    internal var look: Desk? by mutableStateOf(null)
        private set

    /** The phone locked, or its screen went dark: what an unlock let in is dropped at once, whatever time it had left. */
    private val screenOff = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            val desk = desk ?: return
            if (intent.action != Intent.ACTION_SCREEN_OFF) return
            desk.shelf.dropLocked()
            // The server is told too, so that nothing of it comes back with the next reading.
            desk.scope.launch { desk.shelf.endDropped() }
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        // No saved state is read: this app saves none (onSaveInstanceState), so a process that was ended and started
        // again draws nothing it drew before.
        super.onCreate(null)
        // Out of screenshots and of the recent apps' pictures, from before the first frame. It is lifted only where
        // the phone stands with no content at all (see below).
        window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) window.setHideOverlayWindows(true)
        enableEdgeToEdge()

        val paired = Halves.link
        // A debug build's scene, and only while no pairing half is there.
        val scene = if (paired == null) demoOf(intent) else null
        val link = paired ?: scene?.link
        val approver = Halves.approver ?: scene?.approver
        val upkeep = Halves.upkeep ?: scene?.upkeep
        lock = paired?.let { Locks.of(application, it) }?.also { it.watch(this) }
        desk = when {
            link == null || approver == null -> null
            scene != null -> Desk.paired(link, approver, clock = scene.clock, upkeep = upkeep).also {
                for (project in scene.opened) it.shelf.openedHere(project)
                it.tab = scene.tab
                it.places += scene.open
            }
            else -> Held.desk?.takeIf { it.link === link } ?: lock?.desk(approver, upkeep)?.also { Held.desk = it }
        }
        if (scene != null && scene.look) startDemo(scene)
        // Only the system sends this one, and the receiver is not exported: no other app can reach it.
        ContextCompat.registerReceiver(this, screenOff, IntentFilter(Intent.ACTION_SCREEN_OFF), ContextCompat.RECEIVER_NOT_EXPORTED)
        if (scene == null && savedInstanceState == null) atTheList(intent)
        setContent {
            val standing by (link?.standing?.collectAsState() ?: remember { mutableStateOf(Standing.NotPaired()) })
            LaunchedEffect(standing) {
                // The whole window is kept out of screenshots and recents while the phone is paired, or may be. Made-up
                // items (the demo, a debug build's scene) are the one place the screens can be pictured.
                val content = standing is Standing.Paired || standing is Standing.Starting
                if (content && scene == null) {
                    window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
                } else {
                    window.clearFlags(WindowManager.LayoutParams.FLAG_SECURE)
                }
                // And while there is content, a press that comes through another app's window over this one is not taken.
                window.decorView.filterTouchesWhenObscured = content && scene == null
                // Whatever was read belongs to the pairing: when it ends, so does that.
                if (standing !is Standing.Paired) desk?.dropAll()
                // The demo is for a phone that is not paired. One that is, or waits to be, has none.
                if (standing !is Standing.NotPaired) look = null
            }
            BehindLock(lock, standing) {
                PhoneFrame(standing, desk, look, started, Halves.pair, ::openPage, onDemo = { startDemo(null) }, onLeave = { look = null }, upkeep = upkeep)
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        atTheList(intent)
    }

    /** A start from anywhere but the launcher (the notification's) opens at the list, never at a decision left open. */
    private fun atTheList(intent: Intent) {
        if (intent.action == Intent.ACTION_MAIN) return
        desk?.run {
            decider.reset()
            places.clear()
            tab = Tab.Home
        }
    }

    /** Starts the demo: a desk made without a link and without a key. */
    private fun startDemo(scene: Parts?) {
        look = Desk.demo().also {
            if (scene != null) {
                it.tab = scene.tab
                it.places += scene.open
            }
        }
    }

    override fun onDestroy() {
        unregisterReceiver(screenOff)
        super.onDestroy()
    }

    override fun onStart() {
        super.onStart()
        started = true
        desk?.shelf?.foreground()
    }

    override fun onStop() {
        super.onStop()
        started = false
        val desk = desk ?: return
        desk.shelf.background()
        // Five minutes out of view end what an unlock let in, whether or not the app is looked at again.
        desk.scope.launch {
            delay(Shelf.AWAY_MILLIS)
            desk.shelf.stillAway()
        }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        // Nothing of any answer, and nothing else either: where the owner was is not worth a file.
        outState.clear()
    }

    /** Opens a page of the paired server's console in the browser. The origin is the phone's own; the path is fixed. */
    private fun openPage(path: String) {
        val origin = desk?.server?.invoke()?.url ?: return
        if (!path.startsWith("/console")) return
        try {
            startActivity(Intent(Intent.ACTION_VIEW, (origin + path).toUri()).addCategory(Intent.CATEGORY_BROWSABLE))
            lock?.page()
        } catch (_: ActivityNotFoundException) {
            // No browser on this phone: the page stays where it is, on the console.
        }
    }
}
