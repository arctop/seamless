package com.arctop.seamless.phone

import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.junit4.v2.createEmptyComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import com.arctop.seamless.phone.Vectors.text
import com.arctop.seamless.phone.core.Base64Url
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/**
 * The access request, from the list to the signature, on the screens themselves: a touch on its row, the choices, one
 * press, the prompt, and what the server was sent. The server is in memory and the key is the vectors' test key.
 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36])
class RequestScreenTest {
    @get:Rule(order = 0)
    internal val app = Launched()

    @get:Rule(order = 1)
    val rule = createEmptyComposeRule()

    @Test
    fun aRequestIsApprovedFromItsScreenWithTheVectorsMessage() {
        // The grant offers a choice of access: the vector chooses read only, for this session.
        val case = Vectors.decision("approve-access-grant-read-only")
        val server = Vectors.serverFor(case)
        val approver = TestApprover()
        app.start(server, approver)
        val id = case.ids.single()

        rule.onNodeWithTag("row $id").assertIsDisplayed().performClick()
        rule.onNodeWithTag("signed").assertIsDisplayed()
        // The access is the owner's to choose: until then Approve cannot be pressed, and Deny can.
        rule.onNodeWithTag("act approve").performScrollTo().assertIsNotEnabled()
        rule.onNodeWithTag("act deny").performScrollTo().assertIsEnabled()
        assertTrue(approver.asked.isEmpty())
        rule.onNodeWithTag("access read-only").performScrollTo().performClick()
        rule.onNodeWithTag("act approve").performScrollTo().assertIsEnabled().performClick()
        rule.waitForIdle()

        // One prompt, over the bytes the server's own tests sign for this decision; and that signature was sent.
        assertArrayEquals(case.message, approver.asked.single().message)
        val sent = server.posted.single { it.first == "decide" }.second
        val body = com.arctop.seamless.phone.core.Json.parse(sent.toByteArray())
        assertTrue(Vectors.verifies(case.message, Base64Url.decode(body.text("signature"))))
        assertEquals(case.members.text("ticket"), body.text("ticket"))
        rule.onNodeWithTag("done").performScrollTo().assertIsDisplayed()
    }
}
