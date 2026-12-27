package com.arctop.seamless.phone

import android.graphics.Bitmap
import android.graphics.Canvas
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** The screen as it is drawn, in both themes: this runs on the JVM, with no phone and no emulator. */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36])
class NotPairedScreenTest {
    @get:Rule(order = 0)
    internal val installed = Installed()

    @get:Rule(order = 1)
    val rule = createAndroidComposeRule<MainActivity>()

    /** The color of the page beside the panel. */
    private fun page(): Int {
        val view = rule.activity.window.decorView
        val drawn = Bitmap.createBitmap(view.width, view.height, Bitmap.Config.ARGB_8888)
        rule.runOnUiThread { view.draw(Canvas(drawn)) }
        return drawn.getPixel(2, view.height / 2)
    }

    private fun assertSaysNotPaired() {
        rule.onNodeWithText("Not paired").assertIsDisplayed()
        rule.onNodeWithText(rule.activity.getString(R.string.not_paired_text)).assertIsDisplayed()
    }

    @Test
    @Config(qualifiers = "notnight")
    fun saysThatThisPhoneIsNotPaired() {
        assertSaysNotPaired()
        assertEquals("#fff4f2ec", "#%08x".format(page()))
    }

    @Test
    @Config(qualifiers = "night")
    fun saysSoAtNightInTheNightsColors() {
        assertSaysNotPaired()
        assertEquals("#ff07080e", "#%08x".format(page()))
    }
}
