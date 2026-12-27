package com.arctop.seamless.phone.demo

import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.api.Row
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.LocalDate

/** The demo's Work tab and Diary: every line of them leads somewhere, and they tell of the same morning as Home. */
class DemoWorkTest {
    private val api = DemoApi()

    private suspend fun everyPlan() = api.plans(null, "", "", 50).rows + api.plans(null, "all", "", 50).rows

    @Test
    fun everyPlanAndEveryTaskOpens() = runBlocking {
        api.open("example-finance")
        val plans = everyPlan()
        assertEquals(8, plans.size)
        for (row in plans) {
            val plan = api.plan(row.project, row.plan)
            val steps = plan.lanes.flatMap { it.steps }
            assertEquals(row.plan, row.steps.total, steps.size)
            assertEquals(row.plan, row.steps.done, steps.count { it.status == "done" })
            for (step in steps) {
                val task = api.task(step.id)
                assertEquals(step.title to row.plan, task.title to task.plan)
                for (ref in task.dependsOn + task.blocks) assertEquals(ref.title, api.task(ref.id).title)
            }
            val ids = steps.map { it.id }.toSet()
            val graph = plan.graph ?: continue
            assertTrue(row.plan, ids.containsAll(graph.start + graph.longestChain + graph.edges.flatMap { listOf(it.task, it.dependsOn) }))
        }
        for (row in api.tasks(null, "", 50).rows) assertEquals(row.title, api.task(row.id).title)
    }

    @Test
    fun whatWaitsOnHomeIsTheSameTaskHere() = runBlocking {
        val items = api.queue().rows.map { (it as Row.Whole).item }
        val tasks = items.filter { it.kind in setOf("gates", "step-approval", "claims-lapsed", "claims-unclaimed") }
        assertEquals(5, tasks.size)
        for (item in tasks) assertEquals(item.title to item.id, api.task(item.thing).let { it.title to it.item })
        val plan = items.single { it.kind == "plan-approval" }
        val board = api.plans(null, "", "", 50).rows
        assertEquals("rate-limits", board.single { it.item == plan.id && it.canApprove }.plan)
        // And nothing here names an item that Home does not have.
        val named = board.map { it.item } + api.tasks(null, "", 50).rows.map { it.item } +
            board.flatMap { row -> api.plan(row.project, row.plan).lanes.flatMap { it.steps }.map { it.item } }
        assertEquals((tasks + plan).map { it.id }.toSet(), named.filter { it.isNotEmpty() }.toSet())
    }

    @Test
    fun aLockedProjectIsNotInIt() = runBlocking {
        assertFalse(everyPlan().any { it.project == "example-finance" })
        assertEquals(listOf("example-finance", "example-legal"), api.plans(null, "", "", 50).locked)
        for (ask in listOf<suspend () -> Any>(
            { api.plans("example-finance", "", "", 50) }, { api.tasks("example-finance", "", 50) }, { api.plan("example-finance", "year-end") },
        )) {
            assertEquals("locked", refusal(ask)?.reason)
        }
        assertEquals("not_found", refusal { api.task("01MA0000000000000000000531") }?.reason)
        api.open("example-finance")
        assertEquals(listOf("example-finance"), api.task("01MA0000000000000000000531").unlocked)
    }

    @Test
    fun theDiaryEndsAtTheDemosToday() = runBlocking {
        val today = api.diary("")
        assertEquals("2026-12-26" to "", today.day to today.later)
        assertTrue(today.today)
        assertEquals("not_found", refusal { api.diary("2026-12-27") }?.reason)
        val days = generateSequence("2026-12-26") { LocalDate.parse(it).minusDays(1).toString() }.take(6).map { runBlocking { api.diary(it) } }.toList()
        for (day in days) {
            assertEquals(day.day, day.facts["tasks_closed"] ?: 0, day.closed.size)
            assertEquals(day.day, if (day.short.sessions == 0) 0 else day.facts["short_sessions"], day.shortSessions.size)
            assertEquals(day.day, day.day < day.first, day.quiet)
            for (thread in day.spotlight + day.also) {
                for (move in thread.moved) assertEquals(move.task.title, api.task(move.task.id).title)
                if (thread.isPlan) api.plan(thread.project, thread.plan)
            }
        }
        assertEquals("2026-12-21", days.last().day)
        assertTrue(days.last().quiet)
    }

    private suspend fun refusal(ask: suspend () -> Any): Refusal? = try {
        ask()
        null
    } catch (e: Refusal) {
        e
    }
}
