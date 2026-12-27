package com.arctop.seamless.phone.decide

import com.arctop.seamless.phone.Bench
import com.arctop.seamless.phone.TestApprover
import com.arctop.seamless.phone.Vectors
import com.arctop.seamless.phone.Vectors.text
import com.arctop.seamless.phone.api.Row
import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.Decisions
import com.arctop.seamless.phone.core.Facts
import com.arctop.seamless.phone.core.Item
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.Signing
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Signed
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** From the press to the signature and its end, over a server in memory: what is signed, and everything that stops it. */
class DecidingTest {
    private fun bench(case: Vectors.Decision) = Bench(Vectors.serverFor(case))

    /** Makes one of the vectors' decisions as a screen would: every item read and on the stage, the entries too. */
    private fun make(bench: Bench, case: Vectors.Decision): Phase {
        val rows = case.ids.map { bench.shown(it) }
        val entries = if ("entries" in case.params) bench.entries() else emptyList()
        return bench.decide(rows, case.decision, case.params, entries)
    }

    @Test
    fun everyDecisionOfTheVectorsSignsExactlyTheVectorsMessage() {
        assertTrue(Vectors.decisions.size >= 30)
        for (case in Vectors.decisions) {
            val bench = bench(case)
            val phase = make(bench, case)
            assertTrue("${case.name}: $phase", phase is Phase.Done && phase.sent)
            // One prompt, over the very bytes the server's own tests sign.
            assertEquals(case.name, 1, bench.approver.asked.size)
            assertArrayEquals(case.name, case.message, bench.approver.asked.single().message)
            // And what was sent is that signature, with the ticket, the ids and the hashes that were shown.
            val sent = bench.posted("decide").single()
            assertTrue(case.name, Vectors.verifies(case.message, Base64Url.decode(sent.text("signature"))))
            assertEquals(case.name, case.members.text("ticket"), sent.text("ticket"))
            assertEquals(case.name, case.hashes, (sent.members.getValue("items") as Json.Arr).values.map { it.text("hash") })
        }
    }

    @Test
    fun everyKindThatAPhoneSignsHasADecisionInTheVectors() {
        val made = Vectors.decisions.map { bench(it).shown(it.ids.first()).item.kind to it.decision }.toSet()
        val signs = Decisions.rows.filter { it.phone == Decisions.Phone.SIGNS }.map { it.kind to it.decision }.toSet()
        assertEquals(signs, made)
    }

    @Test
    fun nothingIsSignedForAnItemThatNoScreenShows() {
        val case = Vectors.decision("clear-gate")
        val bench = bench(case)
        val row = bench.shown(case.ids.single())
        bench.desk.stage.clear()
        assertEquals(Phase.Stopped(Stop.NotShown), bench.decide(listOf(row), case.decision, case.params))
        assertTrue(bench.approver.asked.isEmpty())
        assertTrue(bench.server.posted.isEmpty())
    }

    @Test
    fun nothingIsSignedForAnotherVersionThanTheOneOnTheScreen() {
        // The same id, two versions: the stage holds one, and a decision on the other does not pass.
        val shown = Bench(Vectors.server("step-approval")).let { it.shown(it.server.things.single().item.id) }
        val other = Bench(Vectors.server("step-approval-without-peer-auth"))
        val now = other.shown(shown.item.id)
        assertFalse(now.item.hash == shown.item.hash)
        assertEquals(Phase.Stopped(Stop.NotShown), other.decide(listOf(shown), "approve"))
        assertTrue(other.approver.asked.isEmpty())
        assertTrue(other.server.posted.isEmpty())
        // And a screen that left takes its item down.
        val bench = Bench(Vectors.server("gate"))
        val row = bench.shown(bench.server.things.single().item.id)
        bench.desk.stage.take(row.item)
        assertEquals(Phase.Stopped(Stop.NotShown), bench.decide(listOf(row), "clear", mapOf("note" to Json.Text(""))))
    }

    @Test
    fun anEntryThatWasNotOnTheScreenIsNotDecided() {
        val case = Vectors.decision("apply-proposals")
        val bench = bench(case)
        val row = bench.shown(case.ids.single())
        val entries = bench.entries()
        bench.desk.stage.clear()
        bench.desk.stage.put(row.item)
        bench.desk.stage.put(entries.first())
        assertEquals(Phase.Stopped(Stop.NotShown), bench.decide(listOf(row), case.decision, case.params, entries))
        assertTrue(bench.approver.asked.isEmpty())
        assertTrue(bench.server.posted.isEmpty())
    }

    /** Another value of the same form: what a server that binds something else would state. */
    private fun otherwise(value: String): String = when {
        value == "yes" -> "no"
        value == "no" -> "yes"
        value.startsWith("sha256:") -> "sha256:" + (if (value.endsWith("0")) "1" else "0").repeat(64)
        else -> value.dropLast(1) + if (value.endsWith("A")) "B" else "A"
    }

    @Test
    fun aMemberOfBindThatThePhoneComputesAndTheAnswerStatesOtherwiseStopsTheSigning() {
        val seen = mutableSetOf<String>()
        for (case in Vectors.decisions) {
            val kind = bench(case).shown(case.ids.first()).item.kind
            for (member in Decisions.row(kind, case.decision)!!.bind.filter { it.from == Decisions.From.PHONE }) {
                val bench = bench(case)
                bench.server.bindOtherwise[member.name] = otherwise(case.bind.getValue(member.name))
                val phase = make(bench, case)
                assertTrue("${case.name} ${member.name}: $phase", phase is Phase.Stopped && phase.why == Stop.AnswerDiffers)
                assertTrue("${case.name} ${member.name}: prompted", bench.approver.asked.isEmpty())
                assertTrue("${case.name} ${member.name}: sent", bench.posted("decide").isEmpty())
                seen += member.name
            }
        }
        // Every member a phone computes, of every row, was moved once.
        assertEquals(setOf("facts", "mark", "batch", "fingerprint", "in_place", "entries"), seen)
    }

    @Test
    fun aMemberTheAnswerLeavesOutOrAddsStopsTheSigning() {
        val case = Vectors.decision("clear-gate")
        val more = bench(case)
        more.server.bindOtherwise["facts"] = "sha256:" + "0".repeat(64)
        assertEquals(Stop.AnswerDiffers, (make(more, case) as Phase.Stopped).why)
        assertTrue(more.approver.asked.isEmpty())
    }

    @Test
    fun anAnswerThatNamesAnotherPhoneOrAnotherKeyIsNotSignedFor() {
        val case = Vectors.decision("approve-access-lock")
        val bench = bench(case)
        bench.server.deviceOtherwise = "01MA0000000000000000000099"
        assertEquals(Phase.Stopped(Stop.OtherPhone), make(bench, case))
        assertTrue(bench.approver.asked.isEmpty())
    }

    @Test
    fun factsThatMovedUnderTheSameItemStopTheSigning() {
        // The screen showed one set of facts; the server binds another under the same item hash.
        val case = Vectors.decision("approve-access-lock")
        val bench = bench(case)
        val row = bench.shown(case.ids.single())
        val other = Vectors.facts.getValue("access-refresh")
        bench.server.bindOtherwise["facts"] = com.arctop.seamless.phone.core.Hash.of(other).text
        val phase = bench.decide(listOf(row), case.decision, case.params)
        assertEquals(Stop.AnswerDiffers, (phase as Phase.Stopped).why)
        assertTrue(bench.approver.asked.isEmpty())
    }

    @Test
    fun anItemThatChangedIsReadAgainAndTheScreenSaysWhatChanged() {
        val bench = Bench(Vectors.server("step-approval"))
        val row = bench.shown(bench.server.things.single().item.id)
        // The server now holds another version of the same task.
        bench.server.things[0] = Vectors.thing("step-approval-without-peer-auth")
        val now = bench.server.things[0].item
        val phase = bench.decide(listOf(row), "approve")
        assertEquals(Stop.Changed, (phase as Phase.Stopped).why)
        assertTrue(phase.detail, phase.detail.isNotEmpty())
        assertTrue(bench.approver.asked.isEmpty())
        assertTrue(bench.posted("decide").isEmpty())
        // The shelf holds the item as it is now, and says that its list is behind.
        assertEquals(now.hash, bench.desk.shelf.row(row.item.id)!!.item.hash)
        assertFalse(bench.desk.shelf.fresh)
        assertTrue(stopWords(phase.why, phase.detail).contains("Nothing was decided"))
    }

    @Test
    fun aTicketThatRanOutBeginsAgainOnceAndAsksForANewTouch() {
        val case = Vectors.decision("release-held-write")
        val once = bench(case)
        once.server.once.getOrPut("decide") { ArrayDeque() }.addLast(once.server.problem(403, "ticket"))
        assertTrue(make(once, case) is Phase.Done)
        assertEquals(2, once.approver.asked.size)
        assertEquals(2, once.posted("decide/begin").size)

        val twice = bench(case)
        repeat(2) { twice.server.once.getOrPut("decide") { ArrayDeque() }.addLast(twice.server.problem(403, "ticket")) }
        assertEquals(Phase.Stopped(Stop.Ticket), make(twice, case))
        assertEquals(2, twice.approver.asked.size)
    }

    @Test
    fun everyRefusalHasItsWordsAndSaysWhetherAnythingWasSigned() {
        val case = Vectors.decision("release-held-write")
        fun begin(status: Int, reason: String, more: String = ""): Phase {
            val bench = bench(case)
            bench.server.once.getOrPut("decide/begin") { ArrayDeque() }.addLast(bench.server.problem(status, reason, more))
            return make(bench, case).also { assertTrue(reason, bench.approver.asked.isEmpty()) }
        }
        assertEquals(Phase.Stopped(Stop.Gone), begin(404, "gone"))
        assertEquals(Phase.Stopped(Stop.Gone, LOCKED), begin(403, "locked"))
        assertTrue("locked again" in stopWords(Stop.Gone, LOCKED))
        assertEquals(Phase.Stopped(Stop.KeptOut), begin(403, "kept_out"))
        assertEquals(Phase.Stopped(Stop.Page), begin(403, "row"))
        assertEquals(Phase.Stopped(Stop.Params), begin(400, "params"))
        assertEquals(Phase.Stopped(Stop.Limit), begin(429, "limit"))
        assertEquals(Phase.Stopped(Stop.Other), begin(503, "server"))
        assertEquals(Phase.Stopped(Stop.Paused, until = "2026-12-26T12:16:00Z"), begin(429, "paused", ""","until":"2026-12-26T12:16:00Z""""))

        fun end(status: Int, reason: String): Phase {
            val bench = bench(case)
            bench.server.once.getOrPut("decide") { ArrayDeque() }.addLast(bench.server.problem(status, reason))
            return make(bench, case)
        }
        assertEquals(Phase.Stopped(Stop.Signature), end(403, "signature"))
        assertEquals(Stop.Cannot, (end(409, "stale") as Phase.Stopped).why)
        assertEquals(Stop.Cannot, (end(409, "held") as Phase.Stopped).why)
        assertEquals(Phase.Stopped(Stop.Unknown), end(503, "server"))

        // The prompt turned away, the phone locked out, the key ended: nothing leaves the phone.
        for ((answer, stop) in listOf(Signed.Cancelled to Stop.Cancelled, Signed.LockedOut to Stop.LockedOut, Signed.KeyEnded to Stop.KeyEnded)) {
            val bench = Bench(Vectors.serverFor(case), TestApprover { answer })
            assertEquals(Phase.Stopped(stop), make(bench, case))
            assertTrue(bench.posted("decide").isEmpty())
        }
        val offline = bench(case)
        val row = offline.shown(case.ids.single())
        offline.server.offline = true
        assertEquals(Phase.Stopped(Stop.Offline), offline.decide(listOf(row), case.decision))

        // Every stop has words of its own, and each says what became of the signature.
        val words = Stop.entries.map { stopWords(it, "detail", "12:16") }
        assertEquals(words.size, words.toSet().size)
        for (stop in Stop.entries) {
            val said = stopWords(stop, "detail", "12:16")
            assertTrue("$stop: $said", listOf("Nothing was signed", "Nothing was decided", "You signed", "after you signed", "paused", "A phone does not", "keeps phones away").any { it in said })
        }
    }

    @Test
    fun aPauseIsKeptOnTheShelfUntilItsTime() {
        val case = Vectors.decision("release-held-write")
        val bench = bench(case)
        bench.server.once.getOrPut("decide/begin") { ArrayDeque() }
            .addLast(bench.server.problem(429, "paused", ""","until":"2026-12-26T12:16:00Z""""))
        make(bench, case)
        assertEquals("2026-12-26T12:16:00Z", bench.desk.shelf.pausedUntil)
        bench.now += 20 * 60_000
        bench.desk.shelf.tick()
        assertEquals("", bench.desk.shelf.pausedUntil)
    }

    @Test
    fun aDecisionThatAPhoneDoesNotMakeIsNeverSigned() {
        val bench = Bench(Vectors.server("warrant"))
        val row = bench.shown(bench.server.things.single().item.id)
        val phase = bench.decide(listOf(row), "sign")
        assertEquals(Stop.NotOffered, (phase as Phase.Stopped).why)
        assertTrue(bench.approver.asked.isEmpty())
        assertTrue(bench.server.posted.isEmpty())
        assertFalse(sheetOf(row).acts.first { it.decision == "sign" }.signs)
        // And one this app has never heard of.
        assertEquals(Stop.NotOffered, (bench.decide(listOf(row), "sign-everything") as Phase.Stopped).why)
        assertTrue(bench.server.posted.isEmpty())
    }

    @Test
    fun thePromptNamesTheDecisionAndNeverAnybodysWords() {
        for (case in Vectors.decisions) {
            val bench = bench(case)
            make(bench, case)
            val asked = bench.approver.asked.single()
            val name = Vectors.itemNamed(case.ids.first(), case.hashes.first())
            val item = com.arctop.seamless.phone.core.Item.read(Vectors.items.getValue(name))
            val facts = Vectors.facts[name]?.let { com.arctop.seamless.phone.core.Facts.read(it) }
            val words = item.evidence.filter { it.words }.map { it.value } + listOfNotNull(item.question?.value, facts?.reason)
            for (said in words.filter { it.length > 12 }) {
                assertFalse("${case.name}: the prompt holds ${said.take(20)}", said in asked.title || said in asked.text)
            }
            assertTrue(case.name, asked.title.isNotBlank())
            // Nothing that hides or turns the line is in the system's prompt.
            assertTrue(case.name, (asked.title + asked.text).none { com.arctop.seamless.phone.core.hides(it.code) })
        }
    }

    @Test
    fun aMoveThatIsForGoodSignsSessionAndNothingElse() {
        val case = Vectors.decision("approve-access-move")
        val bench = bench(case)
        val row = bench.shown(case.ids.single())
        assertTrue(forGood(row.facts!!))
        val chosen = Chosen("session").apply { duration = "4h" }
        val (params, _) = paramsOf(row, "approve", chosen)
        assertEquals("session", (params!!.getValue("duration") as Json.Text).value)
        // A caller that hands a time all the same is refused before anything is asked of the server.
        val phase = bench.decide(listOf(row), "approve", mapOf("access" to Json.Text("read-write"), "duration" to Json.Text("4h")))
        assertEquals(Stop.NotOffered, (phase as Phase.Stopped).why)
        assertTrue(bench.server.posted.isEmpty())
    }

    @Test
    fun accessIsNeverChosenForTheOwner() {
        val case = Vectors.decision("approve-access-grant-read-only")
        val row = bench(case).shown(case.ids.single())
        assertTrue(row.facts!!.accessChoices.size > 1)
        val (params, missing) = paramsOf(row, "approve", Chosen("session"))
        assertEquals(null, params)
        assertEquals("Choose the access first.", missing)
    }

    @Test
    fun openingALockedProjectSignsTheVectorsUnlockMessage() {
        val members = Vectors.unlock.members.getValue("members")
        val server = Vectors.server("gate").apply {
            locked += members.text("project")
            unlockId = members.text("unlock")
            unlockChallenge = members.text("challenge")
        }
        val bench = Bench(server)
        runBlocking {
            bench.desk.shelf.refresh()
            bench.desk.unlocker.open(members.text("project"))
        }
        assertTrue(bench.desk.unlocker.phase.toString(), bench.desk.unlocker.phase is Phase.Done)
        assertArrayEquals(Base64Url.decode(Vectors.unlock.text("message")), bench.approver.asked.single().message)
        assertEquals(listOf(members.text("project")), bench.desk.shelf.queue!!.open.map { it.project })

        // A name that is on no row is not opened, and an answer about another project is not signed for.
        val other = Bench(Vectors.server("gate").apply { locked += "example-finance" })
        runBlocking {
            other.desk.shelf.refresh()
            other.desk.unlocker.open("example-legal")
        }
        assertEquals(Phase.Stopped(Stop.NotShown), other.desk.unlocker.phase)
        assertTrue(other.approver.asked.isEmpty())
        other.server.say("unlock/example-finance/begin", 200, """{"unlock":"01MA0000000000000000000006","project":"example-legal","challenge":"AAAA","credential":"${other.server.credential}","device":"${other.server.device}","expires_at":"2026-12-26T12:05:00Z"}""")
        runBlocking { other.desk.unlocker.open("example-finance") }
        assertEquals(Phase.Stopped(Stop.AnswerDiffers), other.desk.unlocker.phase)
        assertTrue(other.approver.asked.isEmpty())
    }

    @Test
    fun theDemoSignsNothingAndSendsNothing() {
        val desk = com.arctop.seamless.phone.home.Desk.demo(kotlinx.coroutines.CoroutineScope(kotlinx.coroutines.Dispatchers.Unconfined))
        assertTrue(desk.demo)
        assertEquals(null, desk.link)
        assertEquals(null, desk.server())
        runBlocking {
            desk.shelf.refresh()
            val first = desk.shelf.queue!!.rows.filterIsInstance<Row.Whole>().first { it.item.kind == "held" }
            desk.shelf.read(first.item.id)
            val row = desk.shelf.row(first.item.id)!!
            // Not on a screen: nothing, in the demo too.
            desk.decider.decide(Ask(listOf(row), "release"))
            assertEquals(Phase.Stopped(Stop.NotShown), desk.decider.phase)
            desk.stage.put(row.item)
            desk.decider.reset()
            desk.decider.decide(Ask(listOf(row), "release"))
            val done = desk.decider.phase as Phase.Done
            assertFalse(done.sent)
        }
    }

    @Test
    fun aRequestOfAKindThisAppDoesNotKnowIsNotApprovedFromIt() {
        val (name, bytes) = Vectors.facts.entries.first { "\"kind\":\"request\"" in String(it.value) }
        val item = Item.read(Vectors.items.getValue(name))
        val facts = Facts.read(String(bytes).replace("\"kind\":\"request\"", "\"kind\":\"lease\"").toByteArray())
        assertEquals("lease", facts.kind)
        val row = Row.Whole(item, read = true, facts = facts)
        // The screen offers no approval of it, whatever was chosen.
        val (params, words) = paramsOf(row, "approve", Chosen("session").apply { access = "read" })
        assertEquals(null, params)
        assertTrue(words, "does not know" in words)
        // And nothing that asks for one all the same gets a prompt, or sends anything.
        val bench = Bench(Vectors.server(name))
        bench.desk.stage.put(item)
        val phase = bench.decide(listOf(row), "approve", mapOf("access" to Json.Text("read"), "duration" to Json.Text("session")))
        assertEquals(Phase.Stopped(Stop.NotOffered, "a kind of request this phone does not know"), phase)
        assertTrue(bench.approver.asked.isEmpty())
        assertTrue(bench.server.posted.isEmpty())
        // The same request with its own facts is offered.
        val known = Row.Whole(item, read = true, facts = Facts.read(bytes))
        assertTrue(paramsOf(known, "approve", Chosen("session").apply { access = "read" }).first != null)
    }

    @Test
    fun oneTouchIsAskedForAtATime() = runBlocking {
        val server = Vectors.server("gate").apply { lock("example-legal") }
        val hold = CompletableDeferred<Unit>()
        var asked = 0
        val approver = object : Approver {
            override val fingerprint: String = Vectors.approverKey.approverFingerprint.text

            override suspend fun sign(what: Signing): Signed {
                asked++
                hold.await()
                return Signed.Cancelled
            }
        }
        val desk = Desk.paired(server, approver, clock = { Bench.NOW }, scope = CoroutineScope(Dispatchers.Unconfined))
        desk.shelf.refresh()
        val id = desk.shelf.queue!!.rows.filterIsInstance<Row.Whole>().single().item.id
        desk.shelf.read(id)
        val row = desk.shelf.row(id)!!.also { desk.stage.put(it.item) }
        // The owner pressed "Open" on a locked project: its prompt is up.
        val opening = launch(Dispatchers.Unconfined) { desk.unlocker.open("example-legal") }
        assertEquals(1, asked)
        // A decision pressed meanwhile asks for no touch and sends nothing.
        val pressed = launch(Dispatchers.Unconfined) { desk.decider.decide(Ask(listOf(row), "clear", mapOf("note" to Json.Text("")))) }
        assertEquals(1, asked)
        assertEquals(Phase.Idle, desk.decider.phase)
        assertTrue(server.posted.none { it.first == "decide/begin" })
        pressed.join()
        hold.complete(Unit)
        opening.join()
        assertEquals(Phase.Stopped(Stop.Cancelled), desk.unlocker.phase)
        // The turn is free again.
        desk.decider.decide(Ask(listOf(row), "clear", mapOf("note" to Json.Text(""))))
        assertEquals(2, asked)
        assertEquals(Phase.Stopped(Stop.Cancelled), desk.decider.phase)
    }
}
