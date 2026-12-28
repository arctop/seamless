package com.arctop.seamless.phone.work

import android.content.ClipboardManager
import androidx.activity.compose.setContent
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertHeightIsAtLeast
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertTextContains
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.Installed
import com.arctop.seamless.phone.MainActivity
import com.arctop.seamless.phone.TestApprover
import com.arctop.seamless.phone.Vectors
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.PhoneFrame
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Tab
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.work.Golden.texts
import com.arctop.seamless.phone.work.Golden.with
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.time.Instant

/** The Work tab as it is drawn, over a server in memory. */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36], qualifiers = "w411dp-h891dp-420dpi")
class WorkScreensTest {
    @get:Rule(order = 0)
    internal val installed = Installed()

    @get:Rule(order = 1)
    val rule = createAndroidComposeRule<MainActivity>()

    private var now = Instant.parse("2026-12-26T12:01:30Z").toEpochMilli()
    private val server = WorkServer()
    private val desk = Desk.paired(server, TestApprover(), clock = { now })

    private fun draw(tab: Tab = Tab.Work, vararg places: Place) {
        desk.tab = tab
        desk.places += places
        val standing = server.standing.value
        rule.runOnUiThread {
            rule.activity.setContent { PhoneFrame(standing, desk, null, true, null, {}, {}, {}) }
        }
        rule.waitForIdle()
    }

    private fun see(list: String, tag: String) = rule.onNodeWithTag(list).performScrollToNode(hasTestTag(tag))

    private fun clip(): String? = rule.activity.getSystemService(ClipboardManager::class.java).primaryClip?.getItemAt(0)?.text?.toString()

    @Test
    fun theBoardSaysWhatTheServerSays() {
        draw()
        rule.onNodeWithText("NEEDS YOU").assertIsDisplayed()
        rule.onNodeWithText("1 step waits on you.", useUnmergedTree = true).assertIsDisplayed()
        rule.onNodeWithText("1 of 3 done", useUnmergedTree = true).assertIsDisplayed()
        rule.onNodeWithTag("counts").assertTextContains("1 needs you, 1 ready")
        see("work", "locked example-finance")
        rule.onNodeWithTag("locked example-finance").assertIsDisplayed()
        assertEquals("plans?limit=50", server.asked.first())
    }

    @Test
    fun aPlansTagCopiesAndNothingElseDoes() {
        draw()
        see("work", "copy plan:ship-the-thing")
        rule.onNodeWithTag("copy plan:ship-the-thing").assertHeightIsAtLeast(48.dp).performClick()
        assertEquals("plan:ship-the-thing", clip())
        rule.onNodeWithText("Copied plan:ship-the-thing", useUnmergedTree = true).assertIsDisplayed()
        rule.onNodeWithContentDescription("Copied the plan's tag, plan:ship-the-thing").assertIsDisplayed()
        // The press was the copy's alone: the plan did not open.
        assertTrue(desk.places.isEmpty())
        rule.mainClock.advanceTimeBy(5_000)
        rule.onNodeWithContentDescription("Copy the plan's tag, plan:ship-the-thing").assertIsDisplayed()
    }

    @Test
    fun aPlanIsItsColumnsAndItsFacts() {
        draw()
        rule.onNodeWithTag("plan ship-the-thing").performClick()
        assertEquals(Place.Plan("example-ops", "ship-the-thing"), desk.places.single())
        rule.onNodeWithTag("sentence").assertTextContains("1 step waits on you.")
        see("plan", "step 01JPH0NE0000000000000000T2")
        rule.onNodeWithText("Needs \u2066Decide the cutover day\u2069", useUnmergedTree = true).assertIsDisplayed()
        // What is done stands folded, and says how much it is.
        see("plan", "lane done fold")
        rule.onNodeWithText("Show 1 closed step").performClick()
        see("plan", "step 01JPH0NE0000000000000000T1")
        see("plan", "chain")
        see("plan", "waits 01JPH0NE0000000000000000T2")
        see("plan", "narrative 0")
        rule.onNodeWithText("Ship the thing", useUnmergedTree = true).assertExists()
        rule.onNodeWithTag("plan").performScrollToNode(hasTestTag("back"))
        rule.onNodeWithTag("back").performClick()
        rule.onNodeWithTag("work").assertIsDisplayed()
    }

    @Test
    fun aStepsShortIdCopiesWhole() {
        draw(Tab.Work, Place.Plan("example-ops", "ship-the-thing"))
        see("plan", "copy 01JPH0NE0000000000000000G1")
        rule.onNodeWithText("\u2026000000G1", useUnmergedTree = true).assertIsDisplayed()
        rule.onNodeWithTag("copy 01JPH0NE0000000000000000G1").performClick()
        assertEquals("01JPH0NE0000000000000000G1", clip())
        rule.onNodeWithText("Copied 01JPH0NE0000000000000000G1", useUnmergedTree = true).assertIsDisplayed()
    }

    @Test
    fun aTaskSaysItsStateItsTextItsDependenciesAndItsHistory() {
        draw(Tab.Work, Place.Task("01JPH0NE0000000000000000T2"))
        rule.onNodeWithText("Rotate the staging key").assertIsDisplayed()
        rule.onNodeWithTag("copy 01JPH0NE0000000000000000T2").performClick()
        assertEquals("01JPH0NE0000000000000000T2", clip())
        rule.onNodeWithTag("copy planner").performClick()
        assertEquals("planner", clip())
        see("task", "body 0")
        rule.onNodeWithText("Rotate it, then tell the on-call.").assertIsDisplayed()
        see("task", "waits")
        rule.onNodeWithText("Nothing: no other task holds it.").assertIsDisplayed()
        see("task", "to 01JPH0NE0000000000000000K1")
        see("task", "history")
        rule.onNodeWithText("\u2066created\u2069 by \u2066planner\u2069", useUnmergedTree = true).assertExists()
        rule.onNodeWithTag("task").performScrollToNode(hasTestTag("to 01JPH0NE0000000000000000K1"))
        rule.onNodeWithTag("to 01JPH0NE0000000000000000K1").performClick()
        assertEquals(Place.Task("01JPH0NE0000000000000000K1"), desk.places.last())
    }

    @Test
    fun aGateOfTheOwnersLeadsToItsDecisionOnHomeAndDecidesNothing() {
        // Home's list has the vectors' gate; the task is that gate.
        server.base.things += Vectors.thing("gate")
        val id = "01MA0000000000000000000201"
        val gate = Golden.of("""{"who":"owner","what":"approve the window","decision":"Saturday or Sunday?","open":true}""")
        server.say("task", Golden.read("task").with("id", value = Json.Text(id)).with("kind", value = Json.Text("gate")).with("gate", value = gate)
            .with("item", value = Json.Text("gates:$id")))
        draw(Tab.Work, Place.Task(id))
        see("task", "gate")
        rule.onNodeWithText("Saturday or Sunday?").assertIsDisplayed()
        see("task", "decide gates:$id")
        rule.onNodeWithTag("decide gates:$id").performClick()
        assertEquals(Place.Decide("gates:$id"), desk.places.last())
        assertTrue(server.base.posted.isEmpty())
        rule.onNodeWithTag("work").assertDoesNotExist()
    }

    @Test
    fun aGateHomeDoesNotListHasNoWayToIt() {
        val gate = Golden.of("""{"who":"owner","what":"approve the window","open":true}""")
        server.say("task", Golden.read("task").with("gate", value = gate))
        draw(Tab.Work, Place.Task("01JPH0NE0000000000000000T2"))
        see("task", "gate")
        rule.onAllNodesWithText("Read and decide").assertCountEquals0()
        rule.onNodeWithTag("waiting").assertDoesNotExist()
        // The server says that it waits there, and the list this phone holds is another one.
        server.say("task", Golden.read("task").with("gate", value = gate).with("item", value = Json.Text("gates:01JPH0NE0000000000000000T2")))
        rule.onNodeWithTag("task").performScrollToNode(hasTestTag("refresh"))
        rule.onNodeWithTag("refresh").performClick()
        rule.waitForIdle()
        see("task", "waiting")
        rule.onAllNodesWithText("Read and decide").assertCountEquals0()
    }

    /** What leads to a decision is the id the server gives, and not that Home's list has something of the same task. */
    @Test
    fun theServerSaysWhatWaitsOnHome() {
        server.base.things += Vectors.thing("gate")
        val id = "01MA0000000000000000000201"
        val item = "gates:$id"
        server.say("plan", Golden.read("plan").with("columns", 0, "steps", 0, "id", value = Json.Text(id)).with("columns", 0, "steps", 0, "item", value = null))
        draw(Tab.Work, Place.Plan("example-ops", "ship-the-thing"))
        see("plan", "step $id")
        rule.onNodeWithTag("decide $item").assertDoesNotExist()
        // The question stands on the card, and not only what must happen.
        rule.onNodeWithText("Waits on you: \u2066Friday or Monday?\u2069", useUnmergedTree = true).assertExists()
        for ((address, tag, body) in listOf(
            Triple("plan", "plan", Golden.read("plan").with("columns", 0, "steps", 0, "item", value = Json.Text(item))),
            Triple("plans", "work", Golden.read("plans").with("plans", 0, "item", value = Json.Text(item))),
            Triple("tasks", "work", Golden.read("tasks").with("next", value = null).with("tasks", 0, "item", value = Json.Text(item))),
        )) {
            server.say(address, body)
            rule.runOnUiThread {
                desk.reads.dropAll()
                desk.places.clear()
                if (address == "plan") desk.places += Place.Plan("example-ops", "ship-the-thing")
                desk.reads.view = if (address == "tasks") View.Tasks else View.Plans
            }
            rule.waitForIdle()
            see(tag, "decide $item")
            rule.onNodeWithTag("decide $item").assertHeightIsAtLeast(48.dp).performClick()
            assertEquals(address, Place.Decide(item), desk.places.last())
        }
        assertTrue(server.base.posted.isEmpty())
    }

    @Test
    fun aHeldStepSaysWhetherItsClaimIsLiveAsTheServerDoes() {
        val held = { live: Boolean?, lease: String ->
            Golden.read("plan").with("columns", 0, "steps", 0, "holder", value = Golden.of("""{"id":"01JPH0NE0000000000000000S1","name":"cc/1a2b"}"""))
                .with("columns", 0, "steps", 0, "claim_live", value = live?.let(Json::Bool)).with("columns", 0, "steps", 0, "lease_expires_at", value = Json.Text(lease))
        }
        val live = "held by \u2066cc/1a2b\u2069, 9m left, holds 1"
        val lapsed = "was held by \u2066cc/1a2b\u2069, whose claim ran out, holds 1"
        draw()
        for ((body, words) in listOf(
            held(true, "2026-12-26T12:11:00Z") to live,
            // It was live when this was read, and an agent renews its claim: the phone's clock does not end it.
            held(true, "2026-12-26T11:00:00Z") to "held by \u2066cc/1a2b\u2069, holds 1",
            held(false, "2026-12-26T12:11:00Z") to lapsed,
            // A server of the release before does not say: the lease does.
            held(null, "2026-12-26T12:11:00Z") to live,
            held(null, "2026-12-26T11:00:00Z") to lapsed,
        )) {
            server.say("plan", body)
            rule.runOnUiThread {
                desk.reads.dropAll()
                desk.places.clear()
                desk.places += Place.Plan("example-ops", "ship-the-thing")
            }
            rule.waitForIdle()
            see("plan", "step 01JPH0NE0000000000000000G1")
            rule.onNodeWithText(words, useUnmergedTree = true).assertExists(words)
        }
    }

    @Test
    fun aTaskOfAnotherProjectSaysWhoseItIs() {
        val away = { project: String -> Golden.read("plan").with("columns", 1, "steps", 0, "blocked_by", 0, "project", value = Json.Text(project)) }
        draw()
        for ((project, words) in listOf("example-ops" to "", "example-site" to " (in \u2066example-site\u2069)", "global" to " (in the global scope)")) {
            server.say("plan", away(project))
            rule.runOnUiThread {
                desk.reads.dropAll()
                desk.places.clear()
                desk.places += Place.Plan("example-ops", "ship-the-thing")
            }
            rule.waitForIdle()
            see("plan", "step 01JPH0NE0000000000000000T2")
            rule.onNodeWithText("Needs \u2066Decide the cutover day\u2069$words", useUnmergedTree = true).assertExists()
        }
        server.say("task", Golden.read("task").with("blocks", 0, "project", value = Json.Text("global")))
        rule.runOnUiThread { desk.places += Place.Task("01JPH0NE0000000000000000T2") }
        rule.waitForIdle()
        see("task", "to 01JPH0NE0000000000000000K1")
        rule.onNodeWithText("\u2066open\u2069, in the global scope", useUnmergedTree = true).assertExists()
    }

    @Test
    fun aPlansNoteThatWasCutSaysSo() {
        server.say("plan", Golden.read("plan").with("body_cut", value = Json.Bool(true)))
        draw(Tab.Work, Place.Plan("example-ops", "ship-the-thing"))
        see("plan", "narrative cut")
    }

    @Test
    fun aCapturedPlanLeadsToItsApproval() {
        server.base.things += Vectors.thing("plan")
        server.say("plan", Golden.read("plan").with("plan", "can_approve", value = Json.Bool(true))
            .with("plan", "item", value = Json.Text("plan-approval:01MA0000000000000000000311")))
        draw(Tab.Work, Place.Plan("example-ops", "rate-limits"))
        rule.onNodeWithTag("decide plan-approval:01MA0000000000000000000311").performClick()
        assertEquals(Place.Decide("plan-approval:01MA0000000000000000000311"), desk.places.last())
        assertTrue(server.base.posted.isEmpty())
    }

    @Test
    fun theTasksAreListedByProject() {
        draw()
        rule.onNodeWithTag("see Tasks").performClick()
        rule.onNodeWithText("NEEDS YOU").assertIsDisplayed()
        rule.onNodeWithTag("scope").performClick()
        rule.onNodeWithTag("scope example-ops").performClick()
        rule.waitForIdle()
        assertEquals("tasks?limit=50&project=example-ops", server.asked.last { !it.contains("after") })
        rule.onNodeWithTag("see Shipped").performClick()
        rule.onNodeWithTag("see Month").performClick()
        rule.waitForIdle()
        assertEquals("plans?limit=50&project=example-ops&lens=shipped&window=30d", server.asked.last())
    }

    @Test
    fun aLockedProjectIsNamedAndOpensAsOnHome() {
        server.base.locked += "example-vault"
        val names = { texts(*server.base.opened.keys.toTypedArray()) }
        server.say("plans") {
            if (server.base.opened.isEmpty() && it["project"] == "example-vault") server.base.problem(403, "locked", ""","project":"example-vault"""") else {
                val body = Golden.read("plans").with("locked", value = if (server.base.opened.isEmpty()) texts("example-vault") else texts()).with("unlocked", value = names())
                Reply(200, Golden.write(body).toByteArray())
            }
        }
        draw()
        rule.onNodeWithTag("scope").performClick()
        rule.onNodeWithTag("scope example-vault").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("locked example-vault").assertIsDisplayed()
        rule.onNodeWithTag("plan ship-the-thing").assertDoesNotExist()
        rule.onNodeWithTag("unlock example-vault").assertIsEnabled().performClick()
        rule.waitForIdle()
        // Opened with the approver key, as from Home: the board is read again by itself.
        assertEquals(listOf("unlock/example-vault/begin", "unlock/example-vault"), server.base.posted.map { it.first })
        rule.onNodeWithTag("plan ship-the-thing").assertExists()
        rule.onNodeWithTag("locked example-vault").assertDoesNotExist()
        see("work", "unlocked")
        // And what was read is gone with the lock.
        rule.runOnUiThread { desk.shelf.dropLocked("example-vault") }
        server.base.opened.clear()
        rule.waitForIdle()
        rule.onNodeWithTag("plan ship-the-thing").assertDoesNotExist()
    }

    @Test
    fun aPlanThatLocksAgainLeavesTheProjectsNameAlone() {
        server.base.locked += "example-vault"
        server.base.opened["example-vault"] = "2026-12-26T15:00:00Z"
        server.say("plan", Golden.read("plan").with("plan", "project", value = Json.Text("example-vault")).with("unlocked", value = texts("example-vault")))
        desk.shelf.openedHere("example-vault")
        draw(Tab.Work, Place.Plan("example-vault", "ship-the-thing"))
        rule.onNodeWithTag("sentence").assertIsDisplayed()
        server.base.opened.clear()
        server.refuse("plan", 403, "locked")
        rule.runOnUiThread { desk.shelf.dropLocked("example-vault") }
        rule.waitForIdle()
        rule.onNodeWithTag("locked example-vault").assertIsDisplayed()
        assertEquals(listOf(Place.Shut("example-vault")), desk.places.toList())
        assertEquals(0, rule.onAllNodesWithText("ship", substring = true, ignoreCase = true, useUnmergedTree = true).fetchSemanticsNodes().size)
    }

    @Test
    fun withoutAConnectionTheBoardSaysFromWhenItIs() {
        draw()
        rule.onNodeWithTag("read-at").assertIsDisplayed()
        now += 4 * 60_000
        server.base.offline = true
        rule.onNodeWithTag("refresh").performClick()
        rule.mainClock.advanceTimeBy(16_000)
        rule.waitForIdle()
        rule.onNodeWithTag("stale").assertIsDisplayed()
        rule.onNodeWithText("No connection to the server. What is shown was read at", substring = true).assertIsDisplayed()
        rule.onNodeWithText(", 4m ago.", substring = true).assertIsDisplayed()
        rule.onNodeWithTag("plan ship-the-thing").assertExists()
    }

    @Test
    fun nothingReadIsAnErrorInOneSentenceAndAWayToTryAgain() {
        server.base.offline = true
        draw()
        rule.onNodeWithText("No connection to the server.").assertIsDisplayed()
        server.base.offline = false
        rule.onNodeWithTag("try-again").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("plan ship-the-thing").assertExists()
        server.say("plans", Golden.of("""{"plans":"none"}"""))
        rule.runOnUiThread { desk.reads.dropAll() }
        rule.waitForIdle()
        rule.onNodeWithText("The server answered in a form this app does not read.").assertIsDisplayed()
    }

    @Test
    fun aBoardWithNothingSaysSo() {
        server.say("plans", Golden.of("""{"plans":[],"counts":{},"projects":[],"locked":[],"unlocked":[]}"""))
        server.say("tasks", Golden.of("""{"tasks":[],"counts":{},"projects":[],"locked":[],"unlocked":[]}"""))
        draw()
        rule.onNodeWithText("No plan is open.").assertIsDisplayed()
        rule.onNodeWithTag("see Tasks").performClick()
        rule.onNodeWithText("No task waits outside a plan.").assertIsDisplayed()
        rule.onNodeWithTag("see Shipped").performClick()
        rule.onNodeWithText("Nothing shipped in the last 7 days.").assertIsDisplayed()
    }

    @Test
    fun theNextPageIsReadAtTheEndAndAMovedListSaysSo() {
        val rows = (1..60).map {
            Golden.of(
                """{"id":"01JPH0NE0000000000000${10_000 + it}","title":"Task $it","project":"example-ops","group":"ready","kind":"step","status":"open",
                "word":{"key":"ready","text":"ready"},"created":"2026-12-26T09:00:00Z","updated":"2026-12-26T10:00:00Z"}""",
            )
        }
        val page = { some: List<Json>, next: String ->
            Reply(200, Golden.write(Golden.read("tasks").with("tasks", value = Json.Arr(some)).with("next", value = Json.Text(next))).toByteArray())
        }
        server.say("tasks") {
            when (it["after"]) {
                null -> page(rows.take(20), "a")
                "a" -> page(rows.subList(20, 40), "b")
                else -> server.base.problem(410, "cursor")
            }
        }
        draw()
        rule.onNodeWithTag("see Tasks").performClick()
        rule.waitForIdle()
        assertFalse(server.asked.any { "after=a" in it })
        see("work", "task 01JPH0NE000000000000010020")
        rule.onNodeWithTag("work").performScrollToNode(hasTestTag("task 01JPH0NE000000000000010040"))
        see("work", "list-changed")
        rule.onNodeWithTag("read-anew").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("counts").assertIsDisplayed()
        rule.onNodeWithTag("list-changed").assertDoesNotExist()
    }

    @Test
    fun aHiddenCharacterInATitleIsWrittenOutAndAnOddIdDoesNotCopy() {
        val body = Golden.read("task").with("title", value = Json.Text("Rotate\u202e the key")).with("body", value = Json.Text("See [here](https://x.example/a)\n- one\u200b"))
            .with("id", value = Json.Text("01JPH0NE\nrm")).with("creator", "name", value = Json.Text("a planner"))
        server.say("task", body)
        draw(Tab.Work, Place.Task("01JPH0NE\nrm"))
        rule.onNodeWithText("Rotate<U+202E> the key").assertIsDisplayed()
        rule.onNodeWithText("01JPH0NE<U+000A>rm").assertIsDisplayed()
        rule.onNodeWithTag("copy 01JPH0NE\nrm").assertDoesNotExist()
        // A session by words is named, and copies by its id.
        rule.onNodeWithTag("copy 01JPH0NE0000000000000000S1").assertExists()
        see("task", "body 0")
        rule.onNodeWithText("See here (https://x.example/a)").assertIsDisplayed()
        rule.onNodeWithText("one<U+200B>").assertIsDisplayed()
        val links = SemanticsMatcher("has a link") { node -> node.config.getOrElseNullable(SemanticsProperties.Text) { null }.orEmpty().any { it.hasLinkAnnotations(0, it.length) } }
        assertEquals(0, rule.onAllNodes(links, useUnmergedTree = true).fetchSemanticsNodes().size)
    }

    @Test
    fun aLongTextFoldsAndSaysHowMuch() {
        server.say("task", Golden.read("task").with("body", value = Json.Text((1..60).joinToString("\n") { "line $it" })).with("body_cut", value = Json.Bool(true)))
        draw(Tab.Work, Place.Task("01JPH0NE0000000000000000T2"))
        see("task", "body fold")
        rule.onNodeWithText("Show all of it: ", substring = true).performClick()
        rule.waitForIdle()
        see("task", "body 2")
        see("task", "body cut")
        rule.onNodeWithTag("task").performScrollToNode(hasText("Fold it again"))
    }

    /** Every screen of the demo, all of it in view, in the biggest type. */
    @Test
    @Config(qualifiers = "w411dp-h6000dp-420dpi", fontScale = 2.0f)
    fun everyTargetIsAFingerWideInBigType() {
        val demo = Desk.demo()
        rule.runOnUiThread { rule.activity.setContent { PhoneFrame(Standing.NotPaired(), null, demo, true, null, {}, {}, {}) } }
        assertTargets(8)
        for (place in listOf(Place.ThisPhone, Place.Decide("held:01MA0000000000000000000301"), Place.Decide("access:01MA0000000000000000000101"))) {
            rule.runOnUiThread {
                demo.places.clear()
                demo.places += place
            }
            assertTargets(3)
        }
        rule.runOnUiThread {
            demo.places.clear()
            demo.tab = Tab.Work
        }
        for (view in View.entries) {
            rule.runOnUiThread { demo.reads.view = view }
            assertTargets(6)
        }
        rule.onNodeWithTag("scope").performClick()
        assertTargets(10)
        for (place in listOf(
            Place.Plan("example-ops", "storage"), Place.Plan("example-ops", "alerting-path"), Place.Plan("example-ops", "rate-limits"),
            Place.Task("01MA0000000000000000000201"), Place.Task("01MA0000000000000000000502"), Place.Shut("example-vault"),
        )) {
            rule.runOnUiThread {
                demo.places.clear()
                demo.places += place
            }
            assertTargets(5)
        }
        rule.runOnUiThread {
            demo.places.clear()
            demo.tab = Tab.Diary
        }
        assertTargets(15)
    }

    private fun assertTargets(some: Int) {
        rule.waitForIdle()
        val least = with(rule.density) { 47.5.dp.toPx() }
        val targets = rule.onAllNodes(SemanticsMatcher.keyIsDefined(SemanticsActions.OnClick), useUnmergedTree = true).fetchSemanticsNodes()
        assertTrue("${targets.size} targets", targets.size >= some)
        for (node in targets) {
            assertTrue("${node.config} is ${node.size}", node.size.height >= least && node.size.width >= least)
            // Something is said of it: a text, or a description.
            val said = node.config.contains(SemanticsProperties.ContentDescription) || node.config.contains(SemanticsProperties.Text) || node.children.isNotEmpty()
            assertTrue("${node.config}", said)
        }
    }

    private fun androidx.compose.ui.test.SemanticsNodeInteractionCollection.assertCountEquals0() = assertEquals(0, fetchSemanticsNodes().size)

    private fun <T> androidx.compose.ui.semantics.SemanticsConfiguration.getOrElseNullable(key: androidx.compose.ui.semantics.SemanticsPropertyKey<T>, other: () -> T?): T? =
        if (contains(key)) get(key) else other()
}
