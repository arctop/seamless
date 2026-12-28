package com.arctop.seamless.phone.pair

import android.Manifest
import android.app.Activity
import android.app.Application
import android.content.pm.PackageManager
import android.graphics.Matrix
import android.graphics.SurfaceTexture
import android.hardware.camera2.CameraManager
import android.os.Looper
import android.os.SystemClock
import android.view.Surface
import android.view.TextureView
import android.view.View
import android.view.ViewGroup
import androidx.activity.compose.setContent
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.LocalSaveableStateRegistry
import androidx.compose.runtime.saveable.SaveableStateRegistry
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.lifecycle.Lifecycle
import androidx.test.core.app.ApplicationProvider
import com.arctop.seamless.phone.Installed
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.link.Server
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Trouble
import com.arctop.seamless.phone.lock.AppLock
import com.arctop.seamless.phone.lock.BehindLock
import com.arctop.seamless.phone.lock.ChoiceFile
import com.arctop.seamless.phone.lock.Knock
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.emptyFlow
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotSame
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.ExternalResource
import org.junit.rules.TemporaryFolder
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.util.ReflectionHelpers

/**
 * The scanner's screen, drawn on the JVM in the pairing screens, against Android's question for the camera and
 * Robolectric's stand-in for the camera itself: when the camera is asked for, opened and let go, and what the owner
 * is told when there is none to show. The stand-in sends no frames, and the view gets its surface from the test.
 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36], qualifiers = "w360dp-h640dp-xxhdpi")
class CameraScannerTest {
    /** After the screens are gone, however a test left them: no thread of the scanner's is left, and so no camera. */
    @get:Rule(order = 0)
    val nothingLeft = object : ExternalResource() {
        override fun after() {
            repeat(PATIENCE) {
                if (scannerThreads().isEmpty()) return
                shadowOf(Looper.getMainLooper()).idle()
                Thread.sleep(2)
            }
            throw AssertionError("the screens are gone and the scanner's threads are not: ${scannerThreads()}")
        }
    }

    @get:Rule(order = 0)
    val folder = TemporaryFolder()

    @get:Rule(order = 1)
    internal val installed = Installed()

    @get:Rule(order = 2)
    val rule = createAndroidComposeRule<PairActivity>()

    /** The pairing half is not reached from the scanner's screen. */
    private class Nobody : Pairer {
        override val standing = MutableStateFlow<Standing>(Standing.NotPaired())
        override val trouble = MutableStateFlow<Trouble?>(null)
        override val needsUpdate = MutableStateFlow(false)

        override fun validName(name: String) = true

        override suspend fun pair(code: PairingText, name: String): Failure? = throw AssertionError("the camera pairs nothing")

        override suspend fun look(): Failure? = throw AssertionError("the camera calls nobody")

        override suspend fun rescan(code: PairingText): Failure? = throw AssertionError("the camera pairs nothing")

        override suspend fun forget() = throw AssertionError("the camera forgets nothing")

        override suspend fun unpair() = throw AssertionError("the camera unpairs nothing")
    }

    private val app: Application = ApplicationProvider.getApplicationContext()
    private val manager = app.getSystemService(CameraManager::class.java)
    private val scanner = CameraScanner { _, _, _ -> null }

    /** The pairing screens of a phone with a camera, before the owner chose to scan. */
    private fun show(content: @Composable (@Composable () -> Unit) -> Unit = { it() }) {
        rule.runOnUiThread { rule.activity.setContent { content { PairFlow(Nobody(), scanner, suggested = "pixel-8") {} } } }
        rule.waitForIdle()
    }

    private fun press(tag: String) {
        rule.onNodeWithTag(tag).performScrollTo().performClick()
        rule.waitForIdle()
    }

    private fun words(id: Int): String = rule.activity.getString(id)

    private fun shown(tag: String): Boolean = rule.onAllNodesWithTag(tag).fetchSemanticsNodes().isNotEmpty()

    private fun said(id: Int): Boolean = rule.onAllNodesWithText(words(id)).fetchSemanticsNodes().isNotEmpty()

    /** Whether the screens are in view. While they are not, the test rule waits two seconds for them each time it is asked to settle. */
    private var inView = true

    private fun settle() = if (inView) rule.waitForIdle() else shadowOf(Looper.getMainLooper()).idle()

    private fun until(what: String, done: () -> Boolean) {
        repeat(PATIENCE) {
            settle()
            if (done()) return
            Thread.sleep(2)
        }
        throw AssertionError("never: $what")
    }

    private fun allow() = shadowOf(app).grantPermissions(Manifest.permission.CAMERA)

    private fun question() = shadowOf(rule.activity).lastRequestedPermission

    /** What the owner answers to Android's question for the camera; [again] is whether Android would ask once more. */
    @Suppress("DEPRECATION")
    private fun answer(granted: Boolean, again: Boolean = false) {
        val question = question()
        assertEquals(listOf(Manifest.permission.CAMERA), question.requestedPermissions.toList())
        if (granted) allow()
        shadowOf(app.packageManager).setShouldShowRequestPermissionRationale(Manifest.permission.CAMERA, again)
        val result = if (granted) PackageManager.PERMISSION_GRANTED else PackageManager.PERMISSION_DENIED
        rule.runOnUiThread {
            // As Android does before it hands over an answer: the next question is a question again. (Its own note
            // of an open question outlives an answer that a test hands over, and it answers "no" to a second one.)
            ReflectionHelpers.setField(Activity::class.java, rule.activity, "mHasCurrentPermissionsRequest", false)
            rule.activity.onRequestPermissionsResult(question.requestCode, question.requestedPermissions, intArrayOf(result))
        }
        rule.waitForIdle()
    }

    private fun view(): TextureView = find(rule.activity.window.decorView) ?: throw AssertionError("no view for the camera's picture")

    private fun find(view: View): TextureView? = when (view) {
        is TextureView -> view
        is ViewGroup -> (0 until view.childCount).firstNotNullOfOrNull { find(view.getChildAt(it)) }
        else -> null
    }

    /** A surface that says whether it was given up. */
    private class Watched : SurfaceTexture(false) {
        var givenUp = false

        override fun release() {
            givenUp = true
            super.release()
        }
    }

    /** Android hands the view the surface it draws on, once the view is on the screen. */
    private fun surface(): Watched {
        val view = view()
        val texture = Watched()
        rule.runOnUiThread { view.surfaceTextureListener!!.onSurfaceTextureAvailable(texture, view.width, view.height) }
        return texture
    }

    /** The owner leaves the app, and comes back. */
    private fun away() {
        rule.activityRule.scenario.moveToState(Lifecycle.State.CREATED)
        inView = false
        settle()
    }

    private fun back() {
        rule.activityRule.scenario.moveToState(Lifecycle.State.RESUMED)
        inView = true
        settle()
    }

    @Test
    fun theCameraIsAskedForWhenTheOwnerScansAndOpenedWhenAndroidAllowsIt() {
        manager.put("0", 1280 to 960)
        show()
        assertNull("not before the owner chose to scan", question())
        press("scan")
        assertEquals(listOf(Manifest.permission.CAMERA), question().requestedPermissions.toList())
        // Android's own question is on the screen: no camera yet, and the line can be typed all the same.
        assertFalse(shown("camera"))
        assertTrue(shown("type-instead"))
        answer(granted = true)
        assertTrue(shown("camera"))
        assertNull("no surface, no camera", lastCamera())
        surface()
        until("the camera is open") { lastCamera() != null }
        val camera = lastCamera()!!
        assertFalse(camera.isClosed())
        assertEquals("the scanner's thread and the reading one", 2, scannerThreads().size)
        press("type-instead")
        until("the camera is let go with the screen") { camera.isClosed() && scannerThreads().isEmpty() }
        assertTrue(shown("line"))
    }

    @Test
    fun aNoIsSaidInWordsAndAskedAboutOnceMoreAndANoForGoodIsSaidToo() {
        manager.put("0", 1280 to 960)
        show()
        press("scan")
        val first = question()
        answer(granted = false, again = true)
        assertTrue(said(R.string.scan_refused))
        assertTrue(shown("type-instead"))
        assertFalse(shown("camera"))
        press("camera-ask")
        assertNotSame("Android is asked again", first, question())
        answer(granted = false, again = false)
        assertTrue(said(R.string.scan_refused_lasting))
        assertFalse("Android would not ask", shown("camera-ask"))
        assertTrue(shown("type-instead"))
        assertNull(lastCamera())
        // The owner allows it in the phone's settings, and comes back.
        away()
        allow()
        back()
        assertTrue(shown("camera"))
        assertFalse(said(R.string.scan_refused_lasting))
    }

    /** A phone turned while Android's question is on the screen: the screens are drawn anew from what they saved. */
    @Test
    fun theQuestionIsAskedOnceThoughTheScreenIsDrawnAnew() {
        var drawn by mutableStateOf(true)
        var registry by mutableStateOf(SaveableStateRegistry(null) { true })
        show { content -> if (drawn) CompositionLocalProvider(LocalSaveableStateRegistry provides registry) { content() } }
        press("scan")
        val first = question()
        val saved = rule.runOnUiThread<Map<String, List<Any?>>> { registry.performSave().also { drawn = false } }
        rule.waitForIdle()
        rule.runOnUiThread {
            registry = SaveableStateRegistry(saved) { true }
            drawn = true
        }
        rule.waitForIdle()
        assertTrue("the scan is still chosen", shown("type-instead") && !shown("line"))
        assertSame("and Android is not asked again", first, question())
        answer(granted = true)
        assertTrue("the answer reaches the screen that was drawn anew", shown("camera"))
    }

    @Test
    fun aPhoneWithNoCameraToOpenSaysSoAndTheLineCanBeTyped() {
        allow()
        show()
        press("scan")
        assertNull("allowed already: nothing to ask", question())
        surface()
        until("the screen says there is no camera") { said(R.string.scan_no_camera) }
        assertFalse("there is nothing to try again", shown("camera-again"))
        assertFalse(shown("camera"))
        assertTrue(shown("type-instead"))
        until("nothing of the scanner is left") { scannerThreads().isEmpty() }
        press("type-instead")
        assertTrue(shown("line"))
    }

    @Test
    fun aCameraThatIsTakenIsSaidInWordsAndTriedAgainOnAPressAndOnTheWayBack() {
        allow()
        manager.put("0", 1280 to 960)
        show()
        press("scan")
        surface()
        until("the camera is open") { lastCamera() != null && scannerThreads().size == 2 }
        val first = lastCamera()!!
        rule.waitForIdle()
        shadowOf(manager).triggerDisconnect()
        until("the screen says the camera is not free") { said(R.string.scan_taken) }
        assertTrue(shown("camera-again"))
        assertTrue(shown("type-instead"))
        assertFalse(shown("camera"))
        until("what the scanner held is let go while the words stand") { first.isClosed() && scannerThreads().isEmpty() }

        press("camera-again")
        assertFalse(said(R.string.scan_taken))
        surface()
        until("another try opens the camera") { lastCamera() !== first && scannerThreads().size == 2 }
        val second = lastCamera()!!
        assertFalse(second.isClosed())
        shadowOf(manager).triggerDisconnect()
        until("the screen says so again") { said(R.string.scan_taken) }

        // The owner closes the other app and comes back: no press is needed.
        away()
        back()
        assertTrue(shown("camera"))
        assertFalse(said(R.string.scan_taken))
        surface()
        until("the camera is open again") { lastCamera() !== second && lastCamera()?.isClosed() == false }
    }

    @Test
    fun anAppThatIsNotSeenHoldsNoCameraAndASurfaceThatGoesTakesTheCameraAlong() {
        allow()
        manager.put("0", 1280 to 960)
        show()
        press("scan")
        val texture = surface()
        until("the camera is open") { lastCamera() != null && scannerThreads().size == 2 }
        val first = lastCamera()!!
        away()
        until("out of view, the camera is let go") { first.isClosed() && scannerThreads().isEmpty() }
        back()
        until("in view again, it is opened again") { lastCamera() !== first && scannerThreads().size == 2 }
        val second = lastCamera()!!
        assertFalse(second.isClosed())

        // Android takes the surface away. While the camera may draw on it, the scanner keeps it, and gives it up after.
        val view = view()
        val given = rule.runOnUiThread<Boolean> { view.surfaceTextureListener!!.onSurfaceTextureDestroyed(texture) }
        assertFalse("not given up under the camera: the view is told to leave it", given)
        until("the camera is let go, and then its surface") { second.isClosed() && scannerThreads().isEmpty() && texture.givenUp }
        assertSame("no other camera without a surface", second, lastCamera())
        val next = surface()
        until("the next surface opens the camera again") { lastCamera() !== second && lastCamera()?.isClosed() == false }
        // And a surface no camera draws on is the view's own to give up.
        press("type-instead")
        until("the camera is let go with the screen") { scannerThreads().isEmpty() }
        assertTrue(rule.runOnUiThread<Boolean> { view.surfaceTextureListener!!.onSurfaceTextureDestroyed(next) })
        assertFalse(next.givenUp)
    }

    /** A paired phone left in the middle of "scan again": the app comes back shut, and no camera runs behind the lock. */
    @Test
    fun anAppThatComesBackShutOpensNoCameraUntilTheOwnerOpensTheLock() {
        allow()
        manager.put("0", 1280 to 960)
        val paired = Standing.Paired(Server("https://seamless.example.test:8443", "01PH0NE0000000000000000000", "01CRED", "AAAA-BBBB-CCCC-DDDD", "phone-one", true))
        val link = object : Link {
            override val standing = MutableStateFlow<Standing>(paired)
            override suspend fun get(path: String): Reply = throw AssertionError("nothing is asked")
            override suspend fun post(path: String, body: ByteArray): Reply = throw AssertionError("nothing is asked")
            override suspend fun delete(path: String): Reply = throw AssertionError("nothing is asked")
            override fun lines(path: String): Flow<String> = emptyFlow()
        }
        val pairer = Nobody().apply { standing.value = paired }
        // The owner's finger, when the test gives it.
        var finger = CompletableDeferred<Knock>(Knock.Opened)
        lateinit var lock: AppLock
        rule.runOnUiThread {
            lock = AppLock(link, ChoiceFile(folder.root), { _, _ -> finger.await() }, { SystemClock.elapsedRealtime() })
            lock.watch(rule.activity)
            rule.activity.setContent { BehindLock(lock, paired) { PairFlow(pairer, scanner, suggested = "pixel-8") {} } }
        }
        until("the lock opened") { !lock.closed() && shown("scan-again") }
        press("scan-again")
        press("scan")
        surface()
        until("the camera is open") { lastCamera() != null && scannerThreads().size == 2 }
        val first = lastCamera()!!
        away()
        until("out of view, the camera is let go") { first.isClosed() && scannerThreads().isEmpty() }

        finger = CompletableDeferred()
        // In steps: at the start the screens of before are still there, and the lock is shut already.
        rule.activityRule.scenario.moveToState(Lifecycle.State.STARTED)
        assertTrue(lock.closed())
        assertTrue("no thread for a camera behind the lock", scannerThreads().isEmpty())
        back()
        until("the lock screen stands") { shown("lock-screen") }
        assertSame("no camera is opened behind the lock", first, lastCamera())
        assertTrue(scannerThreads().isEmpty())

        finger.complete(Knock.Opened)
        until("the lock opened again, on the first page") { !lock.closed() && shown("scan-again") }
        assertFalse(shown("camera"))
        press("scan-again")
        press("scan")
        surface()
        until("and the camera with it") { lastCamera() !== first && lastCamera()?.isClosed() == false }
        press("type-instead")
        until("the camera is let go with the screen") { scannerThreads().isEmpty() }
    }

    @Test
    fun aScreenTurnedFromOneSideToTheOtherTurnsThePictureWithTheNextFrame() {
        allow()
        manager.put("0", 1280 to 960)
        show()
        press("scan")
        val texture = surface()
        until("the camera is open") { lastCamera() != null && scannerThreads().size == 2 }
        rule.waitForIdle()
        val view = view()
        val picture = Sight.Picture(1280, 960, 90)
        fun drawn(rotation: Int) = Matrix().apply {
            val fit = fit(view.width, view.height, picture, rotation)
            setScale(fit.scaleX, fit.scaleY, view.width / 2f, view.height / 2f)
            postRotate(fit.degrees, view.width / 2f, view.height / 2f)
        }
        assertTrue("the view has the picture's shape", view.width > 0 && view.width * 4 in (view.height * 3 - 4)..(view.height * 3 + 4))
        assertEquals(drawn(Surface.ROTATION_0), view.getTransform(null))
        // Nothing is laid out anew when a phone is turned over from its left side to its right.
        shadowOf(view.display).setRotation(Surface.ROTATION_270)
        rule.runOnUiThread { view.surfaceTextureListener!!.onSurfaceTextureUpdated(texture) }
        assertEquals(drawn(Surface.ROTATION_270), view.getTransform(null))
        assertTrue(drawn(Surface.ROTATION_270) != drawn(Surface.ROTATION_0))
    }

    private companion object {
        /** How often a wait looks, two milliseconds apart, before it gives up. (The clock a test reads is not the wall's.) */
        const val PATIENCE = 5_000
    }
}
