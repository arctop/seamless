package com.arctop.seamless.phone.ui

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextDirection
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.core.Revealed
import com.arctop.seamless.phone.core.reveal

/** A sentence of the app's own, whole: no text in this app is cut short by an ellipsis. */
@Composable
fun Say(
    text: String,
    modifier: Modifier = Modifier,
    style: TextStyle = Type.body,
) {
    BasicText(text, modifier, style)
}

/** A heading, said as one to a screen reader. */
@Composable
fun Heading(text: String, modifier: Modifier = Modifier, style: TextStyle = Type.title) {
    BasicText(text, modifier.semantics { heading() }, style)
}

/** The one text in capitals: what a block is. */
@Composable
fun Label(text: String, modifier: Modifier = Modifier, color: Color = LocalPalette.current.muted) {
    BasicText(text.uppercase(), modifier, Type.label.copy(color = color))
}

/** [revealed] with what was written out set apart from the text around it. */
@Composable
fun marked(revealed: Revealed): AnnotatedString {
    val palette = LocalPalette.current
    val faces = LocalFaces.current
    return remember(revealed, palette) {
        buildAnnotatedString {
            append(revealed.text)
            val style = SpanStyle(
                color = palette.wait, background = palette.waitSoft, fontFamily = faces.mono, fontWeight = FontWeight.Medium,
            )
            for (mark in revealed.marks) addStyle(style, mark.first, mark.last + 1)
        }
    }
}

/**
 * A value that did not come from this app, alone in its place: every hidden character in view, read from left to
 * right whatever it holds, and never cut short without saying by how much.
 *
 * @param lines a block labeled as somebody's own words keeps its line breaks; everywhere else one is a mark.
 * @param fold show no more than this many characters, and say how many more there are; 0 shows all.
 */
@Composable
fun Foreign(
    text: String,
    modifier: Modifier = Modifier,
    style: TextStyle = Type.body,
    lines: Boolean = false,
    fold: Int = 0,
) {
    val (shown, more) = remember(text, fold) { if (fold > 0) folded(text, fold) else text to 0 }
    val revealed = remember(shown, lines) { reveal(shown, lines) }
    val marked = marked(revealed)
    val faint = LocalPalette.current.faint
    val all = remember(marked, more, faint) {
        if (more == 0) {
            marked
        } else {
            buildAnnotatedString {
                append(marked)
                withStyle(SpanStyle(color = faint)) { append(" ... and $more more characters") }
            }
        }
    }
    BasicText(all, modifier, style.copy(textDirection = TextDirection.Ltr))
}

/**
 * Two things side by side, the first taking the room that is left; one under the other where the text is set so large
 * that side by side would break words apart.
 */
@Composable
fun Spread(modifier: Modifier = Modifier, first: @Composable (Modifier) -> Unit, second: @Composable () -> Unit) {
    if (LocalDensity.current.fontScale <= 1.3f) {
        Row(modifier, horizontalArrangement = Arrangement.spacedBy(Space.s), verticalAlignment = Alignment.CenterVertically) {
            first(Modifier.weight(1f))
            second()
        }
    } else {
        Column(modifier, verticalArrangement = Arrangement.spacedBy(2.dp)) {
            first(Modifier)
            second()
        }
    }
}

/** A raised block of the page. */
@Composable
fun Panel(
    modifier: Modifier = Modifier,
    line: Color = LocalPalette.current.border,
    fill: Color = LocalPalette.current.card,
    padding: Dp = Space.l,
    content: @Composable ColumnScope.() -> Unit,
) {
    val shape = RoundedCornerShape(Space.block)
    Column(
        modifier.fillMaxWidth().background(fill, shape).border(1.dp, line, shape).padding(padding),
        verticalArrangement = Arrangement.spacedBy(Space.m),
        content = content,
    )
}

enum class Tone { Primary, Plain, Danger, Quiet }

/**
 * A button. It is as high as a finger needs at least, grows with its text, and says what it is to a screen reader.
 *
 * @param tag the name a test finds it by.
 */
@Composable
fun Press(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    tone: Tone = Tone.Plain,
    enabled: Boolean = true,
    tag: String = "",
    icon: Int? = null,
    minHeight: Dp = 56.dp,
) {
    val palette = LocalPalette.current
    val source = remember { MutableInteractionSource() }
    val pressed by source.collectIsPressedAsState()
    val shape = RoundedCornerShape(Space.radius)
    val (fill, ink, line) = when (tone) {
        Tone.Primary -> Triple(palette.brand, palette.brandInk, palette.brand)
        Tone.Plain -> Triple(if (palette.dark) palette.surface3 else palette.surface, palette.ink, palette.borderStrong)
        Tone.Danger -> Triple(palette.dangerSoft, palette.danger, palette.danger.copy(alpha = 0.55f))
        Tone.Quiet -> Triple(Color.Transparent, palette.brand, Color.Transparent)
    }
    val shown = when {
        !enabled -> palette.surface3
        pressed && tone == Tone.Primary -> palette.brand.copy(alpha = 0.8f)
        pressed -> palette.brandSoft
        else -> fill
    }
    Row(
        modifier
            .defaultMinSize(minWidth = Space.target, minHeight = minHeight)
            .clip(shape)
            .background(shown, shape)
            .border(BorderStroke(1.dp, if (enabled) line else palette.border), shape)
            .clickable(source, indication = null, enabled = enabled, role = Role.Button, onClick = onClick)
            .semantics { if (tag.isNotEmpty()) testTag = tag }
            .padding(horizontal = Space.l, vertical = Space.m),
        horizontalArrangement = Arrangement.Center,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        val color = if (enabled) ink else palette.faint
        if (icon != null) {
            Image(painterResource(icon), null, Modifier.size(20.dp), colorFilter = ColorFilter.tint(color))
            Spacer(Modifier.width(Space.s))
        }
        BasicText(text, style = Type.strong.copy(color = color, textAlign = TextAlign.Center))
    }
}

/** A small mark with a word in it: a state, never a decoration. */
@Composable
fun Chip(text: String, ink: Color, fill: Color, modifier: Modifier = Modifier) {
    BasicText(
        text,
        // A chip may run over several lines at a large text size: its corners stay those of a block, not of a pill.
        modifier.background(fill, RoundedCornerShape(10.dp)).padding(horizontal = 10.dp, vertical = 3.dp),
        Type.small.copy(color = ink, fontWeight = FontWeight.SemiBold),
    )
}

/** Something the owner should know before reading on. */
@Composable
fun Notice(
    text: String,
    modifier: Modifier = Modifier,
    ink: Color = LocalPalette.current.wait,
    fill: Color = LocalPalette.current.waitSoft,
    icon: Int? = null,
    tag: String = "",
    foreign: Boolean = false,
) {
    val shape = RoundedCornerShape(10.dp)
    Row(
        modifier.fillMaxWidth().background(fill, shape).semantics { if (tag.isNotEmpty()) testTag = tag }.padding(Space.m),
        horizontalArrangement = Arrangement.spacedBy(Space.s),
    ) {
        if (icon != null) Glyph(icon, ink, Modifier.padding(top = 2.dp))
        val style = Type.body.copy(color = LocalPalette.current.ink)
        if (foreign) Foreign(text, Modifier.weight(1f), style) else Say(text, Modifier.weight(1f), style)
    }
}

/** One of several, of which the owner chooses one. Nothing is chosen until they do. */
@Composable
fun Option(
    text: String,
    chosen: Boolean,
    onChoose: () -> Unit,
    modifier: Modifier = Modifier,
    note: String = "",
    tag: String = "",
    /** [text] is a handed value, not a word of the app's. */
    foreign: Boolean = false,
) {
    val palette = LocalPalette.current
    val shape = RoundedCornerShape(Space.radius)
    Row(
        modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 56.dp)
            .clip(shape)
            .background(if (chosen) palette.brandSoft else palette.card, shape)
            .border(if (chosen) 2.dp else 1.dp, if (chosen) palette.brand else palette.borderStrong, shape)
            .selectable(chosen, role = Role.RadioButton, onClick = onChoose)
            .semantics { if (tag.isNotEmpty()) testTag = tag }
            .padding(horizontal = Space.l, vertical = Space.m),
        horizontalArrangement = Arrangement.spacedBy(Space.m),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            Modifier.size(22.dp).border(2.dp, if (chosen) palette.brand else palette.faint, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            if (chosen) Box(Modifier.size(10.dp).background(palette.brand, CircleShape))
        }
        Column(Modifier.weight(1f)) {
            if (foreign) Foreign(text, style = Type.strong) else Say(text, style = Type.strong)
            if (note.isNotEmpty()) Say(note, style = Type.small)
        }
    }
}

/** A box that is ticked or not. */
@Composable
fun Tick(checked: Boolean, modifier: Modifier = Modifier) {
    val palette = LocalPalette.current
    val shape = RoundedCornerShape(6.dp)
    Box(
        modifier.size(24.dp).background(if (checked) palette.brand else Color.Transparent, shape)
            .border(2.dp, if (checked) palette.brand else palette.faint, shape),
        contentAlignment = Alignment.Center,
    ) {
        if (checked) Glyph(R.drawable.ic_check, palette.brandInk, size = 16.dp)
    }
}

/** A row that is ticked as a whole. */
@Composable
fun Ticked(
    checked: Boolean,
    onChange: (Boolean) -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    tag: String = "",
    content: @Composable ColumnScope.() -> Unit,
) {
    Row(
        modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = Space.target)
            .toggleable(checked, enabled = enabled, role = Role.Checkbox, onValueChange = onChange)
            .semantics { if (tag.isNotEmpty()) testTag = tag }
            .padding(vertical = Space.s),
        horizontalArrangement = Arrangement.spacedBy(Space.m),
    ) {
        Tick(checked, Modifier.padding(top = 2.dp))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(Space.xs), content = content)
    }
}

/** Where the owner writes. */
@Composable
fun Field(value: String, onChange: (String) -> Unit, hint: String, modifier: Modifier = Modifier, tag: String = "") {
    val palette = LocalPalette.current
    val shape = RoundedCornerShape(Space.radius)
    BasicTextField(
        value = value,
        onValueChange = onChange,
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 96.dp)
            .background(palette.card, shape)
            .border(1.dp, palette.borderStrong, shape)
            .semantics {
                contentDescription = hint
                if (tag.isNotEmpty()) testTag = tag
            }
            .padding(Space.l),
        textStyle = Type.body.copy(color = palette.ink),
        cursorBrush = SolidColor(palette.brand),
        decorationBox = { inner ->
            Box {
                if (value.isEmpty()) Say(hint, style = Type.body.copy(color = palette.faint))
                inner()
            }
        },
    )
}

@Composable
fun Hairline(modifier: Modifier = Modifier) {
    Box(modifier.fillMaxWidth().height(1.dp).background(LocalPalette.current.border))
}

/** An icon that says nothing: the words beside it do. */
@Composable
fun Glyph(icon: Int, tint: Color, modifier: Modifier = Modifier, size: Dp = 20.dp) {
    Image(painterResource(icon), null, modifier.size(size), colorFilter = ColorFilter.tint(tint))
}
