package com.arctop.seamless.phone

import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.Decisions
import com.arctop.seamless.phone.core.Entry
import com.arctop.seamless.phone.core.Hash
import com.arctop.seamless.phone.core.Item
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.demo.DemoData
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.NoReply
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.link.Server
import com.arctop.seamless.phone.link.Standing
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.flow

/**
 * A server in memory, behind the link: what a debug build's scenes and the screens' tests talk to. It answers the
 * addresses of the owner API (version 1) in the shapes of its reference, holds no key and reaches nothing. Debug builds
 * only: no release compiles this file.
 */
internal class FakeServer(
    val device: String = DemoData.DEVICE,
    val credential: String = DemoData.CREDENTIAL,
) : Link {
    /** One item as the server holds it: its sealed bytes, and what the one-item read says beside them. */
    class Thing(
        val sealed: ByteArray,
        val facts: ByteArray? = null,
        /** More members of the one-item answer, written as they are: `"detail":[...]`, `"choices":{...}`, `"reports":[...]`. */
        val more: String = "",
        /** The locked project it lies in, or empty. */
        val inside: String = "",
        /** Members that say other things than the bytes do, written into the answer's object after its own. */
        val beside: String = "",
    ) {
        val item: Item = Item.read(sealed)

        init {
            require(inside.isEmpty() || inside == item.project) { "an item lies in its own project, and in no other" }
        }
    }

    val things = mutableListOf<Thing>()
    val entries = mutableListOf<ByteArray>()

    /** The locked projects, and which of them this phone opened, until when. */
    val locked = mutableListOf<String>()
    val opened = mutableMapOf<String, String>()

    /** The count the answer states; the number of blocking items in view when null. */
    var count: Int? = null

    /** How many rows a page of the list holds: small, to see the pages read. */
    var pageSize = 200

    /** What the server alone knows of an item: the members of `bind` that are its own to state. */
    val stated = mutableMapOf<String, Map<String, String>>().apply { putAll(DemoData.stated) }
    var ticket = DemoData.TICKET
    var challenge = DemoData.CHALLENGE
    var unlockId = DemoData.UNLOCK
    var unlockChallenge = DemoData.UNLOCK_CHALLENGE

    /** Members of `bind` the answer states otherwise than they are: a server that lies. */
    val bindOtherwise = mutableMapOf<String, String>()
    var deviceOtherwise: String? = null

    /** Answers given once, in turn, in the place of the real one, by the address without its query. */
    val once = mutableMapOf<String, ArrayDeque<Reply>>()
    var offline = false

    /** The stream cannot be held, though everything else answers. */
    var streamFails = false

    /** So many more items in the list whose bytes are no item. */
    var unreadable = 0

    /** Every body that was posted, with its address; and every address that was read. */
    val posted = mutableListOf<Pair<String, String>>()
    val asked = mutableListOf<String>()
    val wakes = MutableSharedFlow<String>(extraBufferCapacity = 16)
    var unlockEnds = "2026-12-26T15:00:00Z"

    override val standing = MutableStateFlow<Standing>(
        Standing.Paired(Server("https://seamless.example", device, credential, "RHAJ-9PE3-CMZM-XHTB", "Phone one", pinned = true)),
    )

    /** Locks these projects: what lies in them is hidden until this phone opens one, the owner's own queues aside. */
    fun lock(vararg projects: String) {
        locked += projects
        things.replaceAll { if (it.item.project in projects && !own(it)) Thing(it.sealed, it.facts, it.more, it.item.project, it.beside) else it }
    }

    /** The next answer of an address is this one. */
    fun say(path: String, status: Int, body: String) {
        once.getOrPut(path) { ArrayDeque() }.addLast(Reply(status, body.toByteArray()))
    }

    private fun visible(): List<Thing> = things.filter { it.inside.isEmpty() || it.inside in opened }

    /** No lock hides the owner's own queues. */
    private fun own(thing: Thing) = thing.item.kind in setOf("access", "lock-declarations", "device-pairing")

    private fun query(path: String, name: String): String =
        path.substringAfter('?', "").split('&').firstOrNull { it.startsWith("$name=") }?.substringAfter('=').orEmpty()
            .let { java.net.URLDecoder.decode(it, "UTF-8") }

    override suspend fun get(path: String): Reply {
        if (offline) throw NoReply(NoReply.Why.Offline)
        asked += path
        val address = path.substringBefore('?')
        once[address]?.removeFirstOrNull()?.let { return it }
        return when (address) {
            "needs" -> ok(needs(query(path, "after")))
            "item" -> {
                val id = query(path, "id")
                things.firstOrNull { it.item.id == id && (it in visible() || own(it)) }?.let { ok(one(it, detail = true)) } ?: problem(404, "gone")
            }
            "unlocks" -> ok(
                """{"unlocks":[${opened.entries.joinToString(",") { unlock(it.key, it.value) }}],"locked":[${notOpened()}]}""",
            )
            else -> problem(404, "path")
        }
    }

    override suspend fun post(path: String, body: ByteArray): Reply {
        if (offline) throw NoReply(NoReply.Why.Offline)
        posted += path to String(body)
        once[path]?.removeFirstOrNull()?.let { return it }
        val project = path.removePrefix("unlock/").substringBefore('/')
        return when {
            path == "decide/begin" -> begin(Json.parse(body) as Json.Obj)
            path == "decide" -> decide(Json.parse(body) as Json.Obj)
            path.startsWith("unlock/") && project !in locked -> problem(404, "not_locked")
            path.endsWith("/begin") -> ok(
                """{"unlock":${q(unlockId)},"project":${q(project)},"challenge":${q(unlockChallenge)},"credential":${q(credential)},""" +
                    """"device":${q(deviceOtherwise ?: device)},"expires_at":"2026-12-26T12:05:00Z"}""",
            )
            path.endsWith("/end") -> {
                opened.remove(project)
                ok("""{"project":${q(project)},"locked":true}""")
            }
            path.startsWith("unlock/") -> {
                opened[project] = unlockEnds
                ok(unlock(project, unlockEnds))
            }
            else -> problem(404, "path")
        }
    }

    /** The one address that is deleted is the push registration, and this server sends no pushes. */
    override suspend fun delete(path: String): Reply = if (offline) throw NoReply(NoReply.Why.Offline) else problem(404, "path")

    override fun lines(path: String): Flow<String> = flow {
        if (offline || streamFails) throw NoReply(NoReply.Why.Offline)
        asked += path
        emit("event: open")
        emit("""data: {"cursor":"0","beat":25,"until":"2026-12-26T12:15:00Z"}""")
        emit("")
        wakes.collect { emit(it) }
    }

    private fun ok(body: String) = Reply(200, body.toByteArray())

    fun problem(status: Int, reason: String, more: String = ""): Reply =
        Reply(status, """{"error":"the server's own words for $reason","reason":${q(reason)}$more}""".toByteArray())

    private fun unlock(project: String, until: String) = """{"unlock":${q(unlockId)},"project":${q(project)},"expires_at":${q(until)}}"""

    private fun notOpened(): String = locked.filter { it !in opened }.sorted().joinToString(",") { q(it) }

    private fun open(): String = opened.keys.sorted().joinToString(",") { q(it) }

    /** One item as the list has it, or as the one-item read does. */
    private fun one(thing: Thing, detail: Boolean): String = buildString {
        append("""{"id":""").append(q(thing.item.id)).append(""","blocks":""").append(thing.item.blocks)
        append(""","sealed":""").append(q(Base64Url.encode(thing.sealed)))
        if (detail) {
            thing.facts?.let { append(""","facts":""").append(q(Base64Url.encode(it))) }
            if (thing.item.kind == "proposals") {
                append(""","entries":[""").append(entries.joinToString(",") { """{"id":${q(Entry.read(it).id)},"sealed":${q(Base64Url.encode(it))}}""" }).append(']')
            }
            if (""""detail":""" !in thing.more) append(""","detail":[]""")
            if (thing.more.isNotEmpty()) append(',').append(thing.more)
            append(""","unlocked":[""").append(open()).append(']')
        }
        if (thing.beside.isNotEmpty()) append(',').append(thing.beside)
        append('}')
    }

    private fun needs(after: String): String {
        val seen = visible()
        val rows = seen + (things - seen.toSet()).filter(::own)
        val reduced = things - rows.toSet()
        val all = rows.map { one(it, detail = false) } + List(unreadable) { """{"id":"gates:unreadable$it","blocks":true,"sealed":"e30"}""" }
        val from = after.toIntOrNull() ?: 0
        val page = all.drop(from).take(pageSize)
        val waiting = rows.mapIndexed { i, it -> """{"id":"wake$i","kind":${q(it.item.kind)},"ts":${q(it.item.since)},"item":${q(it.item.id)}}""" } +
            reduced.mapIndexed { i, it -> """{"id":"reduced$i","kind":${q(it.item.kind)},"ts":${q(it.item.since)}}""" }
        return buildString {
            append("""{"count":""").append(count ?: (rows.count { it.item.blocks } + unreadable))
            append(""","state":""").append(q(Hash.sum(rows.map { it.item.hash.text }).text))
            append(""","items":[""").append(page.joinToString(",")).append(']')
            if (from + pageSize < all.size) append(""","next":""").append(q((from + pageSize).toString()))
            append(""","locked":[""").append(notOpened()).append(']')
            append(""","unlocked":[""").append(open()).append(']')
            if (from == 0) append(""","wake":{"cursor":"cursor1","waiting":[""").append(waiting.joinToString(",")).append("]}")
            append('}')
        }
    }

    private fun text(value: Json?): String = (value as Json.Text).value

    private fun begin(ask: Json.Obj): Reply {
        val decision = text(ask.members["decision"])
        val params = ask.members.getValue("params") as Json.Obj
        val asked = (ask.members.getValue("items") as Json.Arr).values.map { it as Json.Obj }
        val found = asked.map { one ->
            things.firstOrNull { it.item.id == text(one.members["id"]) && (it in visible() || own(it)) } ?: return problem(404, "gone")
        }
        val moved = asked.zip(found).filter { (one, thing) -> text(one.members["hash"]) != thing.item.hash.text }
        if (moved.isNotEmpty()) {
            val ids = moved.joinToString(",") { q(it.second.item.id) }
            return problem(409, "changed", ""","changed":[$ids],"items":[${moved.joinToString(",") { one(it.second, detail = true) }}]""")
        }
        val first = found.first()
        val row = Decisions.row(first.item.kind, decision) ?: return problem(403, "row")
        if (row.phone != Decisions.Phone.SIGNS) return problem(403, "row")
        val bind = row.bind.associate { member ->
            member.name to when (member.name) {
                "facts" -> Hash.of(first.facts ?: ByteArray(0)).text
                "mark" -> first.item.mark
                "batch" -> Hash.batch(found.map { it.item.thing to Hash.parse(it.item.line("content_hash")!!.value) }).text
                "fingerprint" -> first.item.line("fingerprint")!!.value
                "in_place" -> if (first.item.line("in_place")?.value == "yes") "yes" else "no"
                "entries" -> Hash.sum(
                    (params.members.getValue("entries") as Json.Arr).values.flatMap { id ->
                        listOf(text(id), entries.map { Entry.read(it) }.first { it.id == text(id) }.sum.text)
                    },
                ).text
                "open" -> stated[first.item.id]?.get("open") ?: Hash.of(ByteArray(1)).text
                else -> stated[first.item.id]?.get(member.name) ?: if (member.name == "challenge") Base64Url.encode(ByteArray(32)) else ""
            }
        } + bindOtherwise
        val members = bind.entries.joinToString(",") { "${q(it.key)}:${q(it.value)}" }
        return ok(
            """{"ticket":${q(ticket)},"challenge":${q(challenge)},"bind":{$members},"credential":${q(credential)},""" +
                """"device":${q(deviceOtherwise ?: device)},"expires_at":"2026-12-26T12:05:00Z"}""",
        )
    }

    private fun decide(answer: Json.Obj): Reply {
        if (text(answer.members["ticket"]) != ticket) return problem(403, "ticket")
        val ids = (answer.members.getValue("items") as Json.Arr).values.map { text((it as Json.Obj).members["id"]) }
        val named = ((answer.members.getValue("params") as Json.Obj).members["entries"] as? Json.Arr)?.values.orEmpty().map { text(it) }
        val kind = things.first { it.item.id == ids.first() }.item.kind
        if (named.isEmpty()) things.removeAll { it.item.id in ids } else entries.removeAll { Entry.read(it).id in named }
        val count = if (named.isEmpty()) ids.size else named.size
        return ok(
            """{"kind":${q(kind)},"decision":${q(text(answer.members["decision"]))},"items":[${ids.joinToString(",") { q(it) }}],""" +
                """"at":"2026-12-26T12:02:00Z","result":{"decided":"$count"}}""",
        )
    }

    companion object {
        fun q(text: String): String = buildString {
            append('"')
            for (c in text) {
                when {
                    c == '"' -> append("\\\"")
                    c == '\\' -> append("\\\\")
                    c < ' ' -> append("\\u").append(c.code.toString(16).padStart(4, '0'))
                    else -> append(c)
                }
            }
            append('"')
        }
    }
}
