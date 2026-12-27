package com.arctop.seamless.phone.work

import com.arctop.seamless.phone.api.Reading
import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.api.Why
import com.arctop.seamless.phone.core.Json

// What the Work board, a plan, the tasks and a task are, as the owner API answers them. No signature covers any of it
// and nothing on these screens decides: it is for reading. A member this app does not know is passed over. A member
// that is always there and is not makes the answer one this app does not read: a screen that would say "handled" of an
// open gate, because the word for it was missing, is worse than one that says it could not read.

/** One answer of the Work tab or of the Diary. */
interface Answered {
    /** The locked projects this phone had open when it was read: the answer is dropped when one of them locks. */
    val unlocked: List<String>
}

/** A state in the owner's words. [key] is stable; [text] is what the server prints for it. */
class Word(val key: String, val text: String)

class Session(val id: String, val name: String)

class TaskRef(
    val id: String,
    val title: String,
    /** Its project and plan, where the line is about a task outside the plan. A task of the global scope says [GLOBAL]. */
    val project: String,
    val plan: String,
    val status: String,
    val word: Word?,
    val gate: Boolean,
) {
    val finished: Boolean get() = finished(status)
}

fun finished(status: String): Boolean = status == "done" || status == "dropped"

/** What a [TaskRef] calls the global scope: a project that is left out is the one the line stands in. */
const val GLOBAL = "global"

/** Who must act, what must happen, and the question it asks; empty when it asks none. */
class Wait(val who: String, val what: String, val decision: String)

class Tally(val total: Int, val done: Int, val dropped: Int, val inProgress: Int, val open: Int, val gatesOpen: Int)

class PlanRow(
    val project: String,
    val plan: String,
    val title: String,
    /** "capture" (from plan mode) or "composed". */
    val source: String,
    /** A capture's status; empty for a composed plan. */
    val status: String,
    /** The board's group. */
    val state: String,
    val stalledDays: Int,
    /** What the plan says of itself, computed by the server from its graph. */
    val lead: String,
    val rest: String,
    val steps: Tally,
    val canApprove: Boolean,
    /** The narrative note's id; empty for none. */
    val note: String,
    val updated: String,
    /** The id of its item on Home's list; empty when nothing of it waits there. So it is on a step and a task as well. */
    val item: String,
) {
    val key: String get() = "$project/$plan"
}

/** A project of the menu. */
class ProjectCount(val project: String, val count: Int)

class Plans(
    val rows: List<PlanRow>,
    val next: String,
    val counts: Map<String, Int>,
    val projects: List<ProjectCount>,
    val locked: List<String>,
    override val unlocked: List<String>,
) : Answered {
    /**
     * With the page after it. A row that moved between two readings is in the list once, and what either was read through
     * closes both.
     */
    fun with(page: Plans) =
        Plans((rows + page.rows).distinctBy { it.key }, page.next, page.counts, page.projects, page.locked, (unlocked + page.unlocked).distinct())
}

class Step(
    val id: String,
    val title: String,
    val gate: Boolean,
    val status: String,
    val word: Word,
    val claimable: Boolean,
    val holder: Session?,
    /** Whether the holder's claim is live; null where nobody holds it, and from a server that does not say. */
    val claimLive: Boolean?,
    val lease: String,
    val waits: List<Wait>,
    /** The nearest unfinished blockers, and how many more there are. */
    val blockedBy: List<TaskRef>,
    val blockedByMore: Int,
    val unblocks: Int,
    /** The locked projects that hold blockers this phone cannot read, once per blocker. */
    val lockedBlockers: List<String>,
    val created: String,
    val closed: String,
    val item: String,
)

/** A column of a plan: now, next, then or done. */
class Lane(val key: String, val steps: List<Step>)

class Edge(val task: String, val dependsOn: String)

/** An open gate, and every unfinished task that waits for it. */
class Holding(val id: String, val holds: List<String>)

/** The plan's dependency facts, by task id. */
class Graph(
    val edges: List<Edge>,
    /** The steps an agent could claim now, and those of them with no dependency path between any two. */
    val start: List<String>,
    val apart: List<String>,
    /** The pairs of [start] that do have a path between them: the first, then the one that depends on it. */
    val paths: List<Pair<String, String>>,
    val gates: List<Holding>,
    val longestChain: List<String>,
    /** Not empty only when the graph is damaged. */
    val cycle: List<String>,
    /** The tasks the graph names that are no step of the plan. */
    val outside: List<TaskRef>,
)

class NoteRef(val id: String, val title: String, val agent: Boolean, val updated: String)

class Plan(
    val row: PlanRow,
    val pace: String,
    val lead: String,
    /** The narrative, markdown as stored: somebody's words. */
    val body: String,
    val bodyCut: Boolean,
    val lanes: List<Lane>,
    val graph: Graph?,
    val attached: List<NoteRef>,
    override val unlocked: List<String>,
) : Answered

class Gate(
    val who: String,
    val what: String,
    val decision: String,
    val readyWhen: String,
    val open: Boolean,
    val clearedAt: String,
    val note: String,
)

class TaskRow(
    val id: String,
    val title: String,
    val project: String,
    val plan: String,
    /** The list's group it stands in. */
    val group: String,
    val kindIsGate: Boolean,
    val status: String,
    val word: Word,
    val gate: Gate?,
    val holder: Session?,
    val claimLive: Boolean,
    val lease: String,
    val blockedBy: List<TaskRef>,
    val lockedBlockers: List<String>,
    val created: String,
    val updated: String,
    val closed: String,
    val item: String,
)

class Tasks(
    val rows: List<TaskRow>,
    val next: String,
    val counts: Map<String, Int>,
    val projects: List<ProjectCount>,
    val locked: List<String>,
    override val unlocked: List<String>,
) : Answered {
    fun with(page: Tasks) =
        Tasks((rows + page.rows).distinctBy { it.id }, page.next, page.counts, page.projects, page.locked, (unlocked + page.unlocked).distinct())
}

/** One thing that happened to a task. */
class Happened(val verb: String, val at: String, val who: Session?, val byOwner: Boolean, val times: Int)

class Task(
    val id: String,
    val title: String,
    val project: String,
    val plan: String,
    val kindIsGate: Boolean,
    val status: String,
    val word: Word,
    /** Markdown as stored: somebody's words. */
    val body: String,
    val bodyCut: Boolean,
    val gate: Gate?,
    val creator: Session?,
    val holder: Session?,
    val claimLive: Boolean,
    val lease: String,
    val dependsOn: List<TaskRef>,
    val blocks: List<TaskRef>,
    val lockedBlockers: List<String>,
    val account: String,
    val filed: String,
    val history: List<Happened>,
    val historyMore: Boolean,
    val created: String,
    val updated: String,
    val closed: String,
    val item: String,
    override val unlocked: List<String>,
) : Answered

// ---------------------------------------------------------------------------------------------------------------------
// Reading them.

/** [name], which the reference says is always there. */
internal fun Reading.sure(name: String): String {
    if ((members()[name] ?: Json.Null) == Json.Null) throw Refusal(Why.Answer)
    return name
}

/** A number, whole: 0 when it is not there. One past what fits (a day's tokens never are) is the largest there is. */
internal fun Reading.whole(name: String): Long = when (val one = members()[name]) {
    null, Json.Null -> 0
    is Json.Num -> one.literal.toDoubleOrNull()?.toLong() ?: throw Refusal(Why.Answer)
    else -> throw Refusal(Why.Answer)
}

internal fun Reading.int(name: String): Int = whole(name).coerceIn(0, Int.MAX_VALUE.toLong()).toInt()

/** An object of numbers. Its names may grow, so whoever reads it takes the ones it knows. */
internal fun Reading.numbers(name: String): Map<String, Int> = counted(obj(sure(name)))

internal fun counted(all: Reading): Map<String, Int> = all.members().keys.associateWith { all.int(it) }

/** Every object of a list. */
internal fun <T> Reading.each(name: String, read: (Reading) -> T): List<T> = list(name).map { read(Reading(it)) }

/** An object that is there, or null. */
internal fun <T> Reading.one(name: String, read: (Reading) -> T): T? =
    if ((members()[name] ?: Json.Null) == Json.Null) null else read(obj(name))

private fun word(of: Reading) = Word(of.text(of.sure("key")), of.text(of.sure("text")))

private fun session(of: Reading) = Session(of.text("id"), of.text(of.sure("name")))

private fun isGate(of: Reading) = of.text(of.sure("kind")) == "gate"

private fun taskRef(of: Reading) = TaskRef(
    id = of.text(of.sure("id")),
    title = of.text(of.sure("title")),
    project = of.text("project"),
    plan = of.text("plan"),
    status = of.text(of.sure("status")),
    word = of.one("word", ::word),
    gate = of.flag("gate"),
)

private fun planRow(of: Reading): PlanRow {
    val answer = of.obj(of.sure("answer"))
    val steps = of.obj(of.sure("steps"))
    return PlanRow(
        project = of.text(of.sure("project")),
        plan = of.text(of.sure("plan")),
        title = of.text(of.sure("title")),
        source = of.text(of.sure("source")),
        status = of.text("status"),
        state = of.text(of.sure("state")),
        stalledDays = of.int("stalled_days"),
        lead = answer.text(answer.sure("lead")),
        rest = answer.text("rest"),
        steps = Tally(
            total = steps.int(steps.sure("total")),
            done = steps.int(steps.sure("done")),
            dropped = steps.int(steps.sure("dropped")),
            inProgress = steps.int(steps.sure("in_progress")),
            open = steps.int(steps.sure("open")),
            gatesOpen = steps.int(steps.sure("gates_open")),
        ),
        canApprove = of.flag("can_approve"),
        note = of.text("note"),
        updated = of.text(of.sure("updated")),
        item = of.text("item"),
    )
}

private fun projectCount(of: Reading) = ProjectCount(of.text(of.sure("project")), of.int(of.sure("count")))

internal fun plansOf(of: Reading) = Plans(
    rows = of.each(of.sure("plans"), ::planRow).distinctBy { it.key },
    next = of.text("next"),
    counts = of.numbers("counts"),
    projects = of.each(of.sure("projects"), ::projectCount),
    locked = of.texts(of.sure("locked")),
    unlocked = of.texts(of.sure("unlocked")),
)

private fun step(of: Reading) = Step(
    id = of.text(of.sure("id")),
    title = of.text(of.sure("title")),
    gate = isGate(of),
    status = of.text(of.sure("status")),
    word = word(of.obj(of.sure("word"))),
    claimable = of.flag("claimable"),
    holder = of.one("holder", ::session),
    claimLive = if (of.has("claim_live")) of.flag("claim_live") else null,
    lease = of.text("lease_expires_at"),
    waits = of.each("waits") { Wait(it.text(it.sure("who")), it.text(it.sure("what")), it.text("decision")) },
    blockedBy = of.each("blocked_by", ::taskRef),
    blockedByMore = of.int("blocked_by_more"),
    unblocks = of.int("unblocks"),
    lockedBlockers = of.texts("locked_blockers"),
    created = of.text(of.sure("created")),
    closed = of.text("closed"),
    item = of.text("item"),
)

private fun graph(of: Reading) = Graph(
    edges = of.each(of.sure("edges")) { Edge(it.text(it.sure("task")), it.text(it.sure("depends_on"))) },
    start = of.texts(of.sure("start")),
    apart = of.texts(of.sure("no_dependency_between")),
    paths = of.each(of.sure("start_paths")) { it.text(it.sure("first")) to it.text(it.sure("then")) },
    gates = of.each(of.sure("gates")) { Holding(it.text(it.sure("id")), it.texts(it.sure("holds"))) },
    longestChain = of.texts(of.sure("longest_chain")),
    cycle = of.texts(of.sure("cycle")),
    outside = of.each(of.sure("outside"), ::taskRef),
)

internal fun planOf(of: Reading) = Plan(
    row = planRow(of.obj(of.sure("plan"))),
    pace = of.text("pace"),
    lead = of.text("lead"),
    body = of.text("body"),
    bodyCut = of.flag("body_cut"),
    lanes = of.each(of.sure("columns")) { lane -> Lane(lane.text(lane.sure("key")), lane.each(lane.sure("steps"), ::step).distinctBy { it.id }) }
        .distinctBy { it.key },
    graph = of.one("graph", ::graph),
    attached = of.each(of.sure("attached")) {
        NoteRef(it.text(it.sure("id")), it.text(it.sure("title")), it.flag("agent"), it.text(it.sure("updated")))
    },
    unlocked = of.texts(of.sure("unlocked")),
)

private fun gate(of: Reading) = Gate(
    who = of.text(of.sure("who")),
    what = of.text(of.sure("what")),
    decision = of.text("decision"),
    readyWhen = of.text("ready_when"),
    open = of.flag(of.sure("open")),
    clearedAt = of.text("cleared_at"),
    note = of.text("note"),
)

private fun taskRow(of: Reading) = TaskRow(
    id = of.text(of.sure("id")),
    title = of.text(of.sure("title")),
    project = of.text(of.sure("project")),
    plan = of.text("plan"),
    group = of.text(of.sure("group")),
    kindIsGate = isGate(of),
    status = of.text(of.sure("status")),
    word = word(of.obj(of.sure("word"))),
    gate = of.one("gate", ::gate),
    holder = of.one("holder", ::session),
    claimLive = of.flag("claim_live"),
    lease = of.text("lease_expires_at"),
    blockedBy = of.each("blocked_by", ::taskRef),
    lockedBlockers = of.texts("locked_blockers"),
    created = of.text(of.sure("created")),
    updated = of.text(of.sure("updated")),
    closed = of.text("closed"),
    item = of.text("item"),
)

internal fun tasksOf(of: Reading) = Tasks(
    rows = of.each(of.sure("tasks"), ::taskRow).distinctBy { it.id },
    next = of.text("next"),
    counts = of.numbers("counts"),
    projects = of.each(of.sure("projects"), ::projectCount),
    locked = of.texts(of.sure("locked")),
    unlocked = of.texts(of.sure("unlocked")),
)

internal fun taskOf(of: Reading) = Task(
    id = of.text(of.sure("id")),
    title = of.text(of.sure("title")),
    project = of.text(of.sure("project")),
    plan = of.text("plan"),
    kindIsGate = isGate(of),
    status = of.text(of.sure("status")),
    word = word(of.obj(of.sure("word"))),
    body = of.text(of.sure("body")),
    bodyCut = of.flag("body_cut"),
    gate = of.one("gate", ::gate),
    creator = of.one("creator", ::session),
    holder = of.one("holder", ::session),
    claimLive = of.flag("claim_live"),
    lease = of.text("lease_expires_at"),
    dependsOn = of.each(of.sure("depends_on"), ::taskRef),
    blocks = of.each(of.sure("blocks"), ::taskRef),
    lockedBlockers = of.texts("locked_blockers"),
    account = of.text("account"),
    filed = of.text("filed"),
    history = of.each(of.sure("history")) {
        Happened(it.text(it.sure("verb")), it.text(it.sure("at")), it.one("who", ::session), it.flag("owner"), it.int("times"))
    },
    historyMore = of.flag("history_more"),
    created = of.text(of.sure("created")),
    updated = of.text(of.sure("updated")),
    closed = of.text("closed"),
    item = of.text("item"),
    unlocked = of.texts(of.sure("unlocked")),
)
