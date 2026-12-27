package com.arctop.seamless.phone.wake

import android.app.Application
import android.app.Notification
import android.app.NotificationManager
import android.app.job.JobInfo
import android.app.job.JobScheduler
import android.content.ComponentName
import android.content.Context
import android.content.pm.ApplicationInfo
import android.content.pm.PackageManager
import androidx.test.core.app.ApplicationProvider
import com.arctop.seamless.phone.MainActivity
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.NoReply
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.link.Server
import com.arctop.seamless.phone.link.Standing
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.emptyFlow
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.io.File
import java.time.Instant

/** The paired server, as far as pushes and the list's wake rows go. It holds one registration, as the real one does. */
internal class PushServer : Link {
    override val standing = MutableStateFlow<Standing>(paired("01JPH0NE0000000000000000D1"))
    var key = "server-key-1"
    var kinds = listOf("fcm", "unifiedpush")
    var registration: Pair<String, String>? = null
    var outcome = ""
    var offline = false
    var noPushes = false

    /** What a registration is refused with. */
    var refuse: Pair<Int, String>? = null

    /** The wake rows whose items still wait: id and kind. */
    var waiting = listOf<Pair<String, String>>()

    /** While this is set, a request waits for it. */
    var hold: CompletableDeferred<Unit>? = null
    private var running = 0
    var most = 0

    /** Happens while the server takes a registration. */
    var meanwhile: () -> Unit = {}
    val calls = mutableListOf<String>()
    val posted = mutableListOf<Map<String, String>>()

    private suspend fun answer(call: String, reply: () -> Reply): Reply {
        calls += call
        most = maxOf(most, ++running)
        try {
            hold?.await()
            if (offline) throw NoReply(NoReply.Why.Offline)
            return if (noPushes && call.endsWith(" push")) no(404, "path") else reply()
        } finally {
            running--
        }
    }

    private fun no(status: Int, reason: String) = Reply(status, """{"error":"no","reason":"$reason"}""".toByteArray())

    private fun yes(text: String) = Reply(200, text.toByteArray())

    override suspend fun get(path: String) = answer("GET $path") {
        when (path) {
            "push" -> yes(
                """{"registration":${registration?.let { """{"kind":"${it.first}","host":"${it.second}"}""" }},""" +
                    """"last":${if (outcome.isEmpty()) "null" else """{"at":"2026-12-26T12:00:00.5Z","outcome":"$outcome"}"""},""" +
                    """"public_key":"$key","kinds":[${kinds.joinToString(",") { "\"$it\"" }}]}""",
            )
            else -> yes(
                """{"count":${waiting.size},"state":"x","items":[],"locked":[],"unlocked":[],"wake":{"cursor":"${waiting.maxOfOrNull { it.first } ?: "0"}",""" +
                    """"waiting":[${waiting.joinToString(",") { """{"id":"${it.first}","kind":"${it.second}","ts":"2026-12-26T11:00:00Z"}""" }}]}}""",
            )
        }
    }

    override suspend fun post(path: String, body: ByteArray) = answer("POST $path") {
        val members = (Json.parse(body) as Json.Obj).members.mapValues { (it.value as Json.Text).value }
        posted += members
        meanwhile()
        refuse?.let { no(it.first, it.second) } ?: run {
            registration = members.getValue("kind") to members.getValue("endpoint").removePrefix("https://").substringBefore('/')
            outcome = ""
            yes("""{"kind":"${registration!!.first}","host":"${registration!!.second}"}""")
        }
    }

    override suspend fun delete(path: String) = answer("DELETE $path") {
        registration = null
        Reply(204, ByteArray(0))
    }

    override fun lines(path: String): Flow<String> = emptyFlow()

    companion object {
        fun paired(device: String) =
            Standing.Paired(Server("https://seamless.example", device, "01JPH0NE0000000000000000C1", "RHAJ-9PE3-CMZM-XHTB", "Phone one", true))
    }
}

/** The push services of a phone, in a test: they write down what they are asked, and answer when the test says so. */
internal class TestWaker : Waker {
    class Asked(val service: Service, val registration: String, val serverKey: String, val keys: PushKeys)

    var there = listOf(GOOGLE, DISTRIBUTOR)
    val asked = mutableListOf<Asked>()
    val left = mutableListOf<String>()
    var fails = false

    override fun services() = there

    override fun ask(service: Service, registration: String, serverKey: String, keys: PushKeys) {
        if (fails) throw SecurityException("no")
        asked += Asked(service, registration, serverKey, keys)
    }

    override fun leave(registration: String) {
        if (fails) throw IllegalStateException("no")
        left += registration
    }

    companion object {
        val GOOGLE = Service(Service.Kind.Google, "app.itself", "")
        val DISTRIBUTOR = Service(Service.Kind.Distributor, "org.example.distributor", "Example distributor")
    }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [36])
class WakesTest {
    @get:Rule
    val folder = TemporaryFolder()

    private val context = ApplicationProvider.getApplicationContext<Application>()
    private val manager = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    private val jobs = context.getSystemService(Context.JOB_SCHEDULER_SERVICE) as JobScheduler
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Unconfined)
    private val server = PushServer()
    private val waker = TestWaker()
    private var now = Instant.parse("2026-12-26T12:00:00Z").toEpochMilli()
    private var shown = ""
    private val pauses = mutableListOf<Long>()
    private val go = Channel<Unit>(Channel.UNLIMITED)
    private lateinit var wakes: Wakes

    @Before
    fun begin() {
        wakes = process()
    }

    @After
    fun end() = scope.cancel()

    /** A process of the app: a new one knows what the file says. */
    private fun process() = Wakes(
        server, waker, Notice(context), KeptFile(folder.root), Alarm(context), scope, googleFirst = true, shown = { shown }, now = { now },
        rest = {
            pauses += it
            go.receive()
        },
    )

    private val file get() = File(folder.root, KeptFile.NAME)
    private val posted: List<Notification> get() = shadowOf(manager).allNotifications
    private val period: Long? get() = jobs.getPendingJob(Alarm.ID)?.intervalMillis

    /** Turned on by [service] and registered at the server, the app out of view. */
    private fun registered(service: Service = TestWaker.GOOGLE, url: String = "https://fcm.googleapis.com/one") {
        wakes.foreground()
        wakes.turnOn(service)
        val asked = waker.asked.last()
        wakes.endpoint(asked.registration, url, asked.keys)
        go.trySend(Unit)
        wakes.background()
        assertTrue(wakes.told.value.ready)
        server.calls.clear()
    }

    private fun wake(id: String, at: Long = now, kind: String = "access"): ByteArray {
        val seconds = Instant.ofEpochMilli(at).toString().substringBefore('Z').substringBefore('.')
        val message = """{"id":"$id","kind":"$kind","ts":"$seconds.000000000Z","v":1}"""
        return Sealing.body(waker.asked.last().keys, message.toByteArray() + 2 + ByteArray(20))
    }

    private fun push(id: String, at: Long = now) = wakes.sealed(waker.asked.last().registration, wake(id, at))

    private fun id(n: Int) = "01MAQ00000000000000000%04d".format(n)

    @Test
    fun itIsOffAndAsksNobodyAnythingUntilTheOwnerTurnsItOn() {
        wakes.foreground()
        wakes.background()
        assertFalse(wakes.told.value.on)
        assertTrue(server.calls.isEmpty() && waker.asked.isEmpty())
        assertNull(period)
        assertTrue(manager.notificationChannels.isEmpty())
        assertFalse(file.exists())
    }

    @Test
    fun turnedOnItRegistersAnEndpointMadeForTheServersKey() {
        wakes.foreground()
        wakes.turnOn(TestWaker.GOOGLE)
        val asked = waker.asked.single()
        assertEquals(TestWaker.GOOGLE, asked.service)
        assertEquals("server-key-1", asked.serverKey)
        assertFalse(wakes.told.value.ready)
        assertEquals("until it is registered the phone looks by itself", Wakes.LOOK, period)
        wakes.endpoint(asked.registration, "https://fcm.googleapis.com/fcm/send/abc", asked.keys)
        val body = mapOf("kind" to "fcm", "endpoint" to "https://fcm.googleapis.com/fcm/send/abc", "p256dh" to asked.keys.p256dh, "auth" to asked.keys.auth)
        assertEquals(listOf(body), server.posted)
        assertTrue(wakes.told.value.ready)
        assertEquals(Wakes.CHECK, period)
        // Another look finds it as it should be, and changes nothing. So does a new process.
        wakes.background()
        wakes.foreground()
        wakes = process().also { it.foreground() }
        assertTrue(wakes.told.value.ready)
        assertEquals(1, server.posted.size)
        assertEquals(1, waker.asked.size)
    }

    @Test
    fun tenWakesAreOneNotificationWithFixedWordsThatOnlyOpensTheApp() {
        registered()
        for (n in 1..10) push(id(n))
        val one = posted.single()
        for (words in listOf(one, one.publicVersion)) {
            assertEquals("Something waits on you", words.extras.getCharSequence(Notification.EXTRA_TITLE).toString())
            assertEquals("Open the app to see what it is.", words.extras.getCharSequence(Notification.EXTRA_TEXT).toString())
            assertNull(words.actions)
            assertNull(words.fullScreenIntent)
            assertEquals(0, words.number)
        }
        // Every value it carries, but for Android's own record of the app: that one prints a random number of its own.
        val everything = listOf(one.extras, one.publicVersion.extras).flatMap { bundle ->
            @Suppress("DEPRECATION")
            bundle.keySet().map { bundle.get(it) }.filter { it !is ApplicationInfo }.map { "$it" }
        } + "${one.group}" + "${one.tickerText}"
        assertTrue("Something waits on you" in everything)
        for (word in listOf("access", "seamless.example", "10", id(10))) assertFalse(word, everything.any { word in it })
        assertEquals(Notification.VISIBILITY_PRIVATE, one.visibility)
        val channel = manager.notificationChannels.single()
        assertEquals(one.channelId, channel.id)
        assertEquals("Something waits", channel.name)
        assertTrue(channel.description.isNotEmpty())
        // The tap: this app's activity by its name, nothing in the intent, and nothing to be added to it.
        val tap = shadowOf(one.contentIntent)
        assertTrue(tap.isActivity && tap.isImmutable)
        val intent = tap.savedIntent
        assertEquals(ComponentName(context, MainActivity::class.java), intent.component)
        assertNull(intent.action)
        assertNull(intent.data)
        assertNull(intent.extras)
        assertNull(intent.clipData)
        // The app opens: it is gone.
        wakes.foreground()
        assertTrue(posted.isEmpty())
    }

    @Test
    fun aWakeFromMoreThanFifteenMinutesAgoShowsNothing() {
        registered()
        push(id(1), now - 15 * 60_000L - 1_000)
        assertTrue(posted.isEmpty())
        assertEquals(1, wakes.told.value.late)
        push(id(2), now - 15 * 60_000L)
        assertEquals(1, posted.size)
    }

    @Test
    fun aWakeSeenBeforeShowsNothingAlsoInANewProcess() {
        registered()
        push(id(1))
        manager.cancelAll()
        push(id(1))
        assertTrue(posted.isEmpty())
        wakes = process()
        push(id(1))
        assertTrue(posted.isEmpty())
        push(id(2))
        assertEquals(1, posted.size)
    }

    @Test
    fun whatIsNoWakeIsDroppedAndCounted() {
        registered()
        val name = waker.asked.last().registration
        val asked = waker.asked.last()
        wakes.sealed(name, ByteArray(300))
        wakes.sealed(name, Sealing.body(PhoneKeys.make().public, """{"v":1}""".toByteArray() + 2))
        wakes.sealed(name, Sealing.body(asked.keys, """{"id":"${id(1)}","kind":"access","ts":"2026-12-26T12:00:00.000000000Z","v":2}""".toByteArray() + 2))
        wakes.opened(name, "not a wake".toByteArray())
        assertTrue(posted.isEmpty())
        assertEquals(4, wakes.told.value.unread)
        // One the library has decrypted by itself is judged by the same rules.
        wakes.opened(name, """{"id":"${id(1)}","kind":"access","ts":"2026-12-26T12:00:00.000000000Z","v":1}""".toByteArray())
        assertEquals(1, posted.size)
    }

    @Test
    fun aRegistrationOfBeforeWakesNobodyAndAnOffSwitchNeither() {
        registered()
        val old = waker.asked.last()
        val message = """{"id":"${id(1)}","kind":"access","ts":"2026-12-26T12:00:00.000000000Z","v":1}""".toByteArray()
        registered(TestWaker.DISTRIBUTOR, "https://push.example/two")
        wakes.opened(old.registration, message)
        wakes.endpoint(old.registration, "https://fcm.googleapis.com/late", old.keys)
        assertTrue(posted.isEmpty())
        assertEquals("unifiedpush" to "push.example", server.registration)
        val last = waker.asked.last()
        wakes.turnOff()
        wakes.opened(last.registration, message)
        assertTrue(posted.isEmpty())
    }

    @Test
    fun whileTheAppIsInViewNothingIsPosted() {
        registered()
        wakes.foreground()
        push(id(1))
        assertTrue(posted.isEmpty())
        wakes.background()
        push(id(2))
        assertEquals(1, posted.size)
    }

    @Test
    fun aPushThatStartsTheProcessIsShownAndAsksTheServerNothing() {
        registered()
        val paired = server.standing.value
        server.standing.value = Standing.Starting
        wakes = process()
        push(id(1))
        assertEquals(1, posted.size)
        server.standing.value = paired
        assertTrue(server.calls.toString(), server.calls.isEmpty())
        assertEquals(1, posted.size)
        // And once it turns out that the phone is not paired, nothing is left to be told.
        server.standing.value = Standing.NotPaired()
        assertTrue(posted.isEmpty())
        push(id(2))
        assertTrue(posted.isEmpty())
    }

    @Test
    fun anotherEndpointIsRegisteredAgainAlsoOutOfView() {
        registered()
        val asked = waker.asked.single()
        wakes.endpoint(asked.registration, "https://fcm.googleapis.com/two", asked.keys)
        assertEquals("https://fcm.googleapis.com/two", server.posted.last().getValue("endpoint"))
        assertTrue(wakes.told.value.ready)
        val before = server.posted.size
        wakes.endpoint(asked.registration, "https://fcm.googleapis.com/two", asked.keys)
        assertEquals("the same one is no news", before, server.posted.size)
    }

    @Test
    fun anEndpointThatChangesWhileTheServerTakesTheOneBeforeIsRegisteredToo() {
        wakes.foreground()
        wakes.turnOn(TestWaker.GOOGLE)
        val asked = waker.asked.single()
        server.meanwhile = {
            server.meanwhile = {}
            wakes.endpoint(asked.registration, "https://fcm.googleapis.com/two", asked.keys)
        }
        wakes.endpoint(asked.registration, "https://fcm.googleapis.com/one", asked.keys)
        assertEquals(listOf("one", "two"), server.posted.map { it.getValue("endpoint").substringAfterLast('/') })
        assertTrue(wakes.told.value.ready)
    }

    @Test
    fun anotherServerKeyMakesANewRegistrationWithKeysOfItsOwn() {
        registered()
        val old = waker.asked.single()
        server.key = "server-key-2"
        wakes.foreground()
        assertEquals(listOf(old.registration), waker.left)
        val new = waker.asked.last()
        assertEquals("server-key-2", new.serverKey)
        assertNotEquals(old.registration, new.registration)
        assertNotEquals(old.keys.p256dh, new.keys.p256dh)
        assertNotEquals(old.keys.auth, new.keys.auth)
        assertFalse(old.keys.p256dh in file.readText())
        wakes.endpoint(new.registration, "https://fcm.googleapis.com/two", new.keys)
        assertEquals(new.keys.p256dh, server.posted.last().getValue("p256dh"))
        assertTrue(wakes.told.value.ready)
    }

    @Test
    fun registerAgainMakesOneNewRegistrationHoweverOftenTheServerSaysIt() {
        registered()
        server.outcome = "register-again"
        wakes.foreground()
        assertEquals(2, waker.asked.map { it.registration }.distinct().size)
        // Until the new one is there, the server goes on saying it of the old one.
        repeat(3) { go.trySend(Unit) }
        assertEquals(2, waker.asked.map { it.registration }.distinct().size)
        val new = waker.asked.last()
        wakes.endpoint(new.registration, "https://fcm.googleapis.com/two", new.keys)
        assertTrue(wakes.told.value.ready)
        assertEquals(2, waker.asked.map { it.registration }.distinct().size)
    }

    @Test
    fun anEndpointThePushServiceEndedIsNotRegisteredASecondTime() {
        registered()
        server.registration = null
        wakes.foreground()
        val new = waker.asked.last()
        assertNotEquals(waker.asked.first().registration, new.registration)
        assertEquals("the dead endpoint was not sent again", 1, server.posted.size)
        wakes.endpoint(new.registration, "https://fcm.googleapis.com/two", new.keys)
        assertEquals("fcm" to "fcm.googleapis.com", server.registration)
    }

    @Test
    fun turnedOffItIsForgottenHereAtOnceAndByTheServerAsSoonAsItAnswers() {
        registered()
        push(id(1))
        val asked = waker.asked.single()
        server.offline = true
        wakes.turnOff()
        assertTrue(posted.isEmpty())
        assertEquals(listOf(asked.registration), waker.left)
        for (secret in listOf(asked.keys.p256dh, asked.keys.auth, "googleapis")) assertFalse(secret, secret in file.readText())
        assertFalse(wakes.told.value.on)
        assertEquals("the job tells the server later", Wakes.LOOK, period)
        assertNotNull(server.registration)
        server.offline = false
        wakes = process()
        runBlocking { wakes.due() }
        assertNull(server.registration)
        assertEquals("DELETE push", server.calls.last())
        assertNull("and then nothing is left to do", period)
    }

    @Test
    fun whatTheOwnerDoesWaitsForNoPause() {
        server.offline = true
        wakes.foreground()
        wakes.turnOn(TestWaker.GOOGLE)
        repeat(5) { go.trySend(Unit) }
        server.offline = false
        val before = server.calls.size
        wakes.turnOn(TestWaker.DISTRIBUTOR)
        assertEquals("it was in the middle of a long pause", before + 1, server.calls.size)
        val asked = waker.asked.last()
        // Turned off while the server is about to take the registration: it is to forget it again.
        server.meanwhile = { wakes.turnOff() }
        wakes.endpoint(asked.registration, "https://push.example/one", asked.keys)
        go.trySend(Unit)
        assertEquals(listOf("POST push", "DELETE push"), server.calls.takeLast(2))
        assertNull(server.registration)
        assertFalse(wakes.told.value.on)
        assertNull(period)
    }

    @Test
    fun turnedOffInTheMiddleOfTheLastStepItStillTellsTheServer() {
        wakes.foreground()
        wakes.turnOn(TestWaker.GOOGLE)
        val asked = waker.asked.single()
        server.refuse = 503 to "server"
        wakes.endpoint(asked.registration, "https://fcm.googleapis.com/one", asked.keys)
        assertEquals(Hitch.Server, wakes.told.value.hitch)
        server.refuse = null
        server.meanwhile = { wakes.turnOff() }
        go.trySend(Unit)
        assertEquals("DELETE push", server.calls.last())
        assertNull(server.registration)
        assertNull(period)
    }

    @Test
    fun aServiceThatFailsIsNoFailureOfTheApp() {
        waker.fails = true
        wakes.foreground()
        wakes.turnOn(TestWaker.GOOGLE)
        assertEquals(Hitch.Service, wakes.told.value.hitch)
        wakes.turnOff()
        assertFalse(wakes.told.value.on)
    }

    @Test
    fun itEndsWithThePairing() {
        registered()
        push(id(1))
        val name = waker.asked.single().registration
        server.standing.value = Standing.NotPaired(Ended.Unpaired)
        assertFalse(wakes.told.value.on)
        assertFalse("keys, endpoint and all", file.exists())
        assertEquals(listOf(name), waker.left)
        assertNull(period)
        assertTrue(posted.isEmpty())
        assertTrue("the server forgets it with the phone", server.calls.isEmpty())
    }

    @Test
    fun aPairingThatCannotBeReadJustNowEndsNothing() {
        registered()
        val paired = server.standing.value
        server.standing.value = Standing.NotPaired()
        assertNull("no pairing, no job", period)
        assertTrue(wakes.told.value.on)
        server.standing.value = paired
        assertTrue(wakes.told.value.ready)
        assertEquals(Wakes.CHECK, period)
        // Nor does one that was not read yet: the job stays as it is, and its period does not begin again.
        val job = jobs.getPendingJob(Alarm.ID)
        server.standing.value = Standing.Starting
        wakes = process()
        wakes.foreground()
        wakes.background()
        server.standing.value = paired
        assertSame(job, jobs.getPendingJob(Alarm.ID))
    }

    @Test
    fun anotherServerStartsFromOff() {
        registered()
        server.standing.value = PushServer.paired("01JPH0NE0000000000000000D2")
        assertFalse(wakes.told.value.on)
        assertFalse(file.exists())
        assertEquals(listOf(waker.asked.single().registration), waker.left)
        assertNull(period)
        assertTrue(server.calls.isEmpty())
    }

    @Test
    fun oneRequestAtATimeHoweverManyThingsHappen() {
        wakes.foreground()
        server.hold = CompletableDeferred()
        wakes.turnOn(TestWaker.GOOGLE)
        wakes.turnOn(TestWaker.DISTRIBUTOR)
        wakes.turnOff()
        wakes.turnOn(TestWaker.GOOGLE)
        assertEquals(1, server.calls.size)
        fun answered() = server.hold!!.also { server.hold = null }.complete(Unit)
        answered()
        val asked = waker.asked.last()
        // The service says one address after another while the server is still slow to answer, and the owner opens the app.
        server.hold = CompletableDeferred()
        for (n in 1..3) wakes.endpoint(asked.registration, "https://fcm.googleapis.com/$n", asked.keys)
        go.trySend(Unit)
        wakes.background()
        wakes.foreground()
        assertEquals(1, server.most)
        answered()
        assertEquals("the last one is what the server holds", "https://fcm.googleapis.com/3", server.posted.last().getValue("endpoint"))
        assertEquals(1, server.most)
        assertEquals(TestWaker.GOOGLE, asked.service)
        assertTrue(wakes.told.value.ready)
    }

    @Test
    fun aFailureIsTriedAgainAfterAPauseThatGrowsAndOnlyWhileTheAppIsInView() {
        server.offline = true
        wakes.foreground()
        wakes.turnOn(TestWaker.GOOGLE)
        assertEquals(1, server.calls.size)
        repeat(8) { go.trySend(Unit) }
        assertEquals(listOf(5L, 10, 20, 40, 80, 160, 300, 300, 300).map { it * 1000 }, pauses)
        assertEquals("one request a pause", 9, server.calls.size)
        assertEquals(Hitch.Server, wakes.told.value.hitch)
        wakes.background()
        go.trySend(Unit)
        assertEquals("out of view nothing is tried", 9, server.calls.size)
        assertEquals("but by the job", Wakes.LOOK, period)
    }

    @Test
    fun aServiceThatEndsEveryRegistrationIsAskedAtTheSamePace() {
        wakes.foreground()
        wakes.turnOn(TestWaker.DISTRIBUTOR)
        repeat(20) {
            val asked = waker.asked.last()
            wakes.endpoint(asked.registration, "https://push.example/$it", asked.keys)
            wakes.gone(asked.registration)
        }
        assertEquals("nothing goes on before the pause", 1, waker.asked.size)
        val asked = waker.asked.size
        go.trySend(Unit)
        assertEquals(asked + 1, waker.asked.size)
        assertNotEquals(waker.asked[0].registration, waker.asked[1].registration)
        assertEquals(listOf(5_000L, 10_000L), pauses)
        // Out of view it is left to the job.
        wakes.background()
        wakes.gone(waker.asked.last().registration)
        assertEquals(asked + 1, waker.asked.size)
        assertEquals(Wakes.LOOK, period)
    }

    @Test
    fun aServerWithoutPushesOrThatRefusesTheHostIsNamedAndThePhoneLooks() {
        server.noPushes = true
        wakes.foreground()
        wakes.turnOn(TestWaker.GOOGLE)
        assertEquals(Hitch.NoPushes, wakes.told.value.hitch)
        assertTrue("it is not asked over and over", pauses.isEmpty())
        assertTrue(waker.asked.isEmpty())
        assertEquals(Wakes.LOOK, period)
        server.noPushes = false
        server.kinds = listOf("unifiedpush")
        wakes.turnOn(TestWaker.GOOGLE)
        assertEquals("not by this kind of service", Hitch.NoPushes, wakes.told.value.hitch)
        assertTrue(waker.asked.isEmpty())
        server.refuse = 400 to "host"
        wakes.turnOn(TestWaker.DISTRIBUTOR)
        val asked = waker.asked.single()
        wakes.endpoint(asked.registration, "https://10.0.0.5:8443/up", asked.keys)
        assertEquals(Hitch.Host, wakes.told.value.hitch)
        assertFalse(wakes.told.value.ready)
        val before = server.posted.size
        repeat(3) { go.trySend(Unit) }
        assertTrue("a refusal for good is not repeated", server.posted.size <= before + 1)
        assertEquals(Wakes.LOOK, period)
    }

    @Test
    fun withoutAPushServiceItLooksEveryFifteenMinutesAndOnANetworkOnly() {
        waker.there = emptyList()
        wakes = process().also { it.foreground() }
        assertTrue(wakes.told.value.services.isEmpty())
        wakes.turnOn(null)
        wakes.background()
        val job = jobs.getPendingJob(Alarm.ID)!!
        assertEquals(15 * 60_000L, job.intervalMillis)
        @Suppress("DEPRECATION")
        assertEquals(JobInfo.NETWORK_TYPE_ANY, job.networkType)
        assertFalse(job.isPersisted)
        assertEquals(ComponentName(context, LookJob::class.java), job.service)
        val info = context.packageManager.getServiceInfo(job.service, PackageManager.GET_META_DATA)
        assertFalse(info.exported)
        assertEquals("android.permission.BIND_JOB_SERVICE", info.permission)

        server.calls.clear()
        runBlocking { wakes.due() }
        assertTrue("nothing waits", posted.isEmpty())
        assertEquals("the least that says what waits", listOf("GET needs?limit=1"), server.calls)
        server.waiting = listOf(id(5) to "gates")
        runBlocking { wakes.due() }
        assertEquals("Something waits on you", posted.single().extras.getCharSequence(Notification.EXTRA_TITLE).toString())
        manager.cancelAll()
        runBlocking { wakes.due() }
        assertTrue("what was told is no news", posted.isEmpty())
        // Also in the process of the next look; and what blocks nobody is no reason to call the owner.
        wakes = process()
        server.waiting = listOf(id(5) to "gates", id(6) to "mishaps")
        runBlocking { wakes.due() }
        assertTrue(posted.isEmpty())
        server.waiting = listOf(id(5) to "gates", id(7) to "held")
        runBlocking { wakes.due() }
        assertEquals(1, posted.size)
    }

    @Test
    fun whatTheAppsOwnListShowedIsNoNewsToALook() {
        wakes.foreground()
        wakes.turnOn(null)
        server.waiting = listOf(id(3) to "gates")
        shown = id(3)
        wakes.background()
        runBlocking { wakes.due() }
        assertTrue(posted.isEmpty())
    }

    @Test
    fun itNeverLooksWithoutAPairingAndTheJobEndsWithIt() {
        wakes.foreground()
        wakes.turnOn(null)
        wakes.background()
        assertEquals(Wakes.LOOK, period)
        server.waiting = listOf(id(3) to "gates")
        // The process the job started finds that the phone is not paired (any more).
        server.standing.value = Standing.Starting
        wakes = process()
        server.standing.value = Standing.NotPaired()
        jobs.schedule(JobInfo.Builder(Alarm.ID, ComponentName(context, LookJob::class.java)).setPeriodic(Wakes.LOOK).build())
        server.calls.clear()
        runBlocking { wakes.due() }
        assertTrue(server.calls.isEmpty() && posted.isEmpty())
        assertNull(period)
    }

    @Test
    fun aPhoneThatIsWokenDoesNotLook() {
        registered()
        server.waiting = listOf(id(3) to "gates")
        runBlocking { wakes.due() }
        assertEquals("it only sees to its registration", listOf("GET push"), server.calls)
        assertTrue(posted.isEmpty())
    }

    @Test
    fun theBuildSaysWhichServiceIsOfferedFirst() {
        val free = Wakes(
            server, waker, Notice(context), KeptFile(folder.newFolder()), Alarm(context), scope, googleFirst = false, shown = { "" }, now = { now },
        )
        assertEquals(listOf(TestWaker.GOOGLE, TestWaker.DISTRIBUTOR), wakes.told.value.services)
        assertEquals(listOf(TestWaker.DISTRIBUTOR, TestWaker.GOOGLE), free.told.value.services)
    }

    @Test
    fun aFileThatIsNotWholeIsAsGoodAsNone() {
        registered()
        val good = file.readText()
        assertTrue(KeptFile(folder.root).read().on)
        for (broken in listOf("", "{", good.dropLast(1), good.replace("\"v\":\"1\"", "\"v\":\"2\""), good.replace("\"on\":\"yes\"", "\"on\":\"maybe\""), good.dropLast(1) + ",\"more\":\"x\"}")) {
            assertNotEquals(good, broken)
            file.writeText(broken)
            assertEquals(Kept(), KeptFile(folder.root).read())
        }
        assertFalse("no log line holds the endpoint or a key", "googleapis" in KeptFile(folder.root).apply { file.writeText(good) }.read().toString())
    }

    /** The package has no way to reach any host but through the link, and the manifest has no other component of its own. */
    @Test
    fun thePackageOpensNoConnectionOfItsOwn() {
        val sources = File("src/main/kotlin/com/arctop/seamless/phone/wake").listFiles()!!.toList()
        assertTrue(sources.size >= 8)
        for (source in sources) {
            val text = source.readText()
            for (word in listOf("java.net", "javax.net", "URLConnection", "Socket", "WebView", "Connector", "firebase")) assertFalse("${source.name}: $word", word in text)
        }
    }
}
