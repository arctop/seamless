package com.arctop.seamless.phone.work

import com.arctop.seamless.phone.FakeServer
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.NoReply
import com.arctop.seamless.phone.link.Reply
import kotlinx.coroutines.CompletableDeferred
import java.time.LocalDate

/** The server's golden answers, as the debug build carries them (app/build.gradle.kts), and small changes to them. */
internal object Golden {
    fun read(name: String): Json =
        Json.parse(checkNotNull(Golden::class.java.getResource("/$name.json")) { "this build carries no golden answer $name.json" }.readBytes())

    fun of(text: String): Json = Json.parse(text.toByteArray())

    fun write(value: Json): String = when (value) {
        is Json.Text -> FakeServer.q(value.value)
        is Json.Num -> value.literal
        is Json.Bool -> value.value.toString()
        Json.Null -> "null"
        is Json.Arr -> value.values.joinToString(",", "[", "]") { write(it) }
        is Json.Obj -> value.members.entries.joinToString(",", "{", "}") { FakeServer.q(it.key) + ":" + write(it.value) }
    }

    /** With the member at [path] as [value], or without it for null. A number in the path is a place in a list. */
    fun Json.with(vararg path: Any, value: Json?): Json {
        val rest = path.drop(1).toTypedArray()
        return when (val at = path.first()) {
            is Int -> {
                val all = (this as Json.Arr).values.toMutableList()
                if (rest.isEmpty()) all[at] = checkNotNull(value) else all[at] = all[at].with(*rest, value = value)
                Json.Arr(all)
            }
            else -> {
                val all = LinkedHashMap((this as Json.Obj).members)
                val name = at as String
                if (rest.isNotEmpty()) all[name] = all.getValue(name).with(*rest, value = value) else if (value == null) all.remove(name) else all[name] = value
                Json.Obj(all)
            }
        }
    }

    fun texts(vararg names: String): Json = Json.Arr(names.map { Json.Text(it) })

    /** The golden day as another one. Nothing is after [today]. */
    fun day(day: LocalDate, today: LocalDate): Json = read("diary")
        .with("day", value = Json.Text(day.toString()))
        .with("today", value = Json.Bool(day == today))
        .with("earlier", value = Json.Text(day.minusDays(1).toString()))
        .with("later", value = if (day == today) null else Json.Text(day.plusDays(1).toString()))
}

/**
 * The server of FakeServer, which also answers what the Work tab and the Diary ask: the golden answers, or what a scene
 * or a test puts in their place. Everything else (Home's list, the unlocks) is FakeServer's. Debug builds only, as that.
 */
internal class WorkServer(val base: FakeServer = FakeServer()) : Link by base {
    /** An address's answer, from the query. */
    val answers = mutableMapOf<String, (Map<String, String>) -> Reply>()
    val asked = mutableListOf<String>()

    /** While it is set, an answer is on its way and does not arrive. */
    var held: CompletableDeferred<Unit>? = null

    init {
        for (name in listOf("plans", "plan", "tasks", "task", "diary")) say(name, Golden.read(name))
    }

    fun say(address: String, body: Json, status: Int = 200) = say(address) { Reply(status, Golden.write(body).toByteArray()) }

    fun say(address: String, answer: (Map<String, String>) -> Reply) {
        answers[address] = answer
    }

    fun refuse(address: String, status: Int, reason: String) = say(address) { base.problem(status, reason) }

    override suspend fun get(path: String): Reply {
        val address = path.substringBefore('?')
        val answer = answers[address] ?: return base.get(path)
        asked += path
        if (base.offline) throw NoReply(NoReply.Why.Offline)
        val query = path.substringAfter('?', "").split('&').filter { it.isNotEmpty() }
            .associate { it.substringBefore('=') to java.net.URLDecoder.decode(it.substringAfter('='), "UTF-8") }
        val reply = answer(query)
        held?.await()
        return reply
    }
}
