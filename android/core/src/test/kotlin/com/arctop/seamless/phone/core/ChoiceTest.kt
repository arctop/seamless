package com.arctop.seamless.phone.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Test

/** What the owner's press may not become. The vectors hold what it does become ([VectorsTest]). */
class ChoiceTest {
    private val items = Vectors.cases("items.json").associate { it.text("name") to Item.read(it.bytes("bytes")) }
    private val facts = Vectors.cases("facts.json").associate { it.text("name") to Facts.read(it.bytes("bytes")) }
    private val entries = Vectors.cases("entries.json").map { Entry.read(it.bytes("bytes")) }

    private fun item(name: String): Item = items.getValue(name)

    private fun str(text: String): Json = Json.Text(text)

    private fun list(texts: List<String>): Json = Json.Arr(texts.map(Json::Text))

    /** An item of the file with a part of its bytes changed: what another server, or a faulty one, might seal. */
    private fun changed(name: String, from: String, to: String): Item {
        val case = Vectors.cases("items.json").single { it.text("name") == name }
        val text = String(case.bytes("bytes"))
        assertEquals("$name holds it once", 1, text.split(from).size - 1)
        return Item.read(text.replace(from, to).toByteArray())
    }

    private fun assertNoDecision(what: String, make: () -> Choice) =
        assertEquals(what, Fault.DECISION, refused(what) { make() }.fault)

    @Test
    fun onlyARowThisPhoneSigns() {
        assertNoDecision("a decision with no row") { Choice(listOf(item("gate")), "postpone") }
        assertNoDecision("a warrant's signature") { Choice(listOf(item("warrant")), "sign") }
        assertNoDecision("nothing") { Choice(emptyList(), "approve") }
        assertNoDecision("one the item does not offer") {
            Choice(listOf(changed("plan", "\"name\":\"approve\"", "\"name\":\"archive\"")), "approve")
        }
        // The server says who may pair what. A phone that is asked about another phone signs nothing all the same.
        val phone = changed("relay", "\"value\":\"relay\"", "\"value\":\"phone\"")
        assertNoDecision("another phone's pairing") { Choice(listOf(phone), "approve") }
        assertNoDecision("another phone's denial") { Choice(listOf(phone), "deny") }
    }

    @Test
    fun oneItemOrProposedTasksInOrder() {
        val first = item("step-approval")
        val second = item("step-approval-long-body")
        Choice(listOf(first, second), "approve")
        assertNoDecision("out of order") { Choice(listOf(second, first), "approve") }
        assertNoDecision("the same twice") { Choice(listOf(first, first), "approve") }
        assertNoDecision("two claims") { Choice(listOf(item("claim-lapsed"), item("claim-lapsed")), "release") }
        assertNoDecision("two kinds") { Choice(listOf(first, item("plan")), "approve") }

        val sealed = Vectors.cases("items.json").single { it.text("name") == "step-approval" }.bytes("bytes")
        fun tasks(count: Int) = (1..count).map { i ->
            val id = "01MA" + i.toString().padStart(22, '0')
            Item.read(String(sealed).replace(first.thing, id).toByteArray())
        }
        Choice(tasks(Decisions.APPROVALS_MAX), "approve")
        assertNoDecision("too many") { Choice(tasks(Decisions.APPROVALS_MAX + 1), "approve") }
    }

    @Test
    fun anAccessIsChosenFromTheFactsOfThisRequest() {
        val grant = item("access-grant")
        fun choose(access: String, facts: Facts?, item: Item = grant) =
            Choice(listOf(item), "approve", mapOf("access" to str(access), "duration" to str("1h")), facts)
        choose("read-only", facts.getValue("access-grant"))
        choose("read-write", facts.getValue("access-grant"))
        assertNoDecision("no facts") { choose("read-only", null) }
        assertNoDecision("another request's facts") { choose("read-only", facts.getValue("access-lock")) }
        assertNoDecision("an access it does not offer") { choose("", facts.getValue("access-grant")) }
        assertNoDecision("more than it offers") {
            choose("read-write", facts.getValue("access-grant-read-only"), item("access-grant-read-only"))
        }
        assertNoDecision("no access named") {
            Choice(listOf(grant), "approve", mapOf("duration" to str("1h")), facts.getValue("access-grant"))
        }
        assertFalse(facts.getValue("access-grant").areOf(item("access-lock")))
    }

    @Test
    fun aMoveThatIsForGoodTakesNoTime() {
        val move = item("access-move")
        val forGood = facts.getValue("access-move")
        assertEquals("move", forGood.kind)
        assertFalse(forGood.locked)
        fun choose(duration: String, facts: Facts) =
            Choice(listOf(move), "approve", mapOf("access" to str(facts.access), "duration" to str(duration)), facts)
        choose("session", forGood)
        for (duration in listOf("1h", "4h", "")) assertNoDecision("a move for good, for $duration") { choose(duration, forGood) }
        // A move that opens the project's lock as well: the time is the lock's, and the owner chooses it.
        val bytes = Vectors.cases("facts.json").single { it.text("name") == "access-move" }.bytes("bytes")
        val withLock = Facts.read(String(bytes).replace("\"locked\":\"no\"", "\"locked\":\"yes\"").toByteArray())
        choose("1h", withLock)
        choose("session", withLock)
    }

    @Test
    fun theChoicesAreTheRowsAndOfTheirForm() {
        val gate = listOf(item("gate"))
        Choice(gate, "clear", mapOf("note" to str("")))
        assertNoDecision("no note") { Choice(gate, "clear") }
        assertNoDecision("one more") { Choice(gate, "clear", mapOf("note" to str(""), "more" to str(""))) }
        assertNoDecision("a list for a text") { Choice(gate, "clear", mapOf("note" to list(emptyList()))) }

        val talk = listOf(item("conversation"))
        fun open(release: String) =
            Choice(talk, "open", mapOf("counterpart" to str("x"), "duration" to str("2h"), "release" to str(release)))
        open("yes")
        assertNoDecision("a flag that is none") { open("true") }

        val mishaps = listOf(item("mishaps"))
        fun reviewed(through: String) = Choice(mishaps, "mark-reviewed", mapOf("through" to str(through)))
        reviewed("2026-12-26T11:30:00.123456789Z")
        assertNoDecision("a shorter time") { reviewed("2026-12-26T11:30:00Z") }
    }

    @Test
    fun entriesAreTheOnesShown() {
        val review = listOf(item("proposals"))
        val ids = entries.map { it.id }
        fun apply(named: Json, shown: List<Entry> = entries) =
            Choice(review, "apply", mapOf("entries" to named), entries = shown)
        apply(list(ids))
        assertNoDecision("none") { apply(list(emptyList())) }
        assertNoDecision("out of order") { apply(list(ids.reversed())) }
        assertNoDecision("one twice") { apply(list(listOf(ids[0], ids[0]))) }
        assertNoDecision("one not shown") { apply(list(ids), entries.drop(1)) }
        assertNoDecision("a text") { apply(str(ids[0])) }
        assertNoDecision("a list of numbers") { apply(Json.Arr(listOf(Json.Num("1")))) }
        assertNoDecision("too many") { apply(list((100..150).map { "$it" })) }
    }

    @Test
    fun whatTheServerAloneKnowsIsHeldToItsForm() {
        fun answer(choice: Choice, bind: Map<String, String>) {
            choice.message(Ticket("ticket", ByteArray(32), bind), "device", "credential")
        }
        fun assertOtherwise(what: String, fault: Fault, choice: Choice, bind: Map<String, String>) =
            assertEquals(what, fault, refused(what) { answer(choice, bind) }.fault)

        val deny = Choice(listOf(item("access-lock")), "deny")
        answer(deny, mapOf("challenge" to Base64Url.encode(ByteArray(32))))
        assertOtherwise("a short challenge", Fault.ANSWER, deny, mapOf("challenge" to Base64Url.encode(ByteArray(16))))
        assertOtherwise("no base64url", Fault.VALUE, deny, mapOf("challenge" to "="))

        val hash = Hash.of(ByteArray(0)).text
        val relay = Choice(listOf(item("relay")), "approve")
        val of = mapOf("fingerprint" to "5F8V-P324-N2BW-62KT", "in_place" to "no")
        assertOtherwise("another key", Fault.ANSWER, relay, of + ("key" to hash))
        assertOtherwise("a relay with no key", Fault.ANSWER, relay, of + ("key" to ""))
        val device = Choice(listOf(item("key-device")), "approve")
        val key = mapOf("fingerprint" to "RHAJ-9PE3-CMZM-XHTB", "in_place" to "no")
        answer(device, key + ("key" to ""))
        assertOtherwise("a key device with a key", Fault.ANSWER, device, key + ("key" to hash))
    }

    @Test
    fun anItemSaysOneThing() {
        val id = "\"id\":\"plan-approval:"
        assertEquals(Fault.VALUE, refused("another id") { changed("plan", id, "\"id\":\"held:") }.fault)
        val twice = changed("step-approval", "\"name\":\"plan\"", "\"name\":\"content_hash\"")
        assertEquals(Fault.VALUE, refused("two hashes") { Choice(listOf(twice), "approve") }.fault)
        for (around in listOf(" %s", "%s\n")) {
            val bytes = around.format(String(Vectors.cases("items.json").first().bytes("bytes"))).toByteArray()
            assertEquals(Fault.SYNTAX, refused("whitespace around it") { Item.read(bytes) }.fault)
        }
        assertEquals(Fault.TYPE, refused("a list") { Item.read("[]".toByteArray()) }.fault)
        assertEquals(Fault.MISSING_MEMBER, refused("nothing in it") { Item.read("{}".toByteArray()) }.fault)
    }
}
