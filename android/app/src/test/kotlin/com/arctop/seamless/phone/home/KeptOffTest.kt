package com.arctop.seamless.phone.home

import android.Manifest
import android.content.pm.PackageManager
import androidx.activity.compose.setContent
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import com.arctop.seamless.phone.Bench
import com.arctop.seamless.phone.Installed
import com.arctop.seamless.phone.Vectors
import com.arctop.seamless.phone.api.LinkApi
import com.arctop.seamless.phone.api.OwnerApi
import com.arctop.seamless.phone.api.Queue
import com.arctop.seamless.phone.pair.PairActivity
import com.arctop.seamless.phone.ui.PhoneTheme
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

/** Android 17 keeps an app off the phone's own network until the owner allows it: Home says so where that is why nothing came. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [36])
class KeptOffTest {
    @get:Rule(order = 0)
    internal val installed = Installed()

    @get:Rule(order = 1)
    val rule = createAndroidComposeRule<PairActivity>()

    private val bench = Bench(Vectors.server("gate"))
    private var keptOff = true

    private fun show(desk: Desk = bench.desk) {
        rule.runOnUiThread { rule.activity.setContent { PhoneTheme { HomeScreen(desk, bench.now, keptOff = { keptOff }) } } }
        rule.waitForIdle()
    }

    @Test
    fun aListThatCannotBeReadSaysThatAndroidKeepsTheAppOffTheNetworkAndAsksForIt() {
        bench.server.offline = true
        runBlocking { bench.desk.shelf.refresh() }
        show()
        rule.onNodeWithTag("failed").assertExists()
        rule.onNodeWithTag("kept-off").assertExists()

        bench.server.offline = false
        allow()
        // Allowed: the list was read again, and nothing is said of the network any more.
        rule.onNodeWithTag("kept-off").assertDoesNotExist()
        rule.onNodeWithTag("row " + bench.server.things.single().item.id).assertExists()
    }

    @Test
    fun theListIsReadAgainAlsoWhenTheServerAnswersAfterTheNoticeIsGone() {
        val answer = CompletableDeferred<Unit>()
        val slow = object : OwnerApi by LinkApi(bench.server) {
            override suspend fun queue(): Queue {
                if (!bench.server.offline) answer.await()
                return LinkApi(bench.server).queue()
            }
        }
        val desk = Desk.paired(bench.server, bench.approver, slow, { bench.now }, CoroutineScope(Dispatchers.Unconfined))
        bench.server.offline = true
        runBlocking { desk.shelf.refresh() }
        show(desk)

        bench.server.offline = false
        allow()
        rule.onNodeWithTag("kept-off").assertDoesNotExist()
        rule.runOnUiThread { answer.complete(Unit) }
        rule.waitForIdle()
        rule.onNodeWithTag("row " + bench.server.things.single().item.id).assertExists()
    }

    /** Presses the button and gives Android's yes. */
    private fun allow() {
        rule.onNodeWithTag("allow-network").performClick()
        rule.waitForIdle()
        val question = shadowOf(rule.activity).lastRequestedPermission
        assertEquals(listOf(Manifest.permission.ACCESS_LOCAL_NETWORK), question.requestedPermissions.toList())
        keptOff = false
        @Suppress("DEPRECATION")
        rule.runOnUiThread {
            rule.activity.onRequestPermissionsResult(question.requestCode, question.requestedPermissions, intArrayOf(PackageManager.PERMISSION_GRANTED))
        }
        rule.waitForIdle()
    }

    @Test
    fun nothingIsSaidWhereTheNetworkIsAllowedOrTheListWasRead() {
        keptOff = false
        bench.server.offline = true
        runBlocking { bench.desk.shelf.refresh() }
        show()
        rule.onNodeWithTag("failed").assertExists()
        rule.onNodeWithTag("kept-off").assertDoesNotExist()

        keptOff = true
        bench.server.offline = false
        runBlocking { bench.desk.shelf.refresh() }
        show()
        rule.onNodeWithTag("kept-off").assertDoesNotExist()
    }
}
