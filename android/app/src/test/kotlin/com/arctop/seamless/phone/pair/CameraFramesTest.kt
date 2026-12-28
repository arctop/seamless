package com.arctop.seamless.phone.pair

import android.content.Context
import android.graphics.ImageFormat
import android.hardware.camera2.CameraCharacteristics
import android.hardware.camera2.CameraDevice
import android.hardware.camera2.CameraManager
import android.os.HandlerThread
import android.os.Looper
import android.util.Size
import android.view.Surface
import androidx.test.core.app.ApplicationProvider
import java.io.Closeable
import java.nio.ByteBuffer
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.math.abs
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowCameraCharacteristics
import org.robolectric.shadows.ShadowCameraManager
import org.robolectric.shadows.StreamConfigurationMapBuilder
import org.robolectric.util.ReflectionHelpers

/** The threads the scanner starts, by the names it gives them: the ones that still run. */
internal fun scannerThreads(): List<HandlerThread> =
    Thread.getAllStackTraces().keys.filterIsInstance<HandlerThread>().filter { it.isAlive && (it.name == "scanner" || it.name == "scanner-read") }

/** The camera Android's stand-in opened last, and whether it was closed since. */
internal fun lastCamera(): CameraDevice? = ReflectionHelpers.getStaticField(ShadowCameraManager::class.java, "lastDevice")

internal fun CameraDevice.isClosed(): Boolean = try {
    createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW)
    false
} catch (_: IllegalStateException) {
    true
}

/** A camera for Android's stand-in: where it looks, how its sensor is turned, and the frames it sends to an app and to the screen. */
internal fun CameraManager.put(id: String, vararg sizes: Pair<Int, Int>, facing: Int = CameraCharacteristics.LENS_FACING_BACK, turn: Int = 90) {
    val traits = ShadowCameraCharacteristics.newCameraCharacteristics()
    val streams = StreamConfigurationMapBuilder.newBuilder()
    for ((width, height) in sizes) {
        streams.addOutputSize(ImageFormat.YUV_420_888, Size(width, height))
        streams.addOutputSize(Size(width, height))
    }
    shadowOf(traits).apply {
        set(CameraCharacteristics.LENS_FACING, facing)
        set(CameraCharacteristics.SENSOR_ORIENTATION, turn)
        set(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP, streams.build())
    }
    shadowOf(this).addCamera(id, traits)
}

/**
 * What stands between the camera and the decoder, on the JVM: the frame that is asked for, how its brightness is
 * copied, how the picture is turned for the screen, and the order in which the camera, its frames and its threads
 * are started and let go. Android's camera is Robolectric's stand-in: it opens, shows, is taken away and closes, and
 * sends no frames. Frames from a camera are the test on a phone (androidTest's OnDeviceTest).
 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [36], qualifiers = "w360dp-h640dp-xxhdpi")
class CameraFramesTest {
    private val context: Context = ApplicationProvider.getApplicationContext()
    private val manager = context.getSystemService(CameraManager::class.java)
    private val main = shadowOf(Looper.getMainLooper())
    private val seen = CopyOnWriteArrayList<Sight>()
    private val read = CopyOnWriteArrayList<String>()

    /** What a test started. A test that fails half-way leaves it open, and the next test would find its threads. */
    private val started = mutableListOf<Closeable>()

    /** Every test ends with the scanner's threads ended: once it is closed, nothing of the camera's outlives its use. */
    @After
    fun noThreadIsLeft() {
        started.forEach { it.close() }
        until("the scanner's threads end") { scannerThreads().isEmpty() }
    }

    /** Looks every two milliseconds, for ten seconds. (The clock a test reads is not the wall's: the looks are counted.) */
    private fun until(what: String, done: () -> Boolean) {
        repeat(5_000) {
            main.idle()
            if (done()) return
            Thread.sleep(2)
        }
        throw AssertionError("never: $what")
    }

    private fun looper(name: String): Looper = scannerThreads().single { it.name == name }.looper

    @Test
    fun theLargestFrameThatEveryCameraSendsToTheScreenToo() {
        val phone = listOf(4032 to 3024, 1920 to 1440, 1920 to 1080, 1440 to 1080, 1280 to 720, 640 to 480)
        assertEquals(1440 to 1080, frameSize(phone))
        assertEquals("the emulator's", 1280 to 960, frameSize(listOf(320 to 240, 640 to 480, 1280 to 720, 1280 to 960)))
        assertEquals("no 4 to 3 within the bound", 1920 to 1080, frameSize(listOf(4000 to 3000, 1920 to 1080, 1280 to 720)))
        assertEquals("a small screen", 960 to 720, frameSize(phone + (960 to 720), frameBound(1280, 720)))
        assertEquals(1280 to 720, frameBound(1280, 720))
        assertEquals(1920 to 1080, frameBound(3120, 1440))
        assertEquals("all beyond the bound: the smallest", 2560 to 1440, frameSize(listOf(4032 to 3024, 2560 to 1440)))
        assertNull(frameSize(emptyList()))
    }

    @Test
    fun aFramesBrightnessIsCopiedRowByRowWhateverTheRowsLength() {
        val (width, height, stride) = Triple(5, 3, 8)
        // Rows of eight, of which five are the picture's; the last row ends with the picture.
        val buffer = ByteArray(2 + stride * (height - 1) + width) { (it - 2).toByte() }
        val into = ByteArray(width * height + 1) { 99 }
        assertTrue(brightness(ByteBuffer.wrap(buffer, 2, buffer.size - 2), stride, width, height, into))
        assertArrayEquals(byteArrayOf(0, 1, 2, 3, 4, 8, 9, 10, 11, 12, 16, 17, 18, 19, 20, 99), into)
        // A buffer that does not hold the picture, or an array that does not, is no frame.
        assertFalse("a byte short", brightness(ByteBuffer.wrap(buffer, 3, buffer.size - 3), stride, width, height, into))
        assertFalse("rows shorter than the picture", brightness(ByteBuffer.wrap(buffer), width - 1, width, height, into))
        assertFalse("nowhere to put it", brightness(ByteBuffer.wrap(buffer), stride, width, height, ByteArray(width * height - 1)))
        assertFalse(brightness(ByteBuffer.wrap(buffer), stride, 0, height, into))
        assertFalse(brightness(ByteBuffer.wrap(buffer), stride, width, -1, into))
    }

    /** Whatever the sensor's turn, the screen's turn and the view's shape: upright, not stretched, the view filled. */
    @Test
    fun thePictureIsDrawnUprightUnstretchedAndFillsTheView() {
        val emulators = Sight.Picture(1280, 960, 90)
        assertEquals(0.75f, emulators.shape(Surface.ROTATION_0), 1e-6f)
        assertEquals(4f / 3, emulators.shape(Surface.ROTATION_90), 1e-6f)
        assertEquals(Fit(1f, 1f, 0f), fit(1080, 1440, emulators, Surface.ROTATION_0))
        assertEquals(Fit(0.75f, 4f / 3, -90f), fit(1440, 1080, emulators, Surface.ROTATION_90))
        for (turn in listOf(0, 90, 180, 270)) for (rotation in 0..3) for ((viewWidth, viewHeight) in listOf(1080 to 1440, 1440 to 1080, 1000 to 1000, 2000 to 300)) {
            val picture = Sight.Picture(1280, 720, turn)
            val fit = fit(viewWidth, viewHeight, picture, rotation)
            val what = "sensor $turn, screen $rotation, view ${viewWidth}x$viewHeight"
            assertEquals(what, -90f * rotation, fit.degrees, 0f)
            // What the view draws, after the scale and the turn.
            val side = rotation % 2 == 1
            val width = if (side) fit.scaleY * viewHeight else fit.scaleX * viewWidth
            val height = if (side) fit.scaleX * viewWidth else fit.scaleY * viewHeight
            assertEquals("$what: its shape", picture.shape(rotation), width / height, 1e-3f)
            assertTrue("$what: the view is filled", width >= viewWidth - 0.5f && height >= viewHeight - 0.5f)
            assertTrue("$what: and no more is cut off than must be", minOf(abs(width - viewWidth), abs(height - viewHeight)) < 0.5f)
        }
    }

    /** One frame of [width] by [height] in rows of [stride], every pixel as bright as [shade]. */
    private fun frame(shade: Int, width: Int = 4, height: Int = 3, stride: Int = 6): ByteBuffer =
        ByteBuffer.wrap(ByteArray(stride * height) { shade.toByte() })

    private fun Reading.settled() {
        shadowOf(looper("scanner-read")).idle()
        main.idle()
    }

    @Test
    fun aCodeThatStaysBeforeTheLensIsSaidOnceAndAnotherOneAfterIt() {
        val says = mutableMapOf(1 to "one", 2 to "two")
        val reading = reading { luma, width, height -> says[luma[0].toInt()].also { assertEquals(12, width * height) } }
        for (shade in listOf(1, 1, 0, 1, 2, 2, 1)) {
            reading.frame(frame(shade), 6, 4, 3)
            reading.settled()
        }
        assertEquals(listOf("one", "two", "one"), read)
        reading.close()
    }

    @Test
    fun aFrameThatComesWhileOneIsReadIsLetGoAndTheCameraDoesNotWait() {
        val entered = CountDownLatch(1)
        val go = CountDownLatch(1)
        val decoded = CopyOnWriteArrayList<Int>()
        val reading = reading { luma, _, _ ->
            entered.countDown()
            go.await(5, TimeUnit.SECONDS)
            // The frame it was given is the one it still holds: the next one did not write over it.
            decoded += luma[0].toInt()
            "code ${luma[0]}"
        }
        reading.frame(frame(1), 6, 4, 3)
        assertTrue(entered.await(20, TimeUnit.SECONDS))
        reading.frame(frame(2), 6, 4, 3)
        reading.frame(frame(3), 6, 4, 3)
        go.countDown()
        reading.settled()
        assertEquals(listOf(1), decoded)
        // A buffer that holds no such picture is let go as well, and the frame after it is read.
        reading.frame(ByteBuffer.wrap(ByteArray(5)), 6, 4, 3)
        reading.frame(frame(4), 6, 4, 3)
        reading.settled()
        assertEquals(listOf(1, 4), decoded)
        assertEquals(listOf("code 1", "code 4"), read)
        reading.close()
    }

    @Test
    fun whatIsReadAfterTheEndIsHandedToNobody() {
        val entered = CountDownLatch(1)
        val go = CountDownLatch(1)
        var decodes = 0
        val reading = reading { _, _, _ ->
            decodes++
            entered.countDown()
            go.await(5, TimeUnit.SECONDS)
            "read too late"
        }
        reading.frame(frame(1), 6, 4, 3)
        assertTrue(entered.await(20, TimeUnit.SECONDS))
        reading.close()
        go.countDown()
        until("the reading thread ends") { scannerThreads().isEmpty() }
        reading.frame(frame(2), 6, 4, 3)
        main.idle()
        assertEquals(emptyList<String>(), read)
        assertEquals(1, decodes)
    }

    private fun frames() = CameraFrames(context, { _, _, _ -> null }, seen::add, read::add).also { started += it }

    private fun reading(decoder: Decoder) = Reading(decoder, read::add).also { started += it }

    @Test
    fun theCameraOnTheBackIsOpenedForTheFrameThePhoneShowsAndLetGoOnClose() {
        manager.put("0", 640 to 480, facing = CameraCharacteristics.LENS_FACING_FRONT, turn = 270)
        manager.put("1", 4032 to 3024, 1920 to 1080, 1440 to 1080, 640 to 480)
        val frames = frames()
        frames.start(null)
        until("the camera says what it sends") { seen.isNotEmpty() }
        until("the camera is open") { lastCamera() != null }
        assertEquals(listOf<Sight>(Sight.Picture(1440, 1080, 90)), seen)
        val camera = lastCamera()!!
        assertEquals("1", camera.id)
        assertFalse(camera.isClosed())
        var told = 0
        frames.close { told++ }
        until("the one who closed it is told") { told == 1 }
        assertTrue(camera.isClosed())
        until("its threads end") { scannerThreads().isEmpty() }
        assertEquals("nothing more was said", 1, seen.size)
    }

    @Test
    fun aCameraThatIsTakenAwaySaysSoAndIsLetGo() {
        manager.put("0", 1280 to 960)
        val frames = frames()
        frames.start(null)
        until("the camera is open") { lastCamera() != null && seen.isNotEmpty() }
        shadowOf(looper("scanner")).idle()
        val camera = lastCamera()!!
        shadowOf(manager).triggerDisconnect()
        until("the screen is told") { seen.size == 2 }
        assertEquals(listOf(Sight.Picture(1280, 960, 90), Sight.Blind.Taken), seen)
        until("the camera is closed") { camera.isClosed() }
        assertEquals("the thread waits for the close", 1, scannerThreads().count { it.name == "scanner" })
        frames.close()
    }

    @Test
    fun aPhoneWithoutACameraOrWithoutAFrameSaysSo() {
        val none = frames()
        none.start(null)
        until("the screen is told") { seen.isNotEmpty() }
        assertEquals(listOf<Sight>(Sight.Blind.NoCamera), seen)
        none.close()
        until("its threads end") { scannerThreads().isEmpty() }

        seen.clear()
        manager.put("0")
        val frameless = frames()
        frameless.start(null)
        until("the screen is told") { seen.isNotEmpty() }
        assertEquals(listOf<Sight>(Sight.Blind.NoCamera), seen)
        assertNull("it was never opened", lastCamera())
        frameless.close()
    }

    /** The camera arrives on the scanner's thread; the close may come first, from the main thread. */
    @Test
    fun aCameraClosedWhileAndroidStillOpensItIsClosedWhenItArrivesAndNothingIsSaid() {
        manager.put("0", 1280 to 960)
        val frames = frames()
        val scanner = shadowOf(looper("scanner"))
        scanner.pause()
        frames.start(null)
        // Android is asked for the camera; its answer waits in line.
        scanner.runOneTask()
        val camera = lastCamera()!!
        assertFalse(camera.isClosed())
        var told = 0
        frames.close { told++ }
        scanner.unPause()
        until("the one who closed it is told") { told == 1 }
        assertTrue(camera.isClosed())
        assertEquals("nothing is said after the close, not even what was on its way", emptyList<Sight>(), seen)
    }

    @Test
    fun aCameraClosedBeforeItWasEverStartedOpensNothing() {
        manager.put("0", 1280 to 960)
        val frames = frames()
        var told = 0
        frames.close { told++ }
        frames.start(null)
        until("the one who closed it is told") { told == 1 }
        until("its threads end") { scannerThreads().isEmpty() }
        assertNull(lastCamera())
        assertEquals(emptyList<Sight>(), seen)
    }

    /** Whoever closes it waits for the word that it let go, to give up what it drew on: the word always comes. */
    @Test
    fun everyoneWhoClosesItIsToldThatItHasLetGo() {
        val frames = frames()
        val scanner = shadowOf(looper("scanner"))
        scanner.pause()
        var told = 0
        // Both stand in line before the first is heard.
        frames.close { told++ }
        frames.close { told++ }
        scanner.unPause()
        until("both are told") { told == 2 }
        until("its threads end") { scannerThreads().isEmpty() }
        // And one that comes after the thread's end.
        frames.close { told++ }
        until("the late one is told") { told == 3 }
    }
}
