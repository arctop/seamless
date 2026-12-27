package com.arctop.seamless.phone.lock

import android.app.Application
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Canvas
import android.hardware.biometrics.BiometricManager
import android.os.Looper
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsOff
import androidx.compose.ui.test.assertIsOn
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.v2.createEmptyComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performScrollToNode
import androidx.lifecycle.Lifecycle
import androidx.test.core.app.ApplicationProvider
import com.arctop.seamless.phone.FakeServer
import com.arctop.seamless.phone.FakeUpkeep
import com.arctop.seamless.phone.Halves
import com.arctop.seamless.phone.Launched
import com.arctop.seamless.phone.MainActivity
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.TestApprover
import com.arctop.seamless.phone.Vectors
import com.arctop.seamless.phone.core.Leaf
import com.arctop.seamless.phone.demo.DemoData
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.pair.PairActivity
import com.arctop.seamless.phone.rig.FakeVault
import com.arctop.seamless.phone.session.Pairing
import com.arctop.seamless.phone.session.Phone
import com.arctop.seamless.phone.session.Reach
import com.arctop.seamless.phone.session.Record
import com.arctop.seamless.phone.session.RecordFile
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.time.Duration

/** The app lock as it is drawn, over the app's real activity: what is seen, and what is not, around a leaving. */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36], qualifiers = "notnight")
class LockScreenTest {
    @get:Rule(order = 0)
    internal val app = Launched(locked = true)

    @get:Rule(order = 1)
    val rule = createEmptyComposeRule()

    private val door = TestDoor()
    private var now = 1_000_000L
    private val context: Application get() = ApplicationProvider.getApplicationContext()

    @Before
    fun prompt() {
        Locks.make = { application, link -> AppLock(link, ChoiceFile(application.noBackupFilesDir), door, { now }) }
    }

    private fun tag(tag: String): SemanticsNodeInteraction = rule.onNodeWithTag(tag, useUnmergedTree = true)

    private fun none(tag: String) = rule.onAllNodesWithTag(tag, useUnmergedTree = true).assertCountEquals(0)

    private fun says(tag: String, text: String) {
        val words = hasText(text, substring = true)
        rule.onNode(hasTestTag(tag) and (words or hasAnyDescendant(words)), useUnmergedTree = true).assertExists("$tag does not say: $text")
    }

    private fun locked() {
        rule.waitForIdle()
        tag("lock-screen").assertExists()
        for (part in listOf("home", "decision", "this-phone", "tab Home", "count")) none(part)
    }

    private fun answer(knock: Knock) {
        rule.waitForIdle()
        rule.runOnUiThread { door.say(knock) }
        rule.waitForIdle()
    }

    private fun leave() {
        app.scenario!!.moveToState(Lifecycle.State.CREATED)
        rule.waitForIdle()
    }

    private fun comeBack() {
        app.scenario!!.moveToState(Lifecycle.State.RESUMED)
        rule.waitForIdle()
    }

    private fun openItem(id: String) {
        rule.onNodeWithTag("home").performScrollToNode(hasTestTag("row $id"))
        rule.onNodeWithTag("row $id").performClick()
        rule.waitForIdle()
        tag("decision").assertExists()
    }

    private fun picture(activity: ComponentActivity): Bitmap {
        val view = activity.window.decorView
        return Bitmap.createBitmap(view.width, view.height, Bitmap.Config.ARGB_8888).also { view.draw(Canvas(it)) }
    }

    /** How many colors a picture has: an empty page has one. */
    private fun colors(picture: Bitmap): Int {
        val pixels = IntArray(picture.width * picture.height)
        picture.getPixels(pixels, 0, picture.width, 0, 0, picture.width, picture.height)
        return pixels.toSet().size
    }

    // ---- a new process

    @Test
    fun aNewProcessShowsTheLockAndNothingElseAndAsksTheServerNothing() {
        val server = Vectors.server("gate", "conversation").apply { lock("example-finance") }
        val item = server.things.first().item
        app.start(server, TestApprover())
        locked()
        assertEquals(1, door.asked.size)
        assertEquals(context.getString(R.string.lock_prompt_title), door.asked.single().first)
        assertTrue(server.asked.isEmpty())
        assertNull(app.activity().desk!!.shelf.queue)
        // Nothing of the owner's: no item, no project, no server, no name, no number.
        for (word in listOf(item.title, item.project, "example", "Phone one", "seamless.example")) {
            rule.onAllNodesWithText(word, substring = true, useUnmergedTree = true).assertCountEquals(0)
        }
        assertTrue(app.activity().window.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE != 0)

        answer(Knock.Opened)
        none("lock-screen")
        tag("home").assertExists()
        tag("row ${item.id}").assertExists()
        assertNotNull(app.activity().desk!!.shelf.queue)
    }

    @Test
    fun aStartThatNamesSomethingToOpenMeetsTheLockFirst() {
        val case = Vectors.decision("release-held-write")
        val server = Vectors.serverFor(case)
        val start = Intent(context, MainActivity::class.java).putExtra("id", case.ids.single()).putExtra("demo", "home")
        app.start(server, TestApprover(), intent = start)
        locked()
        assertTrue(server.asked.isEmpty())
    }

    @Test
    fun turnedAwayTheScreenStaysAndTheButtonAsksAgain() {
        app.start(Vectors.server("gate"), TestApprover())
        answer(Knock.TurnedAway)
        locked()
        assertEquals("it does not ask again by itself", 1, door.asked.size)
        none("lock-said")
        tag("lock-open").assertIsDisplayed().performClick()
        rule.waitForIdle()
        assertEquals(2, door.asked.size)
        answer(Knock.Opened)
        tag("home").assertExists()
    }

    @Test
    fun whatKeepsItShutIsSaidAndTheButtonStays() {
        app.start(Vectors.server("gate"), TestApprover())
        val said = mapOf(
            Knock.LockedOut to "30 seconds", Knock.Barred to "PIN, pattern or password",
            Knock.NoneEnrolled to "no fingerprint and no face", Knock.NoReader to "no answer",
        )
        for ((knock, words) in said) {
            answer(knock)
            locked()
            says("lock-said", words)
            tag("lock-open").performScrollTo().performClick()
            rule.waitForIdle()
            none("lock-said")
        }
    }

    @Test
    fun thePromptTakesAStrongBiometricAloneAndNoPin() {
        val prompt = AndroidDoor(context).prompt("Open", "Nothing is approved") { }
        assertEquals(BiometricManager.Authenticators.BIOMETRIC_STRONG, prompt.allowedAuthenticators)
        assertTrue(prompt.isConfirmationRequired)
    }

    // ---- leaving and coming back

    @Test
    fun aReturnMeetsTheLockAndEverythingReadIsGone() {
        val server = Vectors.server("gate")
        app.start(server, TestApprover())
        answer(Knock.Opened)
        openItem(server.things.single().item.id)
        val desk = app.activity().desk!!

        leave()
        assertNull(desk.shelf.queue)
        assertTrue(desk.places.isEmpty())
        assertEquals("nobody is asked while the app is out of view", 1, door.asked.size)
        comeBack()
        locked()
        assertEquals(2, door.asked.size)
        answer(Knock.Opened)
        // At Home, not at the item.
        tag("home").assertExists()
        none("decision")
    }

    @Test
    fun noFrameOfTheContentIsDrawnOnceTheAppIsShut() {
        val server = Vectors.server("gate")
        Halves.link = server
        Halves.approver = TestApprover()
        val controller = Robolectric.buildActivity(MainActivity::class.java).setup()
        answer(Knock.Opened)
        tag("home").assertExists()
        assertTrue("the content", colors(picture(controller.get())) > 1)

        // Out of view, and drawn before the screens could be made anew: in one step of the main thread, as Android
        // may take its picture for the recent apps.
        lateinit var after: Bitmap
        rule.runOnUiThread {
            controller.pause().stop()
            after = picture(controller.get())
        }
        assertEquals("an empty page", 1, colors(after))

        // Back, and the first frame drawn: the lock, or nothing yet.
        lateinit var first: Bitmap
        rule.runOnUiThread {
            controller.start().resume()
            first = picture(controller.get())
        }
        rule.waitForIdle()
        val lock = picture(controller.get())
        assertTrue("an empty page or the lock", colors(first) == 1 || first.sameAs(lock))
        locked()
        controller.pause().stop().destroy()
    }

    @Test
    fun aTurnedScreenNeitherShutsAnOpenAppNorOpensAShutOne() {
        app.start(Vectors.server("gate"), TestApprover())
        rule.waitForIdle()
        app.scenario!!.recreate()
        locked()
        assertEquals("the prompt that stands is the only one", 1, door.asked.size)
        assertEquals(0, door.gone)
        answer(Knock.Opened)
        tag("home").assertExists()
        app.scenario!!.recreate()
        rule.waitForIdle()
        tag("home").assertExists()
        none("lock-screen")
        assertEquals(1, door.asked.size)
    }

    @Test
    fun theWarrantsPageInTheBrowserDoesNotShutTheAppForTwoMinutes() {
        val server = Vectors.server("warrant")
        app.start(server, TestApprover())
        answer(Knock.Opened)
        openItem(server.things.single().item.id)
        tag("page sign").performScrollTo().performClick()
        assertEquals(Intent.ACTION_VIEW, shadowOf(app.activity()).nextStartedActivity.action)
        leave()
        now += 60_000
        comeBack()
        tag("decision").assertExists()
        assertEquals(1, door.asked.size)

        // Longer than that, the app shuts while it is away: nothing waits for the return.
        tag("back").performScrollTo().performClick()
        rule.waitForIdle()
        openItem(server.things.single().item.id)
        tag("page sign").performScrollTo().performClick()
        leave()
        val desk = app.activity().desk!!
        assertNotNull(desk.shelf.queue)
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(AppLock.PAGE_MILLIS))
        assertNull(desk.shelf.queue)
        comeBack()
        locked()
    }

    @Test
    fun aPageThatNoBrowserTookLeavesNoTime() {
        val server = Vectors.server("warrant")
        app.start(server, TestApprover())
        answer(Knock.Opened)
        openItem(server.things.single().item.id)
        shadowOf(context).checkActivities(true)
        tag("page sign").performScrollTo().performClick()
        leave()
        comeBack()
        locked()
    }

    // ---- phones with nothing to hide

    @Test
    fun aPhoneThatIsNotPairedOrWaitsOrLooksAtTheDemoHasNoLock() {
        val server = FakeServer()
        server.standing.value = Standing.NotPaired(Ended.Revoked)
        app.start(server, TestApprover())
        rule.waitForIdle()
        tag("not-paired").assertExists()
        tag("demo").performScrollTo().performClick()
        rule.waitForIdle()
        tag("demo-bar").assertExists()
        leave()
        comeBack()
        none("lock-screen")
        server.standing.value = Standing.Waiting("https://seamless.example", "Phone one", "7K3M-Q9XD", "5F8V-P324-N2BW-62KT", "RHAJ-9PE3-CMZM-XHTB")
        rule.waitForIdle()
        tag("waiting").assertExists()
        assertTrue(door.asked.isEmpty())

        // The terminal says yes: the phone is paired, and shut, whoever holds it.
        server.standing.value = FakeServer().standing.value
        locked()
        assertEquals(1, door.asked.size)
        assertTrue(server.asked.isEmpty())
    }

    @Test
    fun aPairedPhoneWhoseServerShowsAnotherCertificateIsLockedToo() {
        val server = FakeServer()
        server.standing.value = Standing.OtherCertificate((server.standing.value as Standing.Paired).server)
        app.start(server, TestApprover())
        locked()
        none("certificate")
        answer(Knock.Opened)
        tag("certificate").assertExists()
    }

    @Test
    fun thePairingScreensOfAPairedPhoneStandBehindTheSameLock() {
        val vault = FakeVault().apply { make("keys1") }
        val reach = Reach("https://seamless.example", pinned = true, leaf = Leaf.parse("ab".repeat(32)))
        RecordFile(context.noBackupFilesDir).write(Record(Pairing(reach, DemoData.DEVICE, "phone-one", "keys1", "", DemoData.CREDENTIAL)))
        val made = Phone::class.java.getDeclaredField("made").apply { isAccessible = true }
        val phone = Phone(context, vault)
        made.set(null, phone)
        try {
            rule.waitUntil(10_000) { phone.link.standing.value is Standing.Paired }
            val controller = Robolectric.buildActivity(PairActivity::class.java).setup()
            rule.waitForIdle()
            tag("lock-screen").assertExists()
            none("unpair")
            rule.onAllNodesWithText("seamless.example", substring = true, useUnmergedTree = true).assertCountEquals(0)
            answer(Knock.Opened)
            tag("unpair").assertExists()
            controller.pause().stop().start().resume()
            rule.waitForIdle()
            tag("lock-screen").assertExists()
            controller.pause().stop().destroy()
        } finally {
            // The process's own pairing half may have read the record meanwhile: the next test makes a new one.
            made.set(null, null)
        }
    }

    // ---- the switch on "This phone"

    @Test
    fun theSwitchAsksBeforeItTurnsTheLockOffAndNotBeforeItTurnsItOn() {
        val server = Vectors.server("gate")
        val approver = TestApprover()
        app.start(server, approver, FakeUpkeep(server.standing))
        answer(Knock.Opened)
        fun thisPhone() {
            rule.runOnUiThread { app.activity().desk!!.go(Place.ThisPhone) }
            rule.waitForIdle()
            tag("lock-switch").performScrollTo()
        }
        thisPhone()
        tag("lock-switch").assertIsOn()
        says("lock-switch", "whoever picks up this phone")

        tag("lock-switch").performClick()
        rule.waitForIdle()
        assertEquals(context.getString(R.string.lock_off_title), door.asked.last().first)
        tag("lock-switch").assertIsOn()
        answer(Knock.TurnedAway)
        tag("lock-switch").assertIsOn()
        tag("lock-switch").performClick()
        answer(Knock.LockedOut)
        tag("lock-switch").assertIsOn()
        says("lock-off-said", "30 seconds")

        tag("lock-switch").performClick()
        answer(Knock.Opened)
        tag("lock-switch").assertIsOff()
        none("lock-off-said")
        leave()
        comeBack()
        none("lock-screen")
        val prompts = door.asked.size

        thisPhone()
        tag("lock-switch").performClick()
        rule.waitForIdle()
        tag("lock-switch").assertIsOn()
        assertEquals("on takes no touch", prompts, door.asked.size)
        leave()
        comeBack()
        locked()
        assertTrue("the approver key was never asked", approver.asked.isEmpty())
    }

    @Test
    fun theChoiceOutlivesTheProcessAndNotThePairing() {
        val server = Vectors.server("gate")
        ChoiceFile(context.noBackupFilesDir).write((server.standing.value as Standing.Paired).server.device)
        app.start(server, TestApprover())
        rule.waitForIdle()
        tag("home").assertExists()
        val paired = server.standing.value
        server.standing.value = Standing.NotPaired(Ended.Unpaired)
        rule.waitForIdle()
        server.standing.value = paired
        locked()
    }
}
