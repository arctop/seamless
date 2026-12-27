package com.arctop.seamless.phone

import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.Rect
import android.os.Looper
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.junit4.v2.createEmptyComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performScrollToNode
import androidx.test.core.app.ApplicationProvider
import org.junit.Assume.assumeTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File
import java.time.Duration

/**
 * Pictures of every screen and state, for looking at: no test of anything. It runs only when SCREENS_OUT names a
 * folder, and draws a debug build's scenes (made-up items over a server in memory) in both themes, on a small and a
 * large phone, and at the largest text.
 *
 *   SCREENS_OUT=<folder> ./gradlew :app:testFreeDebugUnitTest --tests '*Pictures*'
 *
 * It writes each screen as a whole page (pages/), the pages packed for reading (review/), each screen as a phone shows
 * it (phone/), and one sheet of all of those small (sheet.png).
 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36])
class Pictures {
    @get:Rule(order = 0)
    internal val app = Launched()

    @get:Rule(order = 1)
    val rule = createEmptyComposeRule()

    private val out: File? = System.getenv("SCREENS_OUT")?.takeIf { it.isNotEmpty() }?.let(::File)

    /** One scene: what a debug build is started with, and what is pressed before the picture. */
    private class Scene(val name: String, val demo: String, val fail: String = "", val press: List<String> = emptyList())

    private val lock = "access:01MA0000000000000000000101"
    private val held = "held:01MA0000000000000000000301"

    private fun scenes(): List<Scene> {
        val list = mutableListOf(
            Scene("home", "home"),
            Scene("home-unlocked", "unlocked"),
            Scene("home-empty", "empty"),
            Scene("home-offline", "offline"),
            Scene("home-not-live", "stale"),
            Scene("home-unread", "unread"),
            Scene("home-paused", "item:held-write", "paused", listOf("act release", "back")),
            Scene("home-server-does-not-know", "not-known"),
            Scene("home-certificate-renewed", "renewed"),
            Scene("home-needs-update", "needs-update"),
            Scene("work", "work"),
            Scene("diary", "diary"),
            Scene("this-phone", "this-phone"),
            Scene("this-phone-unpair", "this-phone", press = listOf("unpair")),
            Scene("not-paired", "not-paired"),
            Scene("not-paired-revoked", "revoked"),
            Scene("not-paired-key-ended", "key-ended"),
            Scene("not-paired-record", "record"),
            Scene("not-paired-no-keystore", "no-keystore"),
            Scene("certificate-changed", "certificate"),
            Scene("waiting", "waiting"),
            Scene("demo", "look"),
            Scene("demo-item", "look", press = listOf("row $held")),
            Scene("demo-done", "look", press = listOf("row $held", "act release")),
            Scene("batch", "batch"),
            Scene("review", "review"),
        )
        for (name in Scenes.names) list += Scene("item-$name", "item:$name")
        list += Scene("request-choice-made", "item:access-grant", press = listOf("access read-only"))
        list += Scene("conversation-chosen", "item:conversation", press = listOf("counterpart 01MA0000000000000000000002", "duration 2h", "release no"))
        list += Scene("decide-touch", "item:access-lock", "touch", listOf("act approve"))
        list += Scene("decide-done", "item:access-lock", "", listOf("act approve"))
        for (fail in listOf("cancel", "locked-out", "key-ended", "mismatch", "other-phone", "signature", "expired", "gone", "kept-out", "paused")) {
            list += Scene("decide-$fail", "item:access-lock", fail, listOf("act approve"))
        }
        list += Scene("decide-held", "item:gate", "held", listOf("act clear"))
        return list
    }

    private fun pass(millis: Long) {
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(millis))
        rule.waitForIdle()
    }

    /** Starts a scene and presses what it names. A press that finds nothing is left out: the picture shows what there is. */
    private fun show(scene: Scene) {
        val intent = Intent(ApplicationProvider.getApplicationContext(), MainActivity::class.java).putExtra("demo", scene.demo)
        if (scene.fail.isNotEmpty()) intent.putExtra("fail", scene.fail)
        app.start(null, intent = intent)
        pass(100)
        for (tag in scene.press) {
            try {
                if (tag.startsWith("row ")) {
                    rule.onNodeWithTag("home").performScrollToNode(hasTestTag(tag))
                    rule.onNodeWithTag(tag).performClick()
                } else if (rule.onAllNodesWithTag(tag, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()) {
                    val node = rule.onNodeWithTag(tag, useUnmergedTree = true)
                    try {
                        node.performScrollTo()
                    } catch (_: AssertionError) {
                        // Not in a scrolling page: it is in view as it is.
                    }
                    node.performClick()
                }
            } catch (e: AssertionError) {
                println("pictures: ${scene.name}: no $tag (${e.message?.lineSequence()?.firstOrNull()})")
            }
            pass(1_200)
        }
    }

    private fun save(bitmap: Bitmap, path: String) {
        val file = File(out, path)
        file.parentFile!!.mkdirs()
        file.outputStream().use { bitmap.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    /** Takes the longest band of empty rows out of a page drawn on a very tall screen, so that only what is drawn is left. */
    private fun squeeze(page: Bitmap): Bitmap {
        val w = page.width
        val h = page.height
        val px = IntArray(w * h)
        page.getPixels(px, 0, w, 0, 0, w, h)
        fun plain(y: Int): Boolean {
            val c = px[y * w]
            for (x in 1 until w) if (px[y * w + x] != c) return false
            return true
        }
        var best = 0
        var from = 0
        var start = -1
        for (y in 0..h) {
            val empty = y < h && plain(y) && (start < 0 || px[y * w] == px[start * w])
            if (empty) {
                if (start < 0) start = y
            } else if (start >= 0) {
                if (y - start > best) {
                    best = y - start
                    from = start
                }
                start = if (y < h && plain(y)) y else -1
            }
        }
        val keep = 24
        if (best < 4 * keep) return page
        val cut = Bitmap.createBitmap(w, h - best + keep, Bitmap.Config.ARGB_8888)
        val canvas = Canvas(cut)
        canvas.drawBitmap(page, Rect(0, 0, w, from + keep), Rect(0, 0, w, from + keep), null)
        canvas.drawBitmap(page, Rect(0, from + best, w, h), Rect(0, from + keep, w, cut.height), null)
        return cut
    }

    private val ink = Paint().apply {
        color = Color.BLACK
        textSize = 15f
        isAntiAlias = true
    }

    /** Packs labeled pictures left to right into sheets of [across], each as tall as its tallest. */
    private fun pack(pictures: List<Pair<String, Bitmap>>, across: Int, folder: String, prefix: String) {
        pictures.chunked(across).forEachIndexed { index, row ->
            val gap = 14
            val head = 22
            val width = row.sumOf { it.second.width + gap } + gap
            val height = row.maxOf { it.second.height } + head + gap
            val sheet = Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888)
            val canvas = Canvas(sheet)
            canvas.drawColor(Color.rgb(200, 200, 200))
            var x = gap
            for ((label, picture) in row) {
                canvas.drawText(label, x.toFloat(), 16f, ink)
                canvas.drawBitmap(picture, x.toFloat(), head.toFloat(), null)
                x += picture.width + gap
            }
            save(sheet, "$folder/$prefix-%02d.png".format(index + 1))
        }
    }

    private fun set(qualifiers: String, fontScale: Float) {
        RuntimeEnvironment.setQualifiers(qualifiers)
        RuntimeEnvironment.setFontScale(fontScale)
    }

    @Test
    fun everyScreenAsAWholePage() {
        assumeTrue("SCREENS_OUT names no folder", out != null)
        val only = System.getenv("SCREENS_ONLY").orEmpty()
        for (theme in listOf("light" to "notnight", "dark" to "night")) {
            val columns = mutableListOf<Pair<String, Bitmap>>()
            for (scene in scenes()) {
                if (only.isNotEmpty() && only !in scene.name) continue
                set("w360dp-h3000dp-${theme.second}-mdpi", 1f)
                show(scene)
                val page = squeeze(app.picture())
                save(page, "pages/${theme.first}/${scene.name}.png")
                // Cut for reading: pieces of one screen's height, side by side.
                val piece = 800
                var y = 0
                var part = 1
                while (y < page.height) {
                    val h = minOf(piece, page.height - y)
                    columns += (if (part == 1) scene.name else "${scene.name} ($part)") to Bitmap.createBitmap(page, 0, y, page.width, h)
                    y += h
                    part++
                }
            }
            pack(columns, 4, "review", theme.first)
        }
    }

    @Test
    fun theScreensThatHoldTheMostAsWholePagesOnASmallPhoneAtTheLargestText() {
        assumeTrue("SCREENS_OUT names no folder", out != null)
        val most = setOf(
            "home-unlocked", "this-phone", "this-phone-unpair", "waiting", "batch", "review", "item-access-grant", "item-gate",
            "item-warrant", "item-conversation", "item-held-write-hidden-character", "decide-mismatch", "demo-done", "not-paired-record",
        )
        val columns = mutableListOf<Pair<String, Bitmap>>()
        for (scene in scenes().filter { it.name in most }) {
            set("w320dp-h6000dp-notnight-mdpi", 2f)
            show(scene)
            val page = squeeze(app.picture())
            save(page, "pages/largest-text/${scene.name}.png")
            var y = 0
            var part = 1
            while (y < page.height) {
                val h = minOf(800, page.height - y)
                columns += (if (part == 1) scene.name else "${scene.name} ($part)") to Bitmap.createBitmap(page, 0, y, page.width, h)
                y += h
                part++
            }
        }
        pack(columns, 4, "review", "largest-text")
    }

    @Test
    fun everyScreenAsAPhoneShowsIt() {
        assumeTrue("SCREENS_OUT names no folder", out != null)
        val only = System.getenv("SCREENS_ONLY").orEmpty()
        val phones = listOf(
            Triple("small-light", "w320dp-h568dp-notnight-xhdpi", 1f),
            Triple("small-dark", "w320dp-h568dp-night-xhdpi", 1f),
            Triple("large-light", "w411dp-h891dp-notnight-xhdpi", 1f),
            Triple("large-dark", "w411dp-h891dp-night-xhdpi", 1f),
            Triple("small-largest-text", "w320dp-h568dp-notnight-xhdpi", 2f),
            Triple("large-largest-text-dark", "w411dp-h891dp-night-xhdpi", 2f),
        )
        val thumbs = mutableListOf<Pair<String, Bitmap>>()
        for (scene in scenes()) {
            if (only.isNotEmpty() && only !in scene.name) continue
            for ((name, qualifiers, scale) in phones) {
                set(qualifiers, scale)
                show(scene)
                val shot = app.picture()
                save(shot, "phone/$name/${scene.name}.png")
                val width = 150
                val small = Bitmap.createScaledBitmap(shot, width, shot.height * width / shot.width, true)
                thumbs += (if (name == "small-light") scene.name else name.removePrefix("small-").removePrefix("large-")) to small
            }
        }
        // One sheet: a row for each scene, its six phones side by side, two scenes across.
        val gap = 10
        val head = 20
        val cell = 150 + gap
        val across = 12
        val tall = thumbs.maxOf { it.second.height } + head + gap
        val rows = (thumbs.size + across - 1) / across
        val sheet = Bitmap.createBitmap(across * cell + gap, rows * tall + gap, Bitmap.Config.ARGB_8888)
        val canvas = Canvas(sheet)
        canvas.drawColor(Color.rgb(210, 210, 210))
        val small = Paint(ink).apply { textSize = 12f }
        thumbs.forEachIndexed { i, (label, picture) ->
            val x = gap + (i % across) * cell
            val y = gap + (i / across) * tall
            canvas.drawText(label.take(24), x.toFloat(), y + 12f, small)
            canvas.drawBitmap(picture, x.toFloat(), (y + head).toFloat(), null)
        }
        save(sheet, "sheet.png")
    }
}
