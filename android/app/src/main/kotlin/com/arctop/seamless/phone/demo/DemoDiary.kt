package com.arctop.seamless.phone.demo

import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.api.Why
import com.arctop.seamless.phone.diary.Agent
import com.arctop.seamless.phone.diary.Count
import com.arctop.seamless.phone.diary.Day
import com.arctop.seamless.phone.diary.Kept
import com.arctop.seamless.phone.diary.Moment
import com.arctop.seamless.phone.diary.Move
import com.arctop.seamless.phone.diary.ProjectDay
import com.arctop.seamless.phone.diary.Ref
import com.arctop.seamless.phone.diary.SessionDay
import com.arctop.seamless.phone.diary.Thread
import com.arctop.seamless.phone.diary.Use
import java.time.LocalDate
import java.time.format.DateTimeParseException

/** The demo's Diary: five made-up days, the same as the demo's Work tab tells of. Nothing is recorded before them. */
internal object DemoDiary {
    private const val TODAY = "2026-12-26"

    private fun id(n: Int) = "01MA" + n.toString().padStart(22, '0')

    private fun task(n: Int, title: String, status: String, project: String = "example-ops") = Ref("task", id(n), title, project, true, status)

    private fun session(n: Int, name: String) = Ref("session", id(n), name, "example-ops", true, "active")

    private fun memory(n: Int, name: String) = Ref("memory", id(n), name, "example-ops", true, "active")

    private fun use(busy: Long, agent: Long, tokens: Long, sessions: Int = 0) = Use(busy * 60, agent, tokens, sessions)

    private val none = Use(0, 0, 0, 0)

    private fun closed(n: Int, title: String, at: String, project: String = "example-ops") =
        Move(task(n, title, "done", project), "open", "done", at, created = false, claimed = true, closed = true)

    private val commit = "4f0c2a9d17be5e3f8a6b1c0d9e8f7a6b5c4d3e2f"

    private class Made(
        val headline: String,
        val character: String,
        val rule: String,
        val use: Use,
        val spotlight: List<Thread>,
        val also: List<Thread> = emptyList(),
        val short: Use = none,
        val shorts: List<SessionDay> = emptyList(),
        val kept: List<Kept> = emptyList(),
        val moments: List<Moment> = emptyList(),
        val agents: List<Agent>,
        val projects: List<ProjectDay>,
        val facts: Map<String, Int>,
    )

    private val days = mapOf(
        TODAY to Made(
            "The image sweep moved, and the storage plan waits on you.", "steady", "Two plans moved and none shipped.",
            use(214, 341, 48_200_000, 5),
            spotlight = listOf(
                Thread(
                    "plan:example-ops:image-sweep", true, "image-sweep", "example-ops", "image-sweep", false, Count(0, 3), Count(1, 3),
                    moved = listOf(
                        closed(511, "List the unused images", "2026-12-26T09:40:00Z"),
                        Move(task(512, "Delete what no host runs", "in_progress"), "open", "in_progress", "2026-12-26T11:58:00Z",
                            created = false, claimed = true, closed = false),
                    ),
                    sessions = listOf(SessionDay(session(2, "cc/3c4d"), "claude-code", "example-model", "",
                        "Listed 1,204 images, 731 of them unused", "good", use(128, 190, 31_400_000))),
                    use = use(128, 190, 31_400_000, 1), kept = listOf(memory(601, "image-names-keep-two")), commits = emptyList(), pinned = true,
                ),
                Thread(
                    "plan:example-ops:storage", true, "storage", "example-ops", "storage", false, Count(0, 9), Count(0, 9),
                    moved = listOf(
                        Move(task(211, "Tune the index", "in_progress"), "open", "in_progress", "2026-12-26T11:39:00Z", created = false,
                            claimed = true, closed = false),
                        Move(task(209, "Add a retention policy", "open"), "", "open", "2026-12-26T11:45:00Z", created = true,
                            claimed = false, closed = false),
                        Move(task(210, "Apply the retention policy", "open"), "", "open", "2026-12-26T11:46:00Z", created = true,
                            claimed = false, closed = false),
                    ),
                    sessions = listOf(SessionDay(session(1, "cc/1a2b"), "claude-code", "example-model", "",
                        "Measured the pool and wrote the plan's gate", "", use(71, 128, 15_900_000))),
                    use = use(71, 128, 15_900_000, 1), kept = emptyList(), commits = emptyList(), pinned = false,
                ),
            ),
            also = listOf(
                Thread(
                    "project:example-site", false, "example-site", "example-site", "", false, null, null,
                    moved = listOf(Move(task(563, "Check the links of the status page", "open", "example-site"), "", "open",
                        "2026-12-26T08:15:00Z", created = true, claimed = false, closed = false)),
                    sessions = emptyList(), use = use(9, 14, 610_000, 1), kept = emptyList(), commits = emptyList(), pinned = false,
                ),
            ),
            short = use(6, 9, 290_000, 2),
            shorts = listOf(
                SessionDay(session(3, "cc/5e6f"), "claude-code", "example-model", "", "Looked up the pager's phone number", "",
                    use(4, 7, 290_000)),
                SessionDay(session(4, "cx/9k1m"), "codex", "example-coder", "", "Read the runbook and stopped", "", use(2, 2, 0),
                    unreported = true, busyFromAgent = true),
            ),
            kept = listOf(
                Kept(memory(601, "image-names-keep-two"), true, "2026-12-26T09:52:00Z"),
                Kept(Ref("note", id(571), "Storage: a bigger pool, and a shorter memory", "example-ops", true, "active"), false,
                    "2026-12-26T11:46:00Z"),
            ),
            moments = listOf(
                Moment("mishap", "2026-12-26T11:30:00Z", "Pushed to the wrong branch, and undid it.", null, session(1, "cc/1a2b")),
                Moment("flag", "2026-12-26T10:05:00Z", "good: it asked before it deleted", session(2, "cc/3c4d"), session(2, "cc/3c4d")),
            ),
            agents = listOf(Agent("claude-code", "example-model", "", use(205, 327, 47_300_000, 4)), Agent("codex", "example-coder", "",
                use(9, 14, 900_000, 1))),
            projects = listOf(ProjectDay("example-ops", use(205, 327, 47_500_000, 4)), ProjectDay("example-site", use(9, 14, 700_000, 1))),
            facts = mapOf("sessions" to 5, "short_sessions" to 2, "projects" to 2, "tasks_closed" to 1, "tasks_created" to 3,
                "plans_shipped" to 0, "plans_drafted" to 1, "kept" to 2, "unreported" to 1),
        ),
        "2026-12-25" to Made(
            "A short day: the alert rules were written down.", "calm", "One plan moved, in under an hour.",
            use(41, 52, 6_100_000, 2),
            spotlight = listOf(
                Thread(
                    "plan:example-ops:alerting-path", true, "alerting-path", "example-ops", "alerting-path", false, Count(0, 5), Count(1, 5),
                    moved = listOf(closed(501, "Write the alert rules down", "2026-12-25T14:05:00Z")),
                    sessions = listOf(SessionDay(session(2, "cc/3c4d"), "claude-code", "example-model", "",
                        "Wrote the rules, each with its reason", "", use(33, 41, 5_200_000))),
                    use = use(33, 41, 5_200_000, 1), kept = listOf(memory(602, "alert-rules-need-a-reason")), commits = emptyList(), pinned = false,
                ),
            ),
            also = listOf(
                Thread(
                    "project:example-ops", false, "example-ops", "example-ops", "", false, null, null,
                    moved = listOf(closed(566, "Drop the old webhook", "2026-12-25T18:00:00Z")),
                    sessions = listOf(SessionDay(session(1, "cc/1a2b"), "claude-code", "example-model", "", "Dropped the old webhook", "",
                        use(8, 11, 900_000))),
                    use = use(8, 11, 900_000, 1), kept = emptyList(), commits = emptyList(), pinned = false,
                ),
            ),
            kept = listOf(Kept(memory(602, "alert-rules-need-a-reason"), true, "2026-12-25T14:01:00Z")),
            agents = listOf(Agent("claude-code", "example-model", "", use(41, 52, 6_100_000, 2))),
            projects = listOf(ProjectDay("example-ops", use(41, 52, 6_100_000, 2))),
            facts = mapOf("sessions" to 2, "projects" to 1, "tasks_closed" to 2, "kept" to 1),
        ),
        "2026-12-24" to Made(
            "Every base image is pinned: that plan shipped.", "productive", "A plan shipped.",
            use(176, 263, 1_284_000_000, 4),
            spotlight = listOf(
                Thread(
                    "plan:example-ops:pinned-images", true, "pinned-images", "example-ops", "pinned-images", true, Count(1, 2), Count(2, 2),
                    moved = listOf(closed(542, "Fail a build without a pin", "2026-12-24T11:00:00Z")),
                    sessions = listOf(SessionDay(session(1, "cc/1a2b"), "claude-code", "example-model", "",
                        "Made the build refuse a tag that can move", "", use(97, 150, 822_000_000))),
                    use = use(97, 150, 822_000_000, 1), kept = emptyList(), commits = listOf(Ref("commit", commit, commit, "example-ops",
                        true, "")), pinned = false,
                ),
            ),
            moments = listOf(
                Moment("shipped", "2026-12-24T11:00:00Z", "pinned-images", Ref("plan", "pinned-images", "pinned-images", "example-ops",
                    true, "shipped"), null),
                Moment("commit", "2026-12-24T10:58:00Z", "fix: a build refuses an image without a digest", Ref("commit", commit, commit,
                    "example-ops", true, ""), session(1, "cc/1a2b")),
            ),
            agents = listOf(Agent("claude-code", "example-model", "", use(176, 263, 1_284_000_000, 4))),
            projects = listOf(ProjectDay("example-ops", use(176, 263, 1_284_000_000, 4))),
            facts = mapOf("sessions" to 4, "projects" to 1, "tasks_closed" to 1, "tasks_created" to 9, "plans_shipped" to 1),
        ),
        "2026-12-23" to Made(
            "Every base image got its pin.", "calm", "One plan moved, in under an hour.",
            use(38, 47, 5_600_000, 1),
            spotlight = listOf(
                Thread(
                    "plan:example-ops:pinned-images", true, "pinned-images", "example-ops", "pinned-images", false, Count(0, 0), Count(1, 2),
                    moved = listOf(closed(541, "Pin every base image", "2026-12-23T16:30:00Z")),
                    sessions = listOf(SessionDay(session(1, "cc/1a2b"), "claude-code", "example-model", "",
                        "Pinned 34 images by their digest", "", use(38, 47, 5_600_000))),
                    use = use(38, 47, 5_600_000, 1), kept = emptyList(), commits = emptyList(), pinned = false,
                ),
            ),
            agents = listOf(Agent("claude-code", "example-model", "", use(38, 47, 5_600_000, 1))),
            projects = listOf(ProjectDay("example-ops", use(38, 47, 5_600_000, 1))),
            facts = mapOf("sessions" to 1, "projects" to 1, "tasks_closed" to 1, "tasks_created" to 2),
        ),
        "2026-12-22" to Made(
            "The docs moved to the new theme: that plan shipped.", "productive", "A plan shipped.",
            use(52, 66, 7_300_000, 1),
            spotlight = listOf(
                Thread(
                    "plan:example-site:docs-theme", true, "docs-theme", "example-site", "docs-theme", true, Count(0, 0), Count(1, 1),
                    moved = listOf(closed(551, "Move the docs to the new theme", "2026-12-22T10:00:00Z", "example-site")),
                    sessions = listOf(SessionDay(session(2, "cc/3c4d"), "claude-code", "example-model", "",
                        "Moved every page and read each one", "", use(52, 66, 7_300_000))),
                    use = use(52, 66, 7_300_000, 1), kept = emptyList(), commits = emptyList(), pinned = false,
                ),
            ),
            moments = listOf(
                Moment("shipped", "2026-12-22T10:00:00Z", "docs-theme", Ref("plan", "docs-theme", "docs-theme", "example-site", true, "shipped"),
                    null),
            ),
            agents = listOf(Agent("claude-code", "example-model", "", use(52, 66, 7_300_000, 1))),
            projects = listOf(ProjectDay("example-site", use(52, 66, 7_300_000, 1))),
            facts = mapOf("sessions" to 1, "projects" to 1, "tasks_closed" to 1, "tasks_created" to 1, "plans_shipped" to 1),
        ),
    )

    fun day(asked: String, locked: List<String>, open: List<String>): Day {
        val today = LocalDate.parse(TODAY)
        val date = try {
            if (asked.isEmpty()) today else LocalDate.parse(asked)
        } catch (_: DateTimeParseException) {
            throw Refusal(Why.Params, "input")
        }
        if (date.isAfter(today)) throw Refusal(Why.Gone, "not_found")
        val made = days[date.toString()]
        return Day(
            day = date.toString(), start = "${date}T00:00:00Z", end = "${date.plusDays(1)}T00:00:00Z", hours = 24, today = date == today,
            earlier = date.minusDays(1).toString(), later = if (date == today) "" else date.plusDays(1).toString(),
            headline = made?.headline ?: "Nothing was recorded.", character = made?.character ?: "quiet", characterRule = made?.rule.orEmpty(),
            ahead = 0, clockChange = null, first = days.keys.min(),
            use = made?.use ?: none, facts = made?.facts.orEmpty(), spotlight = made?.spotlight.orEmpty(), also = made?.also.orEmpty(),
            short = made?.short ?: none, shortSessions = made?.shorts.orEmpty(), more = emptyMap(),
            closed = made?.let { it.spotlight + it.also }.orEmpty().flatMap { it.moved }.filter { it.closed }.sortedBy { it.at }, kept = made?.kept.orEmpty(), moments = made?.moments.orEmpty(), agents = made?.agents.orEmpty(),
            projects = made?.projects.orEmpty(), locked = locked, unlocked = open,
        )
    }
}
