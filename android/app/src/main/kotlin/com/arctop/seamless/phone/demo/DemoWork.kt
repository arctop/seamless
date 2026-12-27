package com.arctop.seamless.phone.demo

import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.api.Why
import com.arctop.seamless.phone.work.Edge
import com.arctop.seamless.phone.work.Gate
import com.arctop.seamless.phone.work.Graph
import com.arctop.seamless.phone.work.Happened
import com.arctop.seamless.phone.work.Holding
import com.arctop.seamless.phone.work.Lane
import com.arctop.seamless.phone.work.NoteRef
import com.arctop.seamless.phone.work.Plan
import com.arctop.seamless.phone.work.PlanRow
import com.arctop.seamless.phone.work.Plans
import com.arctop.seamless.phone.work.ProjectCount
import com.arctop.seamless.phone.work.Session
import com.arctop.seamless.phone.work.Step
import com.arctop.seamless.phone.work.Tally
import com.arctop.seamless.phone.work.Task
import com.arctop.seamless.phone.work.TaskRef
import com.arctop.seamless.phone.work.TaskRow
import com.arctop.seamless.phone.work.Tasks
import com.arctop.seamless.phone.work.Wait
import com.arctop.seamless.phone.work.Word

/**
 * The demo's Work tab: made-up plans and tasks of the same made-up morning as Home's items. A task that waits on Home
 * has its item's id, so that the way from one to the other can be seen. Everything a board says is counted from the
 * tasks below, as a server would.
 */
internal object DemoWork {
    /** @param lane where the server's graph would put it; empty for a task outside a plan. */
    private class Made(
        val id: String,
        val title: String,
        val plan: String = "",
        val lane: String = "",
        val project: String = "example-ops",
        val word: Word = Word("ready", "ready"),
        val status: String = "open",
        val needs: List<String> = emptyList(),
        val gate: Gate? = null,
        val isGate: Boolean = false,
        val holder: Session? = null,
        val lease: String = "",
        val body: String = "",
        val created: String = "2026-12-24T09:10:00Z",
        val updated: String = "2026-12-26T10:20:00Z",
        val closed: String = "",
        val group: String = "ready",
        /** The kind of its item on Home's list; empty when it does not wait there. */
        val waits: String = "",
    ) {
        val finished get() = status == "done" || status == "dropped"
        val live get() = word.key == "in-progress"
        val item get() = if (waits.isEmpty()) "" else "$waits:$id"
    }

    private class Written(
        val slug: String,
        val title: String,
        val state: String,
        val lead: String,
        val rest: String = "",
        val project: String = "example-ops",
        val note: String,
        val body: String,
        val updated: String,
        val stalled: Int = 0,
        val source: String = "composed",
        val status: String = "",
        val attached: List<NoteRef> = emptyList(),
    ) {
        /** It waits for the owner's approval, on Home. */
        val asks get() = source == "capture" && status == "presented"
    }

    private val DONE = Word("done", "done")
    private val BLOCKED = Word("blocked", "blocked")
    private val WAITING = Word("waiting", "waiting on the owner")
    private val PROPOSED = Word("proposed", "waiting for approval")

    private fun id(n: Int) = "01MA" + n.toString().padStart(22, '0')

    private val planner = Session(id(1), "cc/1a2b")
    private val worker = Session(id(2), "cc/3c4d")

    private val made = listOf(
        // Two steps side by side, then two more: the plan of the picture.
        Made(id(501), "Write the alert rules down", "alerting-path", "done", word = DONE, status = "done", closed = "2026-12-25T14:05:00Z"),
        Made(
            id(502), "Route paging alerts through the new receiver", "alerting-path", "now", needs = listOf(id(501)),
            body = "Point the pager at the new receiver.\n\n## Steps\n\n- Read [the receiver's guide](https://docs.example/receiver) first.\n" +
                "- Send one test page before the switch.\n- Leave the old receiver running for a day.\n\n```\nreceiver check --dry-run\n```\n\n" +
                "Done when a test page arrives through the new receiver and the old one logs nothing.",
        ),
        Made(id(503), "Add a dead-man switch for the exporter", "alerting-path", "now",
            body = "Page when the exporter says nothing for five minutes."),
        Made(id(504), "Silence rules for planned maintenance", "alerting-path", "next", word = BLOCKED, needs = listOf(id(502)),
            body = "One rule for each window."),
        Made(id(505), "Run a paging drill end to end", "alerting-path", "then", word = BLOCKED, needs = listOf(id(503), id(504)),
            body = "Every step of the runbook, once."),
        // The plan of Home's question, with everything it holds.
        Made(
            id(201), "Storage maintenance window", "storage", "now", word = WAITING, isGate = true, group = "needs",
            gate = Gate("owner", "approve the storage maintenance window", "Saturday night or Sunday morning?", "", true, "",
                ""), updated = "2026-12-26T10:00:00Z",
            body = "The migration takes the storage pool offline for about 90 minutes.", waits = "gates",
        ),
        Made(id(202), "Resize the volume", "storage", "next", word = WAITING, needs = listOf(id(201)), body = "Twice the size it has."),
        Made(id(203), "Move the archive", "storage", "then", word = BLOCKED, needs = listOf(id(202)), body = "Oldest year first."),
        Made(id(204), "Verify the archive", "storage", "then", word = BLOCKED, needs = listOf(id(203)), body = "Compare the sums."),
        Made(id(205), "Drop the old volume", "storage", "then", word = BLOCKED, needs = listOf(id(204)), body = "Only after the sums agree."),
        Made(id(206), "Update the runbook", "storage", "then", word = BLOCKED, needs = listOf(id(205)), body = "The new paths."),
        Made(id(209), "Add a retention policy", "storage", "next", word = PROPOSED, body = "Keep 30 days.", group = "proposed",
            updated = "2026-12-26T11:45:00Z", waits = "step-approval"),
        Made(id(210), "Apply the retention policy", "storage", "then", word = PROPOSED, needs = listOf(id(209)),
            body = "Keep 30 days of logs, then drop the rest.", group = "proposed", updated = "2026-12-26T11:46:00Z", waits = "step-approval"),
        Made(
            id(211), "Tune the index", "storage", "now", word = Word("claim-lapsed", "claim lapsed"), status = "in_progress", holder = planner,
            lease = "2026-12-26T11:54:00Z", body = "The slow query of the report.", group = "needs", updated = "2026-12-26T11:39:00Z",
            waits = "claims-lapsed",
        ),
        // One an agent works on now.
        Made(id(511), "List the unused images", "image-sweep", "done", word = DONE, status = "done", closed = "2026-12-26T09:40:00Z"),
        Made(
            id(512), "Delete what no host runs", "image-sweep", "now", word = Word("in-progress", "in progress"), status = "in_progress",
            holder = worker, lease = "2026-12-26T12:13:00Z", needs = listOf(id(511)), body = "Never the last two of a name.",
            updated = "2026-12-26T11:58:00Z",
        ),
        Made(id(513), "Write the monthly job", "image-sweep", "next", word = BLOCKED, needs = listOf(id(512)), body = "First of the month, 04:00."),
        Made(id(521), "Collect the old dashboards", "dashboards", "now", body = "Export each one.", updated = "2026-12-15T08:00:00Z"),
        // In a locked project: not a word of it before it is open.
        Made(id(531), "Close the December books", "year-end", "now", project = "example-finance", body = "Every invoice of the month is in."),
        Made(id(532), "Send the year to the accountant", "year-end", "next", project = "example-finance", word = BLOCKED, needs = listOf(id(531)),
            body = "In the second envelope."),
        // Shipped.
        Made(id(541), "Pin every base image", "pinned-images", "done", word = DONE, status = "done",
            created = "2026-12-23T15:40:00Z", closed = "2026-12-23T16:30:00Z"),
        Made(id(542), "Fail a build without a pin", "pinned-images", "done", word = DONE, status = "done",
            created = "2026-12-23T15:41:00Z", closed = "2026-12-24T11:00:00Z"),
        Made(id(551), "Move the docs to the new theme", "docs-theme", "done", project = "example-site", word = DONE, status = "done",
            created = "2026-12-22T08:50:00Z", closed = "2026-12-22T10:00:00Z"),
        // Outside a plan.
        Made(
            id(212), "Write the runbook", word = Word("unclaimed", "in progress, nobody holds it"), status = "in_progress", group = "needs",
            updated = "2026-12-26T05:20:00Z", body = "What to do when the disk fills.", waits = "claims-unclaimed",
        ),
        Made(
            id(561), "Tidy the alert routing table", word = Word("in-progress", "in progress"), status = "in_progress", holder = planner,
            lease = "2026-12-26T12:09:00Z", group = "inprogress", body = "Two routes point at nobody.",
        ),
        Made(id(562), "Rename the staging bucket", body = "- the new name is `staging-2`\n- the old one stays readable for a week"),
        Made(id(563), "Check the links of the status page", project = "example-site", body = "Three of them answer 404."),
        Made(id(564), "Announce the new status page", project = "example-site", word = BLOCKED, needs = listOf(id(563)), group = "blocked",
            body = "A line in the changelog."),
        Made(
            id(565), "Renew the domain", word = Word("waiting", "waiting"), isGate = true, group = "waiting", project = "example-site",
            gate = Gate("the registrar", "send the transfer code", "", "the code is in the vault", true, "", ""),
        ),
        Made(id(566), "Drop the old webhook", word = DONE, status = "done", group = "closed", closed = "2026-12-25T18:00:00Z",
            body = "Nothing called it for a month."),
    )

    private val written = listOf(
        Written(
            "storage", "Storage: a bigger pool, and a shorter memory", "needs_you", "A gate and 2 proposed steps wait on you.",
            "A claim lapsed on one step.",
            note = id(571), updated = "2026-12-26T11:46:00Z",
            body = "# Why\n\nThe pool is at 91 percent. At this rate it is full on January 9.\n\n" +
                "# In what order\n\n1. A window, which only the owner can give.\n" +
                "2. Resize, then move the archive and check it.\n3. Only then drop the old volume.\n\n" +
                "The backup window (01:00 to 03:00 UTC) stays clear either way.",
            attached = listOf(NoteRef(id(572), "What the archive holds, by year", true, "2026-12-24T09:00:00Z")),
        ),
        Written(
            "rate-limits", "Plan rate-limits", "needs_you", "No steps yet.", "Approving the plan creates its tracking task.",
            note = id(311), body = "Limit each key to 60 requests a minute.", updated = "2026-12-26T11:10:00Z", source = "capture",
            status = "presented",
        ),
        Written(
            "image-sweep", "Sweep the unused images", "in_progress", "1 step is in progress.", note = id(573), updated = "2026-12-26T11:58:00Z",
            body = "400 GB of images that no host runs. List them, delete them, and keep it so with a monthly job.",
        ),
        Written(
            "dashboards", "One place for the dashboards", "stalled", "1 step can start now.", note = id(574),
            updated = "2026-12-15T08:00:00Z", stalled = 11,
            body = "Three tools hold them today.",
        ),
        Written(
            "alerting-path", "Harden the alerting path", "ready", "2 steps can start now.", "No dependency between them.", note = id(575),
            updated = "2026-12-26T10:20:00Z",
            body = "A page that nobody gets is worse than no page.\n\nThe new receiver first, then the drill that proves it.",
        ),
        Written(
            "year-end", "The year end", "ready", "1 step can start now.", project = "example-finance", note = id(576),
            updated = "2026-12-26T09:00:00Z",
            body = "Once a year, with two people.",
        ),
        Written(
            "pinned-images", "Pin every image", "shipped", "All 2 steps are done.", note = id(577), updated = "2026-12-24T11:00:00Z",
            body = "No more surprises from a moved tag.",
        ),
        Written(
            "docs-theme", "The docs in the new theme", "shipped", "Its one step is done.", project = "example-site", note = id(578),
            updated = "2026-12-22T10:00:00Z",
            body = "The same words, easier to read.",
        ),
    )

    private val GROUPS = listOf("needs", "proposed", "inprogress", "ready", "blocked", "waiting", "closed")

    private fun seen(project: String, scope: String?, locked: List<String>): Boolean = project !in locked && (scope == null || scope == project)

    private fun refuseLocked(scope: String?, locked: List<String>) {
        if (scope != null && scope in locked) throw Refusal(Why.Gone, "locked")
    }

    private fun steps(plan: String) = made.filter { it.plan == plan }

    /** A task as a line beside another one, of this project and this plan: it names its own where they are others. */
    private fun ref(one: Made, project: String, plan: String) = TaskRef(
        one.id, one.title, if (one.project == project) "" else one.project, if (one.plan == plan) "" else one.plan, one.status, one.word, one.isGate,
    )

    private fun byId(id: String) = made.first { it.id == id }

    /** Every unfinished task that waits for this one, nearest first. */
    private fun held(id: String): List<Made> {
        val found = LinkedHashSet<Made>()
        var next = made.filter { id in it.needs && !it.finished }
        while (next.isNotEmpty()) {
            val fresh = next.filter(found::add)
            next = made.filter { one -> !one.finished && one.needs.any { need -> fresh.any { it.id == need } } }
        }
        return found.toList()
    }

    private fun gates(one: Made): List<Gate> =
        if (one.gate?.open == true) listOf(one.gate) else one.needs.map(::byId).filter { !it.finished }.flatMap(::gates)

    private fun step(one: Made): Step {
        val needs = one.needs.map(::byId).filter { !it.finished }
        return Step(
            id = one.id, title = one.title, gate = one.isGate, status = one.status, word = one.word, claimable = one.word.key == "ready",
            holder = one.holder, claimLive = one.holder?.let { one.live }, lease = one.lease,
            waits = if (one.word.key == "waiting") gates(one).take(1).map { Wait(it.who, it.what, it.decision) } else emptyList(),
            blockedBy = needs.take(2).map { ref(it, one.project, one.plan) }, blockedByMore = (needs.size - 2).coerceAtLeast(0),
            unblocks = if (one.finished) 0 else held(one.id).size, lockedBlockers = emptyList(), created = one.created, closed = one.closed,
            item = one.item,
        )
    }

    private fun row(plan: Written): PlanRow {
        val all = steps(plan.slug)
        return PlanRow(
            project = plan.project, plan = plan.slug, title = plan.title, source = plan.source, status = plan.status, state = plan.state,
            stalledDays = plan.stalled, lead = plan.lead, rest = plan.rest,
            steps = Tally(
                all.size, all.count { it.finished }, all.count { it.status == "dropped" }, all.count { it.status == "in_progress" },
                all.count { it.status == "open" }, all.count { it.gate?.open == true },
            ),
            canApprove = plan.asks, note = plan.note, updated = plan.updated, item = if (plan.asks) "plan-approval:${plan.note}" else "",
        )
    }

    /** The longest run of unfinished tasks that ends at [one]. */
    private fun chain(one: Made): List<String> =
        one.needs.map(::byId).filter { !it.finished }.map(::chain).maxByOrNull { it.size }.orEmpty() + one.id

    fun plans(scope: String?, shipped: String, locked: List<String>, open: List<String>): Plans {
        refuseLocked(scope, locked)
        val readable = written.filter { seen(it.project, null, locked) }
        val listed = readable.filter { (it.state == "shipped") == shipped.isNotEmpty() && (scope == null || it.project == scope) }
            .filter { shipped != "24h" || it.updated >= "2026-12-25T12:00:00Z" }
        val states = readable.filter { scope == null || it.project == scope }.groupingBy { it.state }.eachCount()
        return Plans(
            rows = listed.map(::row), next = "",
            counts = states + mapOf("shipped" to if (shipped.isEmpty()) 0 else listed.size, "shipped_all" to (states["shipped"] ?: 0)),
            projects = readable.filter { (it.state == "shipped") == shipped.isNotEmpty() }
                .groupingBy { it.project }.eachCount().map { ProjectCount(it.key, it.value) },
            locked = locked, unlocked = open,
        )
    }

    fun plan(project: String, slug: String, locked: List<String>, open: List<String>): Plan {
        refuseLocked(project, locked)
        val plan = written.firstOrNull { it.project == project && it.slug == slug } ?: throw Refusal(Why.Gone, "not_found")
        val all = steps(slug)
        val unfinished = all.filter { !it.finished }
        val start = all.filter { it.word.key == "ready" }.map { it.id }
        return Plan(
            row = row(plan),
            pace = all.count { it.finished }.let { if (it == 0) "" else if (it == 1) "1 step closed in 2 days" else "$it steps closed in 2 days" },
            lead = "", body = plan.body, bodyCut = false,
            lanes = listOf("now", "next", "then", "done").map { key -> Lane(key, all.filter { it.lane == key }.map(::step)) },
            graph = if (all.isEmpty()) null else Graph(
                edges = all.flatMap { one -> one.needs.map { Edge(one.id, it) } }, start = start, apart = if (start.size > 1) start else emptyList(),
                paths = emptyList(), gates = all.filter { it.gate?.open == true }.map { gate -> Holding(gate.id, held(gate.id).map { it.id }) },
                longestChain = unfinished.map(::chain).maxByOrNull { it.size }.orEmpty(), cycle = emptyList(), outside = emptyList(),
            ),
            attached = plan.attached, unlocked = open,
        )
    }

    fun tasks(scope: String?, locked: List<String>, open: List<String>): Tasks {
        refuseLocked(scope, locked)
        val listed = made.filter { seen(it.project, null, locked) && (it.plan.isEmpty() || it.group == "needs" || it.group == "proposed") }
        val rows = listed.filter { scope == null || it.project == scope }.sortedBy { GROUPS.indexOf(it.group) }
        val keys = rows.groupingBy { it.word.key }.eachCount()
        return Tasks(
            rows = rows.map {
                TaskRow(
                    id = it.id, title = it.title, project = it.project, plan = it.plan, group = it.group, kindIsGate = it.isGate,
                    status = it.status, word = it.word,
                    gate = it.gate, holder = it.holder, claimLive = it.live, lease = it.lease,
                    blockedBy = it.needs.map(::byId).filter { need -> !need.finished }.map { need -> ref(need, it.project, "") }, lockedBlockers = emptyList(),
                    created = it.created, updated = it.updated, closed = it.closed, item = it.item,
                )
            },
            next = "",
            counts = mapOf(
                "open" to rows.count { !it.finished }, "in_progress" to (keys["in-progress"] ?: 0), "lapsed" to (keys["claim-lapsed"] ?: 0),
                "unclaimed" to (keys["unclaimed"] ?: 0), "ready" to (keys["ready"] ?: 0), "blocked" to (keys["blocked"] ?: 0),
                "waiting" to (keys["waiting"] ?: 0), "proposed" to (keys["proposed"] ?: 0), "closed_recent" to rows.count { it.finished },
            ),
            projects = listed.filter { !it.finished }.groupingBy { it.project }.eachCount().map { ProjectCount(it.key, it.value) },
            locked = locked, unlocked = open,
        )
    }

    fun task(id: String, locked: List<String>, open: List<String>): Task {
        val one = made.firstOrNull { it.id == id && it.project !in locked } ?: throw Refusal(Why.Gone, "not_found")
        val holder = one.holder
        return Task(
            id = one.id, title = one.title, project = one.project, plan = one.plan, kindIsGate = one.isGate, status = one.status, word = one.word,
            body = one.body, bodyCut = false, gate = one.gate, creator = planner, holder = holder,
            claimLive = one.live, lease = one.lease,
            dependsOn = one.needs.map(::byId).map { ref(it, one.project, one.plan) }, blocks = made.filter { id in it.needs }.map { ref(it, one.project, one.plan) },
            lockedBlockers = emptyList(), account = "", filed = "",
            history = listOfNotNull(
                Happened("created", one.created, planner, false, 1),
                holder?.let { Happened("claimed", one.updated, it, false, 1) },
                if (one.closed.isEmpty()) null else Happened("closed", one.closed, worker, false, 1),
            ),
            historyMore = false, created = one.created, updated = one.updated, closed = one.closed, item = one.item,
            unlocked = open,
        )
    }
}
