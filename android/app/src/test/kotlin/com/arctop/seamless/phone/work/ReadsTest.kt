package com.arctop.seamless.phone.work

import com.arctop.seamless.phone.TestApprover
import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.api.Why
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.diary.DayOf
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Shelf
import com.arctop.seamless.phone.home.Tab
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.work.Golden.texts
import com.arctop.seamless.phone.work.Golden.with
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.time.Instant

/** What the two tabs keep, and when it goes. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [36])
class ReadsTest {
    private var now = Instant.parse("2026-12-26T12:01:30Z").toEpochMilli()
    private val server = WorkServer()
    private val desk = Desk.paired(server, TestApprover(), clock = { now })
    private val reads = desk.reads

    private val board = BoardOf(null)
    private val vault = PlanOf("example-vault", "key-ceremony")
    private val task = TaskOf("01JPH0NE0000000000000000T2")

    /** Every answer says, as a server does, which locked projects this phone has open now. */
    private fun answerAsOpen(address: String, body: Json) = server.say(address) {
        Reply(200, Golden.write(body.with("unlocked", value = texts(*server.base.opened.keys.sorted().toTypedArray()))).toByteArray())
    }

    private fun open(project: String = "example-vault") {
        server.base.locked += project
        server.base.opened[project] = "2026-12-26T15:00:00Z"
        desk.shelf.openedHere(project)
        for (name in listOf("plans", "tasks", "task", "diary")) answerAsOpen(name, Golden.read(name))
        answerAsOpen("plan", Golden.read("plan").with("plan", "project", value = Json.Text(project)))
    }

    private fun readAll() = runBlocking {
        desk.shelf.refresh()
        reads.read(board)
        reads.read(vault)
        reads.read(task)
        desk.places += listOf(Place.Plan("example-vault", "key-ceremony"), Place.Task(task.id), Place.Plan("example-ops", "ship-the-thing"))
    }

    private fun assertDropped() {
        for (question in listOf(board, vault, task)) assertNull("$question", reads.page(question).answer)
        // The plan's slug is a name out of the project: its place is only the project's name now.
        assertEquals(listOf(Place.Shut("example-vault"), Place.Task(task.id), Place.Plan("example-ops", "ship-the-thing")), desk.places.toList())
    }

    @Test
    fun whatWasReadThroughAnUnlockGoesWhenTheOwnerLocksAgain() {
        open()
        readAll()
        assertNotNull(reads.page(vault).answer)
        val page = reads.page(vault)
        runBlocking { desk.unlocker.lockAgain("example-vault") }
        assertDropped()
        // And not only out of sight.
        assertNull(page.answer)
    }

    @Test
    fun whatTheServerStillHasOpenIsNotKeptWithoutATouchHere() {
        open()
        // Another process of the app touched it open: this one did not, so the project is locked here. Asking ends the
        // server's unlock too, and from then on the server says so.
        val told = server.answers.getValue("plan")
        server.say("plan") {
            if (server.base.opened.isEmpty()) server.base.problem(403, "locked", ""","project":"example-vault"""") else told(it)
        }
        val desk = Desk.paired(server, TestApprover(), clock = { now })
        runBlocking { desk.reads.read(vault) }
        assertNull(desk.reads.page(vault).answer)
        assertTrue(server.base.opened.isEmpty())
    }

    @Test
    fun itGoesWhenTheUnlocksTimeIsUp() {
        open()
        readAll()
        now = Instant.parse("2026-12-26T14:59:59Z").toEpochMilli()
        desk.shelf.tick()
        assertNotNull(reads.page(vault).answer)
        now = Instant.parse("2026-12-26T15:00:00Z").toEpochMilli()
        desk.shelf.tick()
        assertDropped()
    }

    @Test
    fun itGoesAfterFiveMinutesAway() {
        open()
        readAll()
        desk.shelf.background()
        now += Shelf.AWAY_MILLIS - 1
        runBlocking { desk.shelf.stillAway() }
        assertNotNull(reads.page(vault).answer)
        now += 1
        runBlocking { desk.shelf.stillAway() }
        assertDropped()
    }

    @Test
    fun itGoesWhenTheServersListSaysItIsLockedAgain() {
        open()
        readAll()
        server.base.opened.clear()
        runBlocking { desk.shelf.refresh() }
        assertDropped()
    }

    @Test
    fun itGoesWhileHomesListIsNotThere() {
        open()
        readAll()
        desk.shelf.dropLocked()
        desk.shelf.dropLocked()
        assertDropped()
    }

    @Test
    fun oneProjectsLockLeavesAnothers() {
        open("example-legal")
        open()
        readAll()
        // Read when only this one was open.
        server.say("tasks", Golden.read("tasks").with("unlocked", value = texts("example-legal")))
        runBlocking { reads.read(TasksOf(null)) }
        desk.shelf.dropLocked("example-vault")
        assertDropped()
        assertNotNull(reads.page(TasksOf(null)).answer)
        desk.shelf.dropLocked("example-legal")
        assertNull(reads.page(TasksOf(null)).answer)
    }

    /** An older day may be of the locked project alone: its date goes with the answers that told it. */
    @Test
    fun theFirstDayGoesWithTheLock() {
        runBlocking {
            desk.shelf.refresh()
            reads.read(DayOf("2026-12-24"))
        }
        assertEquals("2026-03-02", reads.first)
        now += 1_000
        open()
        answerAsOpen("diary", Golden.read("diary").with("first", value = Json.Text("2025-01-01")))
        runBlocking {
            desk.shelf.refresh()
            reads.read(DayOf("2026-12-23"))
        }
        assertEquals("2025-01-01", reads.first)
        desk.shelf.dropLocked("example-vault")
        assertEquals("2026-03-02", reads.first)
        // One that names none leaves what an older answer said.
        server.say("diary", Golden.read("diary").with("first", value = null))
        now += 1_000
        runBlocking { reads.read(DayOf("2026-12-22")) }
        assertEquals("2026-03-02", reads.first)
        desk.dropAll()
        assertEquals("", reads.first)
    }

    @Test
    fun whatWasReadWithoutAnUnlockStays() {
        runBlocking {
            desk.shelf.refresh()
            reads.read(board)
        }
        desk.shelf.dropLocked()
        assertNotNull(reads.page(board).answer)
    }

    @Test
    fun everythingGoesWithTheDesk() {
        runBlocking {
            reads.read(board)
            reads.read(task)
        }
        val page = reads.page(board)
        page.unfolded["lane done"] = true
        reads.scope = "example-ops"
        reads.view = View.Shipped
        reads.window = "all"
        reads.day = "2026-12-24"
        reads.today = "2026-12-26"
        desk.places += Place.Task(task.id)
        desk.tab = Tab.Work
        desk.dropAll()
        assertNull(page.answer)
        assertNull(reads.page(board).answer)
        assertTrue(reads.page(board).unfolded.isEmpty())
        assertEquals(listOf(null, View.Plans, "7d", "", ""), listOf(reads.scope, reads.view, reads.window, reads.day, reads.today))
        assertTrue(desk.places.isEmpty())
    }

    @Test
    fun anAnswerOnItsWayWhenEverythingIsDroppedIsNotKept() = runBlocking {
        val page = reads.page(board)
        server.held = CompletableDeferred()
        val reading = launch(Dispatchers.Unconfined) { reads.read(board) }
        assertTrue(page.reading)
        desk.dropAll()
        server.held?.complete(Unit)
        reading.join()
        assertNull(page.answer)
        assertNull(reads.page(board).answer)
    }

    @Test
    fun anAnswerOnItsWayWhenTheProjectLocksIsNotKept() = runBlocking {
        open()
        desk.shelf.refresh()
        server.held = CompletableDeferred()
        val page = reads.page(vault)
        val reading = launch(Dispatchers.Unconfined) { reads.read(vault) }
        // The owner locks it while the plan is on its way: that answer still says "unlocked".
        server.base.opened.clear()
        desk.shelf.dropLocked("example-vault")
        server.say("plan") { server.base.problem(403, "locked", ""","project":"example-vault"""") }
        server.held?.complete(Unit)
        reading.join()
        assertNull(page.answer)
        assertEquals("locked", page.failed?.reason)
        assertNull(reads.page(vault).answer)
    }

    @Test
    fun anUnlockHomeDoesNotKnowIsAskedForFirst() = runBlocking {
        desk.shelf.refresh()
        open()
        // The list was read before the project was opened: only it says until when.
        reads.read(vault)
        assertEquals(listOf("example-vault"), desk.shelf.queue?.open?.map { it.project })
        assertNotNull(reads.page(vault).answer)
        // A server that calls a project open and does not list it so has nothing kept of it.
        server.say("tasks", Golden.read("tasks").with("unlocked", value = texts("example-other")))
        reads.read(TasksOf(null))
        assertNull(reads.page(TasksOf(null)).answer)
        assertEquals(Why.Server, reads.page(TasksOf(null)).failed?.why)
    }

    @Test
    fun aFailureLeavesWhatWasReadAndARefusalDoesNot() = runBlocking {
        reads.read(task)
        val page = reads.page(task)
        val read = page.readAt
        now += 60_000
        server.base.offline = true
        reads.read(task)
        assertNotNull(page.answer)
        assertEquals(Why.Offline to read, page.failed?.why to page.readAt)
        server.base.offline = false
        reads.read(task)
        assertEquals(null to now, page.failed to page.readAt)
        server.refuse("task", 404, "not_found")
        reads.read(task)
        assertNull(page.answer)
        assertEquals("not_found", page.failed?.reason)
    }

    @Test
    fun aListIsReadPageByPage() = runBlocking {
        val whole = (1..120).map { row(it) }
        serve(whole)
        val question = TasksOf(null)
        val page = reads.page(question)
        reads.read(question)
        assertEquals(50, page.answer?.rows?.size)
        reads.more(question)
        reads.more(question)
        assertEquals(120, page.answer?.rows?.size)
        assertEquals("", page.answer?.next)
        assertEquals(listOf("tasks?limit=50", "tasks?limit=50&after=50", "tasks?limit=50&after=100"), server.asked)
        // It is read again as far as it was read, in one page.
        reads.read(question)
        assertEquals("tasks?limit=120", server.asked.last())
        assertEquals(120, page.answer?.rows?.size)
    }

    @Test
    fun aRefusedCursorLeavesTheListAndSaysSo() = runBlocking {
        serve((1..120).map { row(it) })
        val question = TasksOf(null)
        val page = reads.page(question)
        reads.read(question)
        server.refuse("tasks", 410, "cursor")
        reads.more(question)
        assertEquals("cursor", page.stuck?.reason)
        assertEquals(50, page.answer?.rows?.size)
        serve((1..10).map { row(it) })
        reads.read(question)
        assertNull(page.stuck)
        assertEquals(10, page.answer?.rows?.size)
    }

    @Test
    fun aPageReadThroughAnUnlockTakesTheWholeListWithIt() = runBlocking {
        server.base.locked += "example-vault"
        serve((1..120).map { row(it) })
        desk.shelf.refresh()
        val question = TasksOf(null)
        reads.read(question)
        server.base.opened["example-vault"] = "2026-12-26T15:00:00Z"
        desk.shelf.openedHere("example-vault")
        desk.shelf.refresh()
        reads.more(question)
        assertEquals(100, reads.page(question).answer?.rows?.size)
        desk.shelf.dropLocked("example-vault")
        assertNull(reads.page(question).answer)
    }

    @Test
    fun onlyTheLastPagesAreHeld() = runBlocking {
        for (i in 1..Reads.KEPT + 5) reads.read(TaskOf("01JPH0NE00000000000000" + (1000 + i)))
        assertNull(reads.page(TaskOf("01JPH0NE000000000000001001")).answer)
        assertNotNull(reads.page(TaskOf("01JPH0NE00000000000000" + (1000 + Reads.KEPT + 5))).answer)
    }

    @Test
    fun theAddressesAreTheReferences() = runBlocking {
        val api = desk.api
        api.plans(null, "", "", 50)
        api.plans("", "7d", "c1.x y", 200)
        api.plan("example-ops", "ship the&thing")
        api.tasks("example-ops", "", 50)
        api.task("01JPH0NE0000000000000000T2")
        api.diary("")
        api.diary("2026-12-24")
        assertEquals(
            listOf(
                "plans?limit=50", "plans?limit=200&project=global&lens=shipped&window=7d&after=c1.x%20y", "plan?plan=ship%20the%26thing&project=example-ops",
                "tasks?limit=50&project=example-ops", "task?id=01JPH0NE0000000000000000T2", "diary", "diary?day=2026-12-24",
            ),
            server.asked,
        )
    }

    @Test
    fun theDiaryThatIsOffIsNoFailureOfTheConnection() = runBlocking {
        server.refuse("diary", 404, "feature_off")
        val refused = try {
            desk.api.diary("")
            null
        } catch (e: Refusal) {
            e
        }
        assertEquals("The Diary is off on this server.", refused?.let { unread(it, "the day") })
    }

    private fun row(n: Int) = Golden.of(
        """{"id":"01JPH0NE0000000000000${10_000 + n}","title":"Task $n","project":"example-ops","group":"ready","kind":"step","status":"open",
        "word":{"key":"ready","text":"ready"},"created":"2026-12-26T09:00:00Z","updated":"2026-12-26T10:00:00Z"}""",
    )

    /** The tasks as a server pages them: the cursor is where the next page starts. */
    private fun serve(all: List<Json>) = server.say("tasks") { query ->
        val from = query["after"]?.toInt() ?: 0
        val to = (from + query.getValue("limit").toInt()).coerceAtMost(all.size)
        val body = Golden.read("tasks").with("tasks", value = Json.Arr(all.subList(from, to)))
            .with("next", value = if (to < all.size) Json.Text(to.toString()) else null)
            .with("unlocked", value = texts(*server.base.opened.keys.toTypedArray()))
        Reply(200, Golden.write(body).toByteArray())
    }
}
