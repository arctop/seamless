package com.arctop.seamless.phone.pair

import android.os.Bundle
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
        enableEdgeToEdge()
        val phone = Phone.of(application)
        // A phone that is paired already keeps its server's name and the way out of the pairing behind the app lock.
        val lock = Locks.of(application, phone.link).also { it.watch(this) }
        setContent {
            BehindLock(lock, phone.link.standing.collectAsState().value) {
                PairFlow(phone.link, Phone.decoder?.let(::CameraScanner), suggested = Phone.suggestedName(), done = ::finish)
            }
        }
    }
}
