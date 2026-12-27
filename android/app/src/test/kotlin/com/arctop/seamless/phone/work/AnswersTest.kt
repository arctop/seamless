package com.arctop.seamless.phone.work

import com.arctop.seamless.phone.api.Reading
import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.api.Why
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.diary.dayOf
import com.arctop.seamless.phone.work.Golden.with
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * The five answers, read. Every member of each golden answer is taken away in turn, given another type, and joined by
 * one nobody knows; what then happens is held to the lists below, which are the reference's "optional" and what these
 * screens do not read.
 */
class AnswersTest {
    private class Answer(val name: String, val json: Json, val read: (Reading) -> Any, val optional: Set<String>, val unused: Set<String> = emptySet())

    private val ref = setOf("project", "plan", "word", "gate")
    private val gate = setOf("decision", "ready_when", "cleared_at", "note")
    private val row = setOf("status", "stalled_days", "can_approve", "note", "item", "answer.rest")

    private val moved = setOf("from", "created", "claimed", "closed", "task.status")
    private val session = setOf(
        "harness", "model", "account", "about", "flag", "use.sessions", "session.status", "unreported", "busy_from_agent", "shared",
    )

    private fun under(path: String, names: Set<String>) = names.map { "$path.$it" }.toSet()

    /** What a golden answer does not show, added to it: everything the reference calls optional. */
    private val task = Golden.of(
        """{"id":"01JPH0NE0000000000000000T2","title":"Rotate the staging key","project":"example-ops","plan":"ship-the-thing","kind":"step",
        "status":"in_progress","word":{"key":"in-progress","text":"in progress"},"body":"Rotate it.\n","body_cut":true,
        "gate":{"who":"owner","what":"the day","decision":"Friday or Monday?","ready_when":"the day is named","open":false,"cleared_at":"2026-12-26T10:00:00Z","note":"Friday"},
        "creator":{"id":"01JPH0NE0000000000000000S1","name":"planner"},"holder":{"id":"01JPH0NE0000000000000000S2","name":"cc/1a2b"},"claim_live":true,
        "lease_expires_at":"2026-12-26T12:15:00Z",
        "depends_on":[{"id":"01JPH0NE0000000000000000K1","title":"First","project":"example-site","plan":"other","status":"done","word":{"key":"done","text":"done"},"gate":true}],
        "blocks":[],"locked_blockers":["example-vault","example-vault"],"account":"builder","filed":"Filed by an executor",
        "history":[{"verb":"claimed","at":"2026-12-26T09:00:00Z","who":{"id":"01JPH0NE0000000000000000S2","name":"cc/1a2b"},"owner":true,"times":3}],"history_more":true,
        "created":"2026-12-26T09:00:00Z","updated":"2026-12-26T10:00:00Z","closed":"2026-12-26T11:00:00Z","item":"gates:01JPH0NE0000000000000000T2","unlocked":["example-vault"]}""",
    )
    private val step = Golden.of(
        """{"id":"01JPH0NE0000000000000000T9","title":"One","kind":"step","status":"open","word":{"key":"blocked","text":"blocked"},"claimable":true,
        "holder":{"id":"01JPH0NE0000000000000000S2","name":"cc/1a2b"},"claim_live":true,"lease_expires_at":"2026-12-26T12:15:00Z",
        "waits":[{"who":"legal","what":"sign","decision":"Which clause?"}],"item":"claims-lapsed:01JPH0NE0000000000000000T9",
        "blocked_by":[{"id":"01JPH0NE0000000000000000K1","title":"First","project":"example-site","status":"open"}],"blocked_by_more":4,"unblocks":2,"locked_blockers":["example-vault"],
        "created":"2026-12-24T12:00:00Z","closed":"2026-12-25T12:00:00Z"}""",
    )
    private val plan = Golden.read("plan").with("columns", 2, "steps", value = Json.Arr(listOf(step)))
        .with("lead", value = Json.Text("Said in one line"))
        .with("graph", "start_paths", value = Golden.of("""[{"first":"01JPH0NE0000000000000000G1","then":"01JPH0NE0000000000000000T2"}]"""))
        .with("attached", value = Golden.of("""[{"id":"01JPH0NE0000000000000000N2","title":"More","agent":true,"updated":"2026-12-26T11:00:00Z"}]"""))
        .with("plan", "stalled_days", value = Json.Num("9")).with("plan", "can_approve", value = Json.Bool(true))
        .with("plan", "item", value = Json.Text("plan-approval:01JPH0NE0000000000000000N1")).with("body_cut", value = Json.Bool(true))

    /** The golden day as the longest it can be: it is cut, and the server's clock moves on it. */
    private val day = Golden.read("diary")
        .with("clock_change", value = Golden.of("""{"at":"2026-12-24T01:00:00Z","utc_offset":3600}"""))
        .with("more", value = Golden.of("""{"tasks_closed":3,"short_sessions":2}"""))
        .with("spotlight", 0, "shared", value = Json.Num("1")).with("spotlight", 0, "unreported", value = Json.Num("1"))
        .with("spotlight", 0, "sessions", 0, "unreported", value = Json.Bool(true)).with("spotlight", 0, "sessions", 0, "busy_from_agent", value = Json.Bool(true))
        .with("spotlight", 0, "sessions", 0, "shared", value = Json.Bool(true))

    private val taskOptional = setOf(
        "plan", "body_cut", "gate", "creator", "creator.id", "holder", "holder.id", "claim_live", "lease_expires_at", "locked_blockers", "account",
        "filed", "history_more", "history[].who", "history[].who.id", "history[].owner", "history[].times", "closed", "item",
    ) + under("gate", gate) + under("depends_on[]", ref) + under("blocks[]", ref)

    private val answers = listOf(
        Answer("plans", Golden.read("plans").with("next", value = Json.Text("c1.x")), ::plansOf, setOf("next") + under("plans[]", row), setOf("counts.*")),
        Answer(
            "plan", plan, ::planOf,
            setOf("pace", "lead", "body", "body_cut", "graph", "attached[].agent", "columns[].steps[].waits[].decision") + under("plan", row) + under("graph.outside[]", ref) +
                under("columns[].steps[].blocked_by[]", ref) +
                under("columns[].steps[]", setOf("claimable", "holder", "holder.id", "claim_live", "lease_expires_at", "waits", "blocked_by", "blocked_by_more", "unblocks", "locked_blockers", "closed", "item")),
            // The graph's layers and per-task facts say again what the columns, the edges and the steps say.
            setOf("graph.layers", "graph.steps"),
        ),
        Answer(
            "tasks", Golden.read("tasks"), ::tasksOf,
            setOf("next") + under("tasks[]", setOf("plan", "gate", "holder", "claim_live", "lease_expires_at", "blocked_by", "locked_blockers", "closed", "item")) + under("tasks[].gate", gate),
            setOf("counts.*"),
        ),
        Answer("task", Golden.read("task"), ::taskOf, taskOptional),
        Answer("task, whole", task, ::taskOf, taskOptional),
        Answer(
            "diary", day, ::dayOf,
            setOf("later", "character_rule", "utc_offset", "clock_change", "first", "short_sessions", "tasks_closed", "more") + under("use", setOf("sessions")) + under("short", setOf("sessions")) +
                under("spotlight[]", setOf("plan", "shipped", "start", "end", "pinned", "use.sessions", "shared", "unreported")) +
                under("spotlight[].moved[]", moved) + under("tasks_closed[]", moved) + under("spotlight[].sessions[]", session) + under("short_sessions[]", session) +
                under("spotlight[].kept[]", setOf("status")) + under("kept[]", setOf("new", "item.status")) +
                under("moments[]", setOf("at", "ref", "ref.status", "session", "session.status")) +
                under("agents[]", setOf("harness", "model", "account", "use.sessions")) + under("projects[]", setOf("use.sessions")),
            // What these screens do not say: the hours, why a thread was scored, whether a session began or ended on the day.
            setOf(
                "by_hour", "facts.*", "more.*", "spotlight[].reasons", "spotlight[].sessions[].started", "spotlight[].sessions[].ended",
                "short_sessions[].started", "short_sessions[].ended", "projects[].project",
            ),
        ),
    )

    /** Every member of every object: its path as the lists above write it, and the way to it. */
    private fun members(json: Json, path: String = "", way: List<Any> = emptyList()): List<Pair<String, List<Any>>> = when (json) {
        is Json.Obj -> json.members.flatMap { (name, value) ->
            val at = if (path.isEmpty()) name else "$path.$name"
            listOf(at to way + name) + members(value, at, way + name)
        }
        is Json.Arr -> json.values.flatMapIndexed { i, one -> members(one, "$path[]", way + i) }
        else -> emptyList()
    }

    private fun Set<String>.holds(path: String): Boolean = any { path == it || path.startsWith("$it.") || path.startsWith("$it[]") || it.endsWith(".*") && path.startsWith(it.dropLast(1)) }

    private fun refused(answer: Answer, json: Json): Boolean = try {
        answer.read(Reading(json))
        false
    } catch (e: Refusal) {
        assertEquals(Why.Answer, e.why)
        true
    }

    /** Everything an answer was read as, in one text. */
    private fun told(value: Any?): String = when (value) {
        null, is String, is Number, is Boolean -> value.toString()
        is Collection<*> -> value.joinToString(",", "[", "]") { told(it) }
        is Map<*, *> -> value.entries.joinToString(",", "{", "}") { "${it.key}=${told(it.value)}" }
        is Pair<*, *> -> told(value.toList())
        else -> value.javaClass.declaredFields.filter { !it.isSynthetic }.joinToString(",", value.javaClass.simpleName + "(", ")") {
            it.isAccessible = true
            it.name + "=" + told(it.get(value))
        }
    }

    @Test
    fun aMemberThatIsAlwaysThereAndIsMissingIsNoAnswer() {
        for (answer in answers) {
            val all = members(answer.json)
            assertTrue(answer.name, all.size > 20)
            for ((path, way) in all) {
                val without = answer.json.with(*way.toTypedArray(), value = null)
                val may = path in answer.optional || answer.unused.holds(path)
                assertEquals("${answer.name} without $path", !may, refused(answer, without))
            }
        }
    }

    @Test
    fun aMemberOfAnotherTypeIsNoAnswer() {
        for (answer in answers) {
            for ((path, way) in members(answer.json)) {
                if (answer.unused.holds(path) && listOf("counts.", "facts.", "more.").none { path.startsWith(it) }) continue
                val other = answer.json.with(*way.toTypedArray(), value = Golden.of("""{"a":["b"]}"""))
                assertTrue("${answer.name} with another $path", refused(answer, other))
            }
        }
    }

    @Test
    fun aMemberNobodyKnowsIsPassedOver() {
        val more = Golden.of("""{"of":[1,"a",null,{"b":false}]}""")
        for (answer in answers) {
            val plain = told(answer.read(Reading(answer.json)))
            val objects = members(answer.json).map { (_, way) -> way.dropLast(1) }.distinct()
            for (way in objects) {
                // An object of numbers may get more names: those are numbers.
                val numbers = way.lastOrNull() in setOf("counts", "facts", "more")
                if (numbers) continue
                assertEquals(answer.name, plain, told(answer.read(Reading(answer.json.with(*way.toTypedArray(), "a_later_member", value = more)))))
            }
        }
    }

    /** What this release's server added. One of the release before leaves it out, and every answer of it still reads. */
    private val added = mapOf(
        "plans" to setOf("plans[].item"),
        "plan" to setOf("plan.item", "columns[].steps[].item", "columns[].steps[].claim_live", "columns[].steps[].waits[].decision", "columns[].steps[].blocked_by[].project"),
        "tasks" to setOf("tasks[].item"), "task, whole" to setOf("item"),
        "diary" to setOf("utc_offset", "clock_change", "first", "short_sessions", "tasks_closed", "spotlight[].shared", "spotlight[].unreported") +
            under("spotlight[].sessions[]", setOf("unreported", "busy_from_agent", "shared")),
    )

    @Test
    fun anAnswerOfTheReleaseBeforeReads() {
        for (answer in answers) {
            var before = answer.json
            while (true) {
                val way = members(before).firstOrNull { (path, _) -> path in added[answer.name].orEmpty() }?.second ?: break
                before = before.with(*way.toTypedArray(), value = null)
            }
            assertFalse(answer.name, refused(answer, before))
        }
        val plan = planOf(Reading(plan.with("columns", 2, "steps", 0, "claim_live", value = null))).lanes[2].steps.single()
        assertEquals("not told is not dead", null, plan.claimLive)
        val day = dayOf(Reading(day.with("utc_offset", value = null)))
        assertEquals(null, day.ahead)
    }

    @Test
    fun theNewMembersAreRead() {
        val plan = planOf(Reading(plan))
        assertTrue(plan.bodyCut)
        assertEquals("plan-approval:01JPH0NE0000000000000000N1", plan.row.item)
        assertEquals("Friday or Monday?", plan.lanes[0].steps.single().waits.single().decision)
        assertEquals("gates:01JPH0NE0000000000000000G1", plan.lanes[0].steps.single().item)
        val step = plan.lanes[2].steps.single()
        assertEquals(listOf(true, "claims-lapsed:01JPH0NE0000000000000000T9", "example-site"), listOf(step.claimLive, step.item, step.blockedBy.single().project))
        assertEquals("gates:01JPH0NE0000000000000000G1", tasksOf(Reading(Golden.read("tasks"))).rows.first().item)
        assertEquals("gates:01JPH0NE0000000000000000T2", taskOf(Reading(task)).item)
        val day = dayOf(Reading(day))
        assertEquals(listOf(0, 3600, "2026-03-02"), listOf(day.ahead, day.clockChange?.ahead, day.first))
        assertEquals(mapOf("tasks_closed" to 3, "short_sessions" to 2), day.more)
        val thread = day.spotlight.single()
        assertEquals(1 to 1, thread.shared to thread.unreported)
        assertTrue(thread.sessions.single().let { it.shared && it.unreported && it.busyFromAgent })
        assertTrue(day.shortSessions.single().let { !it.shared && it.unreported && it.busyFromAgent })
        assertEquals("01JPH0NE0000000000000000T2", day.closed.single().task.id)
    }

    @Test
    fun theGoldenPlanSaysWhatTheConsoleSays() {
        val plan = planOf(Reading(Golden.read("plan")))
        assertEquals("1 step waits on you.", plan.row.lead)
        assertEquals(listOf("now", "next", "then", "done"), plan.lanes.map { it.key })
        assertEquals("Decide the cutover day", plan.lanes[0].steps.single().title)
        assertTrue(plan.lanes[0].steps.single().gate)
        assertEquals("owner", plan.lanes[0].steps.single().waits.single().who)
        val graph = checkNotNull(plan.graph)
        assertEquals("01JPH0NE0000000000000000T2" to "01JPH0NE0000000000000000G1", graph.edges.single().let { it.task to it.dependsOn })
        assertEquals(2, graph.longestChain.size)
        assertEquals("# Ship the thing\n\nWhy, and in what order.\n", plan.body)
    }

    @Test
    fun theGoldenDaySaysWhatTheConsoleSays() {
        val day = dayOf(Reading(Golden.read("diary")))
        assertEquals("2026-12-24", day.day)
        assertEquals("2026-12-23", day.earlier)
        assertEquals("2026-12-25", day.later)
        assertEquals(1860L, day.use.busySeconds)
        assertEquals(0, day.spotlight.single().start?.closed)
        assertEquals(1, day.spotlight.single().end?.closed)
        assertEquals("mishap", day.moments.single().kind)
        assertFalse(day.quiet)
    }

    @Test
    fun aNumberPastAnIntIsRead() {
        val day = dayOf(Reading(Golden.read("diary").with("use", "tokens", value = Json.Num("9876543210123"))))
        assertEquals(9_876_543_210_123L, day.use.tokens)
        assertEquals(Int.MAX_VALUE, plansOf(Reading(Golden.read("plans").with("counts", "ready", value = Json.Num("1e30")))).counts["ready"])
    }

    @Test
    fun aRowThatComesTwiceIsThereOnce() {
        val plans = Golden.read("plans")
        val first = ((plans as Json.Obj).members.getValue("plans") as Json.Arr).values.first()
        assertEquals(1, plansOf(Reading(plans.with("plans", value = Json.Arr(listOf(first, first))))).rows.size)
        val page = plansOf(Reading(plans))
        assertEquals(2, page.with(page).rows.size)
    }
}
