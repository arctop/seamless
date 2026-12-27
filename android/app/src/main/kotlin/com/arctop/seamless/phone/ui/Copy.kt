package com.arctop.seamless.phone.ui

import android.content.ClipData
import android.content.ClipboardManager
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.R
import kotlinx.coroutines.delay

/** An id that may go to the clipboard: letters, digits and the few marks ids have. Anything else is drawn, not copied. */
private val ID = Regex("[0-9A-Za-z][0-9A-Za-z._:/@+-]{0,255}")

fun copies(id: String): Boolean = ID.matches(id)

/** The end of a long id, by which one is told from its neighbors: ids made together begin alike. */
private const val TAIL = 8
private const val LONG = 20

/**
 * An id, copied whole by one touch, which then says in the same place what was copied. It copies the id and nothing
 * else: no command and no address is built around it.
 *
 * @param what the thing the id is of, as in "the step's id".
 * @param whole draw all of it; else a long id is drawn by its end, and all of it once it is copied.
 */
@Composable
fun CopyId(id: String, what: String, modifier: Modifier = Modifier, whole: Boolean = false) {
    if (!copies(id)) {
        Foreign(id, modifier, Type.mono)
        return
    }
    val palette = LocalPalette.current
    val context = LocalContext.current
    var times by remember(id) { mutableIntStateOf(0) }
    LaunchedEffect(times) {
        if (times == 0) return@LaunchedEffect
        delay(SAID_MILLIS)
        times = 0
    }
    val copied = times > 0
    val shape = RoundedCornerShape(8.dp)
    // The touch target is higher than the mark that is drawn.
    Box(
        modifier.defaultMinSize(minWidth = Space.target, minHeight = Space.target).clip(shape)
            .clickable(role = Role.Button, onClickLabel = "Copy") {
                context.getSystemService(ClipboardManager::class.java)?.setPrimaryClip(ClipData.newPlainText(what, id))
                times++
            }
            .semantics {
                contentDescription = if (copied) "Copied $what, $id" else "Copy $what, $id"
                // Said once it happened, and not of every id that scrolls into view.
                if (copied) liveRegion = LiveRegionMode.Polite
                testTag = "copy $id"
            },
        contentAlignment = Alignment.CenterStart,
    ) {
        Row(
            Modifier.background(if (copied) palette.okSoft else palette.surface2, shape)
                .border(1.dp, if (copied) palette.ok else palette.borderStrong, shape)
                .padding(horizontal = 10.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(Space.s),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Say(
                if (copied) "Copied $id" else if (whole || id.length <= LONG) id else "\u2026" + id.takeLast(TAIL),
                Modifier.weight(1f, fill = false), Type.mono.copy(color = if (copied) palette.ok else palette.ink2),
            )
            if (copied) Glyph(R.drawable.ic_check, palette.ok, size = 18.dp) else CopyMark(palette.brand)
        }
    }
}

private const val SAID_MILLIS = 4_000L

/** Two sheets, one behind the other, in the line of the other icons. */
@Composable
private fun CopyMark(color: Color) {
    Canvas(Modifier.size(18.dp)) {
        val unit = size.width / 24f
        val line = Stroke(1.8f * unit)
        val corner = CornerRadius(2.5f * unit)
        drawRoundRect(color, Offset(9 * unit, 9 * unit), Size(11 * unit, 11 * unit), corner, line)
        // The sheet behind: only what the front one leaves of it.
        drawLine(color, Offset(4 * unit, 6 * unit), Offset(4 * unit, 13 * unit), line.width)
        drawLine(color, Offset(6 * unit, 4 * unit), Offset(13 * unit, 4 * unit), line.width)
        drawArc(color, 180f, 90f, false, Offset(4 * unit, 4 * unit), Size(4 * unit, 4 * unit), style = line)
        drawLine(color, Offset(4 * unit, 13 * unit), Offset(6 * unit, 15 * unit), line.width)
        drawLine(color, Offset(13 * unit, 4 * unit), Offset(15 * unit, 6 * unit), line.width)
    }
}
