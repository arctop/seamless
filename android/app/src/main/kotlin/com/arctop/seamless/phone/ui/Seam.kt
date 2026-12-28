package com.arctop.seamless.phone.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.R

// The seam mark as a surface: its two panels and the running stitch that joins them (the launcher's icon, and
// internal/console/static/favicon.svg). It stands behind the one thing a screen is about, and nowhere else.

/**
 * Two panels joined by the running stitch.
 *
 * @param at where the seam crosses the middle, as a share of the width.
 * @param lean how far the seam leans to each side of that.
 */
@Composable
fun Modifier.seam(at: Float = 0.78f, lean: Dp = 22.dp, stitch: Dp = 3.dp): Modifier {
    val palette = LocalPalette.current
    return drawWithCache {
        val x = size.width * at
        val d = lean.toPx()
        val h = size.height
        val line = Path().apply {
            moveTo(x + d, 0f)
            lineTo(x + d, h * 0.12f)
            cubicTo(x + d, h * 0.45f, x - d, h * 0.55f, x - d, h * 0.88f)
            lineTo(x - d, h)
        }
        val far = Path().apply {
            addPath(line)
            lineTo(size.width, h)
            lineTo(size.width, 0f)
            close()
        }
        val w = stitch.toPx()
        val thread = Stroke(w, cap = StrokeCap.Round, pathEffect = PathEffect.dashPathEffect(floatArrayOf(w * 2.6f, w * 2.8f), w))
        onDrawBehind {
            drawRect(palette.near)
            drawPath(far, palette.far)
            drawPath(line, OnSeam, style = thread)
        }
    }
}

/** What is written on the seam's panels, in both themes. */
val OnSeam = Color(0xfff7f6f2)

/** The page's own light: a breath of the brand's color at the top, where the owner starts to read. */
@Composable
fun Modifier.dawn(): Modifier {
    val palette = LocalPalette.current
    return drawBehind {
        val r = size.width * 1.1f
        drawRect(
            Brush.radialGradient(
                listOf(palette.brand.copy(alpha = if (palette.dark) 0.17f else 0.11f), Color.Transparent),
                center = Offset(size.width * 0.85f, -r * 0.25f), radius = r,
            ),
        )
    }
}

/** The mark, for a page that is about the app itself. */
@Composable
fun Mark(modifier: Modifier = Modifier, size: Dp = 56.dp) {
    Box(modifier.size(size).clip(RoundedCornerShape(size * 0.28f)).seam(at = 0.5f, lean = size * 0.11f, stitch = size * 0.055f))
}

/** The round ground of a button that is an icon alone: a little smaller than what the finger hits, which is around it. */
@Composable
fun Modifier.disc(): Modifier = padding(2.dp).background(LocalPalette.current.card, CircleShape)

/** An icon in a tile of its own: what kind of thing a row is, before its words are read. */
@Composable
fun Tile(icon: Int, ink: Color, fill: Color, modifier: Modifier = Modifier, size: Dp = 44.dp) {
    Box(modifier.size(size).background(fill, RoundedCornerShape(size * 0.32f)), contentAlignment = Alignment.Center) {
        Glyph(icon, ink, size = size * 0.5f)
    }
}

/** The icon of an item's kind. One this app does not know has the icon of any question. */
fun kindIcon(kind: String): Int = when (kind) {
    "access" -> R.drawable.ic_key
    "held" -> R.drawable.ic_pencil
    "lock-declarations" -> R.drawable.ic_lock
    "step-approval" -> R.drawable.ic_work
    "warrant-signature" -> R.drawable.ic_shield
    "plan-approval" -> R.drawable.ic_flag
    "claims-lapsed", "claims-unclaimed" -> R.drawable.ic_clock
    "board-conversation" -> R.drawable.ic_talk
    "device-pairing" -> R.drawable.ic_phone
    "mishaps" -> R.drawable.ic_warning
    "proposals" -> R.drawable.ic_sprout
    else -> R.drawable.ic_question
}
