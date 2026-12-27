package com.arctop.seamless.phone

import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Canvas
import androidx.test.core.app.ActivityScenario
import androidx.test.core.app.ApplicationProvider
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.Upkeep
import org.junit.rules.ExternalResource

/**
 * Starts the app's one activity over the two halves a test hands it, as the pairing half does before the activity
 * draws; and takes everything away again afterwards.
 */
internal class Launched : ExternalResource() {
    var scenario: ActivityScenario<MainActivity>? = null
        private set

    override fun before() = Installed.grant()

    fun start(link: Link?, approver: Approver? = null, upkeep: Upkeep? = null, intent: Intent? = null): ActivityScenario<MainActivity> {
        scenario?.close()
        Halves.link = link
        Halves.approver = approver
        Halves.upkeep = upkeep
        val start = intent ?: Intent(ApplicationProvider.getApplicationContext(), MainActivity::class.java)
        return ActivityScenario.launch<MainActivity>(start).also { scenario = it }
    }

    /** What a new process has: nothing of the one before. */
    fun newProcess() {
        Held.desk = null
    }

    fun activity(): MainActivity {
        lateinit var out: MainActivity
        scenario!!.onActivity { out = it }
        return out
    }

    /** The window as it is drawn. */
    fun picture(): Bitmap {
        val view = activity().window.decorView
        val drawn = Bitmap.createBitmap(view.width, view.height, Bitmap.Config.ARGB_8888)
        view.draw(Canvas(drawn))
        return drawn
    }

    override fun after() {
        scenario?.close()
        scenario = null
        Halves.link = null
        Halves.approver = null
        Halves.upkeep = null
        Halves.pair = null
        Held.desk = null
    }
}
