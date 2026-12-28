package com.arctop.seamless.phone

import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Bundle
import android.os.Looper
import android.view.WindowManager
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertTextContains
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasScrollToNodeAction
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.v2.createEmptyComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performTextInput
import androidx.test.core.app.ApplicationProvider
import com.arctop.seamless.phone.Vectors.text
import com.arctop.seamless.phone.api.Row
import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.Decisions
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.decide.Ask
import com.arctop.seamless.phone.decide.Phase
import com.arctop.seamless.phone.decide.Stop
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Trouble
import com.arctop.seamless.phone.ui.grouped
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File
import java.time.Duration

/** The screens as they are drawn and pressed, over a server in memory and the vectors' items. No phone, no emulator. */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36])
class ScreensTest {
    @get:Rule(order = 0)
    internal val app = Launched()

    @get:Rule(order = 1)
    val rule = createEmptyComposeRule()

    private fun tag(tag: String): SemanticsNodeInteraction = rule.onNodeWithTag(tag, useUnmergedTree = true)

    /** Brings a part of a decision screen into view. */
    private fun reach(tag: String): SemanticsNodeInteraction = rule.onNodeWithTag(tag, useUnmergedTree = true).performScrollTo()

    private fun open(id: String) {
        rule.onNodeWithTag("home").performScrollToNode(hasTestTag("row $id"))
        rule.onNodeWithTag("row $id").performClick()
        rule.waitForIdle()
    }

    /** Lets what waits on the main thread's clock happen (the demo's made-up pauses). */
    private fun pass(millis: Long) {
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(millis))
        rule.waitForIdle()
    }

    /** Where a part stands on its page, whether or not the page is scrolled to it. */
    private fun top(tag: String): Float = tag(tag).fetchSemanticsNode().positionInRoot.y

    /** The part with this tag says this, itself or in what it holds. */
    private fun says(tag: String, text: String) {
        val words = hasText(text, substring = true)
        rule.onNode(hasTestTag(tag) and (words or hasAnyDescendant(words)), useUnmergedTree = true).assertExists("$tag does not say: $text")
    }

    @Test
    fun everyItemOfTheVectorsHasAScreenThatShowsItsBytesAndOffersWhatAPhoneSigns() {
        for (name in Vectors.items.keys) {
            val server = Vectors.server(name)
            val item = server.things.single().item
            app.start(server, TestApprover())
            open(item.id)
            tag("decision").assertExists("$name: no decision screen")
            tag("signed").assertExists()
            // The hash on the screen is the hash of the sealed bytes, which every decision binds.
            reach("hash").assertTextContains(grouped(item.hash.text))
            if (item.kind == "proposals") {
                // Its decisions are made over the entries, on their own screen.
                reach("entries").assertIsDisplayed()
                continue
            }
            for (offered in item.decisions) {
                val row = Decisions.row(item.kind, offered.name)
                val signs = row?.phone == Decisions.Phone.SIGNS &&
                    !(item.kind == "device-pairing" && offered.name == "approve" && item.line("device")?.value !in setOf("relay", "key"))
                if (signs) {
                    reach("act ${offered.name}").assertIsDisplayed()
                    rule.onAllNodesWithTag("page ${offered.name}", useUnmergedTree = true).assertCountEquals(0)
                } else {
                    // A decision the phone does not make has no button that signs: only the way to the console's page.
                    rule.onAllNodesWithTag("act ${offered.name}", useUnmergedTree = true).assertCountEquals(0)
                    reach("page ${offered.name}").assertIsDisplayed()
                }
            }
            reach("not-now").assertIsDisplayed()
        }
    }

    @Test
    fun theScreenDrawsTheSealedBytesWhateverTheAnswerSaysBesideThem() {
        val other = """"title":"Something else entirely","kind":"access","project":"example-other""""
        val server = FakeServer().apply { things += Vectors.thing("held-write", beside = other) }
        val item = server.things.single().item
        app.start(server, TestApprover())
        rule.onAllNodesWithText("Something else", substring = true, useUnmergedTree = true).assertCountEquals(0)
        open(item.id)
        tag("title").assertTextContains(item.title, substring = true)
        rule.onAllNodesWithText("Something else", substring = true, useUnmergedTree = true).assertCountEquals(0)
        rule.onAllNodesWithText("example-other", substring = true, useUnmergedTree = true).assertCountEquals(0)
        // Held write, with its own decisions, never the request's.
        reach("act release").assertIsDisplayed()
        rule.onAllNodesWithTag("act approve", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun theWarningsStandBeforeTheReasonAndTheDecisionsAfterEverything() {
        val server = Vectors.server("access-grant")
        val item = server.things.single().item
        app.start(server, TestApprover())
        open(item.id)
        val warnings = rule.onAllNodesWithTag("warning copy_into", useUnmergedTree = true)
        warnings.assertCountEquals(1)
        val reason = top("said The requester says")
        for (code in listOf("copy_into", "session_tainted", "cwd_outside_repo")) assertTrue(code, top("warning $code") < reason)
        // What is signed stands above what is not, and the decisions are reached by reading past both.
        assertTrue(reason < top("act deny"))
        assertTrue(top("signed") < top("act deny"))
        assertTrue(top("act deny") <= top("not-now"))
    }

    @Test
    fun denyIsAsEasyToReachAsApproveAndNeverWhereApproveIs() {
        val server = Vectors.server("access-lock")
        app.start(server, TestApprover())
        open(server.things.single().item.id)
        val deny = reach("act deny").fetchSemanticsNode().boundsInRoot
        val approve = tag("act approve").fetchSemanticsNode().boundsInRoot
        val density = app.activity().resources.displayMetrics.density
        // The same size, side by side, a gap between them, and each a full target.
        assertEquals(deny.height, approve.height, 1f)
        assertEquals(deny.width, approve.width, 1f)
        assertTrue(deny.height >= 48 * density)
        assertTrue("deny $deny, approve $approve", deny.right + 24 * density <= approve.left + 1f)
        // Neither is chosen for the owner: this request offers one access, and the time is the one the board shows.
        tag("act deny").assertIsEnabled()
        tag("act approve").assertIsEnabled()
    }

    @Test
    fun aDecisionAPhoneDoesNotMakeOpensTheConsolesPageAndSaysSo() {
        val server = Vectors.server("warrant")
        val approver = TestApprover()
        app.start(server, approver)
        open(server.things.single().item.id)
        rule.onNodeWithText("a phone does not sign this", substring = true, useUnmergedTree = true).performScrollTo().assertIsDisplayed()
        reach("page sign").performClick()
        val started = shadowOf(app.activity()).nextStartedActivity
        assertEquals(Intent.ACTION_VIEW, started.action)
        // The origin is the one this phone paired with; the path is the console's, for this warrant.
        assertTrue(started.dataString, started.dataString!!.startsWith("https://seamless.example/console/warrants/"))
        assertTrue(approver.asked.isEmpty())
        assertTrue(server.posted.isEmpty())
        // Declining it is a phone's to sign.
        reach("act decline").assertIsEnabled()
    }

    @Test
    fun aPageTheServerNamesIsOpenedOnlyUnderThePairedOrigin() {
        val evil = """"detail":[],"page":"//evil.example/console/x""""
        val server = FakeServer().apply { things += Vectors.thing("warrant", more = evil) }
        app.start(server, TestApprover())
        open(server.things.single().item.id)
        reach("page sign").performClick()
        val started = shadowOf(app.activity()).nextStartedActivity
        assertTrue(started.dataString, started.dataString!!.startsWith("https://seamless.example/console/warrants/"))
    }

    /** The server says that something may have changed. */
    private fun wake(server: FakeServer) {
        assertTrue(server.wakes.tryEmit("event: wake"))
        assertTrue(server.wakes.tryEmit("""data: {"id":"w","kind":"gates","ts":"2026-12-26T12:00:00Z"}"""))
        assertTrue(server.wakes.tryEmit(""))
        rule.waitForIdle()
    }

    @Test
    fun aWakeWhileARequestIsOpenLeavesItReadableAndDecidable() {
        val case = Vectors.decision("approve-access-lock")
        val server = Vectors.serverFor(case)
        val approver = TestApprover()
        app.start(server, approver)
        open(case.ids.single())
        reach("act approve").assertIsEnabled()
        val reads = server.asked.count { it.startsWith("needs") }
        wake(server)
        // The list was read again, and the screen still has the request's facts and its decisions.
        assertTrue(server.asked.count { it.startsWith("needs") } > reads)
        rule.onAllNodesWithTag("reading", useUnmergedTree = true).assertCountEquals(0)
        rule.onAllNodesWithTag("changed-here", useUnmergedTree = true).assertCountEquals(0)
        says("signed", "Facts digest")
        reach("act approve").assertIsEnabled().performClick()
        rule.waitForIdle()
        assertArrayEquals(case.message, approver.asked.single().message)
    }

    @Test
    fun aListReadAgainWhileAnItemIsOpenBringsNoEndlessReadingAndNoLoop() {
        val case = Vectors.decision("release-held-write")
        val server = Vectors.serverFor(case)
        val approver = TestApprover()
        app.start(server, approver)
        open(case.ids.single())
        reach("act release").assertIsEnabled()
        val desk = app.activity().desk!!

        // The list is read again (a return to the app, the button on Home): the item is read again once, and the
        // screen keeps its buttons meanwhile and afterwards.
        fun items() = server.asked.count { it.startsWith("item?") }
        val before = items()
        runBlocking { desk.shelf.refresh() }
        rule.waitForIdle()
        assertEquals(before + 1, items())
        rule.onAllNodesWithTag("reading", useUnmergedTree = true).assertCountEquals(0)
        reach("act release").assertIsEnabled()
        reach("not-now").assertIsDisplayed()

        // The same while the item's own reading fails: asked once, not again and again, and what was read stays.
        server.say("item", 503, """{"error":"busy","reason":"server"}""")
        runBlocking { desk.shelf.refresh() }
        rule.waitForIdle()
        pass(2_000)
        assertEquals(before + 2, items())
        rule.onAllNodesWithTag("reading", useUnmergedTree = true).assertCountEquals(0)
        rule.onAllNodesWithTag("unread", useUnmergedTree = true).assertCountEquals(0)
        reach("act release").assertIsEnabled().performClick()
        rule.waitForIdle()
        assertArrayEquals(case.message, approver.asked.single().message)
    }

    @Test
    fun anItemThatChangesWhileItIsOpenIsShownAsItIsNowAndTheScreenSaysSo() {
        val server = Vectors.server("step-approval")
        val approver = TestApprover()
        app.start(server, approver)
        val id = server.things.single().item.id
        open(id)
        reach("act approve").assertIsEnabled()
        val old = app.activity().desk!!.shelf.row(id)!!.item
        server.things[0] = Vectors.thing("step-approval-without-peer-auth")
        wake(server)
        val now = app.activity().desk!!.shelf.row(id)!!.item
        assertFalse(now.hash == old.hash)
        tag("changed-here").assertExists()
        reach("hash").assertTextContains(grouped(now.hash.text))
        // What stands on the stage is the new one alone: the old one cannot be signed any more.
        assertTrue(app.activity().desk!!.stage.shows(now))
        assertFalse(app.activity().desk!!.stage.shows(old))
    }

    @Test
    fun aRequestIsNotDrawnFromItsOwnLinesBeforeItsFactsAreHere() {
        val server = Vectors.server("access-lock")
        val id = server.things.single().item.id
        // The item answers late: the list has it, its own reading fails for now.
        server.say("item", 503, """{"error":"busy","reason":"server"}""")
        app.start(server, TestApprover())
        open(id)
        rule.onAllNodesWithTag("signed", useUnmergedTree = true).assertCountEquals(0)
        rule.onAllNodesWithTag("act approve", useUnmergedTree = true).assertCountEquals(0)
        rule.onAllNodesWithTag("act deny", useUnmergedTree = true).assertCountEquals(0)
        tag("unread").assertExists()
        reach("retry").performClick()
        rule.waitForIdle()
        tag("signed").assertExists()
        reach("act approve").assertIsEnabled()
    }

    @Test
    fun aGateIsAnsweredWithTheOwnersOwnWords() {
        val case = Vectors.decision("clear-gate")
        val server = Vectors.serverFor(case)
        val approver = TestApprover()
        app.start(server, approver)
        open(case.ids.single())
        reach("note").performTextInput("Sunday morning.")
        reach("act clear").performClick()
        rule.waitForIdle()
        assertArrayEquals(case.message, approver.asked.single().message)
        tag("done").assertExists()
        // What became of it is said, and nothing of the item is kept to say it with.
        tag("outcome").assertExists()
        tag("home").performClick()
        tag("count").assertExists()
    }

    @Test
    fun aConversationIsOpenedOnlyAfterEveryChoiceWasMade() {
        val case = Vectors.decision("open-conversation")
        val server = Vectors.serverFor(case)
        val approver = TestApprover()
        app.start(server, approver)
        open(case.ids.single())
        // Nothing is chosen for the owner: not the counterpart, not the time, not whether content may cross.
        reach("act open").assertIsNotEnabled()
        reach("counterpart 01MA0000000000000000000002").performClick()
        reach("act open").assertIsNotEnabled()
        reach("duration 2h").performClick()
        reach("act open").assertIsNotEnabled()
        reach("release no").performClick()
        reach("act open").assertIsEnabled().performClick()
        rule.waitForIdle()
        assertArrayEquals(case.message, approver.asked.single().message)
    }

    @Test
    fun aSessionTheRequesterDidNotNameStandsThereWithTheIdThatIsSigned() {
        val more = """"detail":[],"choices":{"durations":["1h"],"counterparts":[{"session":"01MA0000000000000000000007","name":"cc/7g8h","project":"p"}]}"""
        val server = Vectors.server().apply { things += Vectors.thing("conversation", more) }
        app.start(server, TestApprover())
        open(server.things.single().item.id)
        reach("counterpart 01MA0000000000000000000007")
        says("counterpart 01MA0000000000000000000007", "cc/7g8h")
        // The prompt names it by its id, since nothing signed holds its name: so the id is here, beside the name.
        says("counterpart 01MA0000000000000000000007", "01MA0000000000000000000007")
    }

    @Test
    fun aMoveThatIsForGoodOffersNoTimeAndSaysSo() {
        val case = Vectors.decision("approve-access-move")
        val server = Vectors.serverFor(case)
        val approver = TestApprover()
        app.start(server, approver)
        open(case.ids.single())
        reach("for-good")
        says("for-good", "for good")
        for (time in listOf("session", "1h", "4h")) rule.onAllNodesWithTag("duration $time", useUnmergedTree = true).assertCountEquals(0)
        reach("act approve").performClick()
        rule.waitForIdle()
        assertArrayEquals(case.message, approver.asked.single().message)
    }

    @Test
    fun aRefusalIsSaidOnTheScreenAndNothingIsSigned() {
        val case = Vectors.decision("release-held-write")
        val server = Vectors.serverFor(case)
        val approver = TestApprover()
        server.once.getOrPut("decide/begin") { ArrayDeque() }.addLast(server.problem(429, "paused", ""","until":"2099-01-01T00:00:00Z""""))
        app.start(server, approver)
        open(case.ids.single())
        reach("act release").performClick()
        rule.waitForIdle()
        reach("stopped")
        says("stopped", "paused")
        assertTrue(approver.asked.isEmpty())
        // Home says it too, above the list, for as long as it lasts.
        reach("back").performClick()
        rule.waitForIdle()
        tag("paused").assertExists()
    }

    @Test
    fun theWindowIsKeptOutOfScreenshotsWhilePairedAndWhatWasReadGoesWithThePairing() {
        val server = Vectors.server("gate")
        app.start(server, TestApprover())
        rule.waitForIdle()
        val activity = app.activity()
        fun secure() = activity.window.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE != 0
        assertTrue(secure())
        // A press through another app's window over this one is not taken while there is content.
        assertTrue(activity.window.decorView.filterTouchesWhenObscured)
        assertNotNull(activity.desk!!.shelf.queue)
        tag("row " + server.things.single().item.id).assertExists()

        server.standing.value = Standing.NotPaired(Ended.Revoked)
        rule.waitForIdle()
        tag("not-paired").assertExists()
        rule.onAllNodesWithTag("row " + server.things.single().item.id, useUnmergedTree = true).assertCountEquals(0)
        assertNull(activity.desk!!.shelf.queue)
        // With nothing of the server left to show, the window may be pictured again.
        assertFalse(secure())
        assertFalse(activity.window.decorView.filterTouchesWhenObscured)
        // A paired phone has no way into the demo, and a revoked one is told why.
        says("ended", "revoked")
    }

    @Test
    fun theOnlyComponentAnotherAppCanStartIsTheActivityAndAStartDecidesNothing() {
        val context = ApplicationProvider.getApplicationContext<android.app.Application>()
        val flags = PackageManager.GET_ACTIVITIES or PackageManager.GET_SERVICES or PackageManager.GET_RECEIVERS or PackageManager.GET_PROVIDERS
        val info = context.packageManager.getPackageInfo(context.packageName, flags)
        val own = "com.arctop.seamless.phone"
        val exported = (info.activities.orEmpty().filter { it.exported }.map { it.name } +
            info.services.orEmpty().filter { it.exported }.map { it.name } +
            info.receivers.orEmpty().filter { it.exported }.map { it.name } +
            info.providers.orEmpty().filter { it.exported }.map { it.name }).filter { it.startsWith(own) }
        assertEquals(listOf("$own.MainActivity"), exported)

        // A start that carries an address, an id and a decision: the app opens at Home, and nothing is asked or signed.
        val case = Vectors.decision("release-held-write")
        val server = Vectors.serverFor(case)
        val approver = TestApprover()
        val start = Intent(Intent.ACTION_VIEW, Uri.parse("seamless://decide?id=${case.ids.single()}&decision=release"))
            .setClass(context, MainActivity::class.java)
            .putExtra("id", case.ids.single()).putExtra("decision", "release").putExtra("demo", "item:held-write").putExtra("decide", true)
        app.start(server, approver, intent = start)
        rule.waitForIdle()
        tag("home").assertExists()
        rule.onAllNodesWithTag("decision", useUnmergedTree = true).assertCountEquals(0)
        assertTrue(approver.asked.isEmpty())
        assertTrue(server.posted.isEmpty())
        assertTrue(app.activity().desk!!.places.isEmpty())
    }

    @Test
    fun aNewProcessShowsNothingOldAndSignsNothing() {
        val case = Vectors.decision("release-held-write")
        val server = Vectors.serverFor(case)
        val approver = TestApprover()
        Halves.link = server
        Halves.approver = approver
        val first = Robolectric.buildActivity(MainActivity::class.java).setup()
        rule.waitForIdle()
        open(case.ids.single())
        tag("decision").assertExists()
        val old = first.get().desk!!
        val row = old.shelf.row(case.ids.single())!!
        assertTrue(old.stage.shows(row.item))

        // What Android keeps of the screen for a later process: nothing.
        val saved = Bundle()
        first.saveInstanceState(saved)
        assertTrue(saved.keySet().toString(), saved.isEmpty)
        first.pause().stop().destroy()

        // The process is gone, and Android starts the app again with what it kept. The server cannot be reached.
        app.newProcess()
        server.offline = true
        val second = Robolectric.buildActivity(MainActivity::class.java).create(saved).start().postCreate(saved).resume().visible()
        rule.waitForIdle()
        val desk = second.get().desk!!
        assertFalse(desk === old)
        rule.onAllNodesWithTag("decision", useUnmergedTree = true).assertCountEquals(0)
        rule.onAllNodesWithTag("row " + case.ids.single(), useUnmergedTree = true).assertCountEquals(0)
        rule.onAllNodesWithText(row.item.title, substring = true, useUnmergedTree = true).assertCountEquals(0)
        assertNull(desk.shelf.queue)
        assertTrue(desk.places.isEmpty())
        // And a decision on what the old process showed does not pass: nothing stands on the new one's stage.
        runBlocking { desk.decider.decide(Ask(listOf(row), case.decision)) }
        assertEquals(Phase.Stopped(Stop.NotShown), desk.decider.phase)
        assertTrue(approver.asked.isEmpty())
        assertTrue(server.posted.isEmpty())
        second.pause().stop().destroy()
    }

    @Test
    fun theDemoIsReachedFromANotPairedPhoneAloneAndSendsNothing() {
        // A paired phone, and one that waits, have no way into it.
        app.start(Vectors.server("gate"), TestApprover())
        rule.onAllNodesWithTag("demo", useUnmergedTree = true).assertCountEquals(0)
        rule.onAllNodesWithTag("demo-bar", useUnmergedTree = true).assertCountEquals(0)
        val waiting = Vectors.server("gate").apply {
            standing.value = Standing.Waiting("https://seamless.example", "Phone one", "7K3M-Q9XD", "5F8V-P324-N2BW-62KT", "RHAJ-9PE3-CMZM-XHTB")
        }
        app.start(waiting, TestApprover())
        tag("waiting").assertExists()
        rule.onAllNodesWithTag("demo", useUnmergedTree = true).assertCountEquals(0)

        // No pairing half at all: not paired, with the one plain control.
        app.start(null)
        tag("not-paired").assertExists()
        says("demo", "Look around with made-up items")
        tag("demo").performClick()
        rule.waitForIdle()
        tag("demo-bar").assertExists()
        val activity = app.activity()
        val look = activity.look!!
        assertTrue(look.demo)
        assertNull(look.link)
        assertNull(look.upkeep)
        assertNull(activity.desk)
        val held = look.shelf.queue!!.rows.filterIsInstance<Row.Whole>().first { it.item.kind == "held" }
        open(held.item.id)
        tag("demo-bar").assertExists()
        reach("act release").performClick()
        pass(1_000)
        tag("demo-bar").assertExists()
        tag("done").assertExists()
        rule.onNodeWithText("Demo: nothing was sent", useUnmergedTree = true).assertExists()
        // Leaving it leaves nothing behind.
        tag("home").performClick()
        tag("leave-demo").performClick()
        rule.waitForIdle()
        tag("not-paired").assertExists()
        assertNull(app.activity().look)
    }

    @Test
    fun onAScreenThatShowsNoTaskToItsEndNothingCanBeTickedOrApproved() {
        val server = Vectors.server("step-approval", "step-approval-long-body")
        val approver = TestApprover()
        app.start(server, approver)
        val ids = server.things.map { it.item.id }
        open(ids.first())
        reach("batch").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("batch").assertExists()
        val desk = app.activity().desk!!
        val read = ids.filter { id -> desk.stage.shows(server.things.first { it.item.id == id }.item) }
        // The small screen of this test shows no task to its end.
        assertEquals(emptyList<String>(), read)
        says("tally", "0 ticked, 0 of 2 read")
        rule.onNodeWithTag("tick-read").assertIsNotEnabled()
        rule.onNodeWithTag("act approve").assertIsNotEnabled()
        // Pressing a task that was not read to its end ticks nothing, and pressing Approve signs nothing.
        rule.onAllNodesWithTag("task ${ids.first()}").assertCountEquals(1)
        rule.onNodeWithTag("task ${ids.first()}").performClick()
        rule.onNodeWithTag("act approve").performClick()
        rule.waitForIdle()
        says("tally", "0 ticked")
        assertTrue(approver.asked.isEmpty())
        assertTrue(server.posted.isEmpty())
    }

    @Test
    @Config(qualifiers = "w411dp-h4000dp")
    fun aBatchIsSignedOverExactlyTheTasksThatWereReadWholeAndTicked() {
        val case = Vectors.decision("approve-step")
        val server = Vectors.serverFor(case).apply { things += Vectors.thing("step-approval-long-body") }
        val long = server.things.last().item
        val approver = TestApprover()
        app.start(server, approver)
        open(case.ids.single())
        reach("batch").performClick()
        rule.waitForIdle()
        // On a screen this tall both tasks stand to their ends. The long one's text is cut in its row, and this server
        // sends no whole text for it: it is not read, cannot be ticked, and says so.
        tag("not-whole ${long.id}").assertExists()
        says("tally", "0 ticked, 1 of 2 read")
        assertFalse(app.activity().desk!!.stage.shows(long))
        rule.onNodeWithTag("task ${long.id}").performClick()
        says("tally", "0 ticked")
        rule.onNodeWithTag("act approve").assertIsNotEnabled()
        rule.onNodeWithTag("tick-read").performClick()
        says("tally", "1 ticked, 1 of 2 read")
        rule.onNodeWithTag("act approve").assertIsEnabled().performClick()
        rule.waitForIdle()
        // One signature, over the one task that was read whole and ticked: the vectors' own message for it.
        assertArrayEquals(case.message, approver.asked.single().message)
        tag("done").assertExists()
    }

    /** The golden answers' task: its sealed line has 600 characters of 840, and the answer brings the whole text. */
    private fun cutTask(text: (String) -> String): FakeServer.Thing {
        val answer = Json.parse(GoldenFiles.read("item.json")) as Json.Obj
        val body = ((answer.members.getValue("detail") as Json.Arr).values.single() as Json.Obj).text("value")
        val more = """"detail":[{"name":"body","value":${FakeServer.q(text(body))},"check":"body"}]"""
        return FakeServer.Thing(Base64Url.decode(answer.text("sealed")), more = more)
    }

    @Test
    @Config(qualifiers = "w411dp-h4000dp")
    fun aCutTaskIsTickedInABatchOnlyOnceItsWholeTextWasReadAndHolds() {
        val holds = FakeServer().apply { things += cutTask { it } }
        val id = holds.things.single().item.id
        app.start(holds, TestApprover())
        open(id)
        reach("batch").performClick()
        rule.waitForIdle()
        rule.onAllNodesWithTag("not-whole $id", useUnmergedTree = true).assertCountEquals(0)
        says("tally", "0 ticked, 1 of 1 read")
        rule.onNodeWithTag("task $id").performClick()
        says("tally", "1 ticked")

        // The same task with a text that is not the one the sealed line's digest is of: nothing of it is taken.
        val other = FakeServer().apply { things += cutTask { "$it And drop the backups too." } }
        val approver = TestApprover()
        app.start(other, approver)
        open(id)
        rule.onAllNodesWithText("drop the backups too", substring = true, useUnmergedTree = true).assertCountEquals(0)
        reach("batch").performClick()
        rule.waitForIdle()
        tag("not-whole $id").assertExists()
        rule.onAllNodesWithText("drop the backups too", substring = true, useUnmergedTree = true).assertCountEquals(0)
        says("tally", "0 ticked, 0 of 1 read")
        rule.onNodeWithTag("task $id").performClick()
        rule.onNodeWithTag("act approve").assertIsNotEnabled()
        assertTrue(approver.asked.isEmpty())
    }

    @Test
    fun theReportsOfAMishapReviewStandInTheUnsignedPartAndTheNewestIsWhatIsMarked() {
        val case = Vectors.decision("mark-mishaps-reviewed")
        val reports = """"detail":[],"reports":[{"at":"2026-12-26T11:30:00.123456789Z","type":"wrong-target","project":"example-ops","session":"cc/1a2b","text":"Pushed to the wrong branch, and undid it."},{"at":"2026-12-26T09:12:00.000000000Z","type":"shell-trap","project":"example-ops","session":"cc/3c4d","text":"An unquoted equals sign ended a command."}]"""
        val server = Vectors.serverFor(case).apply { things[0] = Vectors.thing("mishaps", more = reports) }
        val approver = TestApprover()
        app.start(server, approver)
        open("mishaps:review")
        reach("unsigned")
        says("unsigned", "Pushed to the wrong branch, and undid it.")
        says("unsigned", "An unquoted equals sign ended a command.")
        // The reports are no part of what is signed: they stand under it, apart.
        assertTrue(top("signed") < top("unsigned"))
        // One mark for the whole server: the screen says that it covers what this phone was not sent.
        reach("marks-more")
        says("marks-more", "reports this phone does not list")
        reach("act mark-reviewed").performClick()
        rule.waitForIdle()
        assertArrayEquals(case.message, approver.asked.single().message)
    }

    @Test
    fun reportsThatAreNotListedAreNotMarkedFromHere() {
        val case = Vectors.decision("mark-mishaps-reviewed")
        val reports = """"detail":[],"reports":[{"at":"2026-12-26T11:30:00.123456789Z","type":"wrong-target","project":"example-ops","session":"cc/1a2b","text":"One of a hundred."}],"reports_more":12"""
        val server = Vectors.serverFor(case).apply { things[0] = Vectors.thing("mishaps", more = reports) }
        val approver = TestApprover()
        app.start(server, approver)
        open("mishaps:review")
        reach("act mark-reviewed").assertIsNotEnabled()
        rule.onNodeWithText("12 older reports are not listed on this phone.", substring = true, useUnmergedTree = true).assertExists()
        rule.onNodeWithTag("marks-more").assertDoesNotExist()
        assertTrue(approver.asked.isEmpty())
    }

    /** A server that does not say how many reports it left out is held to the sealed item's own count: it says two. */
    @Test
    fun aReportTheSealedItemCountsAndThePhoneWasNotSentIsNotMarkedEither() {
        val reports = """"detail":[],"reports":[{"at":"2026-12-26T11:30:00.123456789Z","type":"wrong-target","project":"example-ops","session":"cc/1a2b","text":"One of two."}]"""
        val server = Vectors.serverFor(Vectors.decision("mark-mishaps-reviewed")).apply { things[0] = Vectors.thing("mishaps", more = reports) }
        val approver = TestApprover()
        app.start(server, approver)
        open("mishaps:review")
        reach("act mark-reviewed").assertIsNotEnabled()
        rule.onNodeWithText("One older report is not listed on this phone.", substring = true, useUnmergedTree = true).assertExists()
        assertTrue(approver.asked.isEmpty())
    }

    @Test
    @Config(qualifiers = "w411dp-h4000dp")
    fun theReviewsEntriesAreDecidedOverExactlyTheOnesTicked() {
        val case = Vectors.decision("dismiss-a-proposal")
        val server = Vectors.serverFor(case)
        val approver = TestApprover()
        app.start(server, approver)
        open("proposals:review")
        reach("entries").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("review").assertExists()
        rule.onNodeWithTag("act apply").assertIsNotEnabled()
        rule.onNodeWithTag("act dismiss").assertIsNotEnabled()
        // Every member of an entry's payload is on the screen before it can be ticked.
        assertTrue(rule.onAllNodesWithTag("payload", useUnmergedTree = true).fetchSemanticsNodes().size >= Vectors.entries.size)
        assertEquals(
            "0 ticked, ${Vectors.entries.size} of ${Vectors.entries.size} read",
            tag("tally").fetchSemanticsNode().config.getOrNull(SemanticsProperties.Text)?.joinToString { it.text },
        )
        val named = (case.params.getValue("entries") as Json.Arr).values.map { (it as Json.Text).value }
        for (id in named) rule.onNodeWithTag("entry $id").performClick()
        says("tally", "${named.size} ticked")
        rule.onNodeWithTag("act dismiss").assertIsEnabled().performClick()
        rule.waitForIdle()
        assertArrayEquals(case.message, approver.asked.single().message)
    }

    @Test
    @Config(qualifiers = "w411dp-h4000dp")
    fun whenTheLastEntryIsDecidedTheScreenSaysSoAndGoesBackToHome() {
        val case = Vectors.decision("dismiss-a-proposal")
        val server = Vectors.serverFor(case)
        app.start(server, TestApprover())
        open("proposals:review")
        reach("entries").performClick()
        rule.waitForIdle()
        for (id in (case.params.getValue("entries") as Json.Arr).values.map { (it as Json.Text).value }) rule.onNodeWithTag("entry $id").performClick()
        rule.onNodeWithTag("act dismiss").performClick()
        rule.waitForIdle()
        // None waits any more: the server lists no review.
        server.things.clear()
        wake(server)
        tag("outcome").assertExists()
        rule.onNodeWithText("Dismiss: done", substring = true, useUnmergedTree = true).assertExists()
        rule.onAllNodesWithTag("gone", useUnmergedTree = true).assertCountEquals(0)
        tag("home").performScrollTo().performClick()
        rule.waitForIdle()
        rule.onAllNodesWithTag("outcome", useUnmergedTree = true).assertCountEquals(0)
        rule.onNodeWithTag("this-phone-open", useUnmergedTree = true).assertExists()
    }

    /** The gardener adds one, or the console settles one, while the review stands on the screen. */
    @Test
    @Config(qualifiers = "w411dp-h4000dp")
    fun theReviewIsReadAnewWhenAnotherProposalComesOrGoes() {
        val server = Vectors.server("proposals")
        app.start(server, TestApprover())
        open("proposals:review")
        reach("entries").performClick()
        rule.waitForIdle()
        val whole = "0 ticked, ${Vectors.entries.size} of ${Vectors.entries.size} read"
        says("tally", whole)
        val sealed = String(server.things.single().sealed)
        val count = server.things.single().item.line("count")!!.value
        val other = sealed.replace("\"value\":\"$count\"", "\"value\":\"${count.toInt() + 1}\"")
        assertNotEquals(sealed, other)
        server.things[0] = FakeServer.Thing(other.toByteArray())
        wake(server)
        assertEquals(count.toInt() + 1, app.activity().desk!!.shelf.queue!!.rows.filterIsInstance<Row.Whole>().single().item.line("count")!!.value.toInt())
        says("tally", whole)
    }

    @Test
    fun onAScreenThatShowsNoEntryToItsEndNothingOfTheReviewCanBeDecided() {
        val server = Vectors.server("proposals")
        val approver = TestApprover()
        app.start(server, approver)
        open("proposals:review")
        reach("entries").performClick()
        rule.waitForIdle()
        val read = app.activity().desk!!.let { desk -> Vectors.entries.count { desk.stage.shows(com.arctop.seamless.phone.core.Entry.read(it)) } }
        says("tally", "0 ticked, $read of ${Vectors.entries.size} read")
        if (read == 0) rule.onNodeWithTag("tick-read").assertIsNotEnabled()
        rule.onNodeWithTag("act apply").assertIsNotEnabled()
        rule.onNodeWithTag("act dismiss").assertIsNotEnabled()
        rule.onNode(hasScrollToNodeAction()).assertExists()
        assertTrue(approver.asked.isEmpty())
        assertTrue(server.posted.isEmpty())
    }

    @Test
    fun aLockedProjectIsNamedOpenedWithATouchAndLockedAgain() {
        val server = Vectors.server("gate", "conversation").apply { lock("example-finance", "example-legal") }
        val approver = TestApprover()
        app.start(server, approver)
        val inside = server.things.first { it.inside.isNotEmpty() }.item
        // Locked projects stand by their names; what waits inside is one reduced line, and no row.
        rule.onNodeWithTag("home").performScrollToNode(hasTestTag("locked example-finance"))
        tag("locked example-legal").assertExists()
        rule.onNodeWithTag("home").performScrollToNode(hasTestTag("reduced"))
        says("reduced", "One thing waits")
        rule.onAllNodesWithTag("row ${inside.id}", useUnmergedTree = true).assertCountEquals(0)
        rule.onAllNodesWithText(inside.title, substring = true, useUnmergedTree = true).assertCountEquals(1) // the project's own name

        tag("unlock example-finance").performClick()
        rule.waitForIdle()
        assertEquals(1, approver.asked.size)
        assertTrue(approver.asked.single().title.contains("example-finance"))
        rule.onNodeWithTag("home").performScrollToNode(hasTestTag("row ${inside.id}"))
        rule.onNodeWithTag("home").performScrollToNode(hasTestTag("open example-finance"))
        tag("lock example-finance").performClick()
        rule.waitForIdle()
        rule.onAllNodesWithTag("row ${inside.id}", useUnmergedTree = true).assertCountEquals(0)
        assertTrue(server.posted.any { it.first == "unlock/example-finance/end" })
        rule.onNodeWithTag("home").performScrollToNode(hasTestTag("locked example-finance"))
    }

    @Test
    fun whatAnUnlockLetInIsGoneWhenThePhoneLocksAndStaysGoneWithoutANewTouch() {
        val server = Vectors.server("gate", "conversation").apply { lock("example-finance") }
        val approver = TestApprover()
        app.start(server, approver)
        val inside = server.things.first { it.inside.isNotEmpty() }.item
        rule.onNodeWithTag("home").performScrollToNode(hasTestTag("unlock example-finance"))
        tag("unlock example-finance").performClick()
        rule.waitForIdle()
        open(inside.id)
        tag("decision").assertExists()
        reach("unsigned")
        says("unsigned", "Read through your unlock of")

        // The screen goes dark: nothing of the locked project is left, on the screen or in memory.
        app.activity().sendBroadcast(Intent(Intent.ACTION_SCREEN_OFF))
        shadowOf(Looper.getMainLooper()).idle()
        rule.waitForIdle()
        val desk = app.activity().desk!!
        assertNull(desk.shelf.row(inside.id))
        assertTrue(desk.shelf.queue!!.open.isEmpty())
        assertTrue("example-finance" in desk.shelf.queue!!.locked)
        rule.onAllNodesWithTag("decision", useUnmergedTree = true).assertCountEquals(0)
        rule.onAllNodesWithText("Ask finance which ledger is final.", substring = true, useUnmergedTree = true).assertCountEquals(0)
        assertFalse(desk.stage.shows(inside))
        // The server was told, and the next reading brings nothing of it back: it takes a new touch.
        assertTrue(server.posted.any { it.first == "unlock/example-finance/end" })
        runBlocking { desk.shelf.refresh() }
        rule.waitForIdle()
        assertNull(desk.shelf.row(inside.id))
        assertEquals(1, approver.asked.size)
    }

    @Test
    fun anAdvisoryApprovalSaysSoBeforeItIsSigned() {
        val name = Vectors.items.keys.first { it.startsWith("access") && Vectors.thing(it).item.kind == "access" }
        val plain = Vectors.server(name)
        app.start(plain, TestApprover())
        open(plain.things.single().item.id)
        rule.onAllNodesWithTag("advisory", useUnmergedTree = true).assertCountEquals(0)

        val server = FakeServer().apply { things += Vectors.thing(name, more = """"advisory":true""") }
        app.start(server, TestApprover())
        open(server.things.single().item.id)
        says("advisory", "any process that holds the server's key can approve this too")
        assertTrue("it stands before the decisions", top("advisory") < top("act approve"))
    }

    @Test
    fun whatIsNotLiveIsNotShownAsFresh() {
        val stale = Vectors.server("gate").apply { streamFails = true }
        app.start(stale, TestApprover())
        rule.waitForIdle()
        tag("stale").assertExists()
        rule.onAllNodesWithText("Live", substring = true, useUnmergedTree = true).assertCountEquals(0)
        open(stale.things.single().item.id)
        tag("stale").assertExists()

        val live = Vectors.server("gate")
        app.start(live, TestApprover())
        rule.waitForIdle()
        rule.onAllNodesWithTag("stale", useUnmergedTree = true).assertCountEquals(0)
        rule.onNodeWithText("Live", substring = true, useUnmergedTree = true).assertExists()
        tag("count").assertExists()

        val offline = Vectors.server("gate").apply { offline = true }
        app.start(offline, TestApprover())
        rule.waitForIdle()
        tag("failed").assertExists()
        rule.onAllNodesWithTag("row " + offline.things.single().item.id, useUnmergedTree = true).assertCountEquals(0)

        // Nothing waits: the state worth seeing.
        app.start(FakeServer(), TestApprover())
        rule.waitForIdle()
        tag("empty").assertExists()
    }

    /** The licenses of what the app holds ask that their text goes with it: it does, whole, and Seamless's own is the repository's. */
    @Test
    fun thisPhoneShowsTheLicensesWhenAsked() {
        app.start(Vectors.server("gate"), TestApprover())
        tag("this-phone-open").performClick()
        rule.waitForIdle()
        tag("licenses-text").assertDoesNotExist()
        reach("licenses").performClick()
        rule.waitForIdle()
        val own = generateSequence(File("").absoluteFile) { it.parentFile }.map { File(it, "LICENSE") }.first { it.isFile }
        says("licenses-text", own.readText().trim())
        says("licenses-text", "END OF TERMS AND CONDITIONS")
        // Each typeface with its authors, and the license they share.
        for (words in listOf("The Fraunces Project Authors", "The Instrument Sans Project Authors", "SIL OPEN FONT LICENSE Version 1.1")) says("licenses-text", words)
        reach("licenses").performClick()
        rule.waitForIdle()
        tag("licenses-text").assertDoesNotExist()
    }

    @Test
    fun thisPhoneShowsBothFingerprintsAndUnpairsOnlyAfterAConfirm() {
        val server = Vectors.server("gate")
        val approver = TestApprover()
        val upkeep = FakeUpkeep(server.standing)
        app.start(server, approver, upkeep)
        tag("this-phone-open").performClick()
        rule.waitForIdle()
        tag("this-phone").assertExists()
        tag("server").assertTextContains("https://seamless.example")
        tag("name").assertTextContains("Phone one")
        tag("transport-key").assertTextContains("RHAJ-9PE3-CMZM-XHTB")
        tag("approver-key").assertTextContains(approver.fingerprint)
        rule.onNodeWithText("transport key", useUnmergedTree = true).assertExists()
        rule.onNodeWithText("approver key", useUnmergedTree = true).assertExists()
        reach("nothing-unlocked").assertExists()

        // One press asks; it does not unpair.
        reach("unpair").performClick()
        assertEquals(0, upkeep.unpaired)
        reach("unpair-confirm")
        says("unpair-confirm", "approver key is deleted")
        reach("unpair-no").performClick()
        assertEquals(0, upkeep.unpaired)
        reach("unpair").performClick()
        reach("unpair-yes").performClick()
        rule.waitForIdle()
        assertEquals(1, upkeep.unpaired)
        tag("not-paired").assertExists()
        says("ended", "You unpaired this phone.")
    }

    @Test
    fun theApproverKeysFingerprintIsReadWhenThePageIsDrawnNotWhenTheAppIsMade() {
        // At a cold start the desk is made before the pairing is read from the disk: there is no key to name yet.
        var known: String? = null
        val approver = object : Approver by TestApprover() {
            override val fingerprint: String? get() = known
        }
        app.start(Vectors.server("gate"), approver)
        known = "AAAA-BBBB-CCCC-DDDD"
        tag("this-phone-open").performClick()
        rule.waitForIdle()
        tag("approver-key").assertTextContains("AAAA-BBBB-CCCC-DDDD")

        // And one app may see two pairings: the page names the key of the one that stands.
        tag("back").performClick()
        known = "EEEE-FFFF-GGGG-HHHH"
        tag("this-phone-open").performClick()
        rule.waitForIdle()
        tag("approver-key").assertTextContains("EEEE-FFFF-GGGG-HHHH")
    }

    @Test
    fun whatIsWrongWithThePairingStandsAboveTheList() {
        val server = Vectors.server("gate")
        val upkeep = FakeUpkeep(server.standing, Trouble.NotKnown, renewed = true, update = true)
        app.start(server, TestApprover(), upkeep)
        rule.waitForIdle()
        // They stand in the head of the list, above its count and so above everything that waits.
        for (line in listOf("trouble", "needs-update", "renewed")) assertTrue(line, top(line) < top("count"))
        says("trouble", "does not know this phone")
        says("needs-update", "needs an update")
        // The renewal is told once, on This phone.
        rule.onNodeWithTag("home").performScrollToNode(hasTestTag("this-phone-line"))
        tag("this-phone-line").performClick()
        rule.waitForIdle()
        tag("renewed-here").assertExists()
        assertEquals(1, upkeep.seen)
        tag("back").performClick()
        rule.waitForIdle()
        rule.onAllNodesWithTag("renewed", useUnmergedTree = true).assertCountEquals(0)
        tag("trouble").assertExists()

        // A phone that is not paired because its record cannot be read says so where it says "Not paired".
        val alone = Vectors.server("gate").apply { standing.value = Standing.NotPaired() }
        app.start(alone, TestApprover(), FakeUpkeep(alone.standing, Trouble.Unreadable))
        tag("not-paired").assertExists()
        says("trouble", "cannot be read")
    }

    @Test
    @Config(qualifiers = "w320dp-h568dp")
    fun onASmallPhoneAtTheLargestTextBothDecisionsAreReachedAndNeitherLiesOnTheOther() {
        org.robolectric.RuntimeEnvironment.setFontScale(2f)
        val server = Vectors.server("access-grant")
        app.start(server, TestApprover())
        open(server.things.single().item.id)
        val deny = reach("act deny").fetchSemanticsNode().boundsInRoot
        val approve = reach("act approve").fetchSemanticsNode().boundsInRoot
        val density = app.activity().resources.displayMetrics.density
        // Stacked at this size: Deny first, a clear gap, and both as wide as the page.
        assertTrue(tag("act deny").fetchSemanticsNode().positionInRoot.y < tag("act approve").fetchSemanticsNode().positionInRoot.y)
        assertEquals(deny.width, approve.width, 1f)
        assertTrue(deny.height >= 48 * density && approve.height >= 48 * density)
        reach("not-now").assertIsDisplayed()
        // Every option is a full target too.
        for (option in listOf("access read-only", "access read-write", "duration session")) {
            assertTrue(option, reach(option).fetchSemanticsNode().boundsInRoot.height >= 48 * density)
        }
        assertNotNull(tag("hash").fetchSemanticsNode().config.getOrNull(SemanticsProperties.Text))
    }

    @Test
    fun thisPhoneOffersToScanTheServersCodeAgainWhileItIsPaired() {
        var scans = 0
        Halves.pair = { scans++ }
        try {
            val server = Vectors.server("gate")
            app.start(server, TestApprover(), FakeUpkeep(server.standing))
            tag("this-phone-open").performClick()
            rule.waitForIdle()
            reach("scan-again").performClick()
            rule.waitForIdle()
            assertEquals(1, scans)
        } finally {
            Halves.pair = null
        }
    }
}
