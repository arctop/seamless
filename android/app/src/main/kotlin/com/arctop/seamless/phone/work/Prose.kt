package com.arctop.seamless.phone.work

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.background
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.dp
import com.arctop.seamless.phone.ui.Foreign
import com.arctop.seamless.phone.ui.Label
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.Notice
import com.arctop.seamless.phone.ui.Press
import com.arctop.seamless.phone.ui.Say
import com.arctop.seamless.phone.ui.Space
import com.arctop.seamless.phone.ui.Tone
import com.arctop.seamless.phone.ui.Type
import com.arctop.seamless.phone.ui.folded

// Somebody's words: a task's body, a plan's note. It is markdown as an agent stored it, and it is drawn as text: no
// markup is run, nothing in it is an address the app opens, and every line goes through Foreign, so that a character
// that hides is written out. Only two things are read from the marks: what a line is (a heading, an entry of a list, a
// line of code), and where a link goes, which is written beside its words.

internal enum class Sort { Text, Heading, Entry, Code, Blank }

/** One line of the text. [mark] is what stands before an entry of a list, [depth] how far it is set in. */
internal class Line(val sort: Sort, val text: String, val mark: String = "", val depth: Int = 0)

private val HEADING = Regex("^ {0,3}#{1,6} +(.*)$")
private val ENTRY = Regex("^( *)([-*+]|[0-9]{1,9}[.)]) +(.*)$")
private val FENCE = Regex("^ *(```|~~~).*$")

/** A link or a picture. Neither part may hold what would open another: a long text is read through once. */
private val LINK = Regex("!?\\[([^\\[\\]\\n]*)]\\(([^()\\s]+)\\)")

/** [text] with each link as its words and its address. */
internal fun unlinked(text: String): String = LINK.replace(text) {
    val (words, address) = it.destructured
    if (words == address || words.isEmpty()) address else "$words ($address)"
}

internal fun linesOf(text: String): List<Line> {
    var code = false
    return text.trimEnd('\n').split('\n').mapNotNull { raw ->
        when {
            FENCE.matches(raw) -> {
                code = !code
                null
            }
            code -> Line(Sort.Code, raw)
            raw.isBlank() && raw.all { it == ' ' } -> Line(Sort.Blank, "")
            else -> HEADING.matchEntire(raw)?.let { Line(Sort.Heading, unlinked(it.groupValues[1].trimEnd(' ', '#'))) }
                ?: ENTRY.matchEntire(raw)?.let {
                    val (space, mark, words) = it.destructured
                    Line(Sort.Entry, unlinked(words), if (mark.length == 1) "\u2022" else mark, (space.length / 2).coerceAtMost(4))
                }
                ?: Line(Sort.Text, unlinked(raw))
        }
    }
}

/** How much of a long text stands there before it is unfolded. */
private const val CHARS = 900
private const val LINES = 14

/** The first of [text], and how many characters are left out: 0 when it is short enough to stand whole. */
internal fun opening(text: String, chars: Int = CHARS, lines: Int = LINES): Pair<String, Int> {
    val (first, more) = folded(text, chars)
    var at = -1
    repeat(lines) {
        at = first.indexOf('\n', at + 1)
        if (at < 0) return first to more
    }
    // Not for the sake of a last line or two.
    if (more == 0 && first.length - at < 80) return first to 0
    return first.substring(0, at) to more + first.codePointCount(at, first.length)
}

/** The lines one entry of the list draws: a long text is drawn as far as it is looked at. */
private const val CHUNK = 20

/**
 * A text of somebody's own, in a block that says whose words these are.
 *
 * @param label whose words, as in "What the agent wrote".
 * @param cut the server left the end of it out.
 */
internal fun LazyListScope.said(name: String, label: String, text: String, cut: Boolean, page: Page<*>) {
    val whole = page.unfolded[name] == true
    val (shown, more) = if (whole) text to 0 else opening(text)
    val chunks = linesOf(shown).chunked(CHUNK)
    item(key = "$name label") { Label(label, Modifier.padding(top = Space.xl, bottom = Space.s)) }
    if (text.isBlank()) {
        item(key = "$name none") { Say("Nothing.", style = Type.small) }
        return
    }
    items(chunks.size, key = { "$name $it" }) { at -> Block(chunks[at], Modifier.semantics { testTag = "$name $at" }) }
    if (more > 0 || whole && opening(text).second > 0) {
        item(key = "$name fold") {
            Press(
                if (whole) "Fold it again" else "Show all of it: $more more characters",
                { page.unfolded[name] = !whole }, Modifier.fillMaxWidth().padding(top = Space.s), Tone.Quiet, tag = "$name fold",
                minHeight = Space.target,
            )
        }
    }
    if (cut) {
        item(key = "$name cut") {
            Notice("The server sent only the first part of this text. All of it is on the console.", Modifier.padding(top = Space.s),
                tag = "$name cut")
        }
    }
}

/** A shorter text of somebody's, inside a panel that says whose. It keeps its line breaks, and folds as a body does. */
@Composable
internal fun LongText(page: Page<*>, name: String, text: String, style: TextStyle = Type.body) {
    val whole = page.unfolded[name] == true
    val (first, more) = remember(text) { opening(text) }
    Foreign(if (whole) text else first, style = style, lines = true)
    if (more > 0) {
        Press(
            if (whole) "Fold it again" else "Show all of it: $more more characters",
            { page.unfolded[name] = !whole }, Modifier.fillMaxWidth(), Tone.Quiet, tag = "$name fold", minHeight = Space.target,
        )
    }
}

@Composable
private fun Block(lines: List<Line>, modifier: Modifier = Modifier) {
    val palette = LocalPalette.current
    // The rule at the side, along the whole block, says that the words are not the app's.
    Row(modifier.fillMaxWidth().height(IntrinsicSize.Min)) {
        Box(Modifier.width(2.dp).fillMaxHeight().background(palette.borderStrong))
        Column(Modifier.weight(1f).padding(start = Space.l)) {
            for (line in lines) {
                when (line.sort) {
                    Sort.Blank -> Box(Modifier.height(Space.s))
                    Sort.Heading -> Foreign(line.text, Modifier.padding(top = Space.s, bottom = Space.xs).semantics { heading() }, Type.strong)
                    Sort.Entry -> Row(Modifier.padding(start = Space.l * line.depth, top = 2.dp, bottom = 2.dp)) {
                        Say(line.mark, Modifier.defaultMinSize(minWidth = 20.dp).padding(end = Space.xs))
                        Foreign(line.text, Modifier.weight(1f))
                    }
                    Sort.Code -> Foreign(remember(line) { line.text.ifEmpty { " " } }, style = Type.mono)
                    Sort.Text -> Foreign(line.text)
                }
            }
        }
    }
}
