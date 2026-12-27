package com.arctop.seamless.phone.api

import com.arctop.seamless.phone.GoldenFiles
import com.arctop.seamless.phone.FakeServer
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.decide.sheetOf
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.link.Server
import com.arctop.seamless.phone.link.Standing
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asFlow
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * The owner API's golden answers (the server's own files), read by this app: each
 * answer parses, every kind of item reads whole, and every line of detail that names a rule holds by it.
 */
class GoldenTest {
    private fun golden(name: String): ByteArray = GoldenFiles.read(name)

    private val items = listOf(
        "item.json", "item-access.json", "item-gate.json", "item-held.json", "item-lock.json", "item-mishaps.json",
        "item-plan.json", "item-proposals.json",
    )

    private fun idOf(file: String): String = ((Json.parse(golden(file)) as Json.Obj).members.getValue("id") as Json.Text).value

    /** A link that answers every address with its golden file. */
    private inner class Golden : Link {
        override val standing = MutableStateFlow<Standing>(
            Standing.Paired(
                Server("https://seamless.example", "01JPH0NE0000000000000000D1", "01JPH0NE0000000000000000C1", "RHAJ-9PE3-CMZM-XHTB", "Phone one", true),
            ),
        )
        val status = mutableMapOf<String, Pair<Int, String>>()
        val asked = mutableListOf<String>()

        override suspend fun get(path: String): Reply {
            asked += path
            val address = path.substringBefore('?')
            status[address]?.let { return Reply(it.first, golden(it.second)) }
            return when {
                address == "needs" && "after=" in path -> {
                    // The second page: the same state, and nothing after it.
                    val first = Json.parse(golden("needs.json")) as Json.Obj
                    val state = (first.members.getValue("state") as Json.Text).value
                    Reply(200, """{"count":5,"state":"$state","items":[],"locked":["example-finance"],"unlocked":[]}""".toByteArray())
                }
                address == "needs" -> Reply(200, golden("needs.json"))
                address == "unlocks" -> Reply(200, golden("unlocks.json"))
                address == "item" -> {
                    val id = java.net.URLDecoder.decode(path.substringAfter("id=").substringBefore('&'), "UTF-8")
                    val file = items.firstOrNull { idOf(it) == id } ?: return Reply(404, golden("problem-gone.json"))
                    Reply(200, golden(file))
                }
                else -> Reply(404, golden("problem-gone.json"))
            }
        }

        override suspend fun post(path: String, body: ByteArray): Reply {
            asked += path
            status[path]?.let { return Reply(it.first, golden(it.second)) }
            return when (path) {
                "decide/begin" -> Reply(200, golden("decide-begin.json"))
                "decide" -> Reply(200, golden("decide.json"))
                "unlock/example-finance/begin" -> Reply(200, golden("unlock-project-begin.json"))
                "unlock/example-finance" -> Reply(200, golden("unlock-project-open.json"))
                "unlock/example-finance/end" -> Reply(200, golden("unlock-project-end.json"))
                else -> Reply(404, golden("problem-gone.json"))
            }
        }

        override suspend fun delete(path: String): Reply = Reply(404, golden("problem-gone.json"))

        override fun lines(path: String): Flow<String> {
            asked += path
            return String(golden("stream.txt")).lines().asFlow()
        }
    }

    @Test
    fun theListReadsWithItsCountItsLockedProjectsAndTheRowThatIsOnlyAKind() = runBlocking {
        val link = Golden()
        val queue = LinkApi(link).queue()
        assertEquals(5, queue.count)
        assertEquals(listOf("access:01JPH0NE0000000000000000A1", "lock-declarations:01JPH0NE0000000000000000K1"), queue.rows.map { (it as Row.Whole).item.id })
        assertEquals(listOf("example-finance"), queue.locked)
        // One thing waits where this phone cannot look: its kind and its time, and no id of an item.
        assertEquals(listOf(Reduced("gates", "01JPH0NE0000000000000000R2", "2026-12-26T11:20:00Z")), queue.reduced)
        assertEquals("01JPH0NE0000000000000000R2", queue.cursor)
        // Both pages were read, the second from where the first ended.
        assertEquals(2, link.asked.count { it.startsWith("needs") })
        assertTrue(link.asked[1].contains("after=c1."))
        // A row of the list has the sealed item alone: nothing beside it until it is read for itself.
        assertTrue(queue.rows.filterIsInstance<Row.Whole>().none { it.read || it.facts != null || it.detail.isNotEmpty() })
    }

    @Test
    fun everyKindOfItemReadsWholeAndEveryLineWithARuleHoldsByIt() = runBlocking {
        val api = LinkApi(Golden())
        val kinds = mutableSetOf<String>()
        val rules = mutableSetOf<String>()
        for (file in items) {
            val answer = api.one(idOf(file))
            val row = answer as? Row.Whole ?: throw AssertionError("$file was not read")
            assertTrue(file, row.read)
            kinds += row.item.kind
            rules += row.detail.map { it.check }.filter { it.isNotEmpty() }
            val sheet = sheetOf(row)
            // Nothing that names a rule fails it; what holds is drawn as held, and what names no rule as unsigned.
            assertEquals(file, emptyList<String>(), sheet.mismatched)
            val ruled = row.detail.count { it.check.isNotEmpty() }
            val free = row.detail.count { it.check.isEmpty() }
            assertEquals("$file: held", ruled, sheet.held.size + sheet.heldSaid.size)
            assertTrue("$file: unsigned", sheet.unsigned.size >= free)
            assertTrue(file, row.page.startsWith("/console/") || row.page.isEmpty())
        }
        assertEquals(setOf("step-approval", "access", "gates", "held", "lock-declarations", "mishaps", "plan-approval", "proposals"), kinds)
        assertEquals(setOf("body", "content", "holds", "declaration", "file"), rules)
    }

    @Test
    fun theRequestComesWithItsFactsAndWhatIsOfferedForItsChoices() = runBlocking {
        val request = LinkApi(Golden()).one(idOf("item-access.json")) as Row.Whole
        assertTrue(checkNotNull(request.facts).areOf(request.item))
        assertEquals(listOf("session", "1h", "4h"), request.choices!!.durations)
        assertEquals("8h0m0s", request.choices!!.cap)
        val mishaps = LinkApi(Golden()).one("mishaps:review") as Row.Whole
        assertTrue(mishaps.reports.isNotEmpty())
        assertEquals(1, mishaps.reportsMore)
        val review = LinkApi(Golden()).review()
        assertTrue(review.entries.isNotEmpty())
        assertTrue(review.more)
    }

    @Test
    fun aLineThatFailsItsRuleIsNotShown() = runBlocking {
        val row = LinkApi(Golden()).one(idOf("item-held.json")) as Row.Whole
        val moved = Row.Whole(
            row.item, row.through, true, row.facts,
            row.detail.map { Extra(it.name, it.value + " And the 6th.", it.values, it.at, it.bytes, it.cut, it.altered, it.blanked, it.check) },
        )
        val sheet = sheetOf(moved)
        assertEquals(1, sheet.mismatched.size)
        assertTrue(sheet.heldSaid.isEmpty() && sheet.held.isEmpty())
        // And it is not among the unsigned lines either: nothing of it is drawn.
        assertTrue(sheet.unsigned.none { "6th" in it.value })
        assertTrue(sheet.unsignedSaid.none { "6th" in it.text })
    }

    @Test
    fun theOtherAnswersReadAsWhatTheySay() = runBlocking {
        val link = Golden()
        val api = LinkApi(link)
        val gate = api.one(idOf("item-gate.json")) as Row.Whole
        val begun = api.begin(listOf(gate.item), "clear", mapOf("note" to Json.Text("")))
        assertEquals("01JPH0NE0000000000000000D1", begun.device)
        assertEquals("01JPH0NE0000000000000000C1", begun.credential)
        assertEquals(setOf("mark"), begun.ticket.bind.keys)
        assertEquals(mapOf("cleared" to "1"), api.decide(listOf(gate.item), "clear", emptyMap(), begun.ticket.ticket, ByteArray(8)).result)
        val unlock = api.unlockBegin("example-finance")
        assertEquals("example-finance", unlock.project)
        assertEquals("01JPH0NE0000000000000000W1", unlock.unlock)
        assertEquals(Opened("example-finance", "2026-12-26T15:00:00Z"), api.unlock("example-finance", unlock.unlock, ByteArray(8)))
        api.lockAgain("example-finance")

        suspend fun refusal(path: String, status: Int, file: String, call: suspend () -> Unit): Refusal {
            link.status[path] = status to file
            return try {
                call()
                throw AssertionError("$file was taken for a yes")
            } catch (e: Refusal) {
                e
            } finally {
                link.status.remove(path)
            }
        }
        val changed = refusal("decide/begin", 409, "problem-changed.json") { api.begin(listOf(gate.item), "clear", emptyMap()) }
        assertEquals(Why.Changed, changed.why)
        assertEquals(listOf(gate.item.id), changed.fresh.map { (it as Row.Whole).item.id })
        assertEquals(Why.Gone, refusal("decide/begin", 404, "problem-gone.json") { api.begin(listOf(gate.item), "clear", emptyMap()) }.why)
        val locked = refusal("item", 403, "problem-locked.json") { api.one(gate.item.id) }
        assertEquals(Why.Gone, locked.why)
        assertEquals("locked", locked.reason)
        assertEquals(Why.Params, refusal("needs", 400, "problem-input.json") { api.queue() }.why)
        assertFalse(changed.words.isEmpty())
    }

    @Test
    fun theStreamWakesOnceForEachEventAndEndsWhenTheServerEndsIt() = runBlocking {
        val link = Golden()
        val wakes = LinkApi(link).wakes("01JPH0NE0000000000000000R2").toList()
        // Three wakes in the transcript; open and end carry nothing to read again for.
        assertEquals(3, wakes.size)
        assertEquals("stream?after=01JPH0NE0000000000000000R2", link.asked.single())
    }

    @Test
    fun aProjectsNameThatIsNotOnePlainSegmentMakesNoAddress() = runBlocking {
        val server = FakeServer()
        val api = LinkApi(server)
        val odd = listOf("", ".", "..", "../needs", "a/b", "a" + Char(92) + "b", ".hidden", "ends.", "a..b", "a" + Char(10) + "b", "a" + Char(127))
        for (name in odd) {
            val calls = listOf<suspend () -> Unit>({ api.unlockBegin(name) }, { api.unlock(name, "u", ByteArray(64)) }, { api.lockAgain(name) })
            for (call in calls) {
                val why = try {
                    call()
                    null
                } catch (e: Refusal) {
                    e.why
                }
                assertEquals(name, Why.Gone, why)
            }
        }
        // Nothing went out for any of them.
        assertTrue(server.posted.isEmpty() && server.asked.isEmpty())
        // A plain name is one segment, written as its bytes where it must be.
        assertEquals("unlock/example.ops/begin", LinkApi.Paths.unlockBegin("example.ops"))
        assertEquals("unlock/a%20b/end", LinkApi.Paths.unlockEnd("a b"))
        assertEquals("unlock/a%25b", LinkApi.Paths.unlock("a%b"))
    }
}
