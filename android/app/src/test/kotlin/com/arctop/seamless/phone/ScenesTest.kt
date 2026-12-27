package com.arctop.seamless.phone

import android.content.Intent
import android.os.Looper
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertTextContains
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.junit4.v2.createEmptyComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.test.core.app.ApplicationProvider
import com.arctop.seamless.phone.api.LinkApi
import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.link.Standing
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.time.Duration

/** The scenes of a debug build that show the Work tab and the Diary, as `--es demo` starts them. */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36])
class ScenesTest {
    @get:Rule(order = 0)
    internal val app = Launched()

    @get:Rule(order = 1)
    val rule = createEmptyComposeRule()

    private fun start(scene: String) = Intent(ApplicationProvider.getApplicationContext(), MainActivity::class.java).putExtra("demo", scene)

    private fun show(scene: String) {
        app.start(null, intent = start(scene))
        pass(100)
    }

    private fun pass(millis: Long) {
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(millis))
        rule.waitForIdle()
    }

    private fun press(list: String, tag: String) {
        rule.onNodeWithTag(list).performScrollToNode(hasTestTag(tag))
        rule.onNodeWithTag(tag).performClick()
        pass(100)
    }

    /** Whatever a scene is about, its two other tabs are a press away. */
    @Test
    fun everySceneWithAServerAnswersTheWorkTabAndTheDiary() = runBlocking {
        for (scene in listOf("home", "unlocked", "empty", "stale", "unread", "this-phone", "work", "diary", "batch", "item:gate")) {
            val link = checkNotNull(demoOf(start(scene))?.link)
            assertTrue(scene, link.standing.value is Standing.Paired)
            val api = LinkApi(link)
            assertEquals(scene, 2, api.plans(null, "", "", 50).rows.size)
            assertEquals(scene, "ship-the-thing", api.plan("example-ops", "ship-the-thing").row.plan)
            for (row in api.tasks(null, "", 50).rows) assertEquals(scene, row.title, api.task(row.id).title)
            assertTrue(scene, api.diary("").today)
            assertEquals(scene, "2026-12-24", api.diary("2026-12-24").day)
            for (ask in listOf<suspend () -> Any>({ api.plan("example-ops", "tidy-the-logs") }, { api.task("01JPH0NE0000000000000000K1") }, { api.diary("2026-12-27") })) {
                val refused = try {
                    ask()
                    null
                } catch (e: Refusal) {
                    e
                }
                assertEquals(scene, "not_found", refused?.reason)
            }
        }
    }

    @Test
    fun theWorkSceneLeadsFromTheBoardToADecision() {
        show("work")
        rule.onNodeWithTag("read-at").assertIsDisplayed()
        press("work", "plan ship-the-thing")
        press("plan", "decide gates:01MA0000000000000000000201")
        assertEquals(Place.Decide("gates:01MA0000000000000000000201"), app.activity().desk?.places?.last())
        rule.onNodeWithTag("decision").assertIsDisplayed()
    }

    @Test
    fun theLockedProjectOfTheWorkSceneOpens() {
        show("work")
        press("work", "locked example-finance")
        rule.onNodeWithTag("unlock example-finance").assertIsEnabled().performClick()
        pass(1_200)
        rule.onNodeWithTag("locked example-finance").assertDoesNotExist()
        rule.onNodeWithTag("work").performScrollToNode(hasTestTag("unlocked"))
    }

    @Test
    fun theDiarySceneTurnsItsDays() {
        show("diary")
        rule.onNodeWithTag("read-at").assertIsDisplayed()
        rule.onNodeWithTag("date").assertTextContains("26 December 2026")
        press("diary", "earlier")
        rule.onNodeWithTag("date").assertTextContains("25 December 2026")
        rule.onNodeWithTag("headline").assertIsDisplayed()
    }
}
