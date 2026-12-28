package com.arctop.seamless.phone.pair

import android.annotation.SuppressLint
import android.content.Context
import android.graphics.ImageFormat
import android.graphics.SurfaceTexture
import android.hardware.camera2.CameraAccessException
import android.hardware.camera2.CameraCaptureSession
import android.hardware.camera2.CameraCharacteristics
import android.hardware.camera2.CameraDevice
import android.hardware.camera2.CameraManager
import android.hardware.camera2.CaptureRequest
import android.hardware.camera2.params.OutputConfiguration
import android.hardware.camera2.params.SessionConfiguration
import android.hardware.display.DisplayManager
import android.media.ImageReader
import android.os.Handler
import android.os.HandlerThread
import android.os.Looper
import android.view.Display
import android.view.Surface
import java.io.Closeable
import java.nio.ByteBuffer
import java.util.concurrent.Executor
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Reads a code out of one frame of the camera: [luma] is the brightness of every pixel, row by row, [width] times
 * [height] bytes. Null when the frame shows no code it can read. It never throws, whatever the frame shows, and it
 * keeps nothing of the frame.
 *
 * The app's is [QrDecoder], one class around a decoder library; nobody writes a decoder of their own here.
 */
fun interface Decoder {
    fun decode(luma: ByteArray, width: Int, height: Int): String?
}

/** What the camera has to say for itself, besides the texts it reads. */
internal sealed interface Sight {
    /**
     * The picture it sends, as it lies in the camera's buffer: [width] by [height], and [turn], the degrees by
     * which it is turned against a phone held the way it was made to be held (the sensor's orientation).
     */
    data class Picture(val width: Int, val height: Int, val turn: Int) : Sight

    /** Why there is no picture. The screen says each in words. */
    enum class Blind : Sight {
        /** This phone has no camera, or none that Android lets this app open. */
        NoCamera,

        /** Another app holds the camera or took it, or the phone's policy keeps it off. */
        Taken,

        /** The camera did not start, or it stopped. */
        Failed,
    }
}

/**
 * The frame to ask the camera for, of the sizes it [offered]: the largest within [bound], in the shape of 4 to 3
 * where the camera has one. A code on a monitor at an arm's length is a small part of the picture, and each of its
 * modules wants three pixels or more. Where every size is beyond the bound, the smallest.
 *
 * The bound is what every Android camera must be able to send to the screen and to an app at once: 1920 by 1080,
 * or the screen's own size where that is smaller ([frameBound]). The decoder reads a frame of that size whole.
 */
internal fun frameSize(offered: List<Pair<Int, Int>>, bound: Pair<Int, Int> = FULL_HD): Pair<Int, Int>? {
    val within = offered.filter { (width, height) -> width <= bound.first && height <= bound.second }
    if (within.isEmpty()) return offered.minByOrNull { (width, height) -> width.toLong() * height }
    return (within.filter { (width, height) -> width * 3 == height * 4 }.ifEmpty { within }).maxByOrNull { (width, height) -> width * height }
}

/** The bound of [frameSize] on a screen of [long] by [short] pixels. */
internal fun frameBound(long: Int, short: Int): Pair<Int, Int> = minOf(long, FULL_HD.first) to minOf(short, FULL_HD.second)

private val FULL_HD = 1920 to 1080

/**
 * The brightness of one frame out of the camera's buffer, where a row may be longer than the picture is wide
 * ([stride]) and the last row may end with the picture: [width] times [height] bytes [into] the start of an array.
 * False, and nothing is promised of the array, when the buffer does not hold such a picture.
 */
internal fun brightness(pixels: ByteBuffer, stride: Int, width: Int, height: Int, into: ByteArray): Boolean {
    if (width <= 0 || height <= 0 || stride < width || into.size.toLong() < width.toLong() * height) return false
    if (pixels.remaining().toLong() < stride.toLong() * (height - 1) + width) return false
    val start = pixels.position()
    for (row in 0 until height) {
        pixels.position(start + row * stride)
        pixels.get(into, row * width, width)
    }
    return true
}

/**
 * What becomes of the camera's frames: one at a time to the [Decoder], on a thread of their own, so that the camera
 * never waits for a frame to be read. A frame that comes while the one before is still being read is let go. A text
 * is handed to [found] on the main thread, once: the frames that show the same code again say nothing new. After
 * [close] nothing is handed on.
 */
internal class Reading(private val decoder: Decoder, private val found: (String) -> Unit) : Closeable {
    private val thread = HandlerThread("scanner-read").apply { start() }
    private val handler = Handler(thread.looper)
    private val main = Handler(Looper.getMainLooper())
    private val busy = AtomicBoolean()

    /** The one frame being read. Written by [frame]'s caller while nobody reads, read by this thread while [busy]. */
    private var luma = ByteArray(0)

    /** The last text handed on. This thread's alone. */
    private var last: String? = null

    @Volatile
    private var over = false

    /** One frame, as [brightness] takes it. The camera's thread calls this, and gets its buffer back at once. */
    fun frame(pixels: ByteBuffer, stride: Int, width: Int, height: Int) {
        if (over || width <= 0 || height <= 0 || !busy.compareAndSet(false, true)) return
        var handed = false
        try {
            val size = width.toLong() * height
            if (size > Int.MAX_VALUE) return
            if (luma.size != size.toInt()) luma = ByteArray(size.toInt())
            handed = brightness(pixels, stride, width, height, luma) && handler.post { read(width, height) }
        } finally {
            if (!handed) busy.set(false)
        }
    }

    private fun read(width: Int, height: Int) {
        val text = if (over) null else decoder.decode(luma, width, height)
        busy.set(false)
        if (text == null || text == last || over) return
        last = text
        main.post { if (!over) found(text) }
    }

    /** The frame being read is the last, and what it shows is not handed on. The thread ends with it. */
    override fun close() {
        over = true
        thread.quitSafely()
    }
}

/**
 * The camera on the back, opened once, its frames handed to a [Decoder] for as long as it is open. The platform's
 * camera2 and nothing else. What is read is text and no more: the pairing screens judge it as they judge a typed
 * line. No frame is kept, written or logged.
 *
 * One of these is one use of the camera: [start] it once, [close] it once. Everything of the camera's is touched on
 * one thread of its own. That thread ends only when the camera has let go of all it held, or was never given
 * anything: a camera that is closed while Android still opens it is closed when it arrives, and Android's word that
 * a camera is closed is waited for.
 *
 * [sees] is told the picture's shape before the first frame, or why there is none; [found] gets each text. Both are
 * called on the main thread, and neither after [close].
 */
internal class CameraFrames(
    private val context: Context,
    decoder: Decoder,
    private val sees: (Sight) -> Unit = {},
    private val found: (String) -> Unit,
) : Closeable {
    private val thread = HandlerThread("scanner").apply { start() }
    private val handler = Handler(thread.looper)
    private val main = Handler(Looper.getMainLooper())
    private val reading = Reading(decoder) { if (!over) found(it) }

    // The scanner's thread alone touches these.
    private var begun = false
    private var opening = false
    private var ending = false
    private var ended = false
    private var device: CameraDevice? = null
    private var session: CameraCaptureSession? = null

    /** Cameras that were told to close and of which Android has not said yet that they are. */
    private val shutting = mutableSetOf<CameraDevice>()
    private var reader: ImageReader? = null
    private var surface: Surface? = null
    private val after = mutableListOf<() -> Unit>()

    @Volatile
    private var over = false

    /** What Android has to say about the session, on the scanner's thread; after the thread's end, to nobody. */
    private val onThread = Executor { if (thread.isAlive) handler.post(it) }

    /** Opens the camera. [texture] gets what the owner sees while aiming; without one nothing is drawn. */
    fun start(texture: SurfaceTexture?) {
        handler.post { open(texture) }
    }

    @SuppressLint("MissingPermission") // The caller holds the camera permission: the screen asks for it before this runs.
    private fun open(texture: SurfaceTexture?) {
        if (begun || over) return
        begun = true
        try {
            val manager = context.getSystemService(CameraManager::class.java) ?: return blind(Sight.Blind.NoCamera)
            val ids = manager.cameraIdList
            val id = ids.firstOrNull { manager.getCameraCharacteristics(it).get(CameraCharacteristics.LENS_FACING) == CameraCharacteristics.LENS_FACING_BACK }
                ?: ids.firstOrNull() ?: return blind(Sight.Blind.NoCamera)
            val traits = manager.getCameraCharacteristics(id)
            val streams = traits.get(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP)
            // The sizes it sends to an app, and of those the ones it also sends to the screen.
            val drawn = streams?.getOutputSizes(SurfaceTexture::class.java).orEmpty().toSet()
            val sizes = streams?.getOutputSizes(ImageFormat.YUV_420_888).orEmpty().filter { texture == null || it in drawn }
            val (width, height) = frameSize(sizes.map { it.width to it.height }, bound()) ?: return blind(Sight.Blind.NoCamera)
            // Sharp on what is near, all the time, where the lens can be moved at all.
            val focuses = traits.get(CameraCharacteristics.CONTROL_AF_AVAILABLE_MODES)?.contains(CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_PICTURE) == true
            // Two frames: the one being copied, and the one that came meanwhile.
            val frames = ImageReader.newInstance(width, height, ImageFormat.YUV_420_888, 2)
            reader = frames
            frames.setOnImageAvailableListener(::take, handler)
            texture?.setDefaultBufferSize(width, height)
            surface = texture?.let(::Surface)
            tell(Sight.Picture(width, height, traits.get(CameraCharacteristics.SENSOR_ORIENTATION) ?: 0))
            opening = true
            manager.openCamera(
                id,
                object : CameraDevice.StateCallback() {
                    override fun onOpened(camera: CameraDevice) {
                        opening = false
                        // Closed while Android was still opening it: it is let go the moment it arrives.
                        if (over) {
                            shut(camera)
                            return end()
                        }
                        device = camera
                        show(camera, focuses)
                    }

                    // Another app took it, or the phone's policy turned it off.
                    override fun onDisconnected(camera: CameraDevice) = lost(camera, Sight.Blind.Taken)

                    override fun onError(camera: CameraDevice, error: Int) = lost(camera, why(error))

                    override fun onClosed(camera: CameraDevice) {
                        shutting -= camera
                        if (ending && shutting.isEmpty()) finish()
                    }
                },
                handler,
            )
        } catch (e: CameraAccessException) {
            // Android may also say this to the callback above; then the screen is told twice, the same.
            opening = false
            blind(why(e))
        } catch (_: RuntimeException) {
            // No permission after all, a camera that was unplugged between the list and here, a surface that is gone.
            opening = false
            blind(Sight.Blind.Failed)
        }
    }

    private fun bound(): Pair<Int, Int> {
        val screen = context.getSystemService(DisplayManager::class.java)?.getDisplay(Display.DEFAULT_DISPLAY)?.mode ?: return frameBound(Int.MAX_VALUE, Int.MAX_VALUE)
        return frameBound(maxOf(screen.physicalWidth, screen.physicalHeight), minOf(screen.physicalWidth, screen.physicalHeight))
    }

    private fun show(camera: CameraDevice, focuses: Boolean) {
        val targets = listOfNotNull(surface, reader?.surface)
        val watcher = object : CameraCaptureSession.StateCallback() {
            override fun onConfigured(configured: CameraCaptureSession) {
                // One that arrives for a camera that is let go already is closed with it, here.
                if (over || device !== camera) return configured.close()
                session = configured
                try {
                    val request = camera.createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW)
                    targets.forEach(request::addTarget)
                    if (focuses) request.set(CaptureRequest.CONTROL_AF_MODE, CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_PICTURE)
                    configured.setRepeatingRequest(request.build(), null, handler)
                } catch (e: CameraAccessException) {
                    blind(why(e))
                } catch (_: RuntimeException) {
                    blind(Sight.Blind.Failed)
                }
            }

            override fun onConfigureFailed(failed: CameraCaptureSession) {
                if (!over && device === camera) blind(Sight.Blind.Failed)
            }
        }
        try {
            camera.createCaptureSession(
                SessionConfiguration(SessionConfiguration.SESSION_REGULAR, targets.map(::OutputConfiguration), onThread, watcher),
            )
        } catch (e: CameraAccessException) {
            blind(why(e))
        } catch (_: RuntimeException) {
            blind(Sight.Blind.Failed)
        }
    }

    /** The camera's next frame: its brightness is copied for the decoder, and the camera has its buffer back. */
    private fun take(source: ImageReader) {
        if (over || source !== reader) return
        try {
            val image = source.acquireLatestImage() ?: return
            try {
                val plane = image.planes[0]
                reading.frame(plane.buffer, plane.rowStride, image.width, image.height)
            } finally {
                image.close()
            }
        } catch (_: RuntimeException) {
            // The reader was closed under this frame, or the frame is not what was asked for: the next one counts.
        }
    }

    private fun lost(camera: CameraDevice, why: Sight.Blind) {
        opening = false
        shut(camera)
        if (device === camera) device = null
        blind(why)
        if (over) end()
    }

    private fun shut(camera: CameraDevice) {
        if (shutting.add(camera)) camera.close()
    }

    /** No picture, and the screen is told why. What the camera held is let go now; the thread waits for [close]. */
    private fun blind(why: Sight.Blind) {
        release()
        tell(why)
    }

    private fun tell(sight: Sight) {
        main.post { if (!over) sees(sight) }
    }

    private fun why(e: CameraAccessException): Sight.Blind = when (e.reason) {
        CameraAccessException.CAMERA_IN_USE, CameraAccessException.MAX_CAMERAS_IN_USE,
        CameraAccessException.CAMERA_DISABLED, CameraAccessException.CAMERA_DISCONNECTED,
        -> Sight.Blind.Taken
        else -> Sight.Blind.Failed
    }

    private fun why(error: Int): Sight.Blind = when (error) {
        CameraDevice.StateCallback.ERROR_CAMERA_IN_USE, CameraDevice.StateCallback.ERROR_MAX_CAMERAS_IN_USE,
        CameraDevice.StateCallback.ERROR_CAMERA_DISABLED,
        -> Sight.Blind.Taken
        else -> Sight.Blind.Failed
    }

    /**
     * The camera first: when its close returns it draws on nothing any more. Then what it drew on. The session is
     * closed by name, or Android closes it much later, when it clears it away, and looks for this thread then.
     */
    private fun release() {
        try {
            session?.close()
        } catch (_: RuntimeException) {
            // Its camera is gone already.
        }
        session = null
        device?.let(::shut)
        device = null
        reader?.close()
        reader = null
        surface?.release()
        surface = null
    }

    private fun end() {
        if (ending) return
        ending = true
        release()
        reading.close()
        // Android says on this thread that a camera is closed, a moment after its close returned: the thread hears
        // it out before it ends, but does not wait for ever.
        if (shutting.isEmpty()) finish() else handler.postDelayed(::finish, CLOSED_MS)
    }

    private fun finish() {
        if (ended) return
        ended = true
        after.forEach { main.post(it) }
        after.clear()
        thread.quitSafely()
    }

    override fun close() = close(null)

    /**
     * Stops reading at once and lets go of the camera. [then] runs on the main thread when the camera draws on
     * nothing any more: what it drew on may be given up from there on, and another camera opened.
     */
    fun close(then: (() -> Unit)?) {
        over = true
        val asked = handler.post {
            // Whoever asks when all is let go already is told at once: nothing will come to tell it later.
            if (then != null) if (ended) main.post(then) else after += then
            // An open that Android has not answered yet is waited for: its camera is closed when it arrives, and a
            // thread that had ended by then would never hear of it. Not for ever, though.
            if (opening) handler.postDelayed(::end, PATIENCE_MS) else end()
        }
        // The thread has ended: everything was let go already.
        if (!asked && then != null) main.post(then)
    }

    private companion object {
        const val PATIENCE_MS = 10_000L
        const val CLOSED_MS = 2_000L
    }
}
