package com.arctop.seamless.phone.pair

import android.Manifest
import android.content.pm.PackageManager
import android.view.WindowManager
import androidx.activity.compose.setContent
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.LocalSaveableStateRegistry
import androidx.compose.runtime.saveable.SaveableStateRegistry
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextReplacement
import com.arctop.seamless.phone.Installed
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.Vectors
import com.arctop.seamless.phone.Vectors.text
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.link.Server
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Trouble
import kotlinx.coroutines.flow.MutableStateFlow
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** The pairing screens, drawn on the JVM against a pairing half that only remembers what it was asked. */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36])
class PairFlowTest {
    @get:Rule(order = 0)
    internal val installed = Installed()

    @get:Rule(order = 1)
    val rule = createAndroidComposeRule<PairActivity>()

    private class Asked : Pairer {
        override val standing = MutableStateFlow<Standing>(Standing.NotPaired())
        override val trouble = MutableStateFlow<Trouble?>(null)
        override val needsUpdate = MutableStateFlow(false)
        var paired: Pair<String, String>? = null
        var rescanned: String? = null
        var forgotten = false
        var answer: Failure? = null

        override fun validName(name: String) = name.isNotEmpty() && name == fitName(name)

        override suspend fun pair(code: PairingText, name: String): Failure? {
            paired = code.origin.url to name
            return answer
        }

        override suspend fun look(): Failure? = null

        override suspend fun rescan(code: PairingText): Failure? {
            rescanned = code.leaf.text
            return answer
        }

        override suspend fun forget() {
            forgotten = true
        }

        @Volatile var unpaired = false

        override suspend fun unpair() {
            unpaired = true
        }
    }

    private val asked = Asked()
    private val line = "seamless-pair:1?url=https%3A%2F%2Fseamless.example.test%3A8443&leaf=" + "ab".repeat(32)

    private fun show() {
        rule.runOnUiThread { rule.activity.setContent { PairFlow(asked, scanner = null, suggested = "pixel-8") {} } }
        rule.waitForIdle()
    }

    /** A scanner that reads what the test holds before it, while it is on the screen. */
    private class Held : Scanner {
        var read: ((String) -> Unit)? = null

        @Composable
        override fun Scan(onText: (String) -> Unit) {
            val now by rememberUpdatedState(onText)
            DisposableEffect(Unit) {
                read = { now(it) }
                onDispose { read = null }
            }
            Box(Modifier.testTag("held"))
        }
    }

    private val held = Held()

    /** The screens of a phone with a camera, with the scan chosen. */
    private fun scan(content: @Composable (@Composable () -> Unit) -> Unit = { it() }) {
        rule.runOnUiThread { rule.activity.setContent { content { PairFlow(asked, held, suggested = "pixel-8") {} } } }
        rule.waitForIdle()
        rule.onNodeWithTag("scan").performScrollTo().performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("held").assertExists()
        rule.onNodeWithTag("line").assertDoesNotExist()
    }

    private fun reads(text: String) {
        rule.runOnUiThread { held.read!!(text) }
        rule.waitForIdle()
    }

    /** The scanned text is the pairing's trust root: it goes where a typed line goes, and no further by itself. */
    @Test
    fun aScannedPairingTextStandsWhereATypedLineStandsAndStartsNothing() {
        scan()
        reads(line)
        rule.onNodeWithTag("held").assertDoesNotExist()
        assertNull("the scanner is let go", held.read)
        rule.onNodeWithTag("line").assertTextEquals(line)
        repeat(5) { rule.mainClock.advanceTimeByFrame() }
        assertNull("no server is called by a scan", asked.paired)
        assertNull("and nothing is asked of Android", shadowOf(rule.activity).lastRequestedPermission)
        // The press that sends a typed line sends this one, through the same judge.
        rule.onNodeWithTag("continue").performScrollTo().performClick()
        until { asked.paired != null }
        assertEquals("https://seamless.example.test:8443" to "pixel-8", asked.paired)
    }

    /** The server's address stands percent-encoded in the line, and a code can hold space that pushes the line out of sight. */
    @Test
    fun theServerThatALineNamesIsReadableBeforeThePress() {
        scan()
        reads("\n\n\n\n$line \r\n")
        rule.onNodeWithTag("line").assertTextEquals(line)
        rule.onNodeWithTag("line-server").assertTextEquals("https://seamless.example.test:8443")
        rule.onNodeWithTag("line").performTextReplacement(line.dropLast(1))
        rule.onNodeWithTag("line-server").assertDoesNotExist()
        rule.onNodeWithTag("line").performTextReplacement(line.replace("seamless.example", "elsewhere.example"))
        rule.onNodeWithTag("line-server").assertTextEquals("https://elsewhere.example.test:8443")
        assertNull(asked.paired)
    }

    /** A server that Android vouched for, and that shows another certificate now: the scan holds the phone to that one. */
    @Test
    fun aScanThatPinsAPairingSaysSo() {
        val vouched = Server("https://seamless.example.test:8443", "01PH0NE0000000000000000000", "01CRED", "AAAA-BBBB-CCCC-DDDD", "phone-one", false)
        val pinned = vouched.copy(pinned = true)
        val stands = { now: Standing ->
            rule.runOnUiThread { asked.standing.value = now }
            rule.waitForIdle()
        }
        // One that was pinned from the start says nothing new.
        asked.standing.value = Standing.OtherCertificate(pinned)
        show()
        stands(Standing.Paired(pinned))
        rule.onNodeWithText(words(R.string.paired_pinned)).assertDoesNotExist()
        for (before in listOf(Standing.OtherCertificate(vouched), Standing.Paired(vouched))) {
            stands(before)
            rule.onNodeWithText(words(R.string.paired_pinned)).assertDoesNotExist()
            stands(Standing.Paired(pinned))
            rule.onNodeWithText(words(R.string.paired_pinned)).assertExists()
            // The next pairing is another one.
            stands(Standing.NotPaired())
            stands(Standing.Paired(pinned))
            rule.onNodeWithText(words(R.string.paired_pinned)).assertDoesNotExist()
        }
    }

    @Test
    fun aScannedTextThatIsNoPairingTextGoesNowhereAndTheScannerReadsOn() {
        scan()
        rule.onNodeWithText(words(R.string.scan_stray)).assertDoesNotExist()
        for (refused in Vectors.noPairingTexts) {
            reads(refused.text("text"))
            assertTrue(refused.text("name"), held.read != null)
        }
        reads("https://seamless.example.test:8443")
        rule.onNodeWithTag("held").assertExists()
        rule.onNodeWithText(words(R.string.scan_stray)).assertExists()
        assertNull(asked.paired)
        // The line can still be typed, and none of what was read stands in it.
        rule.onNodeWithTag("type-instead").performScrollTo().performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("held").assertDoesNotExist()
        rule.onNodeWithTag("line").assertTextEquals("")
        assertNull(asked.paired)
        assertNull(shadowOf(rule.activity).lastRequestedPermission)
    }

    @Test
    fun aPairedPhoneScansTheCodeAgainWithTheCameraAndTheSameJudge() {
        asked.standing.value = Standing.Paired(Server("https://seamless.example.test:8443", "01PH0NE0000000000000000000", "01CRED", "AAAA-BBBB-CCCC-DDDD", "phone-one", true))
        rule.runOnUiThread { rule.activity.setContent { PairFlow(asked, held, suggested = "pixel-8") {} } }
        rule.waitForIdle()
        rule.onNodeWithTag("scan-again").performScrollTo().performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("scan").performScrollTo().performClick()
        rule.waitForIdle()
        reads("seamless-pair:2?url=https%3A%2F%2Fseamless.example.test%3A8443&leaf=" + "ab".repeat(32))
        rule.onNodeWithTag("held").assertExists()
        rule.onNodeWithText(words(R.string.scan_stray)).assertExists()
        reads(line)
        rule.onNodeWithTag("line").assertTextEquals(line)
        assertNull("the pairing stands until the press", asked.rescanned)
        rule.onNodeWithTag("continue").performScrollTo().performClick()
        until { asked.rescanned != null }
        assertEquals("ab".repeat(32), asked.rescanned)
        assertTrue(!asked.unpaired && !asked.forgotten)
    }

    /** A phone held up to a monitor is turned: Android then draws the screens anew, from what they saved. */
    @Test
    fun aTurnOfTheScreenDoesNotEndTheScan() {
        var drawn by mutableStateOf(true)
        var registry by mutableStateOf(SaveableStateRegistry(null) { true })
        scan { content -> if (drawn) CompositionLocalProvider(LocalSaveableStateRegistry provides registry) { content() } }
        val saved = rule.runOnUiThread<Map<String, List<Any?>>> { registry.performSave().also { drawn = false } }
        rule.waitForIdle()
        assertNull("the screens are gone, and the scanner with them", held.read)
        rule.runOnUiThread {
            registry = SaveableStateRegistry(saved) { true }
            drawn = true
        }
        rule.waitForIdle()
        rule.onNodeWithTag("held").assertExists()
        rule.onNodeWithTag("line").assertDoesNotExist()
        reads(line)
        rule.onNodeWithTag("line").assertTextEquals(line)
    }

    @Test
    fun aPhoneWithoutACameraIsOfferedNoScan() {
        val features = shadowOf(rule.activity.packageManager)
        features.setSystemFeature(PackageManager.FEATURE_CAMERA_ANY, false)
        assertNull(scannerOf(rule.activity) { _, _, _ -> null })
        features.setSystemFeature(PackageManager.FEATURE_CAMERA_ANY, true)
        assertTrue(scannerOf(rule.activity) { _, _, _ -> null } is CameraScanner)
        // Without one, nothing on the screens speaks of scanning.
        show()
        rule.onNodeWithTag("line").assertExists()
        rule.onNodeWithTag("scan").assertDoesNotExist()
        rule.onNodeWithText(words(R.string.pair_intro)).assertExists()
    }

    /** What the owner answers to Android's own question. */
    @Suppress("DEPRECATION")
    private fun answer(granted: Boolean) {
        val question = shadowOf(rule.activity).lastRequestedPermission
        assertEquals(listOf(Manifest.permission.ACCESS_LOCAL_NETWORK), question.requestedPermissions.toList())
        val result = if (granted) PackageManager.PERMISSION_GRANTED else PackageManager.PERMISSION_DENIED
        rule.runOnUiThread { rule.activity.onRequestPermissionsResult(question.requestCode, question.requestedPermissions, intArrayOf(result)) }
    }

    /** Android 17 keeps an app off the phone's own network until the owner allows it: a server there times out. */
    @Test
    fun theLocalNetworkIsAskedForBeforeTheServerIsCalledAndANoIsSaid() {
        var keptOff = true
        asked.answer = Failure.Offline
        rule.runOnUiThread { rule.activity.setContent { PairFlow(asked, scanner = null, suggested = "pixel-8", keptOff = { keptOff }) {} } }
        rule.waitForIdle()
        rule.onNodeWithTag("line").performTextReplacement(line)
        assertNull("not before the press", shadowOf(rule.activity).lastRequestedPermission)
        rule.onNodeWithTag("continue").performScrollTo().performClick()
        until { shadowOf(rule.activity).lastRequestedPermission != null }
        assertNull("the server is not called before the answer", asked.paired)
        answer(granted = false)
        until { asked.paired != null }
        rule.waitForIdle()
        rule.onNodeWithText(words(R.string.fail_local_network)).assertExists()

        asked.answer = null
        asked.paired = null
        rule.onNodeWithTag("continue").performScrollTo().performClick()
        rule.waitForIdle()
        keptOff = false
        answer(granted = true)
        until { asked.paired != null }
        rule.waitForIdle()
        rule.onNodeWithText(words(R.string.fail_local_network)).assertDoesNotExist()
    }

    private fun words(id: Int): String = rule.activity.getString(id)

    /** Lets what a press started run, a frame at a time, until [done]. (A press reaches only what is on the screen: the tests scroll to it first.) */
    private fun until(done: () -> Boolean) {
        repeat(200) {
            rule.waitForIdle()
            if (done()) return
            rule.mainClock.advanceTimeByFrame()
        }
        throw AssertionError("what the press started never finished")
    }

    @Test
    fun thePairingScreensKeepOtherAppsWindowsOffAsTheMainScreenDoes() {
        val window = rule.activity.window
        assertTrue("out of screenshots", window.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE != 0)
        assertTrue("no touch through another window", window.decorView.filterTouchesWhenObscured)
        // setHideOverlayWindows leaves its mark in the window's private flags, which the platform names but keeps hidden.
        val params = WindowManager.LayoutParams::class.java
        val hide = params.getField("SYSTEM_FLAG_HIDE_NON_SYSTEM_OVERLAY_WINDOWS").getInt(null)
        assertTrue("no other app's window over it", params.getField("privateFlags").getInt(window.attributes) and hide != 0)
    }

    @Test
    fun aPairedPhoneScansTheCodeAgainFromWhereThisPhoneLeads() {
        val server = Server("https://seamless.example.test:8443", "01PH0NE0000000000000000000", "01CRED", "AAAA-BBBB-CCCC-DDDD", "phone-one", true)
        asked.standing.value = Standing.Paired(server)
        show()
        rule.onNodeWithTag("line").assertDoesNotExist()
        rule.onNodeWithTag("scan-again").performScrollTo().performClick()
        rule.waitForIdle()
        // The scan is not the way out of the pairing: while it is open there is no press that unpairs.
        rule.onNodeWithTag("unpair").assertDoesNotExist()
        rule.onNodeWithText(words(R.string.again_text).format(server.url)).assertExists()
        // A server that does not know this phone: the screen says so and the form stays.
        asked.answer = Failure.NotKnown
        rule.onNodeWithTag("line").performTextReplacement(line)
        rule.onNodeWithTag("continue").performScrollTo().performClick()
        until { asked.rescanned != null }
        assertEquals("ab".repeat(32), asked.rescanned)
        rule.onNodeWithText(words(R.string.fail_not_known)).assertExists()
        rule.onNodeWithTag("line").assertExists()
        // One that does: back to the paired screen.
        asked.answer = null
        asked.rescanned = null
        rule.onNodeWithTag("continue").performScrollTo().performClick()
        until { asked.rescanned != null && rule.onAllNodesWithTag("done").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithTag("line").assertDoesNotExist()
        assertTrue(!asked.unpaired && !asked.forgotten)
    }

    @Test
    fun aNameIsMadeToFitTheServersRuleAndTheScreenSaysSo() {
        show()
        rule.onNodeWithTag("name").assertTextEquals("pixel-8")
        rule.onNodeWithText(words(R.string.pair_name_rule)).assertExists()
        rule.onNodeWithTag("name").performTextReplacement("Phone One!")
        rule.onNodeWithTag("name").assertTextEquals("phone-one")
        rule.onNodeWithText(words(R.string.pair_name_fitted)).assertExists()
        rule.onNodeWithTag("name").performTextReplacement("phone-two")
        rule.onNodeWithText(words(R.string.pair_name_fitted)).assertDoesNotExist()
    }

    @Test
    fun aLineThatIsNoPairingLineGoesNowhere() {
        show()
        rule.onNodeWithTag("line").performTextReplacement("https://seamless.example.test")
        rule.onNodeWithTag("continue").performScrollTo().performClick()
        rule.onNodeWithText(words(R.string.pair_bad_line)).assertExists()
        assertNull(asked.paired)
    }

    @Test
    fun aGoodLineAndNameAreHandedOnAndARefusalIsSaid() {
        asked.answer = Failure.OtherCertificate
        show()
        rule.onNodeWithTag("line").performTextReplacement(line)
        rule.onNodeWithTag("name").performTextReplacement("phone-one")
        rule.onNodeWithTag("continue").performScrollTo().performClick()
        until { asked.paired != null }
        assertEquals("https://seamless.example.test:8443" to "phone-one", asked.paired)
        rule.waitForIdle()
        rule.onNodeWithText(words(R.string.fail_other_certificate)).assertExists()
    }

    @Test
    fun theWaitingScreenShowsTheNameTheCodeAndBothFingerprints() {
        asked.standing.value = Standing.Waiting("https://seamless.example.test:8443", "phone-one", "ABCD-EFGH", "AAAA-BBBB-CCCC-DDDD", "EEEE-FFFF-GGGG-HHHH")
        show()
        rule.onNodeWithTag("wait-name").assertTextEquals("phone-one")
        rule.onNodeWithTag("wait-code").assertTextEquals("ABCD-EFGH")
        rule.onNodeWithTag("wait-transport").assertTextEquals("AAAA-BBBB-CCCC-DDDD")
        rule.onNodeWithTag("wait-approver").assertTextEquals("EEEE-FFFF-GGGG-HHHH")
        rule.onNodeWithTag("wait-server").assertTextEquals("https://seamless.example.test:8443")
        // The name may be taken, which only the server's terminal says: the screen says what to do then.
        rule.onNodeWithText(words(R.string.wait_note)).assertExists()
        rule.onNodeWithTag("again").performScrollTo().performClick()
        until { asked.forgotten }
    }

    @Test
    fun aChangedCertificateAsksForTheCodeAgainAndAnEndIsSaid() {
        val server = Server("https://seamless.example.test:8443", "01PH0NE0000000000000000000", "01CRED", "AAAA-BBBB-CCCC-DDDD", "phone-one", true)
        asked.standing.value = Standing.OtherCertificate(server)
        show()
        rule.onNodeWithText(words(R.string.other_text)).assertExists()
        rule.onNodeWithTag("line").performTextReplacement(line)
        rule.onNodeWithTag("continue").performScrollTo().performClick()
        until { asked.rescanned != null }
        assertEquals("ab".repeat(32), asked.rescanned)
        rule.runOnUiThread { asked.standing.value = Standing.NotPaired(Ended.KeyEnded) }
        rule.waitForIdle()
        rule.onNodeWithText(words(R.string.ended_key)).assertExists()
        rule.runOnUiThread { asked.trouble.value = Trouble.Unreadable }
        rule.waitForIdle()
        rule.onNodeWithText(words(R.string.trouble_unreadable)).assertExists()
        rule.onNodeWithTag("continue").assertDoesNotExist()
        assertTrue(!asked.forgotten)
        rule.onNodeWithTag("set-aside").performScrollTo().performClick()
        until { asked.forgotten }
    }

    @Test
    fun unpairingTakesASecondPress() {
        asked.standing.value =
            Standing.Paired(Server("https://seamless.example.test:8443", "01PH0NE0000000000000000000", "01CRED", "AAAA-BBBB-CCCC-DDDD", "phone-one", true))
        show()
        rule.onNodeWithTag("unpair").performScrollTo().performClick()
        rule.waitForIdle()
        rule.onNodeWithText(words(R.string.unpair_sure)).assertExists()
        repeat(5) { rule.mainClock.advanceTimeByFrame() }
        assertTrue("one press unpairs nothing", !asked.unpaired)
        rule.onNodeWithTag("unpair-no").performScrollTo().performClick()
        rule.waitForIdle()
        rule.onNodeWithText(words(R.string.unpair_sure)).assertDoesNotExist()
        assertTrue(!asked.unpaired)
        rule.onNodeWithTag("unpair").performScrollTo().performClick()
        rule.onNodeWithTag("unpair-yes").performScrollTo().performClick()
        until { asked.unpaired }
    }

    @Test
    fun whatIsTypedAsANameIsFittedLetterByLetter() {
        assertEquals("phone-one", fitName("Phone One"))
        assertEquals("my_phone.2", fitName("My_Phone.2"))
        assertEquals("pixel8", fitName("Pixel\u00a08\u00e9!?"))
        assertEquals("", fitName("\u00e9\u00e8"))
        assertEquals(253, fitName("a".repeat(300)).length)
    }
}
