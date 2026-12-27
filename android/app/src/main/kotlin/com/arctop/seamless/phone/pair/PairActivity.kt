package com.arctop.seamless.phone.pair

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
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
        setContent { PairFlow(phone.link, Phone.decoder?.let(::CameraScanner), suggested = Phone.suggestedName(), done = ::finish) }
    }
}
