package com.arctop.seamless.phone.pair

import com.arctop.seamless.phone.Vectors
import com.arctop.seamless.phone.Vectors.text
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

/** The pairing text against the server's own lines (internal/phonemsg/testdata/vectors/pairing.json). */
class PairingTextTest {
    @Test
    fun theServersLinesAreRead() {
        for (line in Vectors.pairingTexts) {
            val read = PairingText.parse(line.text("text"))
            assertEquals(line.text("name"), line.text("origin"), read.origin.url)
            assertEquals(line.text("name"), line.text("leaf"), read.leaf.text)
            // Written again, it is the server's line: the space around a pasted one is all that is dropped.
            assertEquals(line.text("name"), line.text("text").trim(), read.text)
        }
    }

    @Test
    fun anythingElseIsRefusedWhole() {
        assertTrue(Vectors.noPairingTexts.size > 30)
        for (line in Vectors.noPairingTexts) {
            assertThrows("${line.text("name")}: ${line.text("why")}", PairingText.Refused::class.java) { PairingText.parse(line.text("text")) }
        }
    }
}
