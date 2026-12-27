package com.arctop.seamless.phone

import android.app.Application
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Canvas
import androidx.test.core.app.ActivityScenario
import androidx.test.core.app.ApplicationProvider
import com.arctop.seamless.phone.demo.DemoData
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.Upkeep
import com.arctop.seamless.phone.lock.ChoiceFile
import com.arctop.seamless.phone.lock.Locks
import org.junit.rules.ExternalResource

/**
 * Starts the app's one activity over the two halves a test hands it, as the pairing half does before the activity
 * draws; and takes everything away again afterwards.
 *
 * @param locked the app lock is on, as on every phone. Without it the owner turned it off, as on "This phone": then
 * the screens are there at once.
 */
internal class Launched(private val locked: Boolean = false) : ExternalResource() {
    var scenario: ActivityScenario<MainActivity>? = null
        private set

    override fun before() {
        Installed.grant()
        if (!locked) ChoiceFile(ApplicationProvider.getApplicationContext<Application>().noBackupFilesDir).write(DemoData.DEVICE)
    }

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
        Locks.forget()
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
        newProcess()
        Locks.make = Locks::real
    }
}
