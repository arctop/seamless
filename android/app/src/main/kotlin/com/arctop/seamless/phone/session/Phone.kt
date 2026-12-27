package com.arctop.seamless.phone.session

import android.app.Activity
import android.app.Application
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.os.SystemClock
import com.arctop.seamless.phone.BuildConfig
import com.arctop.seamless.phone.Halves
import com.arctop.seamless.phone.keys.AndroidVault
import com.arctop.seamless.phone.keys.Vault
import com.arctop.seamless.phone.net.AndroidTrust
import com.arctop.seamless.phone.net.Connector
import com.arctop.seamless.phone.pair.Decoder
import com.arctop.seamless.phone.pair.PairActivity
import com.arctop.seamless.phone.wake.Wakes
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob

/**
 * The pairing half, made once for the process: the keystore's keys, Android's judgment of certificates, the record in
 * the folder no backup takes, and the [PhoneLink] on top of them.
 */
class Phone internal constructor(application: Application, vault: Vault) {
    val link: PhoneLink = PhoneLink(
        vault = vault,
        connector = Connector(AndroidTrust()),
        // Out of every backup and every transfer to another phone (the manifest's rules say the same for the rest).
        disk = RecordFile(application.noBackupFilesDir),
        about = About(application.packageName.take(128), BuildConfig.VERSION_NAME.take(64)),
        scope = CoroutineScope(SupervisorJob() + Dispatchers.Default),
        // Counts while the phone sleeps, and no date moves it.
        mono = SystemClock::elapsedRealtime,
    )

    init {
        link.start()
        // The approver key is looked at whenever the app comes to the front: the first activity that starts after
        // none was started.
        application.registerActivityLifecycleCallbacks(object : Application.ActivityLifecycleCallbacks {
            private var started = 0

            override fun onActivityStarted(activity: Activity) {
                if (started++ == 0) link.foreground()
            }

            override fun onActivityStopped(activity: Activity) {
                started--
            }

            override fun onActivityCreated(activity: Activity, state: Bundle?) = Unit
            override fun onActivityResumed(activity: Activity) = Unit
            override fun onActivityPaused(activity: Activity) = Unit
            override fun onActivitySaveInstanceState(activity: Activity, state: Bundle) = Unit
            override fun onActivityDestroyed(activity: Activity) = Unit
        })
    }

    companion object {
        @Volatile
        private var made: Phone? = null

        /** The one there is. The app makes it when it starts ([PhoneApp]). */
        fun of(application: Application): Phone = made ?: synchronized(this) {
            made ?: Phone(application, AndroidVault(application)).also { made = it }
        }

        /**
         * What reads a code out of the camera's frames. None yet: the app holds no decoder library, so the pairing
         * screens offer no scanning and the line is typed. With the library this is one line and one small class.
         */
        val decoder: Decoder? = null

        /** A name the server would take, from what this phone calls itself: "pixel-8" for "Pixel 8". */
        fun suggestedName(): String = Build.MODEL.orEmpty().lowercase().map { if (it in 'a'..'z' || it in '0'..'9') it else '-' }
            .joinToString("").split('-').filter { it.isNotEmpty() }.joinToString("-").take(40).ifEmpty { "phone" }
    }
}

/**
 * The app's process. It makes the pairing half and hands the rest of the app what it is drawn against: the link, the
 * approver, and the way to the pairing screens.
 */
class PhoneApp : Application() {
    override fun onCreate() {
        super.onCreate()
        val phone = Phone.of(this)
        Halves.link = phone.link
        Halves.approver = phone.link
        Halves.upkeep = phone.link
        Wakes.start(this, phone.link)
        Halves.pair = { startActivity(Intent(this, PairActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
    }
}
