package com.arctop.seamless.phone

import com.arctop.seamless.phone.api.Row
import com.arctop.seamless.phone.core.Entry
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.decide.Ask
import com.arctop.seamless.phone.decide.Phase
import com.arctop.seamless.phone.home.Desk
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import java.time.Instant

/** A desk over a server in memory, with the vectors' test key: everything between a screen and the link, and no screen. */
internal class Bench(val server: FakeServer, val approver: TestApprover = TestApprover()) {
    val desk: Desk = Desk.paired(server, approver, clock = { now }, scope = CoroutineScope(Dispatchers.Unconfined))
    var now: Long = NOW

    /** Reads the list and one item of it, as a screen does, and puts the item on the stage as the screen that draws it does. */
    fun shown(id: String): Row.Whole = runBlocking {
        if (desk.shelf.queue == null) desk.shelf.refresh()
        desk.shelf.read(id)
        desk.shelf.row(id)!!.also { desk.stage.put(it.item) }
    }

    /** The entries of the review, read and put on the stage as the review's screen does for a row that was scrolled past. */
    fun entries(): List<Entry> = runBlocking {
        desk.shelf.readReview()
        desk.shelf.review!!.entries.onEach { desk.stage.put(it) }
    }

    fun decide(rows: List<Row.Whole>, decision: String, params: Map<String, Json> = emptyMap(), entries: List<Entry> = emptyList()): Phase = runBlocking {
        desk.decider.reset()
        desk.decider.decide(Ask(rows, decision, params, entries))
        desk.decider.phase
    }

    /** The bodies posted to an address. */
    fun posted(path: String): List<Json.Obj> = server.posted.filter { it.first == path }.map { Json.parse(it.second.toByteArray()) as Json.Obj }

    companion object {
        val NOW: Long = Instant.parse("2026-12-26T12:01:30Z").toEpochMilli()
    }
}
