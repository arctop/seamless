package com.arctop.seamless.phone.session

import com.arctop.seamless.phone.core.Leaf
import com.arctop.seamless.phone.link.Ended
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File

class RecordFileTest {
    @get:Rule
    val folder = TemporaryFolder()

    private val reach = Reach("https://seamless.example.test:8443", true, Leaf.parse("ab".repeat(32)))
    private val pairing = Pairing(reach, "01PH0NE0000000000000000000", "phone-one", "0123456789abcdef", "", "01CREDENT000000000000000000")
    private val whole = Record(pairing, listOf(Leaving(reach.copy(pinned = false), "01PH0NE0000000000000000001", "ffff", since = 2_500_000_000, tries = 3)), Ended.Unpaired, true)

    @Test
    fun whatWasWrittenIsRead() {
        val file = RecordFile(folder.root)
        assertEquals(Record(), (file.read() as Read.Whole).record)
        file.write(whole)
        assertEquals(whole, (RecordFile(folder.root).read() as Read.Whole).record)
        file.write(Record())
        assertEquals(Record(), (file.read() as Read.Whole).record)
        assertFalse("nothing is left beside the file", File(folder.root, "pairing.json.new").exists())
    }

    @Test
    fun theFileHoldsNoKeyNoTokenAndNothingOfTheServers() {
        RecordFile(folder.root).write(whole)
        val text = File(folder.root, "pairing.json").readText()
        val members = Regex("\"([a-z_]+)\":").findAll(text).map { it.groupValues[1] }.toSet()
        assertEquals(setOf("v", "pairing", "url", "pinned", "leaf", "device", "name", "keys", "code", "credential", "leaving", "since", "tries", "ended", "renewed"), members)
        assertFalse("seamless_ps_" in text)
    }

    @Test
    fun aFileThatIsNotWholeIsSaidToBeUnreadableAndIsLeftAsItIs() {
        val file = File(folder.root, "pairing.json")
        RecordFile(folder.root).write(whole)
        val good = file.readText()
        val broken = listOf(
            "", "{", good.dropLast(1), good.take(good.length / 2), "$good$good", good.replace("\"v\":\"2\"", "\"v\":\"3\""),
            // A leaving entry of this version has its end, in digits: without one, or with another form, it is no record.
            good.replace(",\"since\":\"2500000000\"", ""), good.replace("\"tries\":\"3\"", "\"tries\":\"03\""),
            good.replace("\"tries\":\"3\"", "\"tries\":\"-1\""), good.replace("\"since\":\"2500000000\"", "\"since\":\"soon\""),
            good.replace("\"pinned\":\"yes\"", "\"pinned\":\"maybe\""), good.replace("https://", "http://"),
            good.replace("\"renewed\":\"yes\"", "\"renewed\":\"yes\",\"token\":\"x\""), good.replace("01PH0NE", "01ph0ne"),
            good.replace("\"ended\":\"Unpaired\"", "\"ended\":\"Whatever\""), "[]", "null",
        )
        for (text in broken) {
            file.writeText(text)
            assertTrue(text, RecordFile(folder.root).read() is Read.Unreadable)
            assertEquals("the file is not touched", text, file.readText())
        }
    }

    @Test
    fun aRecordOfTheVersionBeforeIsReadAndItsLeavingEntriesHaveNoDateYet() {
        val file = File(folder.root, "pairing.json")
        RecordFile(folder.root).write(whole)
        val now = file.readText()
        assertTrue(now, "\"v\":\"2\"" in now && "\"since\":\"2500000000\",\"tries\":\"3\"" in now)
        // What the version before wrote: no end for an entry.
        val before = now.replace("\"v\":\"2\"", "\"v\":\"1\"").replace(",\"since\":\"2500000000\",\"tries\":\"3\"", "")
        file.writeText(before)
        val read = (RecordFile(folder.root).read() as Read.Whole).record
        assertEquals(whole.copy(leaving = whole.leaving.map { it.copy(since = 0, tries = 0) }), read)
        // And an entry of that version with an end is not of that version.
        file.writeText(now.replace("\"v\":\"2\"", "\"v\":\"1\""))
        assertTrue(RecordFile(folder.root).read() is Read.Unreadable)
    }

    @Test
    fun aWriteThatNeverFinishedLeavesTheOldFile() {
        RecordFile(folder.root).write(whole)
        // What a crash in the middle of the next write leaves: half a file beside the whole one.
        File(folder.root, "pairing.json.new").writeText("{\"v\":\"1\",\"pai")
        assertEquals(whole, (RecordFile(folder.root).read() as Read.Whole).record)
        assertFalse(File(folder.root, "pairing.json.new").exists())
    }
}
