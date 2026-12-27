package com.arctop.seamless.phone.work

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** Somebody's markdown as plain text. */
class ProseTest {
    private fun drawn(text: String) = linesOf(text).map { it.sort to it.text }

    @Test
    fun aHeadingAndAListAreToldApart() {
        assertEquals(
            listOf(Sort.Heading to "Why", Sort.Blank to "", Sort.Text to "Because.", Sort.Entry to "one", Sort.Entry to "two", Sort.Entry to "third"),
            drawn("## Why ##\n\nBecause.\n- one\n  * two\n3. third\n"),
        )
        assertEquals(listOf("\u2022", "\u2022", "3."), linesOf("- one\n  * two\n3. third").map { it.mark })
        assertEquals(listOf(0, 1, 0), linesOf("- one\n  * two\n3. third").map { it.depth })
    }

    @Test
    fun aLinkIsItsWordsAndItsAddress() {
        assertEquals("the guide (https://docs.example/a) and b", unlinked("[the guide](https://docs.example/a) and b"))
        assertEquals("https://good.example (https://other.example)", unlinked("[https://good.example](https://other.example)"))
        assertEquals("a picture (https://docs.example/p.png)", unlinked("![a picture](https://docs.example/p.png)"))
        assertEquals("https://docs.example/a", unlinked("[https://docs.example/a](https://docs.example/a)"))
        // What is no plain link stays as it was written: its address is in view all the same.
        assertEquals("[a](https://docs.example/b_(c))", unlinked("[a](https://docs.example/b_(c))"))
    }

    @Test
    fun codeIsDrawnAsItStands() {
        assertEquals(
            listOf(Sort.Text to "Run", Sort.Code to "# not a heading", Sort.Code to "- [a](b)", Sort.Text to "then"),
            drawn("Run\n```sh\n# not a heading\n- [a](b)\n```\nthen"),
        )
    }

    @Test
    fun aHiddenCharacterStaysInTheLine() {
        // What draws it (Foreign) writes it out; reading the lines must not lose it.
        assertEquals("a\u202eb", linesOf("- a\u202eb").single().text)
        assertEquals("a\rb", linesOf("a\rb").single().text)
        assertEquals("\ta", linesOf("\ta").single().text)
    }

    @Test
    fun aLongTextSaysHowMuchIsFolded() {
        assertEquals("short" to 0, opening("short"))
        val (first, more) = opening("x".repeat(2000))
        assertEquals(900, first.length)
        assertEquals(1100, more)
        val lines = (1..40).joinToString("\n") { "line number $it of a list" }
        val (top, rest) = opening(lines)
        assertEquals(14, top.lines().size)
        assertEquals(lines.length, top.length + rest)
        // Two code units, one character.
        assertEquals(100, opening("\ud83d\ude00".repeat(1000)).second)
    }

    @Test(timeout = 5_000)
    fun aTextMadeToBeSlowIsRead() {
        for (text in listOf("[".repeat(200_000), "](".repeat(100_000), "# x" + " ".repeat(200_000) + "y", "#".repeat(200_000), "- ".repeat(100_000), "[a](".repeat(50_000))) {
            assertTrue(linesOf(text).isNotEmpty())
        }
    }
}
