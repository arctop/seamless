package com.arctop.seamless.phone.lock

import android.hardware.biometrics.BiometricPrompt
import com.arctop.seamless.phone.FakeServer
import com.arctop.seamless.phone.TestApprover
import com.arctop.seamless.phone.Vectors
import com.arctop.seamless.phone.core.Signing
import com.arctop.seamless.phone.decide.Ask
import com.arctop.seamless.phone.decide.Phase
import com.arctop.seamless.phone.decide.Stop
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Tab
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.NoReply
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.link.Signed
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.rig.signing
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.Runnable
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File
import kotlin.coroutines.CoroutineContext

/** When the app is shut, what opens it, and what goes with it. No Android: the prompt and the clock are the test's. */
class AppLockTest {
    @get:Rule
    val folder = TemporaryFolder()

    private var now = 1_000_000L
    private val door = TestDoor()
    private val scope = CoroutineScope(Dispatchers.Unconfined)

    private fun lockOf(link: Link): AppLock = AppLock(link, ChoiceFile(folder.root), door, { now }, scope)

    /** The app in view, its prompt passed. */
    private fun AppLock.opened(): AppLock {
        appeared()
        greet("Open", "")
        door.say(Knock.Opened)
        assertFalse(closed())
        return this
    }

    private fun AppLock.leftAndBack() {
        disappeared(turning = false)
        appeared()
    }

    private fun paired(server: FakeServer) = (server.standing.value as Standing.Paired).server

    /** Another pairing with the same server: a new device id there. */
    private fun again(server: FakeServer) = Standing.Paired(paired(FakeServer(device = "01MA0000000000000000000077")).copy(url = server.toString()))

    // ---- shut, and what opens it

    @Test
    fun aNewProcessIsShutForAPairedPhoneAndForNoOther() {
        val server = FakeServer()
        val lock = lockOf(server)
        assertTrue(lock.closed())
        assertTrue("paired, with a certificate that changed", lock.closed(Standing.OtherCertificate(paired(server))))
        assertFalse(lock.closed(Standing.Starting))
        assertFalse(lock.closed(Standing.NotPaired()))
        assertFalse(lock.closed(Standing.Waiting("https://seamless.example", "Phone one", "7K3M-Q9XD", "", "")))
    }

    @Test
    fun nothingButThePromptsYesOpensIt() {
        for (no in Knock.entries - Knock.Opened) {
            val lock = lockOf(FakeServer())
            lock.appeared()
            lock.greet("Open", "")
            assertTrue("before an answer", lock.closed())
            door.say(no)
            assertTrue(no.name, lock.closed())
            assertEquals(no, lock.said)
        }
        lockOf(FakeServer()).opened()
    }

    @Test
    fun everyErrorOfThePromptIsANo() {
        for (code in -1..40) assertTrue("$code", AndroidDoor.knockOf(code) != Knock.Opened)
        assertEquals(Knock.LockedOut, AndroidDoor.knockOf(BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT))
        assertEquals(Knock.Barred, AndroidDoor.knockOf(BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT_PERMANENT))
        assertEquals(Knock.NoneEnrolled, AndroidDoor.knockOf(BiometricPrompt.BIOMETRIC_ERROR_NO_BIOMETRICS))
        assertEquals(Knock.NoReader, AndroidDoor.knockOf(BiometricPrompt.BIOMETRIC_ERROR_HW_NOT_PRESENT))
        assertEquals(Knock.TurnedAway, AndroidDoor.knockOf(BiometricPrompt.BIOMETRIC_ERROR_USER_CANCELED))
    }

    @Test
    fun thePromptShowsByItselfOnceAVisitAndAgainOnThePress() {
        val lock = lockOf(FakeServer())
        lock.greet("Open", "")
        assertEquals("nobody looks at the app", 0, door.asked.size)
        lock.appeared()
        lock.greet("Open", "")
        door.say(Knock.TurnedAway)
        lock.greet("Open", "")
        assertEquals("turned away: not again by itself", 1, door.asked.size)
        lock.ask("Open", "")
        assertEquals(2, door.asked.size)
        // A second press while one may stand takes that one away: there is never more than one.
        lock.ask("Open", "")
        assertEquals(3, door.asked.size)
        assertEquals(1, door.gone)
        lock.leftAndBack()
        assertEquals("it goes with the app", 2, door.gone)
        lock.greet("Open", "")
        assertEquals("a new visit", 4, door.asked.size)
        door.say(Knock.Opened)
        assertFalse(lock.closed())
        lock.ask("Open", "")
        assertEquals("open: nothing to ask", 4, door.asked.size)
    }

    @Test
    fun anAnswerFromBeforeTheAppWentOutOfViewOpensNothing() {
        door.late = true
        val lock = lockOf(FakeServer())
        lock.appeared()
        lock.greet("Open", "")
        lock.leftAndBack()
        door.say(Knock.Opened)
        assertTrue(lock.closed())
    }

    @Test
    fun anAnswerForAPairingThatEndedOpensNoOther() {
        door.late = true
        val server = FakeServer()
        val lock = lockOf(server)
        lock.appeared()
        lock.greet("Open", "")
        server.standing.value = Standing.NotPaired(Ended.Unpaired)
        server.standing.value = again(server)
        door.say(Knock.Opened)
        assertTrue(lock.closed())
    }

    @Test
    fun aPhonePairedAnewInTheSameVisitIsShut() {
        val server = FakeServer()
        val lock = lockOf(server).opened()
        server.standing.value = Standing.NotPaired(Ended.Unpaired)
        assertFalse("nothing to hide", lock.closed())
        server.standing.value = again(server)
        assertTrue(lock.closed())
        lock.greet("Open", "")
        assertEquals("the prompt shows by itself for this pairing too", 2, door.asked.size)
        door.say(Knock.Opened)
        assertFalse(lock.closed())
    }

    // ---- leaving

    @Test
    fun leavingShutsAtOnceAndATurnedScreenOrTheAppsOtherActivityDoesNot() {
        val lock = lockOf(FakeServer()).opened()
        lock.disappeared(turning = true)
        assertFalse("a turned screen", lock.closed())
        lock.appeared()
        assertFalse(lock.closed())
        // The pairing screens come over the app: they start before it stops, and the same on the way back.
        lock.appeared()
        lock.disappeared(turning = false)
        lock.appeared()
        lock.disappeared(turning = false)
        assertFalse("the app's own activity", lock.closed())
        lock.disappeared(turning = false)
        assertTrue("out of view, with no time to spare", lock.closed())
        lock.appeared()
        assertTrue(lock.closed())
    }

    @Test
    fun aConsolePageTheAppOpenedKeepsItOpenForTwoMinutesAndForThatOnce() {
        val lock = lockOf(FakeServer()).opened()
        lock.page()
        now += 5_000
        lock.disappeared(turning = false)
        assertFalse(lock.closed())
        now += AppLock.PAGE_MILLIS - 5_001
        lock.appeared()
        assertFalse("back in time", lock.closed())
        lock.disappeared(turning = false)
        assertTrue("the next leaving is an ordinary one", lock.closed())
    }

    @Test
    fun backFromAConsolePageTooLateItIsShutBeforeAnythingIsDrawn() {
        val lock = lockOf(FakeServer()).opened()
        lock.page()
        lock.disappeared(turning = false)
        // The timer of a process that slept has not run; the clock says what it missed.
        now += AppLock.PAGE_MILLIS
        lock.appeared()
        assertTrue(lock.closed())
    }

    @Test
    fun theTimeForAPageRunsFromThePressNotFromTheLeaving() {
        val lock = lockOf(FakeServer()).opened()
        lock.page()
        now += AppLock.PAGE_MILLIS
        lock.disappeared(turning = false)
        assertTrue(lock.closed())
    }

    // ---- what goes with it

    @Test
    fun howFarTheListWentIsToldBeforeItIsDropped() = runBlocking {
        val lock = lockOf(FakeServer()).opened()
        val seen = mutableListOf<String>()
        val desk = lock.desk(TestApprover(), null) { seen += it }
        desk.shelf.refresh()
        val cursor = checkNotNull(desk.shelf.queue).cursor
        assertTrue(cursor.isNotEmpty())
        lock.disappeared(turning = false)
        assertNull(desk.shelf.queue)
        assertEquals(listOf(cursor), seen)
    }

    @Test
    fun whatWasReadGoesWithTheLock() {
        val server = Vectors.server("gate")
        val lock = lockOf(server).opened()
        val desk = lock.desk(TestApprover(), null)
        val row = runBlocking {
            desk.shelf.refresh()
            desk.shelf.row(server.things.single().item.id)!!
        }
        desk.stage.put(row.item)
        desk.tab = Tab.Work
        desk.places += Place.Decide(row.item.id)
        lock.disappeared(turning = false)
        assertNull(desk.shelf.queue)
        assertTrue(desk.places.isEmpty())
        assertFalse(desk.stage.shows(row.item))
        assertEquals(Tab.Home, desk.tab)
    }

    @Test
    fun aShutAppAsksTheServerNothing() {
        val server = Vectors.server("gate")
        val lock = lockOf(server)
        val desk = lock.desk(TestApprover(), null)
        runBlocking { desk.shelf.refresh() }
        assertNull(desk.shelf.queue)
        assertTrue(server.asked.isEmpty())
        assertEquals(NoReply.Why.Closed, runBlocking { runCatching { lock.behind(server).lines("wakes").collect { } }.exceptionOrNull() as NoReply }.why)
        assertEquals(NoReply.Why.Closed, runBlocking { runCatching { lock.behind(server).post("decide/begin", ByteArray(0)) }.exceptionOrNull() as NoReply }.why)
        assertTrue(server.asked.isEmpty() && server.posted.isEmpty())
    }

    @Test
    fun beforeTheStartIsThroughNothingPassesTheLock() {
        val server = Vectors.server("gate")
        val paired = server.standing.value
        server.standing.value = Standing.Starting
        val lock = lockOf(server)
        lock.appeared()
        assertEquals(NoReply.Why.Closed, runBlocking { runCatching { lock.behind(server).get("needs?limit=200") }.exceptionOrNull() as NoReply }.why)
        assertEquals(NoReply.Why.Closed, runBlocking { runCatching { lock.behind(server).lines("stream").collect { } }.exceptionOrNull() as NoReply }.why)
        val approver = TestApprover()
        assertEquals(Signed.Cancelled, runBlocking { lock.behind(approver).sign(signing()) })
        assertTrue(server.asked.isEmpty() && approver.asked.isEmpty())
        server.standing.value = paired
        assertTrue(lock.closed())
    }

    /** A server whose next answers wait for the test. */
    private class Slow(val server: FakeServer) : Link by server {
        var held: CompletableDeferred<Unit>? = null
        var finished = 0

        override suspend fun get(path: String): Reply = server.get(path).also { hold() }

        override suspend fun post(path: String, body: ByteArray): Reply = server.post(path, body).also { hold() }

        private suspend fun hold() {
            held?.await()
            finished++
        }
    }

    @Test
    fun anAnswerThatComesAfterTheLockFellIsNotLetIn() {
        val slow = Slow(Vectors.server("gate"))
        val lock = lockOf(slow).opened()
        val desk = lock.desk(TestApprover(), null)
        slow.held = CompletableDeferred()
        scope.launch { desk.shelf.refresh() }
        lock.leftAndBack()
        slow.held!!.complete(Unit)
        assertEquals("the server did answer", 1, slow.finished)
        assertNull(desk.shelf.queue)
        // Nor when the app was opened again meanwhile.
        door.answer = Knock.Opened
        lock.ask("Open", "")
        slow.held = CompletableDeferred()
        scope.launch { desk.shelf.refresh() }
        lock.leftAndBack()
        lock.ask("Open", "")
        assertFalse(lock.closed())
        slow.held!!.complete(Unit)
        assertNull(desk.shelf.queue)
    }

    @Test
    fun theEndOfAnUnlockIsNotCalledBackByTheLock() {
        val server = Vectors.server("gate").apply { lock("example-finance"); opened["example-finance"] = unlockEnds }
        val slow = Slow(server)
        val lock = lockOf(slow).opened()
        val desk = lock.desk(TestApprover(), null)
        slow.held = CompletableDeferred()
        scope.launch { desk.unlocker.lockAgain("example-finance") }
        lock.disappeared(turning = false)
        slow.held!!.complete(Unit)
        assertTrue(server.opened.isEmpty())
        assertEquals(1, slow.finished)
    }

    @Test
    fun whatThisPhoneHadOpenIsEndedOnTheServerWhenTheLockFalls() = runBlocking {
        val server = Vectors.server("gate", "conversation").apply {
            lock("example-finance", "example-legal")
            opened["example-finance"] = unlockEnds
        }
        val lock = lockOf(server).opened()
        val desk = lock.desk(TestApprover(), null) { }
        desk.shelf.openedHere("example-finance")
        desk.shelf.refresh()
        assertTrue(server.posted.none { it.first.startsWith("unlock/") })
        lock.disappeared(turning = false)
        assertNull(desk.shelf.queue)
        // The server was told, though the app is shut: its unlock does not outlive what the phone shows.
        assertEquals(listOf("unlock/example-finance/end"), server.posted.map { it.first })
        assertTrue(server.opened.isEmpty())
        // It asked nothing else, and asks nothing more.
        val asked = server.asked.size
        desk.shelf.refresh()
        assertEquals(asked, server.asked.size)
        assertEquals(1, server.posted.size)
    }

    @Test
    fun anUnlockTheServerCouldNotBeToldOfIsEndedAtTheNextVisit() = runBlocking {
        val server = Vectors.server("gate", "conversation").apply {
            lock("example-finance", "example-legal")
            opened["example-finance"] = unlockEnds
        }
        val lock = lockOf(server).opened()
        val desk = lock.desk(TestApprover(), null) { }
        desk.shelf.openedHere("example-finance")
        desk.shelf.refresh()
        server.offline = true
        lock.disappeared(turning = false)
        assertTrue("example-finance" in server.opened)
        server.offline = false
        lock.appeared()
        door.answer = Knock.Opened
        lock.ask("Open", "")
        desk.shelf.refresh()
        assertTrue(server.opened.isEmpty())
        assertTrue(desk.shelf.queue!!.open.isEmpty())
    }

    // ---- decisions, and the approver's touch

    /** A prompt for a decision that stands until the test answers it. */
    private class StandingApprover(private val late: Boolean) : Approver {
        override val fingerprint: String? = null
        val answer = CompletableDeferred<Signed>()
        var asked = 0
        var gone = 0

        override suspend fun sign(what: Signing): Signed {
            asked++
            if (late) return withContext(NonCancellable) { answer.await() }
            return try {
                answer.await()
            } catch (e: kotlinx.coroutines.CancellationException) {
                gone++
                throw e
            }
        }
    }

    private fun begun(server: FakeServer, desk: Desk): Ask {
        val case = Vectors.decision("release-held-write")
        val row = runBlocking {
            desk.shelf.refresh()
            desk.shelf.read(case.ids.single())
            desk.shelf.row(case.ids.single())!!
        }
        desk.stage.put(row.item)
        return Ask(listOf(row), case.decision).also { assertEquals(server.things.single().item.id, row.item.id) }
    }

    @Test
    fun aDecisionsPromptIsTakenAwayWhenTheLockFallsAndNothingIsSigned() {
        val server = Vectors.serverFor(Vectors.decision("release-held-write"))
        val approver = StandingApprover(late = false)
        val lock = lockOf(server).opened()
        val desk = lock.desk(approver, null)
        val ask = begun(server, desk)
        scope.launch { desk.decider.decide(ask) }
        assertEquals(1, approver.asked)
        lock.disappeared(turning = false)
        assertEquals("the prompt is gone", 1, approver.gone)
        assertEquals("and what was said of it goes with all the rest", Phase.Idle, desk.decider.phase)
        assertTrue(server.posted.none { it.first == "decide" })
        assertNull(desk.shelf.queue)
    }

    @Test
    fun aSignatureThatComesAsTheLockFallsIsNotUsedAndOpensNothing() {
        val server = Vectors.serverFor(Vectors.decision("release-held-write"))
        val approver = StandingApprover(late = true)
        val lock = lockOf(server).opened()
        val desk = lock.desk(approver, null)
        val ask = begun(server, desk)
        scope.launch { desk.decider.decide(ask) }
        lock.leftAndBack()
        approver.answer.complete(Signed.Signature(ByteArray(8)))
        assertEquals(Phase.Stopped(Stop.Cancelled), desk.decider.phase)
        assertTrue(server.posted.none { it.first == "decide" })
        assertTrue("the approver's touch opens nothing", lock.closed())
        assertEquals("the only prompt of the lock was the first", 1, door.asked.size)
    }

    /** Runs what is due one step at a time, as the main thread's queue does. */
    private class Steps : CoroutineDispatcher() {
        private val due = ArrayDeque<Runnable>()

        override fun dispatch(context: CoroutineContext, block: Runnable) {
            due += block
        }

        fun until(done: () -> Boolean) {
            while (!done()) due.removeFirst().run()
        }

        fun rest() = until { due.isEmpty() }
    }

    @Test
    fun aSignatureThatIsThereAndNotYetPickedUpWhenTheLockFallsIsNotUsed() {
        val lock = lockOf(FakeServer()).opened()
        val touched = CompletableDeferred<Signed>()
        var there = false
        val approver = lock.behind(
            object : Approver {
                override val fingerprint: String? = null

                override suspend fun sign(what: Signing): Signed = touched.await().also { there = true }
            },
        )
        val steps = Steps()
        var got: Signed? = null
        CoroutineScope(steps).launch { got = approver.sign(signing()) }
        steps.rest()
        touched.complete(Signed.Signature(ByteArray(8)))
        steps.until { there }
        assertNull("the caller has not run yet", got)
        lock.disappeared(turning = false)
        steps.rest()
        assertEquals(Signed.Cancelled, got)
    }

    @Test
    fun openingTheAppSignsNothingAndAShutAppAsksForNoTouch() {
        val server = Vectors.serverFor(Vectors.decision("release-held-write"))
        val approver = TestApprover()
        val lock = lockOf(server)
        lock.desk(approver, null)
        assertEquals(Signed.Cancelled, runBlocking { lock.behind(approver).sign(signing()) })
        assertTrue(approver.asked.isEmpty())
        lock.opened()
        assertTrue(approver.asked.isEmpty())
        assertTrue(server.posted.isEmpty())
        // Open, a decision asks for its own touch, and the next one for another.
        val desk = lock.desk(approver, null)
        val ask = begun(server, desk)
        runBlocking { desk.decider.decide(ask) }
        assertTrue(desk.decider.phase.toString(), desk.decider.phase is Phase.Done)
        assertEquals(1, approver.asked.size)
        assertEquals(1, door.asked.size)
    }

    // ---- off and on

    @Test
    fun turningItOffTakesTheTouchFirstAndTurningItOnDoesNot() {
        val server = FakeServer()
        val lock = lockOf(server).opened()
        for (no in Knock.entries - Knock.Opened) {
            lock.turnOff("Off", "")
            assertTrue("before an answer", lock.on)
            door.say(no)
            assertTrue(no.name, lock.on)
            assertEquals(no, lock.saidOfTurningOff)
            assertNull(ChoiceFile(folder.root).read())
        }
        lock.turnOff("Off", "")
        door.say(Knock.Opened)
        assertFalse(lock.on)
        lock.leftAndBack()
        assertFalse(lock.closed())
        // A new process finds the choice.
        assertFalse(lockOf(server).closed())

        val prompts = door.asked.size
        lock.turnOn()
        assertTrue(lock.on)
        assertEquals(prompts, door.asked.size)
        assertFalse("not in the owner's face: it shuts when the app is left", lock.closed())
        lock.leftAndBack()
        assertTrue(lock.closed())
        assertTrue(lockOf(server).closed())
    }

    @Test
    fun aPromptToTurnItOffGoesWithTheAppAndTurnsNothingOff() {
        door.late = true
        val lock = lockOf(FakeServer()).opened()
        lock.turnOff("Off", "")
        lock.leftAndBack()
        door.say(Knock.Opened)
        assertTrue(lock.on)
        assertTrue(lock.closed())
        // And a shut app does not offer it.
        val prompts = door.asked.size
        lock.turnOff("Off", "")
        assertEquals(prompts, door.asked.size)
    }

    @Test
    fun aChoiceTheDiskDoesNotTakeLeavesItOn() {
        val lock = lockOf(FakeServer()).opened()
        val name = folder.root
        assertTrue(name.setWritable(false))
        try {
            lock.turnOff("Off", "")
            door.say(Knock.Opened)
        } finally {
            name.setWritable(true)
        }
        assertTrue(lock.on)
        assertTrue(lock.notKept)
    }

    @Test
    fun unpairingForgetsTheChoice() {
        val server = FakeServer()
        val lock = lockOf(server).opened()
        lock.turnOff("Off", "")
        door.say(Knock.Opened)
        val device = (server.standing.value as Standing.Paired)
        server.standing.value = Standing.NotPaired(Ended.Revoked)
        assertFalse(File(folder.root, ChoiceFile.NAME).exists())
        server.standing.value = device
        assertTrue("even for a server that gives the same id", lock.on && lock.closed())

        // A process that ended before it could forget: the file names another pairing, and counts for nothing.
        ChoiceFile(folder.root).write(device.server.device)
        assertFalse(lockOf(FakeServer()).on)
        assertTrue(lockOf(FakeServer(device = "01MA0000000000000000000077")).closed())
    }

    @Test
    fun aKeystoreThatGivesNoAnswerForNowForgetsNothing() {
        ChoiceFile(folder.root).write(paired(FakeServer()).device)
        val server = FakeServer()
        val standing = server.standing.value
        server.standing.value = Standing.NotPaired()
        val lock = lockOf(server)
        server.standing.value = standing
        assertFalse(lock.on)
    }

    @Test
    fun aChoiceThatIsMissingUnreadableOrHalfWrittenMeansOn() {
        val server = FakeServer()
        val device = paired(server).device
        val file = File(folder.root, ChoiceFile.NAME)
        assertTrue("missing", lockOf(server).on)
        ChoiceFile(folder.root).write(device)
        val whole = file.readText()
        assertFalse(lockOf(server).on)
        for (cut in 0 until whole.length) {
            file.writeText(whole.take(cut))
            assertTrue("cut at $cut", lockOf(server).on)
        }
        for (other in listOf("on $device\n", "off\n", whole + whole, " $whole", whole.lowercase(), whole + "x".repeat(200))) {
            file.writeText(other)
            assertTrue(other, lockOf(server).on)
        }
        file.delete()
        file.mkdir()
        assertTrue("no file but a folder", lockOf(server).on)
        file.delete()
        // What a crash left of a write that never became the file.
        File(folder.root, ChoiceFile.NAME + ".new").writeText(whole)
        assertTrue(lockOf(server).on)
    }
}
