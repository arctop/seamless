package com.arctop.seamless.phone.core

// Every value that did not come from this app is drawn through this file: a title, a name, a reason, a path, a
// warning's text, the server's own words too, on a screen and in the words of the system's prompt alike. Such a value
// is stored as it was written (the facts carry line breaks, direction overrides and zero-width characters as they
// are), so nothing here trusts a mark like `altered`. A character that draws nothing, or that changes how its
// neighbors are ordered or drawn, is written out as its code point in view; and the value stands in one left-to-right
// run of its own. What is signed is the stored text, hidden characters included: the owner sees that they are there.
// It is here, beside the messages, because this module writes the prompt's words from the same values it signs
// (Signing.kt), and there is one such function in the app and no second.

/** [text] with every hidden character written out, and where those stand in it. */
class Revealed(val text: String, val marks: List<IntRange>) {
    /** How many characters were written out. */
    val hidden: Int get() = marks.size
}

/**
 * The code points with the Unicode property Default_Ignorable_Code_Point (DerivedCoreProperties, Unicode 16), as
 * ranges. Kept here as a table: what a phone's own tables say depends on its Android version, and a character that an
 * old phone does not know must not pass for that reason.
 */
internal val DEFAULT_IGNORABLE: List<IntRange> = listOf(
    0x00ad..0x00ad, 0x034f..0x034f, 0x061c..0x061c, 0x115f..0x1160, 0x17b4..0x17b5, 0x180b..0x180f, 0x200b..0x200f,
    0x202a..0x202e, 0x2060..0x206f, 0x3164..0x3164, 0xfe00..0xfe0f, 0xfeff..0xfeff, 0xffa0..0xffa0, 0xfff0..0xfff8,
    0x1bca0..0x1bca3, 0x1d173..0x1d17a, 0xe0000..0xe0fff,
)

/** Controls (Cc), the separators of lines and paragraphs (Zl, Zp), format characters (Cf) that are not in the table above, and the blank of Braille. */
private val OTHER_HIDDEN: List<IntRange> = listOf(
    0x0000..0x001f, 0x007f..0x009f, 0x0600..0x0605, 0x06dd..0x06dd, 0x070f..0x070f, 0x0890..0x0891, 0x08e2..0x08e2,
    0x2028..0x2029, 0x2800..0x2800, 0xfff9..0xfffb, 0x110bd..0x110bd, 0x110cd..0x110cd, 0x13430..0x1343f,
)

/** Whether a code point draws nothing, or changes how the ones around it are drawn or ordered. */
fun hides(code: Int): Boolean =
    DEFAULT_IGNORABLE.any { code in it } || OTHER_HIDDEN.any { code in it } ||
        // Beyond the tables: what this phone itself calls a format character, has no name for, or keeps for private use.
        Character.getType(code).let { it == Character.FORMAT.toInt() || it == Character.UNASSIGNED.toInt() || it == Character.PRIVATE_USE.toInt() }

/**
 * Writes the hidden characters of [text] out as `<U+202E>`.
 *
 * @param lines keep line feeds as line breaks. Only a block that is labeled as somebody's own words asks for that;
 * everywhere else a line break is a mark like every other control, so that no value can start a line of its own.
 */
fun reveal(text: String, lines: Boolean = false): Revealed {
    val out = StringBuilder(text.length)
    val marks = mutableListOf<IntRange>()
    var at = 0
    while (at < text.length) {
        val code = text.codePointAt(at)
        at += Character.charCount(code)
        // Half a surrogate pair never comes from a strict parser; written out all the same, should one get here.
        val lone = code in 0xd800..0xdfff
        if (!lone && !(hides(code) && !(lines && code == 0x0a))) {
            out.appendCodePoint(code)
            continue
        }
        val start = out.length
        out.append("<U+").append(code.toString(16).uppercase().padStart(4, '0')).append('>')
        marks += start until out.length
    }
    return Revealed(out.toString(), marks)
}

/** The start and the end of a left-to-right run of its own (U+2066, U+2069): the app's own, never a value's. */
private const val ISOLATE = 0x2066
private const val POP = 0x2069

/**
 * A handed value inside a sentence of the app's: its hidden characters written out, and set in a run of its own so
 * that nothing in it reorders the words around it. The result is the app's text: draw it with Say, never reveal it
 * again.
 */
fun iso(value: String): String = buildString {
    appendCodePoint(ISOLATE)
    append(reveal(value).text)
    appendCodePoint(POP)
}

/** How much of a name a prompt takes whole, and what it keeps of the start and the end of a longer one. */
private const val WHOLE = 48
private const val START = 24
private const val END = 12

/**
 * A name inside the words of a prompt, its hidden characters written out. The system gives a prompt a few lines, so a
 * name is never long enough to push out what comes after it: a longer one is its start and its end, with the gap in
 * view and the length of the whole behind it.
 */
fun brief(name: String): String {
    val whole = reveal(name).text
    if (whole.length <= WHOLE) return whole
    val pieces = name.codePoints().toArray().map { reveal(String(Character.toChars(it))).text }
    fun taken(from: List<String>, most: Int): List<String> {
        var left = most
        return from.takeWhile { left -= it.length; left >= 0 }
    }
    return taken(pieces, START).joinToString("") + "..." + taken(pieces.asReversed(), END).asReversed().joinToString("") +
        " (${pieces.size} characters)"
}
