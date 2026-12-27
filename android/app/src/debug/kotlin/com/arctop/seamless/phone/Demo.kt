package com.arctop.seamless.phone

import android.content.Intent
import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.Signing
import com.arctop.seamless.phone.demo.DemoData
import com.arctop.seamless.phone.home.Place
import com.arctop.seamless.phone.home.Tab
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.link.Signed
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Trouble
import com.arctop.seamless.phone.link.Upkeep
import com.arctop.seamless.phone.work.Golden
import com.arctop.seamless.phone.work.Golden.texts
import com.arctop.seamless.phone.work.Golden.with
import com.arctop.seamless.phone.work.WorkServer
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.delay
import java.time.Instant
import java.time.LocalDate

// The scenes of a debug build: every screen and state over a server in memory, with made-up items (the vectors'), no
// key and no network, so that each can be looked at and pictured. A scene starts only when the start names it, as in
//   adb shell am start -n <id>.debug/com.arctop.seamless.phone.MainActivity --es demo home
// and only while no pairing half is there. No release compiles this file: its demoOf is the one in src/release. (The
// demo a release has is another thing: demo/Demo.kt, reached from the not-paired screen, with no link and no key.)

/** An approver with no key. It answers as told, after a moment. */
internal class DemoApprover(private val answer: String) : Approver {
    val asked = mutableListOf<Pair<String, String>>()
    override val fingerprint: String = "5F8V-P324-N2BW-62KT"

    override suspend fun sign(what: Signing): Signed {
        asked += what.title to what.text
        if (answer == "touch") awaitCancellation()
        delay(400)
        return when (answer) {
            "cancel" -> Signed.Cancelled
            "locked-out" -> Signed.LockedOut
            "key-ended" -> Signed.KeyEnded
            else -> Signed.Signature(ByteArray(8))
        }
    }
}

/** The pairing's upkeep over the server in memory: it says what it is told to, and unpairs by changing the standing. */
internal class FakeUpkeep(
    private val standing: MutableStateFlow<Standing>,
    trouble: Trouble? = null,
    renewed: Boolean = false,
    update: Boolean = false,
) : Upkeep {
    override val trouble = MutableStateFlow(trouble)
    override val certificateRenewed = MutableStateFlow(renewed)
    override val needsUpdate = MutableStateFlow(update)
    var seen = 0
    var unpaired = 0

    override suspend fun renewalSeen() {
        seen++
        certificateRenewed.value = false
    }

    override suspend fun unpair() {
        unpaired++
        standing.value = Standing.NotPaired(Ended.Unpaired)
    }
}

internal object Scenes {
    /** What the one-item read says beside the sealed bytes of some items. Made up, as all of this is. */
    private val more = mapOf(
        "gate" to """"detail":[{"name":"chain","values":["open Resize the volume","then Move the archive","then the rest"],"unsigned":true}]""",
        "conversation" to """"detail":[],"choices":{"durations":["session","1h","2h","4h"],"cap":"8h0m0s","counterparts":[{"session":"01MA0000000000000000000002","name":"cc/3c4d","project":"example-finance"},{"session":"01MA0000000000000000000007","name":"cc/7g8h","project":"example-finance"}]}""",
        "conversation-converse" to """"detail":[],"choices":{"durations":["session","1h","2h"],"counterparts":[{"session":"01MA0000000000000000000008","name":"cc/9i0j","project":"example-legal"}]}""",
        "mishaps" to """"detail":[],"reports":[{"at":"2026-12-26T11:30:00.123456789Z","type":"wrong-target","project":"example-ops","session":"cc/1a2b","text":"Pushed to the wrong branch, and undid it."},{"at":"2026-12-26T09:12:00.000000000Z","type":"shell-trap","project":"example-ops","session":"cc/3c4d","text":"An unquoted equals sign ended a command."}]""",
        "plan" to """"detail":[{"name":"steps","values":["open 3","done 0"],"unsigned":true}]""",
        "claim-lapsed" to """"detail":[{"name":"holder","value":"cc/1a2b, no longer live","unsigned":true}]""",
        "warrant" to """"detail":[],"page":"/console/warrants/01MA0000000000000000000321"""",
        "access-lock" to """"detail":[],"choices":{"durations":["session","1h","4h"],"cap":"8h0m0s"}""",
    )

    val names: List<String> get() = DemoData.items.map { it.name }.filter { !it.endsWith("-without-peer-auth") }

    fun thing(name: String, inside: String = "", beside: String = ""): FakeServer.Thing {
        val one = DemoData.items.first { it.name == name }
        return FakeServer.Thing(Base64Url.decode(one.sealed), one.facts?.let { Base64Url.decode(it) }, more[name].orEmpty(), inside, beside)
    }

    /** A server with one of everything, in the order the desk lists them. */
    fun full(): FakeServer = FakeServer().apply {
        for (name in listOf(
            "gate", "access-grant", "access-lock", "warrant", "held-write", "step-approval", "step-approval-long-body",
            "lock-declaration", "conversation", "relay", "plan", "claim-lapsed", "claim-unclaimed", "access-move", "access-tab",
            "access-refresh", "access-lock-awkward-text", "access-grant-read-only", "held-write-hidden-character",
            "lock-declaration-host", "gate-on-a-held-step", "conversation-converse", "key-device", "relay-in-place",
            "mishaps", "proposals",
        )) things += thing(name)
        for (entry in DemoData.entries) entries += Base64Url.decode(entry)
    }

    /**
     * The same server with the Work tab and the Diary: the golden answers, whose one gate is Home's here, so that the
     * way from a page to its decision is there. What the goldens do not tell of (another plan, another task) is gone.
     */
    fun working(server: FakeServer): WorkServer = WorkServer(server).apply {
        val gate = thing("gate").item
        val golden = "01JPH0NE0000000000000000G1"
        // What this phone has open is read as each answer is.
        fun seen(json: Json, lists: Boolean = true): Reply {
            val open = server.opened.keys.sorted()
            val body = if (lists) json.with("locked", value = texts(*(server.locked - open.toSet()).toTypedArray())) else json
            return Reply(200, Golden.write(body.with("unlocked", value = texts(*open.toTypedArray()))).replace(golden, gate.thing)
                .replace("Decide the cutover day", gate.title).toByteArray())
        }
        val gone = { server.problem(404, "not_found") }
        say("plans") { seen(Golden.read("plans")) }
        say("plan") { if (it["plan"] == "ship-the-thing") seen(Golden.read("plan"), lists = false) else gone() }
        say("tasks") { seen(Golden.read("tasks").with("next", value = null)) }
        say("task") { asked ->
            val row = (Golden.read("tasks") as Json.Obj).members.getValue("tasks").let { it as Json.Arr }.values.first() as Json.Obj
            when (asked["id"]) {
                "01JPH0NE0000000000000000T2" -> seen(Golden.read("task"), lists = false)
                // The gate's own page: the row the list has of it, and what every task's page has.
                gate.thing -> seen(Json.Obj((Golden.read("task") as Json.Obj).members + (row.members - "group")), lists = false)
                else -> gone()
            }
        }
        val today = LocalDate.of(2026, 12, 26)
        say("diary") {
            val day = it["day"]?.let(LocalDate::parse) ?: today
            if (day > today) gone() else seen(Golden.day(day, today))
        }
    }

    val NOW: Long = Instant.parse("2026-12-26T12:01:30Z").toEpochMilli()
}

internal fun demoOf(intent: Intent): Parts? {
    val scene = intent.getStringExtra("demo") ?: return null
    // The demo every build has, as the not-paired screen starts it.
    if (scene == "look") return Parts(null, null, look = true)
    val fail = intent.getStringExtra("fail").orEmpty()
    val server = Scenes.full()
    val upkeep = FakeUpkeep(server.standing)
    var open: List<Place> = emptyList()
    var tab = Tab.Home
    when {
        scene == "home" -> {
            server.things.removeAll { it.item.id.endsWith("0103") || it.item.id.endsWith("0302") }
            server.lock("example-finance", "example-legal")
        }
        scene == "unlocked" -> {
            server.things.retainAll { it.item.kind == "gates" || it.item.kind == "board-conversation" }
            server.lock("example-finance", "example-legal")
            server.opened["example-finance"] = server.unlockEnds
        }
        scene == "empty" -> server.things.clear()
        scene == "offline" -> server.offline = true
        scene == "stale" -> server.streamFails = true
        scene == "unread" -> server.unreadable = 1
        scene == "this-phone" -> {
            server.lock("example-finance", "example-legal")
            server.opened["example-finance"] = server.unlockEnds
            open = listOf(Place.ThisPhone)
        }
        scene == "not-known" -> upkeep.trouble.value = Trouble.NotKnown
        scene == "renewed" -> upkeep.certificateRenewed.value = true
        scene == "needs-update" -> upkeep.needsUpdate.value = true
        scene == "record" -> {
            server.standing.value = Standing.NotPaired()
            upkeep.trouble.value = Trouble.Unreadable
        }
        scene == "no-keystore" -> {
            server.standing.value = Standing.NotPaired()
            upkeep.trouble.value = Trouble.NoKeystore
        }
        scene == "work" || scene == "diary" -> {
            server.lock("example-finance")
            tab = if (scene == "work") Tab.Work else Tab.Diary
        }
        scene == "batch" -> open = listOf(Place.Batch)
        scene == "review" -> open = listOf(Place.Review)
        scene == "not-paired" -> server.standing.value = Standing.NotPaired()
        scene == "revoked" -> server.standing.value = Standing.NotPaired(Ended.Revoked)
        scene == "key-ended" -> server.standing.value = Standing.NotPaired(Ended.KeyEnded)
        scene == "certificate" -> server.standing.value = Standing.OtherCertificate((server.standing.value as Standing.Paired).server)
        scene == "waiting" -> server.standing.value = Standing.Waiting(
            "https://seamless.example", "Phone one", "7K3M-Q9XD", "5F8V-P324-N2BW-62KT", "RHAJ-9PE3-CMZM-XHTB",
        )
        scene.startsWith("item:") -> {
            val thing = Scenes.thing(scene.removePrefix("item:"))
            server.things.removeAll { it.item.id == thing.item.id }
            server.things.add(0, thing)
            open = listOf(Place.Decide(thing.item.id))
        }
    }
    when (fail) {
        "gone" -> server.once.getOrPut("decide/begin") { ArrayDeque() }.addLast(server.problem(404, "gone"))
        "paused" -> server.once.getOrPut("decide/begin") { ArrayDeque() }.addLast(server.problem(429, "paused", ""","until":"2026-12-26T12:16:00Z""""))
        "kept-out" -> server.once.getOrPut("decide/begin") { ArrayDeque() }.addLast(server.problem(403, "kept_out"))
        "mismatch" -> server.bindOtherwise["facts"] = "sha256:" + "0".repeat(64)
        "other-phone" -> server.deviceOtherwise = "01MA0000000000000000000099"
        "signature" -> server.once.getOrPut("decide") { ArrayDeque() }.addLast(server.problem(403, "signature"))
        "held" -> server.once.getOrPut("decide") { ArrayDeque() }.addLast(server.problem(409, "held"))
        "expired" -> repeat(2) { server.once.getOrPut("decide") { ArrayDeque() }.addLast(server.problem(403, "ticket")) }
    }
    return Parts(Scenes.working(server), DemoApprover(fail), clock = { Scenes.NOW }, open = open, tab = tab, upkeep = upkeep, opened = server.opened.keys.toList())
}
