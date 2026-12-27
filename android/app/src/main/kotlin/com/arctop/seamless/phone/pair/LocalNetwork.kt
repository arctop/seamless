package com.arctop.seamless.phone.pair

import android.Manifest
import android.annotation.SuppressLint
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import kotlinx.coroutines.CompletableDeferred

// From Android 17 on, an app that targets it reaches no address on the network the phone is on, until the owner allows
// it: a connection there is not refused, it times out. A server at home is such an address. One that is reached over a
// VPN or the internet is not, and pairs without it, so a "no" ends nothing: the connection is tried, and says what it says.

private const val ANDROID_17 = 37

/** Whether Android keeps this app off the network the phone is on, for now. */
internal fun keptOffLocalNetwork(context: Context): Boolean = Build.VERSION.SDK_INT >= ANDROID_17 &&
    context.checkSelfPermission(Manifest.permission.ACCESS_LOCAL_NETWORK) != PackageManager.PERMISSION_GRANTED

/**
 * Asks for it when [keptOff] says so, and comes back with the owner's answer given, whatever it is. The permission's
 * name is newer than the oldest Android this app runs on: [keptOff] says so from Android 17 on alone.
 */
@SuppressLint("InlinedApi")
@Composable
internal fun rememberLocalNetwork(keptOff: () -> Boolean): suspend () -> Unit {
    val asked = remember { arrayOfNulls<CompletableDeferred<Unit>>(1) }
    val ask = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { asked[0]?.complete(Unit) }
    return remember(ask) {
        {
            if (keptOff()) {
                val answer = CompletableDeferred<Unit>().also { asked[0] = it }
                ask.launch(Manifest.permission.ACCESS_LOCAL_NETWORK)
                answer.await()
            }
        }
    }
}
