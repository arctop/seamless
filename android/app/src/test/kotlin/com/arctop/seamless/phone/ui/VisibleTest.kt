package com.arctop.seamless.phone.ui

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * What a screen does with a handed value besides marking it: nothing is cut in silence. The marking itself is :core's,
 * and tested there (core's VisibleTest). Every character under test is made from its number here.
 */
class VisibleTest {
    private fun cp(code: Int): String = String(Character.toChars(code))

    @Test
    fun theScreensOfWorkAndDiaryGetTheSameRunOfItsOwn() {
        val value = "ab" + cp(0x202e) + "cd"
        assertEquals(com.arctop.seamless.phone.core.iso(value), iso(value))
    }

    @Test
    fun aValueThatShouldBePlainSaysWhenItIsNot() {
        assertFalse(outsideAscii("example-ops"))
        assertFalse(outsideAscii("/Users/someone/repos/example ops"))
        assertTrue(outsideAscii("example-" + cp(0x43e) + "ps"))
        assertTrue(outsideAscii("example" + cp(0x200b) + "-ops"))
        assertTrue(outsideAscii("example" + cp(0x0a) + "-ops"))
    }

    @Test
    fun aFoldSaysHowMuchItHolds() {
        assertEquals("abc" to 0, folded("abc", 3))
        assertEquals("abc" to 2, folded("abcde", 3))
        // By code points, never through the middle of one.
        val face = cp(0x1f600)
        assertEquals(face + face to 1, folded(face + face + face, 2))
    }

    @Test
    fun aDigestIsGroupedForComparingAndSaysThatItIsShortened() {
        val digest = "sha256:" + "0123456789abcdef".repeat(4)
        assertEquals("0123 4567 89ab ... cdef", grouped(digest))
        assertEquals("0123 4567", grouped("01234567"))
    }
}
