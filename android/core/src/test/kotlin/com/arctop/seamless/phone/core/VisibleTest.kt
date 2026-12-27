package com.arctop.seamless.phone.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * The one function every handed value is drawn through, on a screen and in a prompt: nothing in it hides or turns the
 * line. It holds rule 5 of the vectors' README: a mark for every control and format character, the separators of
 * lines and paragraphs, everything that is default-ignorable and U+2800; a line break too, but in a block labeled as
 * somebody's words; and each value in one left-to-right run of its own. Every character under test is made from its
 * number here, so that this file holds none of them.
 */
class VisibleTest {
    private fun cp(code: Int): String = String(Character.toChars(code))

    private fun mark(code: Int): String = "<U+%04X>".format(code)

    @Test
    fun everyDefaultIgnorableCodePointIsWrittenOut() {
        // The ones the reviewer named, which a drop of Cc and Cf leaves in place, first.
        for (code in listOf(0x115f, 0x1160, 0x3164, 0xffa0, 0x034f, 0xfe00, 0xfe0f, 0xe0100, 0xe01ef, 0x2800, 0x00ad, 0x180e, 0x17b4)) {
            val shown = reveal("a" + cp(code) + "b")
            assertEquals(mark(code), "a" + mark(code) + "b", shown.text)
            assertEquals(1, shown.hidden)
        }
        // And the whole table, by its ranges: both ends of each.
        for (range in DEFAULT_IGNORABLE) {
            for (code in listOf(range.first, range.last)) {
                assertTrue(mark(code), hides(code))
                assertEquals(mark(code), reveal(cp(code)).text)
            }
        }
        assertEquals(17, DEFAULT_IGNORABLE.size)
    }

    @Test
    fun controlsFormatsAndSeparatorsAreWrittenOut() {
        val hidden = listOf(
            0x00, 0x09, 0x0a, 0x0d, 0x1b, 0x7f, 0x85, 0x200b, 0x200d, 0x200e, 0x200f, 0x202a, 0x202e, 0x2066, 0x2069, 0x2028,
            0x2029, 0xfeff, 0x061c, 0x06dd,
        )
        for (code in hidden) assertEquals(mark(code), mark(code), reveal(cp(code)).text)
        // Letters of every script, marks that combine, and emoji are text: they stay.
        val text = listOf("plain ASCII ~", cp(0xe9), "e" + cp(0x301), cp(0x20ac), cp(0x5e9) + cp(0x5dc), cp(0x65e5) + cp(0x672c), cp(0x1f600))
        for (plain in text) {
            assertEquals(plain, reveal(plain).text)
            assertEquals(0, reveal(plain).hidden)
        }
    }

    @Test
    fun aLineBreakIsAMarkExceptInsideSomebodysWords() {
        val feed = cp(0x0a)
        assertEquals("one" + mark(0x0a) + "two", reveal("one" + feed + "two").text)
        assertEquals("one" + feed + "two", reveal("one" + feed + "two", lines = true).text)
        // A carriage return, and the separators that break a line without being a line feed, never break one.
        assertEquals(
            "one" + mark(0x0d) + feed + "two" + mark(0x2028) + "three",
            reveal("one" + cp(0x0d) + feed + "two" + cp(0x2028) + "three", lines = true).text,
        )
    }

    @Test
    fun theMarksSayWhereTheHiddenCharactersStand() {
        val shown = reveal("ab" + cp(0x202e) + "cd" + cp(0x200b))
        assertEquals("ab<U+202E>cd<U+200B>", shown.text)
        assertEquals(listOf(2..9, 12..19), shown.marks)
    }

    @Test
    fun theAwkwardReasonOfTheVectorsShowsEverythingItHides() {
        val facts = Facts.read(Vectors.cases("facts.json").single { it.text("name") == "access-lock-awkward-text" }.bytes("bytes"))
        val shown = reveal(facts.reason, lines = true)
        assertTrue(shown.text, shown.hidden > 0)
        // Nothing that hides is left in what is drawn, line feeds aside.
        var at = 0
        while (at < shown.text.length) {
            val code = shown.text.codePointAt(at)
            at += Character.charCount(code)
            assertTrue(mark(code) + " is drawn as it is", code == 0x0a || !hides(code))
        }
    }

    @Test
    fun aValueInASentenceStandsInARunOfItsOwn() {
        val shown = iso("ab" + cp(0x202e) + "cd")
        assertEquals(0x2066, shown.codePointAt(0))
        assertEquals(0x2069, shown.codePointAt(shown.length - 1))
        // The only format characters in it are the app's own two, around the value.
        assertEquals("ab<U+202E>cd", shown.substring(1, shown.length - 1))
        // A value that brings an end of a run of its own cannot close the app's.
        assertEquals("a<U+2069>b", iso("a" + cp(0x2069) + "b").let { it.substring(1, it.length - 1) })
    }
}
