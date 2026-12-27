package com.arctop.seamless.phone.home

import com.arctop.seamless.phone.Bench
import com.arctop.seamless.phone.FakeServer
import com.arctop.seamless.phone.Vectors
import com.arctop.seamless.phone.api.LinkApi
import com.arctop.seamless.phone.api.OwnerApi
import com.arctop.seamless.phone.api.Queue
import com.arctop.seamless.phone.api.Row
import com.arctop.seamless.phone.api.Why
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** What the app holds of the server's answers: in memory, fresh only while it is live, and gone when it should be. */
class ShelfTest {
    private fun vault(): Bench {
        // A gate of an open project, and a conversation request that lies in a locked one this phone has opened.
        val server = Vectors.server("gate", "conversation").apply {
            lock("example-finance", "example-legal")
            opened["example-finance"] = "2026-12-26T15:00:00Z"
        }
        // The owner opened it with a touch in this process.
        return Bench(server).also { it.desk.shelf.openedHere("example-finance") }
    }

    private fun ids(bench: Bench): List<String> = bench.desk.shelf.queue!!.rows.filterIsInstance<Row.Whole>().map { it.item.id }

    private fun through(bench: Bench): List<String> = bench.desk.shelf.queue!!.rows.filterIsInstance<Row.Whole>().map { it.through }

    @Test
    fun whatAnUnlockLetInIsDroppedAfterFiveMinutesAway() = runBlocking {
        val bench = vault()
        val shelf = bench.desk.shelf
        shelf.refresh()
        val project = shelf.queue!!.open.single().project
        val inside = shelf.queue!!.rows.filterIsInstance<Row.Whole>().filter { it.through == project }
        assertTrue("the fake marked nothing as read through the unlock: ${through(bench)}", inside.isNotEmpty())

        // Four minutes away: everything stays.
        shelf.background()
        bench.now += 4 * 60_000
        shelf.stillAway()
        shelf.foreground()
        assertEquals(inside.size, shelf.queue!!.rows.filterIsInstance<Row.Whole>().count { it.through == project })

        // Five: nothing of the locked project is left, whether or not the app is looked at again.
        shelf.background()
        bench.now += Shelf.AWAY_MILLIS
        shelf.stillAway()
        assertTrue(shelf.queue!!.rows.filterIsInstance<Row.Whole>().none { it.through.isNotEmpty() })
        assertTrue(shelf.queue!!.open.isEmpty())
        assertTrue(project in shelf.queue!!.locked)
        assertFalse(shelf.fresh)
        assertTrue(ids(bench).isNotEmpty())
        // The server was told that the unlock is over.
        assertTrue(bench.server.posted.any { it.first == "unlock/$project/end" })
    }

    @Test
    fun whatWasDroppedDoesNotComeBackWithTheNextReadingWhileTheServerStillCountsItAsOpen() = runBlocking {
        val bench = vault()
        val shelf = bench.desk.shelf
        shelf.refresh()
        assertTrue(shelf.queue!!.rows.filterIsInstance<Row.Whole>().any { it.through == "example-finance" })
        // The server cannot be told for now: its unlock lives on.
        repeat(3) { bench.server.say("unlock/example-finance/end", 503, """{"error":"busy","reason":"server"}""") }
        shelf.dropLocked()
        shelf.refresh()
        assertTrue("example-finance" in bench.server.opened)
        assertTrue(shelf.queue!!.rows.filterIsInstance<Row.Whole>().none { it.through.isNotEmpty() })
        assertTrue(shelf.queue!!.open.isEmpty())
        assertTrue("example-finance" in shelf.queue!!.locked)
        // It is told again until it hears it, and then the unlock is over there too.
        shelf.refresh()
        shelf.refresh()
        assertFalse("example-finance" in bench.server.opened)
    }

    @Test
    fun aProjectThatThisProcessDidNotOpenIsLockedHereWhateverTheServerCounts() = runBlocking {
        // A new process, and a server on which this phone's unlock still lives.
        val server = Vectors.server("gate", "conversation").apply {
            lock("example-finance")
            opened["example-finance"] = "2026-12-26T15:00:00Z"
        }
        val bench = Bench(server)
        bench.desk.shelf.refresh()
        val queue = bench.desk.shelf.queue!!
        assertTrue(queue.rows.filterIsInstance<Row.Whole>().none { it.through.isNotEmpty() || it.item.project == "example-finance" })
        assertTrue(queue.open.isEmpty())
        assertEquals(listOf("example-finance"), queue.locked)
        assertTrue(server.posted.any { it.first == "unlock/example-finance/end" })
    }

    @Test
    fun whatAnUnlockLetInIsDroppedWhenItsTimeIsOverAndWhenItIsLockedAgain() = runBlocking {
        val ends = vault()
        ends.desk.shelf.refresh()
        ends.now = java.time.Instant.parse("2026-12-26T15:00:00Z").toEpochMilli()
        ends.desk.shelf.tick()
        assertTrue(ends.desk.shelf.queue!!.rows.filterIsInstance<Row.Whole>().none { it.through.isNotEmpty() })
        assertTrue(ends.desk.shelf.queue!!.open.isEmpty())

        // "Lock again" drops first and asks the server second: with no connection it is dropped all the same.
        val again = vault()
        again.desk.shelf.refresh()
        again.server.offline = true
        again.desk.unlocker.lockAgain("example-finance")
        assertTrue(again.desk.shelf.queue!!.rows.filterIsInstance<Row.Whole>().none { it.through.isNotEmpty() })
        assertTrue(again.desk.shelf.queue!!.open.isEmpty())
        again.server.offline = false
        again.desk.unlocker.lockAgain("example-finance")
        assertTrue(again.server.posted.any { it.first == "unlock/example-finance/end" })
    }

    @Test
    fun everythingIsDroppedWhenThePairingEnds() = runBlocking {
        val bench = vault()
        bench.desk.shelf.refresh()
        bench.shown(ids(bench).first())
        bench.desk.go(Place.Decide(ids(bench).first()))
        bench.desk.dropAll()
        assertNull(bench.desk.shelf.queue)
        assertNull(bench.desk.shelf.review)
        assertTrue(bench.desk.places.isEmpty())
        assertFalse(bench.desk.shelf.fresh)
        assertFalse(bench.desk.stage.shows(Vectors.thing("gate").item))
    }

    @Test
    fun whatWasReadIsFreshOnlyWhileTheStreamIsHeldAndTheLastReadingWentThrough() = runBlocking {
        val bench = Bench(Vectors.server("gate"))
        val shelf = bench.desk.shelf
        shelf.refresh()
        // Read once, with no stream: listed, and not fresh.
        assertFalse(shelf.fresh)
        val job = CoroutineScope(Dispatchers.Unconfined).launch { shelf.follow() }
        assertTrue(shelf.live)
        assertTrue(shelf.fresh)
        assertTrue(bench.server.asked.any { it.startsWith("stream?after=cursor1") })

        // A wake reads the list again.
        bench.server.things += Vectors.thing("held-write")
        bench.server.wakes.emit("event: wake")
        bench.server.wakes.emit("""data: {"id":"w","kind":"held","ts":"2026-12-26T12:00:00Z"}""")
        delay(100)
        assertEquals(2, ids(bench).size)

        // A reading that fails leaves what was read, and it is not fresh.
        bench.server.offline = true
        shelf.refresh()
        assertEquals(Why.Offline, shelf.failed)
        assertEquals(2, ids(bench).size)
        assertFalse(shelf.fresh)
        job.cancelAndJoin()
        assertFalse(shelf.live)
    }

    @Test
    fun aStreamThatCannotBeHeldLeavesTheListMarkedAsNotLive() = runBlocking {
        val bench = Bench(Vectors.server("gate").apply { streamFails = true })
        val job = CoroutineScope(Dispatchers.Unconfined).launch { bench.desk.shelf.follow() }
        delay(50)
        assertEquals(1, ids(bench).size)
        assertFalse(bench.desk.shelf.live)
        assertFalse(bench.desk.shelf.fresh)
        job.cancelAndJoin()
    }

    /** A proposal or a mishap report wakes nobody: a list that is followed is read again without a wake, and stays live. */
    @Test
    fun aListThatIsFollowedIsReadAgainNowAndThenWithoutAWake() = runBlocking {
        val bench = Bench(Vectors.server("gate"))
        val shelf = Shelf(LinkApi(bench.server), again = 40)
        val job = CoroutineScope(Dispatchers.Unconfined).launch { shelf.follow() }
        assertEquals(1, shelf.queue!!.rows.size)
        bench.server.things += Vectors.thing("mishaps")
        repeat(100) { if (shelf.queue!!.rows.size == 1) delay(20) }
        assertEquals(2, shelf.queue!!.rows.size)
        assertTrue(shelf.fresh)
        assertEquals("one stream is held, however often the list is read", 1, bench.server.asked.count { it.startsWith("stream?") })
        job.cancelAndJoin()
        val read = shelf.readings
        delay(120)
        assertEquals("nothing is read once nobody follows", read, shelf.readings)
    }

    @Test
    fun theCountIsTheServersAndNeverThePhones() = runBlocking {
        val bench = Bench(Vectors.server("gate", "held-write", "mishaps").apply { count = 7 })
        bench.desk.shelf.refresh()
        assertEquals(7, bench.desk.shelf.queue!!.count)
        // The order is the server's too.
        assertEquals(bench.server.things.map { it.item.id }, ids(bench))
    }

    /** The list has the sealed items alone. A wake reads it again, and what was read of an item stays with it. */
    @Test
    fun howManyReportsAreLeftOutStaysWithThemWhenTheListIsReadAgain() = runBlocking {
        val more = """"reports":[{"at":"2026-12-26T11:30:00.000000000Z","text":"One."}],"reports_more":5"""
        val bench = Bench(FakeServer().apply { things += Vectors.thing("mishaps", more = more) })
        assertEquals(5, bench.shown("mishaps:review").reportsMore)
        bench.desk.shelf.refresh()
        assertEquals(1 to 5, bench.desk.shelf.row("mishaps:review")!!.let { it.reports.size to it.reportsMore })
    }

    @Test
    fun aListOfSeveralPagesIsReadWholeAndInOrder() = runBlocking {
        val names = listOf("gate", "held-write", "step-approval", "plan", "claim-lapsed")
        val bench = Bench(Vectors.server(*names.toTypedArray()).apply { pageSize = 2 })
        bench.desk.shelf.refresh()
        assertEquals(bench.server.things.map { it.item.id }, ids(bench))
        assertEquals(3, bench.server.asked.count { it.startsWith("needs") })
    }

    @Test
    fun anAnswerThatComesAfterEverythingWasDroppedIsNotKept() = runBlocking {
        val bench = vault()
        val real = LinkApi(bench.server)
        val arrived = CompletableDeferred<Unit>()
        val hold = CompletableDeferred<Unit>()
        // An answer that is on its way while the standing changes.
        val slow = object : OwnerApi by real {
            override suspend fun queue(): Queue = real.queue().also {
                arrived.complete(Unit)
                hold.await()
            }
        }
        val shelf = Shelf(slow) { bench.now }
        val reading = launch(Dispatchers.Unconfined) { shelf.refresh() }
        arrived.await()
        // The phone is no longer paired: everything goes.
        shelf.dropAll()
        hold.complete(Unit)
        reading.join()
        assertNull(shelf.queue)
        assertFalse(shelf.fresh)
        // A reading asked for afterwards is kept as ever.
        shelf.refresh()
        assertTrue(shelf.queue!!.rows.isNotEmpty())
    }
}
