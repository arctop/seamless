package com.arctop.seamless.phone.demo

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import com.arctop.seamless.phone.api.Begun
import com.arctop.seamless.phone.api.Choices
import com.arctop.seamless.phone.api.Counterpart
import com.arctop.seamless.phone.api.Done
import com.arctop.seamless.phone.api.Extra
import com.arctop.seamless.phone.api.Opened
import com.arctop.seamless.phone.api.OwnerApi
import com.arctop.seamless.phone.api.Queue
import com.arctop.seamless.phone.api.Reduced
import com.arctop.seamless.phone.api.Report
import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.api.Review
import com.arctop.seamless.phone.api.Row
import com.arctop.seamless.phone.api.UnlockBegun
import com.arctop.seamless.phone.api.Why
import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.Choice
import com.arctop.seamless.phone.core.Entry
import com.arctop.seamless.phone.core.Facts
import com.arctop.seamless.phone.core.Item
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.Refused
import com.arctop.seamless.phone.decide.Ask
import com.arctop.seamless.phone.decide.Deciding
import com.arctop.seamless.phone.decide.Phase
import com.arctop.seamless.phone.decide.Stage
import com.arctop.seamless.phone.decide.Step
import com.arctop.seamless.phone.decide.Stop
import com.arctop.seamless.phone.decide.Unlocking
import com.arctop.seamless.phone.decide.Words
import com.arctop.seamless.phone.decide.doneWords
import com.arctop.seamless.phone.diary.Day
import com.arctop.seamless.phone.home.Shelf
import com.arctop.seamless.phone.work.Plan
import com.arctop.seamless.phone.work.Plans
import com.arctop.seamless.phone.work.Task
import com.arctop.seamless.phone.work.Tasks
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import java.time.Instant

// The demo: the app's screens over made-up items, for looking around (a store's reviewer, an owner before pairing).
// It is in every build, and is reached from the not-paired screen alone. Nothing in this file holds a Link or an
// Approver, or is handed one: there is no server to reach and no key to sign with, by the types. A decision here
// changes the made-up list and says that nothing was sent. No item of a real server can get in: the list is DemoData,
// and nothing else is ever put in it.

/** The made-up queue, in memory. Of the owner API it answers the reads; what begins or finishes a real decision it refuses. */
internal class DemoApi : OwnerApi {
    private class Thing(val item: Item, val facts: Facts?, val detail: List<Extra>, val inside: String)

    private val things = mutableListOf<Thing>()
    private val entries = DemoData.entries.map { Entry.read(Base64Url.decode(it)) }.toMutableList()
    private val locked = listOf("example-finance", "example-legal")
    private val opened = mutableMapOf<String, String>()

    init {
        for (name in ORDER) things += thing(name)
        // What lies in a locked project is of that project: until it is opened, only its kind and its time are told.
        things += thing("conversation", inside = "example-finance")
        things += thing("conversation-converse", inside = "example-legal")
    }

    private fun thing(name: String, inside: String = ""): Thing {
        val one = DemoData.items.first { it.name == name }
        return Thing(Item.read(Base64Url.decode(one.sealed)), one.facts?.let { Facts.read(Base64Url.decode(it)) }, DETAIL[name].orEmpty(), inside)
    }

    private fun through(thing: Thing) = if (thing.inside in opened) thing.inside else ""

    /** A row of the list: the sealed item alone. */
    private fun listed(thing: Thing) = Row.Whole(thing.item, through(thing))

    /** The item read for itself. */
    private fun read(thing: Thing) = Row.Whole(
        thing.item, through(thing), read = true, facts = thing.facts, detail = thing.detail,
        reports = REPORTS.takeIf { thing.item.kind == "mishaps" }.orEmpty(),
        choices = Choices(emptyList(), "", COUNTERPARTS.takeIf { thing.item.kind == "board-conversation" }.orEmpty()),
    )

    private fun visible(): List<Thing> = things.filter { it.inside.isEmpty() || it.inside in opened }

    override suspend fun queue(): Queue {
        val seen = visible()
        return Queue(
            count = seen.count { it.item.blocks },
            rows = seen.map(::listed),
            reduced = (things - seen.toSet()).map { Reduced(it.item.kind, it.item.id, it.item.since) },
            locked = locked.filter { it !in opened },
            open = opened.map { Opened(it.key, it.value) },
        )
    }

    override suspend fun one(id: String): Row = visible().firstOrNull { it.item.id == id }?.let(::read) ?: throw Refusal(Why.Gone)

    override suspend fun review(): Review = Review(entries.toList(), unread = 0, more = false)

    // A real decision begins and ends at a server. There is none here, and nothing in the demo calls these.
    override suspend fun begin(items: List<Item>, decision: String, params: Map<String, Json>): Begun = throw Refusal(Why.Other)

    override suspend fun decide(items: List<Item>, decision: String, params: Map<String, Json>, ticket: String, signature: ByteArray): Done =
        throw Refusal(Why.Other)

    override suspend fun unlockBegin(project: String): UnlockBegun = throw Refusal(Why.Other)

    override suspend fun unlock(project: String, unlock: String, signature: ByteArray): Opened = throw Refusal(Why.Other)

    override suspend fun lockAgain(project: String) {
        opened.remove(project)
    }

    /** Nothing happens in the demo unless the owner does it. */
    override fun wakes(after: String): Flow<Unit> = flow { awaitCancellation() }

    private fun closed() = locked.filter { it !in opened }

    override suspend fun plans(project: String?, shipped: String, after: String, limit: Int): Plans =
        DemoWork.plans(project, shipped, closed(), opened.keys.sorted())

    override suspend fun plan(project: String, slug: String): Plan = DemoWork.plan(project, slug, closed(), opened.keys.sorted())

    override suspend fun tasks(project: String?, after: String, limit: Int): Tasks = DemoWork.tasks(project, closed(), opened.keys.sorted())

    override suspend fun task(id: String): Task = DemoWork.task(id, closed(), opened.keys.sorted())

    override suspend fun diary(day: String): Day = DemoDiary.day(day, closed(), opened.keys.sorted())

    /** The made-up list after a made-up decision. */
    fun decided(ask: Ask) {
        val named = (ask.params["entries"] as? Json.Arr)?.values.orEmpty().mapNotNull { (it as? Json.Text)?.value }
        if (named.isNotEmpty()) entries.removeAll { it.id in named } else things.removeAll { thing -> ask.rows.any { it.item.id == thing.item.id } }
    }

    fun open(project: String) {
        if (project in locked) opened[project] = "2026-12-26T15:00:00Z"
    }

    companion object {
        /** The demo's hour: the items are of one made-up morning, and their times are told against it. */
        val NOW: Long = Instant.parse("2026-12-26T12:01:30Z").toEpochMilli()

        /** One of everything, in the order a desk lists them. */
        private val ORDER = listOf(
            "gate", "access-grant", "access-lock", "warrant", "held-write", "step-approval", "step-approval-long-body",
            "lock-declaration", "relay", "plan", "claim-lapsed", "claim-unclaimed", "access-move",
            "access-lock-awkward-text", "key-device", "mishaps", "proposals",
        )

        /** What a server would say beside the sealed bytes: the live detail. Made up, as all of this is. */
        private val DETAIL: Map<String, List<Extra>> = mapOf(
            "gate" to listOf(Extra("chain", values = listOf("open Resize the volume", "then Move the archive", "then the rest"))),
            "plan" to listOf(Extra("steps", values = listOf("open 3", "done 0"))),
            "claim-lapsed" to listOf(Extra("holder", "cc/1a2b, no longer live")),
        )

        private val REPORTS = listOf(
            Report("2026-12-26T11:30:00.123456789Z", "wrong-target", "example-ops", "cc/1a2b", "Pushed to the wrong branch, and undid it."),
            Report("2026-12-26T09:12:00.000000000Z", "shell-trap", "example-ops", "cc/3c4d", "An unquoted equals sign ended a command."),
        )

        private val COUNTERPARTS = listOf(
            Counterpart("01MA0000000000000000000002", "cc/3c4d", "example-finance"),
            Counterpart("01MA0000000000000000000007", "cc/7g8h", "example-finance"),
        )
    }
}

/** A press in the demo. It goes through the same checks as a real one up to the server, and stops there. */
internal class DemoDeciding(private val api: DemoApi, private val shelf: Shelf, private val stage: Stage) : Deciding {
    override var phase: Phase by mutableStateOf(Phase.Idle)
        private set

    override fun reset() {
        if (!working) phase = Phase.Idle
    }

    override suspend fun decide(ask: Ask) {
        if (working) return
        phase = Phase.Working(Step.Asking)
        if (ask.rows.isEmpty() || !ask.rows.all { stage.shows(it.item) }) {
            phase = Phase.Stopped(Stop.NotShown)
            return
        }
        try {
            Choice(ask.rows.map { it.item }, ask.decision, ask.params, ask.rows.first().facts, ask.entries)
        } catch (e: Refused) {
            phase = Phase.Stopped(Stop.NotOffered, e.message.orEmpty())
            return
        }
        delay(300)
        api.decided(ask)
        if (ask.rows.none { it.item.kind == "proposals" }) shelf.remove(ask.rows.map { it.item.id })
        phase = Phase.Done(doneWords(ask.rows.first().item.kind, ask.decision, ask.rows.size), emptyMap(), sent = false)
        shelf.refresh()
    }
}

/** "Open" and "Lock again" in the demo: no touch, no signature, a made-up project. */
internal class DemoUnlocking(private val api: DemoApi, private val shelf: Shelf) : Unlocking {
    override var phase: Phase by mutableStateOf(Phase.Idle)
        private set
    override var project: String by mutableStateOf("")
        private set

    override fun reset() {
        phase = Phase.Idle
    }

    override suspend fun open(name: String) {
        project = name
        api.open(name)
        shelf.openedHere(name)
        shelf.refresh()
        phase = Phase.Done("Opened", emptyMap(), sent = false)
    }

    override suspend fun lockAgain(name: String) {
        project = name
        shelf.dropLocked(name)
        api.lockAgain(name)
        shelf.ended(name)
        shelf.refresh()
        phase = Phase.Idle
    }
}
