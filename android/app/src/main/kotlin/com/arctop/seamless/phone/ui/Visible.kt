package com.arctop.seamless.phone.ui

// What a screen does with a handed value besides marking it. The marking itself (reveal, iso, hides) is :core's
// (core/Visible.kt), where the prompt's words are written through it too: there is one such function, and it is not
// here. Where the app shortens a value it says by how much.

/**
 * A handed value inside a sentence of the app's, as [com.arctop.seamless.phone.core.iso] sets it. This name is kept
 * for the screens of work/ and diary/, which import it from here; it is the same function, not a second one.
 */
fun iso(value: String): String = com.arctop.seamless.phone.core.iso(value)

/** Whether a value that should be plain (a project, a session, a program, a path, a repository, a model) holds a character outside printable ASCII. */
fun outsideAscii(value: String): Boolean = value.any { it.code !in 0x20..0x7e }

/**
 * The first [limit] code points of [text], and how many more there are. The app never shortens a value without
 * saying by how much.
 */
fun folded(text: String, limit: Int): Pair<String, Int> {
    val count = text.codePointCount(0, text.length)
    if (count <= limit) return text to 0
    return text.substring(0, text.offsetByCodePoints(0, limit)) to count - limit
}

/** A long hex digest in groups of four, as a person compares one: the first [groups] of them, and the last. */
fun grouped(digest: String, groups: Int = 3): String {
    val hex = digest.substringAfter(':')
    if (hex.length <= 4 * (groups + 1)) return hex.chunked(4).joinToString(" ")
    return hex.take(4 * groups).chunked(4).joinToString(" ") + " ... " + hex.takeLast(4)
}
