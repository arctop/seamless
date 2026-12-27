package com.arctop.seamless.phone.diary

import android.content.ClipboardManager
import androidx.activity.compose.setContent
import androidx.compose.ui.test.assertHeightIsAtLeast
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertTextContains
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeLeft
import androidx.compose.ui.test.swipeRight
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.Installed
import com.arctop.seamless.phone.MainActivity
import com.arctop.seamless.phone.TestApprover
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.PhoneFrame
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Tab
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.work.Golden
import com.arctop.seamless.phone.work.Golden.texts
import com.arctop.seamless.phone.work.Golden.with
import com.arctop.seamless.phone.work.WorkServer
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.time.Instant
import java.time.LocalDate

/** The Diary as it is drawn, and the way from day to day. */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36], qualifiers = "w411dp-h891dp-420dpi")
class DiaryScreenTest {
    @get:Rule(order = 0)
    internal val installed = Installed()

    @get:Rule(order = 1)
    val rule = createAndroidComposeRule<MainActivity>()

    private val server = WorkServer()
    private val desk = Desk.paired(server, TestApprover(), clock = { Instant.parse("2026-12-26T12:01:30Z").toEpochMilli() })
    private var today = "2026-12-26"

    private fun answer(day: LocalDate): Json {
        val golden = Golden.read("diary").with("day", value = Json.Text(day.toString())).with("earlier", value = Json.Text(day.minusDays(1).toString()))
        return if (day.toString() == today) golden.with("today", value = Json.Bool(true)).with("later", value = null) else
            golden.with("later", value = Json.Text(day.plusDays(1).toString()))
    }

    private fun draw() {
        server.say("diary") { Reply(200, Golden.write(answer(LocalDate.parse(it["day"] ?: today))).toByteArray()) }
        show()
    }

    private fun show() {
        desk.tab = Tab.Diary
        rule.runOnUiThread { rule.activity.setContent { PhoneFrame(server.standing.value, desk, null, true, null, {}, {}, {}) } }
        rule.waitForIdle()
    }

    private fun see(tag: String) = rule.onNodeWithTag("diary").performScrollToNode(hasTestTag(tag))

    @Test
    fun aDayIsAsTheServerTellsIt() {
        draw()
        rule.onNodeWithTag("date").assertTextContains("26 December 2026")
        rule.onNodeWithText("SATURDAY").assertIsDisplayed()
        rule.onNodeWithText("today, so far").assertIsDisplayed()
        rule.onNodeWithTag("headline").assertTextContains("One step of ship-the-thing closed.")
        see("figures")
        rule.onNodeWithTag("facts").assertTextContains("1 task closed, 1 item kept, 1 project.")
        see("moved 01JPH0NE0000000000000000T2")
        see("moments")
        rule.onNodeWithText("ran the wrong target once").assertIsDisplayed()
        see("locked example-finance")
        // Its links lead to the Work tab's pages, inside this tab.
        see("moved 01JPH0NE0000000000000000T2")
        rule.onNodeWithTag("moved 01JPH0NE0000000000000000T2").performClick()
        assertEquals(Place.Task("01JPH0NE0000000000000000T2"), desk.places.single())
    }

    @Test
    fun whatWasKeptCopiesByItsId() {
        draw()
        see("kept")
        rule.onNodeWithTag("diary").performScrollToNode(hasTestTag("kept"))
        rule.onAllNodesWithTagLast("copy 01JPH0NE0000000000000000M1").assertHeightIsAtLeast(48.dp).performClick()
        val clip = rule.activity.getSystemService(ClipboardManager::class.java).primaryClip
        assertEquals("01JPH0NE0000000000000000M1", clip?.getItemAt(0)?.text?.toString())
    }

    @Test
    fun theTwoControlsTurnTheDayAndNeverPastToday() {
        draw()
        rule.onNodeWithTag("later").assertIsNotEnabled()
        rule.onNodeWithTag("earlier").assertHeightIsAtLeast(48.dp).performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("date").assertTextContains("25 December 2026")
        rule.onNodeWithTag("earlier").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("later").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("later").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("date").assertTextContains("26 December 2026")
        rule.onNodeWithTag("later").assertIsNotEnabled()
        assertEquals(
            listOf("diary", "diary?day=2026-12-25", "diary?day=2026-12-24", "diary?day=2026-12-25", "diary?day=2026-12-26"),
            server.asked,
        )
    }

    @Test
    fun aSwipeTurnsTheDayAndNeverPastToday() {
        draw()
        rule.onNodeWithTag("diary").performTouchInput { swipeLeft() }
        rule.waitForIdle()
        rule.onNodeWithTag("date").assertTextContains("26 December 2026")
        rule.onNodeWithTag("diary").performTouchInput { swipeRight() }
        rule.waitForIdle()
        rule.onNodeWithTag("date").assertTextContains("25 December 2026")
        rule.onNodeWithTag("diary").performTouchInput { swipeLeft() }
        rule.waitForIdle()
        rule.onNodeWithTag("date").assertTextContains("26 December 2026")
        // A little to the side turns nothing.
        rule.onNodeWithTag("diary").performTouchInput { swipeRight(startX = centerX, endX = centerX + 60f) }
        rule.waitForIdle()
        rule.onNodeWithTag("date").assertTextContains("26 December 2026")
        assertEquals(listOf("diary", "diary?day=2026-12-25", "diary?day=2026-12-26"), server.asked)
    }

    @Test
    fun withoutAConnectionTheOtherDaysAreStillNamed() {
        draw()
        server.base.offline = true
        rule.onNodeWithTag("earlier").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("date").assertTextContains("25 December 2026")
        rule.onNodeWithText("No connection to the server.").assertIsDisplayed()
        rule.onNodeWithTag("later").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("later").assertIsNotEnabled()
        server.base.offline = false
        rule.onNodeWithTag("to-today").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("headline").assertIsDisplayed()
    }

    @Test
    fun aDiaryThatIsOffSaysSoInOneSentence() {
        server.refuse("diary", 404, "feature_off")
        show()
        rule.onNodeWithText("The Diary is off on this server.").assertIsDisplayed()
        rule.onNodeWithTag("try-again").assertDoesNotExist()
        rule.onNodeWithTag("later").assertIsNotEnabled()
        rule.onNodeWithTag("earlier").assertIsNotEnabled()
    }

    @Test
    fun aQuietDaySaysSo() {
        val none = Golden.of("[]")
        val zero = Golden.of("""{"busy_seconds":0,"agent_minutes":0,"tokens":0}""")
        server.say(
            "diary",
            listOf("spotlight", "also", "kept", "moments", "agents", "projects").fold(answer(LocalDate.parse(today))) { day, name -> day.with(name, value = none) }
                .with("use", value = zero).with("locked", value = texts()),
        )
        show()
        rule.onNodeWithText("A quiet day.").assertIsDisplayed()
        rule.onNodeWithText("No session, task or item was recorded yet.").assertIsDisplayed()
    }

    private fun androidx.compose.ui.test.junit4.ComposeTestRule.onAllNodesWithTagLast(tag: String) =
        onAllNodes(hasTestTag(tag)).let { it[it.fetchSemanticsNodes().size - 1] }
}
