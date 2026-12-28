package com.arctop.seamless.phone.api

import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.Entry
import com.arctop.seamless.phone.core.Facts
import com.arctop.seamless.phone.core.Fault
import com.arctop.seamless.phone.core.Item
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.Refused
import com.arctop.seamless.phone.core.Ticket
import com.arctop.seamless.phone.diary.Day
import com.arctop.seamless.phone.diary.dayOf
import com.arctop.seamless.phone.home.Times
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.NoReply
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.work.Plan
import com.arctop.seamless.phone.work.Plans
import com.arctop.seamless.phone.work.Task
import com.arctop.seamless.phone.work.Tasks
import com.arctop.seamless.phone.work.planOf
import com.arctop.seamless.phone.work.plansOf
import com.arctop.seamless.phone.work.taskOf
import com.arctop.seamless.phone.work.tasksOf
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.catch
import kotlinx.coroutines.flow.transformWhile

/**
 * The owner API over the checked connection, as its reference has it (version 1).
 *
 * Of an item, the bytes of `sealed` and `facts` are read by :core, strictly, and hashed as they came. Whatever else
 * the answer says of the item in members of its own (`id`, `blocks`) is never drawn and never signed: the id and the
 * flag a screen shows are the ones inside the sealed bytes. An answer whose own id is not the sealed one's is not read
 * at all. Members this app does not know are passed over; the sealed bytes are the one place where they are not.
 */
class LinkApi(private val link: Link) : OwnerApi {
    /** The addresses, relative to /api/owner/v1/. */
    object Paths {
        const val BEGIN = "decide/begin"
        const val DECIDE = "decide"
        const val UNLOCKS = "unlocks"

        /** The most rows a page of the list holds. */
        const val PAGE = 200

        fun needs(after: String = ""): String = "needs?limit=$PAGE" + if (after.isEmpty()) "" else "&after=" + escaped(after)

        fun item(id: String, limit: Int = 100): String = "item?id=" + escaped(id) + "&limit=$limit"

        fun unlockBegin(project: String): String = "unlock/" + segment(project) + "/begin"

        fun unlock(project: String): String = "unlock/" + segment(project)

        fun unlockEnd(project: String): String = "unlock/" + segment(project) + "/end"

        /**
         * A project's name as one segment of a path. A name that could be read as more than a name (empty, a dot at
         * either end, two dots in a row, a slash of either kind, a control character) names no project the server
         * has: no address is made of it, and nothing is sent.
         */
        internal fun segment(project: String): String {
            val plain = project.isNotEmpty() && !project.startsWith(".") && !project.endsWith(".") && ".." !in project &&
                project.none { it == '/' || it.code == 0x5c || it.code < 0x20 || it.code == 0x7f }
            if (!plain) throw Refusal(Why.Gone)
            return escaped(project)
        }

        fun stream(after: String): String = "stream" + if (after.isEmpty()) "" else "?after=" + escaped(after)

        fun plans(project: String?, shipped: String, after: String, limit: Int): String =
            "plans?limit=$limit" + scope(project) + (if (shipped.isEmpty()) "" else "&lens=shipped&window=" + escaped(shipped)) + from(after)

        fun plan(project: String, slug: String): String = "plan?plan=" + escaped(slug) + scope(project)

        fun tasks(project: String?, after: String, limit: Int): String = "tasks?limit=$limit" + scope(project) + from(after)

        fun task(id: String): String = "task?id=" + escaped(id)

        fun diary(day: String): String = "diary" + if (day.isEmpty()) "" else "?day=" + escaped(day)

        /** The global scope has no name of its own: a query calls it `global`. */
        private fun scope(project: String?): String = if (project == null) "" else "&project=" + escaped(project.ifEmpty { "global" })

        private fun from(after: String): String = if (after.isEmpty()) "" else "&after=" + escaped(after)

        /** A value in a path or a query: everything but the unreserved characters is written as its bytes. */
        internal fun escaped(text: String): String = buildString {
            for (b in text.toByteArray(Charsets.UTF_8)) {
                val c = b.toInt().toChar()
                if (c in 'A'..'Z' || c in 'a'..'z' || c in '0'..'9' || c in "-._~") {
                    append(c)
                } else {
                    append('%').append(HEX[b.toInt() shr 4 and 15]).append(HEX[b.toInt() and 15])
                }
            }
        }

        private const val HEX = "0123456789ABCDEF"
    }

    override suspend fun queue(): Queue {
        // The list is read page by page. Its state is one digest of the whole of it: when that moves between two
        // pages the list moved while it was read, and the reading starts again.
        repeat(3) {
            val first = read(call { link.get(Paths.needs()) })
            val rows = mutableListOf<Row>()
            val unlocked = first.texts("unlocked")
            var page = first
            var whole = true
            while (true) {
                rows += page.list("items").map { listed(it, unlocked) }
                val next = page.text("next")
                if (next.isEmpty()) break
                page = read(call { link.get(Paths.needs(next)) })
                if (page.text("state") != first.text("state")) {
                    whole = false
                    break
                }
            }
            if (whole) {
                val wake = first.obj("wake")
                val open = if (unlocked.isEmpty()) emptyList() else read(call { link.get(Paths.UNLOCKS) }).list("unlocks").map(::opened)
                return Queue(
                    count = first.count("count"),
                    rows = rows,
                    // A wake row without an item is all this phone is told of something that waits where it cannot look.
                    reduced = hidden(
                        wake.list("waiting").map { Reading(it) }.filter { it.text("item").isEmpty() }
                            .map { Reduced(it.text("kind"), it.text("id"), it.text("ts")) },
                        rows, first.texts("locked"),
                    ),
                    locked = first.texts("locked"),
                    open = open.filter { it.project in unlocked },
                    cursor = wake.text("cursor"),
                )
            }
        }
        throw Refusal(Why.Server, words = "the list kept moving while it was read")
    }

    override suspend fun one(id: String): Row {
        val answer = read(call { link.get(Paths.item(id)) })
        return detailed(answer, id)
    }

    override suspend fun review(): Review {
        val answer = read(call { link.get(Paths.item(REVIEW)) })
        var unread = 0
        val entries = answer.list("entries").mapNotNull {
            try {
                val one = Reading(it)
                Entry.read(one.bytes("sealed")).takeIf { entry -> entry.id == one.text("id") } ?: throw Refused(Fault.VALUE, "an entry of another id")
            } catch (_: Refused) {
                unread++
                null
            } catch (_: Refusal) {
                unread++
                null
            }
        }
        return Review(entries, unread, answer.text("next").isNotEmpty())
    }

    override suspend fun begin(items: List<Item>, decision: String, params: Map<String, Json>): Begun {
        val answer = read(call { link.post(Paths.BEGIN, written(ask(items, decision, params))) })
        val bind = answer.obj("bind").members().mapValues { text(it.value) }
        val ticket = Ticket(answer.text("ticket"), answer.bytes("challenge"), bind)
        return Begun(ticket, answer.text("device"), answer.text("credential"))
    }

    override suspend fun decide(
        items: List<Item>,
        decision: String,
        params: Map<String, Json>,
        ticket: String,
        signature: ByteArray,
    ): Done {
        val body = ask(items, decision, params) +
            mapOf("ticket" to Json.Text(ticket), "signature" to Json.Text(Base64Url.encode(signature)))
        val answer = read(call { link.post(Paths.DECIDE, written(body)) })
        // The result's names may grow: every one that is a string is taken, and nothing else of the answer is needed.
        return Done(answer.obj("result").members().mapNotNull { (name, value) -> (value as? Json.Text)?.let { name to it.value } }.toMap())
    }

    override suspend fun unlockBegin(project: String): UnlockBegun {
        val answer = read(call { link.post(Paths.unlockBegin(project), written(emptyMap())) })
        return UnlockBegun(
            answer.text("unlock"), answer.text("project"), answer.bytes("challenge"), answer.text("device"), answer.text("credential"),
        )
    }

    override suspend fun unlock(project: String, unlock: String, signature: ByteArray): Opened {
        val body = mapOf("unlock" to Json.Text(unlock), "signature" to Json.Text(Base64Url.encode(signature)))
        return opened(read(call { link.post(Paths.unlock(project), written(body)) }).value)
    }

    override suspend fun lockAgain(project: String) {
        read(call { link.post(Paths.unlockEnd(project), written(emptyMap())) })
    }

    /** Server-sent events: `event:` names what the `data:` line after it is. Only what may have changed is passed on. */
    override fun wakes(after: String): Flow<Unit> {
        var event = ""
        return link.lines(Paths.stream(after)).transformWhile { line ->
            when {
                line.startsWith("event:") -> event = line.removePrefix("event:").trim()
                line.isBlank() -> event = ""
                line.startsWith("data:") && (event == "wake" || event == "reset") -> emit(Unit)
            }
            // The server ended the stream (the session's time, an unlock's end): the caller opens another.
            !(line.startsWith("data:") && event == "end")
        }.catch { if (it is NoReply) throw refusal(it) else throw it }
    }

    override suspend fun plans(project: String?, shipped: String, after: String, limit: Int): Plans =
        plansOf(read(call { link.get(Paths.plans(project, shipped, after, limit)) }))

    override suspend fun plan(project: String, slug: String): Plan = planOf(read(call { link.get(Paths.plan(project, slug)) }))

    override suspend fun tasks(project: String?, after: String, limit: Int): Tasks =
        tasksOf(read(call { link.get(Paths.tasks(project, after, limit)) }))

    override suspend fun task(id: String): Task = taskOf(read(call { link.get(Paths.task(id)) }))

    override suspend fun diary(day: String): Day = dayOf(read(call { link.get(Paths.diary(day)) }))

    private fun ask(items: List<Item>, decision: String, params: Map<String, Json>): Map<String, Json> = mapOf(
        "items" to Json.Arr(items.map { Json.Obj(mapOf("id" to Json.Text(it.id), "hash" to Json.Text(it.hash.text))) }),
        "decision" to Json.Text(decision),
        "params" to Json.Obj(params),
    )

    private suspend fun call(ask: suspend () -> Reply): Reply = try {
        ask()
    } catch (e: NoReply) {
        throw refusal(e)
    }

    private fun refusal(e: NoReply): Refusal = Refusal(
        when (e.why) {
            NoReply.Why.Offline, NoReply.Why.Closed -> Why.Offline
            NoReply.Why.Certificate -> Why.Certificate
            NoReply.Why.NotPaired -> Why.NotPaired
            NoReply.Why.TooLarge -> Why.Answer
        },
        cause = e,
    )

    /** The body of an answer that says yes; every other answer is its refusal, by its status and its fixed word. */
    private fun read(reply: Reply): Reading {
        val body = try {
            if (reply.body.isEmpty()) Reading(Json.Obj(emptyMap())) else Reading(Json.parse(reply.body))
        } catch (e: Refused) {
            if (reply.status in 200..299) throw Refusal(Why.Answer, cause = e)
            Reading(Json.Obj(emptyMap()))
        }
        if (reply.status in 200..299) return body
        val reason = body.textOrEmpty("reason")
        val why = when (reason) {
            "changed" -> Why.Changed
            "gone", "locked", "not_locked", "not_found" -> Why.Gone
            "paused" -> Why.Paused
            "kept_out" -> Why.KeptOut
            "row" -> Why.Page
            "params", "input" -> Why.Params
            "ticket" -> Why.Ticket
            "signature" -> Why.Signature
            "held", "stale", "never", "off", "failed", "cannot" -> Why.Cannot
            "limit" -> Why.Limit
            "server" -> Why.Server
            else -> when (reply.status) {
                409 -> Why.Cannot
                404 -> Why.Gone
                429 -> Why.Limit
                in 500..599 -> Why.Server
                else -> Why.Other
            }
        }
        val fresh = if (why != Why.Changed) {
            emptyList()
        } else {
            body.listOrEmpty("items").mapNotNull {
                try {
                    detailed(Reading(it), "")
                } catch (_: Refusal) {
                    null
                }
            }
        }
        throw Refusal(why, reason, body.textOrEmpty("error"), body.textOrEmpty("until"), fresh)
    }

    private fun opened(value: Json): Opened {
        val one = Reading(value)
        return Opened(one.text("project"), one.text("expires_at"))
    }

    /** The sealed bytes of one answer's item, read by :core or refused whole. */
    private fun sealed(one: Reading, want: String): Item {
        if (one.flag("unsealed")) throw Refused(Fault.VALUE, "an item the server could not seal")
        val item = Item.read(one.bytes("sealed"))
        // The answer's own id is no evidence: it only has to be the one the bytes hold, and the one that was asked for.
        if (one.text("id") != item.id || (want.isNotEmpty() && want != item.id)) throw Refused(Fault.VALUE, "an item of another id")
        return item
    }

    private fun through(item: Item, unlocked: List<String>): String = if (item.project in unlocked) item.project else ""

    /** One row of the list. */
    private fun listed(value: Json, unlocked: List<String>): Row = try {
        val item = sealed(Reading(value), "")
        Row.Whole(item, through(item, unlocked))
    } catch (e: Refused) {
        Row.Unread(e.fault)
    } catch (_: Refusal) {
        // The members around the bytes were not what they should be: this one item is not read, the others are.
        Row.Unread(null)
    }

    /** One item read for itself. */
    private fun detailed(one: Reading, want: String): Row = try {
        val item = sealed(one, want)
        val facts = if (one.has("facts")) Facts.read(one.bytes("facts")) else null
        if (facts != null && !facts.areOf(item)) throw Refused(Fault.VALUE, "the facts of another request")
        val choices = one.obj("choices")
        Row.Whole(
            item = item,
            through = through(item, one.texts("unlocked")),
            read = true,
            facts = facts,
            detail = one.list("detail").map(::extra),
            reports = one.list("reports").map {
                val report = Reading(it)
                Report(report.text("at"), report.text("type"), report.text("project"), report.text("session"), report.text("text"))
            },
            choices = Choices(
                durations = choices.texts("durations"),
                cap = choices.text("cap"),
                counterparts = choices.list("counterparts").map {
                    val other = Reading(it)
                    Counterpart(other.text("session"), other.text("name"), other.text("project"))
                },
            ),
            page = one.text("page"),
            reportsMore = one.count("reports_more"),
            advisory = one.flag("advisory"),
        )
    } catch (e: Refused) {
        Row.Unread(e.fault)
    }

    private fun extra(value: Json): Extra {
        val one = Reading(value)
        return Extra(
            name = one.text("name"),
            value = one.text("value"),
            values = one.texts("values"),
            at = one.text("at"),
            bytes = if (one.has("bytes")) one.bytes("bytes") else null,
            cut = one.flag("cut"),
            altered = one.flag("altered"),
            blanked = one.flag("blanked"),
            // A line with a rule this app does not know is unsigned, and so is one that says it is.
            check = if (one.flag("unsigned")) "" else one.text("check"),
        )
    }

    private fun text(value: Json): String = (value as? Json.Text)?.value ?: throw Refusal(Why.Answer)

    private companion object {
        const val REVIEW = "proposals:review"

        fun written(members: Map<String, Json>): ByteArray = buildString { write(Json.Obj(members)) }.toByteArray(Charsets.UTF_8)

        fun StringBuilder.write(value: Json) {
            when (value) {
                is Json.Text -> quote(value.value)
                is Json.Num -> append(value.literal)
                is Json.Bool -> append(value.value)
                Json.Null -> append("null")
                is Json.Arr -> {
                    append('[')
                    value.values.forEachIndexed { i, one ->
                        if (i > 0) append(',')
                        write(one)
                    }
                    append(']')
                }
                is Json.Obj -> {
                    append('{')
                    value.members.entries.forEachIndexed { i, (name, one) ->
                        if (i > 0) append(',')
                        quote(name)
                        append(':')
                        write(one)
                    }
                    append('}')
                }
            }
        }

        /** A request's body is no signed byte: any JSON the server's strict reader takes will do. */
        fun StringBuilder.quote(text: String) {
            append('"')
            for (c in text) {
                when {
                    c == '"' -> append("\\\"")
                    c == '\\' -> append("\\\\")
                    c < ' ' || c.isSurrogate() -> append("\\u").append(c.code.toString(16).padStart(4, '0'))
                    else -> append(c)
                }
            }
            append('"')
        }
    }
}

/**
 * One object of an answer, outside the sealed bytes. A member this app does not know is passed over, and one that is
 * not there reads as nothing: a newer server may say more. A member of another type is an answer this app cannot read.
 */
internal class Reading(val value: Json) {
    private val members: Map<String, Json> = (value as? Json.Obj)?.members ?: wrong()

    fun members(): Map<String, Json> = members

    fun has(name: String): Boolean = members[name].let { it != null && it != Json.Null && it != Json.Text("") }

    fun text(name: String): String = when (val one = members[name]) {
        null, Json.Null -> ""
        is Json.Text -> one.value
        else -> wrong()
    }

    fun textOrEmpty(name: String): String = (members[name] as? Json.Text)?.value.orEmpty()

    fun flag(name: String): Boolean = when (val one = members[name]) {
        null, Json.Null -> false
        is Json.Bool -> one.value
        else -> wrong()
    }

    fun count(name: String): Int = when (val one = members[name]) {
        null, Json.Null -> 0
        is Json.Num -> one.literal.toIntOrNull()?.takeIf { it >= 0 } ?: wrong()
        else -> wrong()
    }

    fun list(name: String): List<Json> = when (val one = members[name]) {
        null, Json.Null -> emptyList()
        is Json.Arr -> one.values
        else -> wrong()
    }

    fun texts(name: String): List<String> = list(name).map { (it as? Json.Text)?.value ?: wrong() }

    fun listOrEmpty(name: String): List<Json> = (members[name] as? Json.Arr)?.values.orEmpty()

    fun obj(name: String): Reading = when (val one = members[name]) {
        null, Json.Null -> Reading(Json.Obj(emptyMap()))
        is Json.Obj -> Reading(one)
        else -> wrong()
    }

    /** Binary, as base64url without padding. */
    fun bytes(name: String): ByteArray = try {
        Base64Url.decode(text(name))
    } catch (e: Refused) {
        throw Refusal(Why.Answer, cause = e)
    }

    private fun wrong(): Nothing = throw Refusal(Why.Answer)
}

/** An id as the server names it in a wake row. Whatever else a thing is called, the row leaves out. */
private val NAMED = Regex("[0-7][0-9A-HJKMNP-TV-Z]{25}", RegexOption.IGNORE_CASE)

/**
 * What waits inside a locked project, of the wake rows that name no item ([nameless]).
 *
 * The server leaves the item out for three reasons and the row does not say which: its project is locked to this
 * phone, it is a board conversation, or its id is no ULID. The last two are in the list ([rows]) like every other
 * item, so each of those there takes one row of its kind with it: the first that is not older than its own wait. What
 * is left is what this phone cannot look at. Where no project is closed ([locked]) there is no such thing.
 */
internal fun hidden(nameless: List<Reduced>, rows: List<Row>, locked: List<String>): List<Reduced> {
    if (locked.isEmpty()) return emptyList()
    val left = nameless.toMutableList()
    val unnamed = rows.filterIsInstance<Row.Whole>().map { it.item }
        .filter { it.kind == "board-conversation" || !NAMED.matches(it.thing) }
    for (item in unnamed.sortedBy { Times.instant(it.since) }) {
        val since = Times.instant(item.since) ?: continue
        val own = left.filter { it.kind == item.kind && Times.instant(it.at)?.isBefore(since) == false }.minByOrNull { Times.instant(it.at)!! }
        if (own != null) left -= own
    }
    return left
}
