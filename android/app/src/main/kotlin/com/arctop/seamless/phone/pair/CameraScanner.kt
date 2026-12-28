package com.arctop.seamless.phone.pair

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.graphics.Matrix
import android.graphics.SurfaceTexture
import android.view.Surface
import android.view.TextureView
import androidx.activity.compose.LocalActivity
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.lock.LocalAppLock

/**
 * How a [TextureView] must draw the camera's picture so that it stands upright and is not stretched: scaled by
 * [scaleX] and [scaleY] about its middle, then turned by [degrees].
 */
internal data class Fit(val scaleX: Float, val scaleY: Float, val degrees: Float)

/** Whether the screen is turned on its side: [rotation] is the display's, as [android.view.Display.getRotation] says it. */
private fun onItsSide(rotation: Int): Boolean = rotation == Surface.ROTATION_90 || rotation == Surface.ROTATION_270

/**
 * The picture's width over its height as the owner sees it. Android hands a [TextureView] the camera's picture
 * upright for a phone held the way it was made to be held; on a screen turned on its side it is as wide as it was
 * high.
 */
internal fun Sight.Picture.shape(rotation: Int): Float {
    val upright = if (turn % 180 != 0) height.toFloat() / width else width.toFloat() / height
    return if (onItsSide(rotation)) 1 / upright else upright
}

/**
 * The [Fit] of [picture] in a view of [viewWidth] by [viewHeight] on a screen turned by [rotation]. A view stretches
 * what it is given to its own shape, upright for a screen that is not turned: this undoes the stretch, fills the view
 * (what is over is cut off, evenly on both sides) and turns the picture back by as much as the screen is turned.
 */
internal fun fit(viewWidth: Int, viewHeight: Int, picture: Sight.Picture, rotation: Int): Fit {
    val swapped = picture.turn % 180 != 0
    val width = (if (swapped) picture.height else picture.width).toFloat()
    val height = (if (swapped) picture.width else picture.height).toFloat()
    val side = onItsSide(rotation)
    val scale = maxOf(viewWidth / (if (side) height else width), viewHeight / (if (side) width else height))
    return Fit(width * scale / viewWidth, height * scale / viewHeight, (-90 * rotation).toFloat())
}

/**
 * Keeps the camera open exactly while there is a surface to draw on and the screen is in view, and tells the view how
 * to draw. The main thread's alone.
 *
 * One camera at a time: the next is opened only when the one before has let go of all it held, and a surface the
 * view gives up is released only when no camera draws on it any more. A camera that failed is not tried again by
 * this one: the next try is another [Eye].
 */
internal class Eye(
    private val context: Context,
    private val decoder: Decoder,
    private val sees: (Sight) -> Unit,
    private val found: (String) -> Unit,
) : TextureView.SurfaceTextureListener {
    private class Open(val camera: CameraFrames, val texture: SurfaceTexture)

    private var view: TextureView? = null
    private var texture: SurfaceTexture? = null
    private var inView = false
    private var done = false
    private var open: Open? = null
    private var picture: Sight.Picture? = null
    private var rotation = -1

    /** Cameras that were closed and have not let go yet, and the surfaces that wait for them. */
    private var closing = 0
    private val orphans = mutableListOf<SurfaceTexture>()

    /** The view that shows the picture. */
    fun draws(on: TextureView) {
        view = on
        on.surfaceTextureListener = this
        on.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ -> fit() }
    }

    /** The screen came into view, or left it: an app that is not seen holds no camera. */
    fun inView(now: Boolean) {
        inView = now
        settle()
    }

    /** The screen is gone for good. */
    fun leave() {
        done = true
        settle()
    }

    override fun onSurfaceTextureAvailable(surface: SurfaceTexture, width: Int, height: Int) {
        texture = surface
        settle()
    }

    override fun onSurfaceTextureDestroyed(surface: SurfaceTexture): Boolean {
        if (texture === surface) texture = null
        settle()
        // While a camera may still draw on it, it is this class that lets it go, afterwards.
        if (closing == 0) return true
        orphans += surface
        return false
    }

    override fun onSurfaceTextureSizeChanged(surface: SurfaceTexture, width: Int, height: Int) = fit()

    /** Every frame the view draws. A screen turned from one side to the other tells nobody, so it is looked at here. */
    override fun onSurfaceTextureUpdated(surface: SurfaceTexture) {
        if (view?.display?.rotation != rotation) fit()
    }

    private fun settle() {
        val on = texture
        val wanted = on != null && inView && !done
        val now = open
        if (now != null && (!wanted || now.texture !== on)) {
            open = null
            closing++
            now.camera.close {
                if (--closing == 0) {
                    orphans.forEach { it.release() }
                    orphans.clear()
                }
                settle()
            }
        }
        if (on != null && wanted && open == null && closing == 0) {
            val camera = CameraFrames(context, decoder, ::heard, found)
            open = Open(camera, on)
            camera.start(on)
        }
    }

    private fun heard(sight: Sight) {
        when (sight) {
            is Sight.Picture -> {
                picture = sight
                fit()
            }
            // It holds nothing any more, and is closed here: the next try starts from nothing.
            is Sight.Blind -> leave()
        }
        sees(sight)
    }

    private fun fit() {
        val on = view ?: return
        val shown = picture ?: return
        if (on.width == 0 || on.height == 0) return
        rotation = on.display?.rotation ?: Surface.ROTATION_0
        val fit = fit(on.width, on.height, shown, rotation)
        on.setTransform(
            Matrix().apply {
                setScale(fit.scaleX, fit.scaleY, on.width / 2f, on.height / 2f)
                postRotate(fit.degrees, on.width / 2f, on.height / 2f)
            },
        )
    }
}

/** This phone's scanner. A phone without a camera has none, and is offered no scanning: its line is typed. */
internal fun scannerOf(context: Context, decoder: Decoder): Scanner? =
    if (context.packageManager.hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY)) CameraScanner(decoder) else null

/** The scanner the pairing screens show on a phone with a camera: the camera's picture, read by a [Decoder]. */
class CameraScanner(private val decoder: Decoder) : Scanner {
    @Composable
    override fun Scan(onText: (String) -> Unit) {
        val context = LocalContext.current
        val activity = LocalActivity.current
        val lifecycle = LocalLifecycleOwner.current.lifecycle
        var allowed by remember { mutableStateOf(allowed(context)) }
        // Asked for when the owner chose to scan, and not before. The question outlives a turn of the screen: it is
        // asked once, and its answer is waited for.
        var question by rememberSaveable { mutableIntStateOf(NOT_ASKED) }
        val ask = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { yes ->
            allowed = yes || allowed(context)
            question = ANSWERED
        }
        LaunchedEffect(Unit) {
            if (!allowed && question == NOT_ASKED) {
                question = ASKED
                ask.launch(Manifest.permission.CAMERA)
            }
        }
        // The owner may have been to the phone's settings and back.
        DisposableEffect(lifecycle) {
            val watch = LifecycleEventObserver { _, event -> if (event == Lifecycle.Event.ON_START) allowed = allowed(context) }
            lifecycle.addObserver(watch)
            onDispose { lifecycle.removeObserver(watch) }
        }
        when {
            allowed -> Camera(onText)
            // Android's own question is on the screen.
            question != ANSWERED -> Unit
            // Android asks a second time and then no more. It says which by whether it wants the reason explained.
            activity?.shouldShowRequestPermissionRationale(Manifest.permission.CAMERA) == true -> {
                Warning(stringResource(R.string.scan_refused))
                Button(stringResource(R.string.scan_ask), "camera-ask", quiet = true) {
                    question = ASKED
                    ask.launch(Manifest.permission.CAMERA)
                }
            }
            else -> Warning(stringResource(R.string.scan_refused_lasting))
        }
    }

    @Composable
    private fun Camera(onText: (String) -> Unit) {
        val context = LocalContext.current
        val lifecycle = LocalLifecycleOwner.current.lifecycle
        val rotation = LocalView.current.display?.rotation ?: Surface.ROTATION_0
        val lock = LocalAppLock.current
        val heard by rememberUpdatedState(onText)
        var picture by remember { mutableStateOf<Sight.Picture?>(null) }
        var blind by remember { mutableStateOf<Sight.Blind?>(null) }
        // One for each try: a camera that failed is done with.
        var tries by remember { mutableIntStateOf(0) }
        val again: () -> Unit = {
            blind = null
            picture = null
            tries++
        }
        val eye = remember(tries) {
            Eye(
                context.applicationContext,
                decoder,
                sees = { sight ->
                    when (sight) {
                        is Sight.Picture -> picture = sight
                        is Sight.Blind -> blind = sight
                    }
                },
                found = { heard(it) },
            )
        }
        DisposableEffect(eye, lifecycle) {
            val watch = LifecycleEventObserver { _, event ->
                when (event) {
                    Lifecycle.Event.ON_START -> when {
                        // The app came back shut, and the lock screen is about to take this one's place: no camera
                        // behind it. When the owner has opened the lock, the pairing screens start from their first page.
                        lock?.closed() == true -> Unit
                        // Coming back to a camera that was not free is a new try: the other app may be closed by now.
                        blind == Sight.Blind.Taken -> again()
                        else -> eye.inView(true)
                    }
                    Lifecycle.Event.ON_STOP -> eye.inView(false)
                    else -> Unit
                }
            }
            // An observer that is added late is told what it missed: a screen in view says so at once.
            lifecycle.addObserver(watch)
            onDispose {
                lifecycle.removeObserver(watch)
                eye.leave()
            }
        }
        when (val why = blind) {
            null -> AndroidView(
                modifier = Modifier.fillMaxWidth().aspectRatio((picture ?: UNKNOWN).shape(rotation)).testTag("camera"),
                factory = { TextureView(it).also(eye::draws) },
            )
            else -> {
                Warning(
                    stringResource(
                        when (why) {
                            Sight.Blind.NoCamera -> R.string.scan_no_camera
                            Sight.Blind.Taken -> R.string.scan_taken
                            Sight.Blind.Failed -> R.string.scan_failed
                        },
                    ),
                )
                if (why != Sight.Blind.NoCamera) Button(stringResource(R.string.scan_again), "camera-again", quiet = true) { again() }
            }
        }
    }

    private companion object {
        const val NOT_ASKED = 0
        const val ASKED = 1
        const val ANSWERED = 2

        /** Until the camera says what it sends: the shape most of them have. */
        val UNKNOWN = Sight.Picture(4, 3, 90)

        fun allowed(context: Context): Boolean = context.checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED
    }
}
