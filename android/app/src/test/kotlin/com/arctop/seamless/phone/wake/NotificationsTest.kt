package com.arctop.seamless.phone.wake

import android.Manifest
import android.app.Application
import android.app.NotificationManager
import android.content.Intent
import android.content.pm.PackageManager
import android.provider.Settings
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsOff
import androidx.compose.ui.test.assertIsOn
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.assertTextContains
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.v2.createEmptyComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.test.core.app.ApplicationProvider
import com.arctop.seamless.phone.Launched
import com.arctop.seamless.phone.MainActivity
import com.arctop.seamless.phone.TestApprover
import com.arctop.seamless.phone.Vectors
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Tab
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.cancel
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File

/** The switch on "This phone", as it is drawn and pressed. */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36])
class NotificationsTest {
    @get:Rule(order = 0)
    internal val app = Launched()

    @get:Rule(order = 1)
    val rule = createEmptyComposeRule()

    @get:Rule(order = 2)
    val folder = TemporaryFolder()

    private val context = ApplicationProvider.getApplicationContext<Application>()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Unconfined)
    private val pushes = PushServer()
    private val waker = TestWaker()
    private lateinit var wakes: Wakes

    @Before
    fun begin() {
        wakes = Wakes(
            pushes, waker, Notice(context), KeptFile(folder.root), Alarm(context), scope, googleFirst = true, shown = { "" },
            rest = { awaitCancellation() },
        )
        Wakes.here = wakes
    }

    @After
    fun end() {
        Wakes.here = null
        scope.cancel()
    }

    private fun reach(tag: String): SemanticsNodeInteraction = rule.onNodeWithTag(tag, useUnmergedTree = true).performScrollTo()

    private fun says(tag: String, text: String) {
        val words = hasText(text, substring = true)
        rule.onNode(hasTestTag(tag) and (words or hasAnyDescendant(words)), useUnmergedTree = true).assertExists("$tag does not say: $text")
    }

    private fun none(tag: String) = rule.onAllNodesWithTag(tag, useUnmergedTree = true).assertCountEquals(0)

    private fun thisPhone() {
        app.start(Vectors.server("gate"), TestApprover())
        rule.onNodeWithTag("this-phone-open", useUnmergedTree = true).performClick()
        rule.waitForIdle()
    }

    /** What the owner answers to Android's own question. */
    @Suppress("DEPRECATION")
    private fun answer(granted: Boolean) {
        val activity = app.activity()
        val asked = shadowOf(activity).lastRequestedPermission
        assertEquals(listOf(Manifest.permission.POST_NOTIFICATIONS), asked.requestedPermissions.toList())
        if (granted) shadowOf(context).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        app.scenario!!.onActivity {
            val result = if (granted) PackageManager.PERMISSION_GRANTED else PackageManager.PERMISSION_DENIED
            it.onRequestPermissionsResult(asked.requestCode, asked.requestedPermissions, intArrayOf(result))
        }
        rule.waitForIdle()
    }

    @Test
    fun itIsOffAndThePermissionIsAskedForAtThePressAndNeverBefore() {
        thisPhone()
        reach("notify").assertIsOff()
        says("notify-way", "Off. This phone does not tell you when something waits.")
        assertNull("not at the start, nor when the screen opens", shadowOf(app.activity()).lastRequestedPermission)
        // What is learned, and by whom, stands there before the press.
        says("notify-learned", "Google learns that this phone is woken, when and how often, and from which address and under which key your server sends")
        says("notify-learned", "It does not learn what waits")
        reach("notify").performClick()
        rule.waitForIdle()
        assertFalse("nothing is on before the answer", wakes.told.value.on)
        assertTrue(waker.asked.isEmpty())
        answer(granted = true)
        assertTrue(wakes.told.value.on)
        assertEquals(TestWaker.GOOGLE, waker.asked.single().service)
        reach("notify").assertIsOn()
        says("notify-way", "Asking Google's push for an address to be woken at. Until then this phone looks every 15 minutes, which can miss a request.")
        val asked = waker.asked.single()
        wakes.endpoint(asked.registration, "https://fcm.googleapis.com/one", asked.keys)
        rule.waitForIdle()
        says("notify-way", "On, through Google's push.")
        reach("notify").performClick()
        rule.waitForIdle()
        reach("notify").assertIsOff()
        assertNull(pushes.registration)
    }

    @Test
    fun aRefusalSaysWhereToChangeItAndTurnsNothingOn() {
        thisPhone()
        none("notify-blocked")
        reach("notify").performClick()
        rule.waitForIdle()
        answer(granted = false)
        reach("notify").assertIsOff()
        assertFalse(wakes.told.value.on)
        assertTrue(pushes.calls.isEmpty() && waker.asked.isEmpty())
        says("notify-blocked", "in the phone's settings, on this app's page, under Notifications")
        reach("notify-settings").performClick()
        val started = shadowOf(app.activity()).nextStartedActivity
        assertEquals(Settings.ACTION_APP_NOTIFICATION_SETTINGS, started.action)
        assertEquals(context.packageName, started.getStringExtra(Settings.EXTRA_APP_PACKAGE))
        // Changed there: the app is back, and says nothing of it any more.
        wakes.foreground()
        rule.waitForIdle()
        none("notify-blocked")
    }

    @Test
    fun aSettingThatHidesTheNotificationIsSaidWhileItIsOn() {
        shadowOf(context).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        thisPhone()
        reach("notify").performClick()
        rule.waitForIdle()
        assertNull("granted before: nobody is asked", shadowOf(app.activity()).lastRequestedPermission)
        none("notify-blocked")
        shadowOf(context.getSystemService(NotificationManager::class.java)).setNotificationsEnabled(false)
        wakes.foreground()
        rule.waitForIdle()
        reach("notify").assertIsOn()
        reach("notify-blocked").assertExists()
    }

    @Test
    fun theOwnerChoosesTheWayAndEachIsNamedForWhatItIs() {
        shadowOf(context).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        thisPhone()
        reach("notify-by app.itself").assertIsSelected()
        reach("notify-by org.example.distributor").performClick()
        says("notify-by org.example.distributor", "through an app on it that you chose")
        says("notify-learned", "The server behind Example distributor learns")
        assertFalse("choosing turns nothing on", wakes.told.value.on)
        reach("notify").performClick()
        rule.waitForIdle()
        assertEquals(TestWaker.DISTRIBUTOR, waker.asked.single().service)
        reach("notify-by look").performClick()
        rule.waitForIdle()
        assertNull(wakes.told.value.service)
        says("notify-way", "On: this phone looks every 15 minutes, which can miss a request.")
        says("notify-look", "A request waits 15 minutes, and Android often lets this phone look later than that")
        says("notify-learned", "Only your server is asked")
    }

    @Test
    fun withoutAPushServiceThereIsNothingToChooseAndTheLookIsNamed() {
        shadowOf(context).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        waker.there = emptyList()
        wakes.foreground()
        thisPhone()
        none("notify-by look")
        reach("notify").performClick()
        rule.waitForIdle()
        says("notify-way", "On: this phone looks every 15 minutes, which can miss a request.")
    }

    @Test
    fun whatWasDroppedIsCounted() {
        shadowOf(context).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        thisPhone()
        none("notify-unread")
        none("notify-late")
        reach("notify").performClick()
        rule.waitForIdle()
        val name = waker.asked.single().registration
        wakes.sealed(name, ByteArray(9))
        wakes.sealed(name, ByteArray(9))
        wakes.opened(name, """{"id":"01MAQ0000000000000000000AA","kind":"access","ts":"2020-01-01T00:00:00.000000000Z","v":1}""".toByteArray())
        rule.waitForIdle()
        says("notify-unread", "could not read, and did not show: 2.")
        says("notify-late", "were not shown: 1.")
    }

    @Test
    fun theWordsNameEachReasonAPushServiceIsNotInUse() {
        val told = Told(on = true, service = TestWaker.DISTRIBUTOR)
        val until = " Until then this phone looks every 15 minutes, which can miss a request."
        assertEquals("The server could not be told of Example distributor yet.$until", wayWords(told.copy(hitch = Hitch.Server)))
        assertEquals("The server sends no pushes through Example distributor.$until", wayWords(told.copy(hitch = Hitch.NoPushes)))
        assertEquals(
            "The server does not send to the host of Example distributor. You list it in the server's config file (phones, push_hosts).$until",
            wayWords(told.copy(hitch = Hitch.Host)),
        )
        assertEquals("Example distributor gave no address to be woken at.$until", wayWords(told.copy(hitch = Hitch.Service)))
        assertEquals("On, through Example distributor.", wayWords(told.copy(ready = true, hitch = Hitch.Server)))
    }

    @Test
    fun theDemoShowsTheSwitchAndDoesNothing() {
        app.start(null)
        rule.onNodeWithTag("demo", useUnmergedTree = true).performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("this-phone-open", useUnmergedTree = true).performClick()
        rule.waitForIdle()
        reach("notify").assertIsOff().performClick()
        rule.waitForIdle()
        reach("notify").assertIsOn()
        says("notifications", "Demo: this switch changes nothing.")
        // The demo offers what the app has: no push service, and so no choice of one.
        rule.onNodeWithTag("notify-by look", useUnmergedTree = true).assertDoesNotExist()
        assertNull(shadowOf(app.activity()).lastRequestedPermission)
        assertFalse(wakes.told.value.on)
        assertTrue(pushes.calls.isEmpty() && waker.asked.isEmpty())
        assertTrue(context.getSystemService(NotificationManager::class.java).notificationChannels.isEmpty())
        assertFalse(File(folder.root, KeptFile.NAME).exists())
    }

    /** N4: the tap leads to the list, never straight to a decision that was open; the launcher leads back to it. */
    @Test
    fun theTapOpensTheListAndTheLauncherWhereTheOwnerWas() {
        val server = Vectors.server("gate")
        app.start(server, TestApprover())
        val item = server.things.single().item
        fun decision() {
            rule.onNodeWithTag("row ${item.id}").performClick()
            rule.waitForIdle()
            rule.onNodeWithTag("decision", useUnmergedTree = true).assertExists()
        }
        fun start(intent: Intent) {
            app.scenario!!.onActivity { it.startActivityAgain(intent) }
            rule.waitForIdle()
        }
        decision()
        start(Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER).setClass(context, MainActivity::class.java))
        assertEquals(listOf(Place.Decide(item.id)), app.activity().desk!!.places.toList())
        app.activity().desk!!.tab = Tab.Work
        // What the notification starts: nothing but the activity's name.
        start(Intent(context, MainActivity::class.java))
        assertTrue(app.activity().desk!!.places.isEmpty())
        rule.onNodeWithTag("home").assertExists()
        rule.onNodeWithTag("decision", useUnmergedTree = true).assertDoesNotExist()
    }

    private fun MainActivity.startActivityAgain(intent: Intent) =
        androidx.test.platform.app.InstrumentationRegistry.getInstrumentation().callActivityOnNewIntent(this, intent)
}
