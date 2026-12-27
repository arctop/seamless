package com.arctop.seamless.phone.pair

import android.Manifest
import android.annotation.SuppressLint
import android.content.Context
import android.content.pm.PackageManager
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
import android.media.ImageReader
import android.os.Handler
import android.os.HandlerThread
import android.os.Looper
import android.view.Surface
import android.view.TextureView
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.colorResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import com.arctop.seamless.phone.R
import java.io.Closeable
import java.util.concurrent.Executor

/**
 * Reads a code out of one frame of the camera: [luma] is the brightness of every pixel, row by row, [width] times
 * [height] bytes. Null when the frame shows no code it can read.
 *
 * The app has none yet. It is one class around a decoder library once that is among the app's libraries; nobody
 * writes a decoder of their own here.
 */
fun interface Decoder {
    fun decode(luma: ByteArray, width: Int, height: Int): String?
}

/**
 * The camera's frames, handed to a [Decoder] one after the other until it reads a text. The platform's camera2 and
 * nothing else. What was read is text and no more: the pairing screens judge it as they judge a typed line.
 */
internal class CameraFrames(private val context: Context, private val decoder: Decoder, private val found: (String) -> Unit) : Closeable {
    private val thread = HandlerThread("scanner").apply { start() }
    private val handler = Handler(thread.looper)
    private var device: CameraDevice? = null
    private var reader: ImageReader? = null

    @Volatile
    private var over = false

    /** Opens the camera on the back. [texture] gets what the owner sees while aiming; without one nothing is drawn. */
    @SuppressLint("MissingPermission") // The caller holds the camera permission: Scan asks for it before this runs.
    fun start(texture: SurfaceTexture?) {
        val manager = context.getSystemService(CameraManager::class.java) ?: return
        try {
            val id = manager.cameraIdList.firstOrNull {
                manager.getCameraCharacteristics(it).get(CameraCharacteristics.LENS_FACING) == CameraCharacteristics.LENS_FACING_BACK
            } ?: manager.cameraIdList.firstOrNull() ?: return
            val sizes = manager.getCameraCharacteristics(id).get(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP)
                ?.getOutputSizes(ImageFormat.YUV_420_888).orEmpty()
            // Enough for a code held before the lens, and no more: a frame is copied and read many times a second.
            val size = sizes.filter { it.width >= 640 && it.height >= 480 }.minByOrNull { it.width * it.height }
                ?: sizes.maxByOrNull { it.width * it.height } ?: return
            val frames = ImageReader.newInstance(size.width, size.height, ImageFormat.YUV_420_888, 2)
            reader = frames
            frames.setOnImageAvailableListener(::read, handler)
            texture?.setDefaultBufferSize(size.width, size.height)
            val targets = listOfNotNull(texture?.let(::Surface), frames.surface)
            manager.openCamera(
                id,
                object : CameraDevice.StateCallback() {
                    override fun onOpened(camera: CameraDevice) {
                        if (over) return camera.close()
                        device = camera
                        show(camera, targets)
                    }

                    override fun onDisconnected(camera: CameraDevice) = camera.close()

                    override fun onError(camera: CameraDevice, error: Int) = camera.close()
                },
                handler,
            )
        } catch (_: CameraAccessException) {
        } catch (_: SecurityException) {
        }
    }

    private fun show(camera: CameraDevice, targets: List<Surface>) {
        val executor = Executor { handler.post(it) }
        val watcher = object : CameraCaptureSession.StateCallback() {
            override fun onConfigured(session: CameraCaptureSession) {
                if (over) return
                try {
                    val request = camera.createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW)
                    targets.forEach(request::addTarget)
                    request.set(CaptureRequest.CONTROL_AF_MODE, CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_PICTURE)
                    session.setRepeatingRequest(request.build(), null, handler)
                } catch (_: CameraAccessException) {
                } catch (_: IllegalStateException) {
                }
            }

            override fun onConfigureFailed(session: CameraCaptureSession) = Unit
        }
        try {
            camera.createCaptureSession(
                SessionConfiguration(SessionConfiguration.SESSION_REGULAR, targets.map(::OutputConfiguration), executor, watcher),
            )
        } catch (_: CameraAccessException) {
        } catch (_: IllegalStateException) {
        }
    }

    private fun read(source: ImageReader) {
        val image = try {
            source.acquireLatestImage()
        } catch (_: IllegalStateException) {
            null
        } ?: return
        try {
            if (over) return
            val width = image.width
            val height = image.height
            val plane = image.planes[0]
            val pixels = plane.buffer
            val luma = ByteArray(width * height)
            // A row in the camera's buffer may be longer than the picture is wide.
            for (row in 0 until height) {
                pixels.position(row * plane.rowStride)
                pixels.get(luma, row * width, minOf(width, pixels.remaining()))
            }
            val text = decoder.decode(luma, width, height) ?: return
            over = true
            Handler(Looper.getMainLooper()).post { found(text) }
        } finally {
            image.close()
        }
    }

    override fun close() {
        over = true
        handler.post {
            device?.close()
            reader?.close()
            thread.quitSafely()
        }
    }
}

/** The scanner the pairing screens show when the app has a [Decoder]. */
class CameraScanner(private val decoder: Decoder) : Scanner {
    @Composable
    override fun Scan(onText: (String) -> Unit, onClose: () -> Unit) {
        val context = LocalContext.current
        var granted by remember {
            mutableStateOf(context.checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED)
        }
        // Asked for when the owner chose to scan, and not before. Without it the line is typed.
        val ask = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { yes ->
            if (yes) granted = true else onClose()
        }
        LaunchedEffect(Unit) { if (!granted) ask.launch(Manifest.permission.CAMERA) }
        if (!granted) return
        val frames = remember { CameraFrames(context.applicationContext, decoder, onText) }
        DisposableEffect(Unit) { onDispose { frames.close() } }
        AndroidView(
            modifier = Modifier.fillMaxWidth().aspectRatio(3f / 4f).testTag("camera"),
            factory = { made ->
                TextureView(made).apply {
                    surfaceTextureListener = object : TextureView.SurfaceTextureListener {
                        override fun onSurfaceTextureAvailable(texture: SurfaceTexture, width: Int, height: Int) = frames.start(texture)

                        override fun onSurfaceTextureSizeChanged(texture: SurfaceTexture, width: Int, height: Int) = Unit

                        override fun onSurfaceTextureDestroyed(texture: SurfaceTexture): Boolean {
                            frames.close()
                            return true
                        }

                        override fun onSurfaceTextureUpdated(texture: SurfaceTexture) = Unit
                    }
                }
            },
        )
        BasicText(
            text = stringResource(R.string.scan_type_instead),
            modifier = Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = onClose).padding(vertical = 14.dp).testTag("type-instead"),
            style = TextStyle(color = colorResource(R.color.brand), fontSize = 16.sp),
        )
    }
}
