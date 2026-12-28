package com.arctop.seamless.phone.decide

import com.arctop.seamless.phone.FakeServer
import com.arctop.seamless.phone.Vectors
import com.arctop.seamless.phone.api.Extra
import com.arctop.seamless.phone.api.LinkApi
import com.arctop.seamless.phone.api.Row
import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.Decisions
import com.arctop.seamless.phone.core.Facts
import com.arctop.seamless.phone.core.Hash
import com.arctop.seamless.phone.core.Item
import com.arctop.seamless.phone.core.Wording
import com.arctop.seamless.phone.core.iso
import com.arctop.seamless.phone.home.rowWords
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** What a decision screen says, before it is drawn: from the sealed bytes, and from nothing an answer says beside them. */
class SheetTest {
    private fun row(name: String): Row.Whole =
        Row.Whole(Item.read(Vectors.items.getValue(name)), read = true, facts = Vectors.facts[name]?.let { Facts.read(it) })

    /** What became of a decision, and a proposal's members, are told in words: the server's own names are for programs. */
    @Test
    fun theServersNamesAreToldInWords() {
        val told = Words.result("expires_at", "2026-12-26T15:00:00Z")
        assertTrue(told, told.startsWith("Until: "))
        assertFalse("a time is told in this phone's zone, not as it was written: $told", "T15:00:00Z" in told)
        for (name in listOf("expires_at", "reviewed_at", "status", "state", "batch_hash", "a_name_of_a_later_release")) {
            assertFalse(name, "_" in Words.result(name, "x"))
        }
        assertEquals(iso("A name of a later release"), Words.plainly("a_name_of_a_later_release"))
        assertEquals(iso("Target.project"), Words.plainly("target.project"))
        // A value is never changed: an id with an underscore stays that id.
        assertTrue(Words.result("item", "some_name").contains("some_name"))
    }

    @Test
    fun everyItemOfTheVectorsHasASheetMadeOfItsOwnBytes() {
        assertTrue(Vectors.items.size >= 33)
        for (name in Vectors.items.keys) {
            val row = row(name)
            val sheet = sheetOf(row)
            val item = row.item
            assertEquals(name, item.hash.text, sheet.hash)
            // The app has a word for every kind the server lists.
            assertEquals(name, Wording.kinds.getValue(item.kind), sheet.kindWord)
            assertTrue(name, sheet.title.isNotBlank())
            // Every decision the item offers is on the sheet, and a phone signs exactly the ones its own table says.
            assertEquals(name, item.decisions.map { it.name }, sheet.acts.map { it.decision })
            for (act in sheet.acts) {
                val known = Decisions.row(item.kind, act.decision)
                if (known?.phone != Decisions.Phone.SIGNS) assertFalse("$name ${act.decision}", act.signs)
                assertTrue("$name ${act.decision}: no word", act.label.isNotBlank() && act.label[0].code != 0x2066)
            }
            // A row with nothing read beside its bytes has nothing unsigned, nothing held and nothing that differs.
            assertTrue(name, sheet.unsigned.isEmpty() && sheet.unsignedSaid.isEmpty() && sheet.held.isEmpty() && sheet.heldSaid.isEmpty())
            assertTrue(name, sheet.mismatched.isEmpty())
            if (row.facts == null) {
                // Every line of evidence is drawn: as somebody's words, as a stated value, or as the digest to compare.
                // (The project stands once: a line that only says it again is not drawn a second time.)
                // (A question stands in the title's place, so the task's own name is a line more.)
                val asks = if (item.kind == "gates" && !item.question?.value.isNullOrEmpty()) 1 else 0
                val again = item.evidence.count { it.name == "project" && !it.words && it.value == item.project && item.project.isNotEmpty() }
                assertEquals(name, item.evidence.size - again + asks + (if (item.project.isEmpty()) 0 else 1) + (if (item.since.isEmpty()) 0 else 1),
                    sheet.said.size - (if (item.question == null) 0 else 1) + sheet.signed.size + (if (sheet.compare == null) 0 else 1))
            } else {
                // A request is drawn from its facts: the warnings, the reason whole, and who asks.
                assertEquals(name, row.facts!!.warnings, sheet.warnings)
                assertEquals(name, row.facts!!.reason, sheet.said.single().text)
                assertTrue(name, sheet.signed.any { it.label == "Facts digest" && it.value == row.facts!!.digest })
            }
        }
    }

    @Test
    fun aPairingOfAnotherPhoneIsNeverSignedHere() {
        for (name in Vectors.items.keys) {
            val row = row(name)
            if (row.item.kind != "device-pairing") continue
            val device = row.item.line("device")?.value
            val approve = sheetOf(row).acts.firstOrNull { it.decision == "approve" } ?: continue
            assertEquals(name, device in setOf("relay", "key"), approve.signs)
        }
    }

    @Test
    fun aLockIsNeverSaidToBeNotLocked() {
        for (name in Vectors.facts.keys) {
            val sheet = sheetOf(row(name))
            val lock = sheet.signed.single { it.label == "The lock" }.value
            assertFalse(name, "not locked" in lock.lowercase())
            val facts = row(name).facts!!
            if (facts.kind == "request") assertTrue(name, "request to open the project's lock" in lock)
            if (facts.kind == "refresh") assertTrue(name, "request to keep the project's lock open" in lock)
        }
    }

    @Test
    fun whatTheAnswerSaysBesideTheBytesIsNotDrawn() = runBlocking {
        // The answer names another title, kind and project than its sealed bytes do.
        val other = """"title":"Something else entirely","kind":"access","project":"example-other","evidence":[],"decisions":[{"name":"approve-all"}]"""
        val server = FakeServer().apply { things += Vectors.thing("held-write", beside = other) }
        val api = LinkApi(server)
        val sealed = Item.read(Vectors.items.getValue("held-write"))
        for (row in listOf(api.queue().rows.single(), api.one(sealed.id))) {
            row as Row.Whole
            assertEquals(sealed.hash, row.item.hash)
            val sheet = sheetOf(row)
            val drawn = listOf(sheet.title, sheet.kindWord, sheet.project, sheet.who) + sheet.signed.flatMap { listOf(it.value) + it.values } +
                sheet.said.map { it.text } + sheet.unsigned.map { it.value } + sheet.acts.map { it.decision }
            assertTrue(drawn.none { "Something else" in it || "example-other" in it || "approve-all" in it })
            assertEquals("Held write", sheet.kindWord)
            assertEquals(sealed.project, sheet.project)
            assertEquals(sealed.decisions.map { it.name }, sheet.acts.map { it.decision })
        }
    }

    @Test
    fun anAnswerWhoseIdOrFlagDisagreesWithItsBytesIsNotTakenAtItsWord() = runBlocking {
        val server = FakeServer().apply { things += Vectors.thing("held-write") }
        val sealed = Item.read(Vectors.items.getValue("held-write"))
        val body = String(server.get("needs?limit=200").body)
        // Another id around the same bytes: the item is not read, and nothing of it is shown.
        server.say("needs", 200, body.replace("\"id\":\"${sealed.id}\"", "\"id\":\"held:01MA0000000000000000009999\""))
        assertTrue(LinkApi(server).queue().rows.single() is Row.Unread)
        // "blocks" said otherwise: the bytes decide.
        assertTrue(sealed.blocks)
        server.say("needs", 200, body.replace("\"blocks\":true", "\"blocks\":false"))
        assertTrue((LinkApi(server).queue().rows.single() as Row.Whole).item.blocks)
        // An item the server could not seal has no bytes to read.
        server.say("needs", 200, """{"count":1,"state":"s","items":[{"id":"${sealed.id}","blocks":true,"unsealed":true}],"locked":[],"unlocked":[]}""")
        assertTrue(LinkApi(server).queue().rows.single() is Row.Unread)
        // One asked for, another answered.
        val gate = Vectors.thing("gate")
        server.things += gate
        server.say("item", 200, String(server.get("item?id=" + gate.item.id).body))
        assertTrue(LinkApi(server).one(sealed.id) is Row.Unread)
    }

    @Test
    fun whatTheServersOwnTestsRefuseIsNotShown() = runBlocking {
        val reads = mutableSetOf<String>()
        for ((what, name, bytes) in Vectors.refused) {
            val server = FakeServer()
            val sealed = Base64Url.encode(bytes)
            reads += what
            when (what) {
                "item" -> {
                    server.say("needs", 200, """{"count":1,"state":"s","items":[{"id":"gates:x","blocks":true,"sealed":"$sealed"}],"locked":[],"unlocked":[]}""")
                    assertTrue(name, LinkApi(server).queue().rows.single() is Row.Unread)
                }
                "facts" -> {
                    val item = Vectors.thing("access-lock")
                    server.say("item", 200, """{"id":"${item.item.id}","blocks":true,"sealed":"${Base64Url.encode(item.sealed)}","facts":"$sealed","detail":[],"unlocked":[]}""")
                    assertTrue(name, LinkApi(server).one(item.item.id) is Row.Unread)
                }
                "entry" -> {
                    val item = Vectors.thing("proposals")
                    server.say("item", 200, """{"id":"${item.item.id}","blocks":false,"sealed":"${Base64Url.encode(item.sealed)}","entries":[{"id":"01MA0000000000000000000331","sealed":"$sealed"}],"detail":[],"unlocked":[]}""")
                    val review = LinkApi(server).review()
                    assertTrue(name, review.entries.isEmpty() && review.unread == 1)
                }
            }
        }
        assertTrue(reads.toString(), "item" in reads)
    }

    @Test
    fun theFactsOfAnotherRequestAreNotDrawnUnderThisOne() = runBlocking {
        val item = Vectors.thing("access-lock")
        val server = FakeServer().apply { things += FakeServer.Thing(item.sealed, Vectors.facts.getValue("access-grant")) }
        assertTrue(LinkApi(server).one(item.item.id) is Row.Unread)
    }

    @Test
    fun aQuestionNamesTheTaskItIsAbout() {
        val row = row("gate")
        assertTrue(row.item.title.isNotEmpty() && !row.item.question?.value.isNullOrEmpty())
        val sheet = sheetOf(row)
        assertTrue(sheet.title.contains(row.item.question!!.value))
        assertEquals(row.item.title, sheet.signed.single { it.label == "The task" }.value)
    }

    @Test
    fun aServerThatKnowsNoProcessIsNotDrawnAsTheAdministrators() {
        val asked = row("access-grant-read-only")
        val known = String(Vectors.facts.getValue("access-grant-read-only"))
        val drawn = { pid: String, uid: String, program: String ->
            val facts = listOf("pid" to pid, "uid" to uid, "program" to program).fold(known) { text, (member, value) ->
                text.replace(Regex("\"$member\":\"[^\"]*\""), "\"$member\":\"$value\"")
            }
            assertNotEquals(known, facts)
            sheetOf(Row.Whole(asked.item, read = true, facts = Facts.read(facts.toByteArray())))
        }
        val labels = { sheet: Sheet -> sheet.signed.map { it.label } }
        val three = listOf("User id", "Program", "Process")
        assertTrue(labels(sheetOf(asked)).containsAll(three))
        // The server writes a number in any case (internal/approval/phone_facts.go): 0 for a process it does not know.
        for (sheet in listOf(drawn("0", "0", ""), drawn("", "0", ""))) {
            assertFalse("User id" in labels(sheet))
            assertFalse("Program" in labels(sheet))
            assertTrue(sheet.signed.single { it.label == "Process" }.value.contains("does not know"))
        }
        // What it does know is never hidden behind these words.
        assertTrue(labels(drawn("0", "501", "")).containsAll(three))
        assertTrue(labels(drawn("0", "0", "claude")).containsAll(three))
    }

    /** Home's row of a request that no session is named for: the program alone, by the name the console gives it. */
    @Test
    fun aRowNamesAProgramByItsNameAndTheItemsScreenByItsWholePath() {
        val name = Vectors.items.keys.single { Vectors.items.getValue(it).decodeToString().contains("/usr/local/bin/example-tool") }
        fun asked(program: String) = Row.Whole(
            Item.read(Vectors.items.getValue(name).decodeToString().replace("/usr/local/bin/example-tool", program).toByteArray()),
        )
        fun row(program: String) = rowWords(asked(program), 0).sub.substringBefore(", asks")

        assertEquals(iso("example-tool"), row("/usr/local/bin/example-tool"))
        assertEquals(iso("claude"), row("/Users/one/a/very/long/way/to/bin/claude"))
        // Claude Code's own install names the binary by its version alone, which says nothing.
        assertEquals(iso("Claude Code 2.1.319"), row("/home/one/.local/share/claude/versions/2.1.319"))
        assertEquals(iso("Claude Code 2.1.319"), row("2.1.319"))
        // What has no name at its end is told whole, and so is a version of something else.
        for (odd in listOf("/opt/tool/", "/", "/opt/tool/1.2.3", "/opt/tool/versions/2.1.319", "/opt/tool/ ", "/opt/tool/..", "tool")) assertEquals(iso(odd), row(odd))
        // The name goes through what every handed value goes through: nothing in it is hidden, or turns the words after it.
        assertEquals(iso("claude\u202e\u200b"), row("/opt/claude\u202e\u200b"))
        assertTrue(row("/opt/claude\u202e"), "<U+202E>" in row("/opt/claude\u202e") && "\u202e" !in row("/opt/claude\u202e"))
        assertEquals(iso("/opt/\u202e"), row("/opt/\u202e"))

        // The request's own screen has the path, whole.
        assertEquals(iso("/usr/local/bin/example-tool"), sheetOf(asked("/usr/local/bin/example-tool")).who)
    }

    /** A session's name, and what the server itself made of the program, come before the path. */
    @Test
    fun aRowOfARequestWithASessionNamesTheSession() {
        val whole = row("access-grant-read-only")
        assertTrue(whole.item.asker.program.contains('/'))
        assertEquals(iso(whole.item.asker.name), rowWords(Row.Whole(whole.item), 0).sub.substringBefore(", asks"))
    }

    /** Several tasks take one signature: what is said of it afterwards counts them. */
    @Test
    fun aDecisionOverSeveralTasksIsToldAsSeveral() {
        assertEquals("Approve the task", doneWords("step-approval", "approve", 1))
        assertEquals("Approve 3 tasks", doneWords("step-approval", "approve", 3))
        assertEquals("Deny", doneWords("access", "deny", 1))
    }

    /** What the server's live detail names (internal/needs/detail.go) reads as words, not as a member of an answer. */
    @Test
    fun theNamesOfTheLiveDetailHaveWords() {
        val names = listOf(
            "lease_expires", "holder_status", "holder_seen", "holder_last_event", "last_transition", "chain", "steps", "diff", "filed_for", "filed_via",
            "item", "replaces", "moves_to", "supersedes", "proposal_kind",
        )
        for (name in names) {
            assertNotEquals(Words.line("no-such-name").replace("no-such-name", name), Words.line(name))
        }
    }

    @Test
    fun theWordsOfTheScreenReadAsAPersonSaysThem() {
        assertEquals("8 hours", Words.span("8h0m0s"))
        assertEquals("1 hour 30 minutes", Words.span("1h30m0s"))
        assertEquals("a conversation", Words.counted("board-conversation", 1))
        assertEquals("3 held writes", Words.counted("held", 3))
        // A word this app does not know is shown as it came, set apart.
        assertTrue(Words.span("soon").contains("soon"))
        assertTrue(Words.counted("something-new", 2).contains("something-new"))
    }

    @Test
    fun aTaskWhoseTextIsCutIsNotWholeInAList() {
        assertTrue(listsWhole(row("step-approval")))
        assertFalse(listsWhole(row("step-approval-long-body")))
    }

    /** Whatever a task's own screen warns of keeps it out of a list, which says none of it. */
    @Test
    fun aTaskWithAnyMarkIsNotWholeInAList() {
        val plain = Vectors.items.getValue("step-approval").decodeToString()
        fun changed(from: String, to: String): Row.Whole {
            assertTrue(from, from in plain)
            return Row.Whole(Item.read(plain.replaceFirst(from, to).toByteArray()), read = true)
        }
        // A Cyrillic letter that looks like the Latin one.
        val twin = Char(0x0430)
        val sum = Hash.sum(listOf("Keep 30" + Char(10) + "days.")).text
        val body = "\"name\":\"body\",\"sum\":\"\""
        for ((row, mark) in listOf(
            changed("\"name\":\"cx/9f\"", "\"name\":\"cx/9f$twin\"") to "The asker's name holds characters outside plain ASCII",
            changed("_example_dispatch", "_ex${twin}mple_dispatch") to "The asker's name holds characters outside plain ASCII",
            changed("\"program\":\"\"", "\"program\":\"/opt/${twin}gent\"") to "The asker's name holds characters outside plain ASCII",
            changed("\"project\":\"example-ops\"", "\"project\":\"ex${twin}mple-ops\"") to "Holds characters outside plain ASCII",
            changed(body, "\"name\":\"body\",\"sum\":\"$sum\"") to "Shown on one line: the stored text has line breaks or other spacing",
        )) {
            assertEquals(listOf(mark), sheetOf(row).marks)
            assertFalse(mark, listsWhole(row))
        }
        assertEquals(emptyList<String>(), sheetOf(changed("example-ops", "example-two")).marks)

        // The stored text with its line break, read whole: it stands in place of the one line, and nothing is left to say.
        val item = changed(body, "\"name\":\"body\",\"sum\":\"$sum\"").item
        val whole = { text: String -> Row.Whole(item, read = true, detail = listOf(Extra("body", text, check = "body"))) }
        assertTrue(listsWhole(whole("Keep 30" + Char(10) + "days.")))
        assertFalse("a text that does not hold is no whole one", listsWhole(whole("Keep 3" + Char(10) + "days.")))
    }

    @Test
    fun aListIsTickedOnlyOverWhatWasRead() {
        val picking = Picking(most = 2)
        picking.tick("a", true)
        assertEquals(emptyList<String>(), picking.picked)
        picking.tickRead()
        assertEquals(emptyList<String>(), picking.picked)
        picking.sawEnd("b")
        picking.sawEnd("a")
        picking.tickRead()
        assertEquals(listOf("a", "b"), picking.picked)
        // Never more than one signature takes, and never one that left the list.
        picking.sawEnd("c")
        picking.tick("c", true)
        assertEquals(listOf("a", "b"), picking.picked)
        picking.keep(setOf("b", "c"))
        assertEquals(listOf("b"), picking.picked)
        assertFalse(picking.isRead("a"))
        picking.tick("b", false)
        assertEquals(emptyList<String>(), picking.picked)
    }

    @Test
    fun forEveryKindTheSheetIsTheSameWhateverTheAnswerSaysBesideTheBytes() = runBlocking {
        // The answer names another title, kind and project than its sealed bytes do, no evidence, and a decision of its own.
        val other = """"title":"Something else entirely","kind":"not-a-kind","project":"zz-other-project","evidence":[],"decisions":[{"name":"approve-all"}]"""
        fun drawn(sheet: Sheet): List<String> = listOf(sheet.title, sheet.kindWord, sheet.project, sheet.who, sheet.hash) +
            sheet.warnings.map { it.code + " " + it.text } + sheet.signed.flatMap { listOf(it.label, it.value) + it.values } + sheet.said.map { it.text } +
            sheet.acts.map { it.decision + " " + it.label + " " + it.signs }
        for (name in Vectors.items.keys) {
            val sealed = Item.read(Vectors.items.getValue(name))
            val honest = LinkApi(FakeServer().apply { things += Vectors.thing(name) })
            val lying = LinkApi(FakeServer().apply { things += Vectors.thing(name, beside = other) })
            val pairs = listOf(lying.queue().rows.single() to honest.queue().rows.single(), lying.one(sealed.id) to honest.one(sealed.id))
            for ((told, plain) in pairs) {
                told as Row.Whole
                plain as Row.Whole
                assertEquals(name, sealed.hash, told.item.hash)
                val sheet = drawn(sheetOf(told))
                assertEquals(name, drawn(sheetOf(plain)), sheet)
                assertTrue(name, sheet.none { "Something else" in it || "zz-other-project" in it || "approve-all" in it || "not-a-kind" in it })
                assertEquals(name, sealed.decisions.map { it.name }, sheetOf(told).acts.map { it.decision })
            }
        }
    }
}
