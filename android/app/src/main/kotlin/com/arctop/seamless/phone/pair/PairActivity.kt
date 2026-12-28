package com.arctop.seamless.phone.pair

import android.os.Build
import android.os.Bundle
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.collectAsState
import com.arctop.seamless.phone.lock.BehindLock
import com.arctop.seamless.phone.lock.Locks
import com.arctop.seamless.phone.session.Phone

/**
 * The pairing screens. Only this app starts it (it is not exported), and it takes nothing from the intent that
 * starts it: no address, no code, no name.
 */
class PairActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        // As MainActivity keeps them: these screens name the server and take the press that pairs and the one that
        // unpairs. Out of screenshots and of the recent apps' pictures; no other app's window over them (Android 12
        // and later), and no touch that came through one.
        window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) window.setHideOverlayWindows(true)
        window.decorView.filterTouchesWhenObscured = true
        enableEdgeToEdge()
        val phone = Phone.of(application)
        // A phone that is paired already keeps its server's name and the way out of the pairing behind the app lock.
        val lock = Locks.of(application, phone.link).also { it.watch(this) }
        val scanner = scannerOf(this, Phone.decoder)
        setContent {
            BehindLock(lock, phone.link.standing.collectAsState().value) {
                PairFlow(phone.link, scanner, suggested = Phone.suggestedName(), done = ::finish)
            }
        }
    }
}
