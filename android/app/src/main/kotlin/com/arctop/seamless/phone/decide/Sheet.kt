package com.arctop.seamless.phone.decide

import com.arctop.seamless.phone.api.Extra
import com.arctop.seamless.phone.api.Row
import com.arctop.seamless.phone.core.Decisions
import com.arctop.seamless.phone.core.Facts
import com.arctop.seamless.phone.core.Hash
import com.arctop.seamless.phone.core.Item
import com.arctop.seamless.phone.core.Refused
import com.arctop.seamless.phone.core.Wording
import com.arctop.seamless.phone.core.iso
import com.arctop.seamless.phone.home.Times
import com.arctop.seamless.phone.ui.folded
import com.arctop.seamless.phone.ui.outsideAscii

// What a decision screen says, as data: made from one item before anything is drawn, so that what is signed and what
// is not are two lists that cannot run together. `signed` and everything above it come from the parsed sealed bytes
// (the item, and an access request's facts) and from nothing else. `held` is live detail the phone itself checked
// against a digest inside those bytes. `unsigned` is the rest of what the answer says: drawn apart, and marked.

/**
 * A value with its name. [values] is a list where the line has one. [label] is the app's text; [value] and [values]
 * are as they were handed over, to be drawn through the one function that shows what hides, unless [own].
 */
data class Stated(
    val label: String,
    val value: String = "",
    val values: List<String> = emptyList(),
    /** [value] is a sentence of the app's own, with any handed value in it already set apart. */
    val own: Boolean = false,
    /** A value that should be plain: a project, a session, a program, a path, a repository, a model. */
    val plain: Boolean = false,
    /** Letter by letter: an id, a path, a digest. */
    val mono: Boolean = false,
    /** There is more than is shown. */
    val cut: Boolean = false,
    /** The agent's own report, which nobody checked. */
    val reported: Boolean = false,
    /** [value] is a time as the server writes one: drawn as the phone's clock reads it, with the written form under it. */
    val time: Boolean = false,
    /** What this line and the ones after it are about, where a long list has parts. */
    val part: String = "",
) {
    /** What has to stand beside it: see [Sheet.marks]. */
    val marks: List<String> get() = buildList {
        if (cut) add(MORE)
        if (plain && (outsideAscii(value) || values.any(::outsideAscii))) add("Holds characters outside plain ASCII")
    }
}

private const val MORE = "There is more than is shown here"

/** What is said of a line whose live detail is not what the signed digest is of. */
internal fun mismatch(name: String): String =
    "$name, as the server sends it now, does not match the digest in the signed part. Do not rely on it."

/** Somebody's own words. */
data class Said(
    val label: String,
    val text: String,
    val cut: Boolean = false,
    /** Hidden characters were dropped from what is shown. */
    val altered: Boolean = false,
    /** It differs from the stored text in some other way (a sum stands beside it, and neither mark). */
    val differs: Boolean = false,
) {
    /** What has to stand beside it: see [Sheet.marks]. */
    val marks: List<String> get() = buildList {
        if (cut) add(MORE)
        if (altered) add(if (text.isEmpty()) "It held hidden characters alone, and nothing to read" else "Hidden characters were dropped from this text")
        if (differs) add("Shown on one line: the stored text has line breaks or other spacing")
    }
}

/** Something the owner may do with the item. */
data class Act(
    val decision: String,
    val label: String,
    /** Deny, discard, decline, dismiss: what says no. */
    val negative: Boolean,
    /** True when the phone's key signs it; false when only the console's page takes it. */
    val signs: Boolean,
)

class Sheet(
    val kind: String,
    /** The kind in the app's words. */
    val kindWord: String,
    /** The app's text, with the handed values in it set apart: drawn as it is. So are [kindWord] and [who]. */
    val title: String,
    val who: String,
    /** The asker's name, account or program holds a character outside plain ASCII. */
    val whoOdd: Boolean,
    val project: String,
    val warnings: List<Facts.Warning>,
    val said: List<Said>,
    val signed: List<Stated>,
    /** What the agent says of itself: its directory, repository and model. In the signed bytes, checked by nobody. */
    val reported: List<Stated>,
    /** A long digest in full, where the owner compares one (a warrant's hash, a device's fingerprint). */
    val compare: Stated?,
    val heldSaid: List<Said>,
    val held: List<Stated>,
    val unsigned: List<Stated>,
    val unsignedSaid: List<Said>,
    /** Live detail that should match a signed digest and does not. */
    val mismatched: List<String>,
    val acts: List<Act>,
    /** The item's own hash, which every decision binds. */
    val hash: String,
) {
    /** What has to stand beside the asker: see [marks]. */
    val whoMarks: List<String> get() = if (whoOdd) listOf("The asker's name holds characters outside plain ASCII") else emptyList()

    /**
     * Everything the owner is warned of beside the signed part: a name that may look like another, a text that is not
     * all here or not as it is stored, live detail that does not hold. The item's own screen draws each mark where it
     * belongs, and a list lets no item with a mark be ticked ([listsWhole]). The whole text, once it is read and holds,
     * stands in place of the part of it in the sealed line.
     */
    val marks: List<String> get() = whoMarks + (heldSaid.ifEmpty { said }).flatMap { it.marks } + (signed + held).flatMap { it.marks } +
        mismatched.map(::mismatch)
}

/** The screens' own words. Those a prompt says too are :core's ([Wording]), which writes the prompt from them. */
internal object Words {
    /** A name this app has no word for is shown as it came, set apart as every handed value is. */
    fun kind(kind: String): String = Wording.kinds[kind] ?: iso(kind)

    /** The names of an item's lines, in the app's words. A name that is not here is shown as it is. */
    private val lines = mapOf(
        "request" to "Request", "project" to "Project", "from_project" to "From project", "access" to "Access asked",
        "lease" to "Lease asked", "repo" to "Repository", "model" to "Model", "expires" to "Runs out",
        "reason" to "The requester says", "op" to "Operation", "tool" to "Tool", "item_kind" to "Writes a",
        "name" to "Name", "memory_kind" to "Memory kind", "reasons" to "Held because", "proposal" to "Held as a proposal",
        "content" to "What would be written", "lock" to "Lock on a", "refs" to "Refs guarded", "host" to "Host",
        "slots" to "Slots", "who" to "Waits on", "what" to "Waits for", "status" to "Task status", "plan" to "Plan",
        "holds_count" to "Steps it holds", "holds" to "It holds", "claim" to "Claim", "depends_on" to "Depends on",
        "content_hash" to "Content hash", "body" to "The task says", "warrant" to "Warrant for", "catalog" to "Catalog",
        "action" to "Action", "executor" to "Executor", "tier" to "Tier", "warrant_hash" to "Warrant hash",
        "mission" to "The requester's mission", "note" to "Note", "opening" to "The plan opens",
        "created" to "Created", "requester_home" to "Requester's project", "duration" to "Duration asked",
        "reach" to "Reach", "suggested" to "Suggested counterpart", "suggested_name" to "Suggested counterpart's name",
        "device" to "Device kind", "fingerprint" to "Key fingerprint", "in_place" to "Approved where it stands",
        "count" to "Count", "reviewed" to "Reviewed through", "sum" to "Sum", "question" to "The question",
        "text" to "The whole text", "aliases" to "Aliases", "projects" to "Projects", "flags" to "Flags",
        "target" to "Target", "justification" to "The requester's justification",
        // The live detail (internal/needs/detail.go). "chain" is a warrant's chain, and all that a gate still holds back.
        "lease_expires" to "The claim ended", "holder_status" to "The holder's session is", "holder_seen" to "The holder was last seen",
        "holder_last_event" to "The holder's last event", "last_transition" to "Status last changed", "chain" to "The chain",
        "steps" to "The plan's steps", "diff" to "Against the file as it is", "filed_for" to "Filed for", "filed_via" to "Filed through",
        "params" to "Parameters", "objects" to "Objects", "preconditions" to "Preconditions", "scope" to "Scope", "renews" to "Renews",
        "attachments" to "Attachments", "issued" to "Issued", "nonce" to "Nonce", "principal" to "The requester's account", "held" to "The conversation held",
        // What releasing a held write does beside landing its text.
        "item" to "The item's id", "replaces" to "Replaces what is there", "moves_to" to "Moves it to the project",
        "supersedes" to "Retires the memory", "proposal_kind" to "Kind of gardener proposal",
    )

    fun line(name: String): String = lines[name] ?: iso(name)

    /** The names of a decision's result (internal/console/phone_apply.go), in the app's words. */
    private val results = mapOf(
        "expires_at" to "Until", "reviewed_at" to "Reviewed up to", "status" to "It is now", "state" to "It is now",
        "access" to "Access", "denied" to "Denied", "batch_hash" to "The batch's hash", "new" to "Still new",
    )

    /** Any other name as words: its underscores read as spaces, and nothing else of it is changed. */
    fun plainly(name: String): String = iso(name.replace('_', ' ').replaceFirstChar { it.uppercase() })

    /** One line of what the server says became of a decision. A time is told in this phone's zone. */
    fun result(name: String, value: String): String =
        (results[name] ?: plainly(name)) + ": " + iso(if (name.endsWith("_at")) Times.local(value) else value)

    val digests = setOf("sum", "content_hash", "warrant_hash")

    val negative = setOf("deny", "discard", "decline", "dismiss")

    /** A kind as one thing and as several, for a sentence: what waits inside a locked project is told by these alone. */
    private val counted = mapOf(
        "access" to ("an access request" to "access requests"),
        "held" to ("a held write" to "held writes"),
        "lock-declarations" to ("a lock declaration" to "lock declarations"),
        "gates" to ("a question" to "questions"),
        "step-approval" to ("a proposed task" to "proposed tasks"),
        "warrant-signature" to ("a warrant" to "warrants"),
        "plan-approval" to ("a plan to approve" to "plans to approve"),
        "claims-lapsed" to ("a lapsed claim" to "lapsed claims"),
        "claims-unclaimed" to ("a task nobody holds" to "tasks nobody holds"),
        "board-conversation" to ("a conversation" to "conversations"),
        "device-pairing" to ("a device pairing" to "device pairings"),
    )

    fun counted(kind: String, count: Int): String {
        val words = counted[kind] ?: return if (count == 1) "one of the kind ${iso(kind)}" else "$count of the kind ${iso(kind)}"
        return if (count == 1) words.first else "$count ${words.second}"
    }

    /** A length of time as the server writes one ("8h0m0s"), in words; as it came when it is not in that form. */
    fun span(written: String): String {
        val parts = Regex("""(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?""").matchEntire(written) ?: return iso(written)
        val (hours, minutes) = parts.groupValues[1].toIntOrNull() to parts.groupValues[2].toIntOrNull()
        val said = listOfNotNull(
            hours?.takeIf { it > 0 }?.let { if (it == 1) "1 hour" else "$it hours" },
            minutes?.takeIf { it > 0 }?.let { if (it == 1) "1 minute" else "$it minutes" },
        )
        return if (written.isEmpty() || said.isEmpty()) iso(written) else said.joinToString(" ")
    }

    /** The names of the lines whose values should be plain. */
    val plain = setOf("project", "from_project", "requester_home", "repo", "model")
}

/**
 * The sheet of one item.
 *
 * @param fold for a row of a list: show no more than so many characters of the title, say how many more there are, and
 * name the asking program by its name. 0, the item's own screen, shows all, the path of the program included.
 */
fun sheetOf(row: Row.Whole, fold: Int = 0): Sheet {
    val item = row.item
    val facts = row.facts
    val said = mutableListOf<Said>()
    val signed = mutableListOf<Stated>()
    val reported = mutableListOf<Stated>()
    var compare: Stated? = null

    item.question?.let { said += said(it, "The question") }
    if (facts != null) {
        accessLines(facts, said, signed, reported)
    } else {
        // The question stands in the title's place there: the task it is about is named beside it.
        if (item.kind == "gates" && !item.question?.value.isNullOrEmpty()) signed += Stated("The task", item.title)
        if (item.project.isNotEmpty()) signed += Stated("Project", item.project, plain = true)
        for (line in item.evidence) {
            when {
                // The item's project stands above already: the same line again says nothing more.
                line.name == "project" && !line.words && line.value == item.project && item.project.isNotEmpty() -> {}
                line.words -> said += said(line, Words.line(line.name))
                line.name == "warrant_hash" || line.name == "fingerprint" ->
                    compare = Stated(Words.line(line.name), line.value, mono = true)
                line.name in Words.digests -> signed += Stated(Words.line(line.name), line.value, mono = true)
                else -> signed += stated(line)
            }
        }
    }
    if (item.since.isNotEmpty()) signed += Stated("Waiting since", item.since, time = true)

    val checked = held(row)
    val acts = item.decisions.map { offered ->
        val known = Decisions.row(item.kind, offered.name)
        Act(
            decision = offered.name,
            label = Wording.act(item.kind, offered.name),
            negative = offered.name in Words.negative,
            signs = known?.phone == Decisions.Phone.SIGNS && signable(row, offered.name),
        )
    }
    return Sheet(
        kind = item.kind,
        kindWord = Words.kind(item.kind),
        title = title(item, facts, fold),
        who = who(item, facts, list = fold > 0),
        whoOdd = listOf(item.asker.name, item.asker.account, item.asker.program).any(::outsideAscii),
        project = item.project,
        warnings = facts?.warnings.orEmpty(),
        said = said,
        signed = signed,
        reported = reported,
        compare = compare,
        heldSaid = checked.said,
        held = checked.stated,
        unsigned = row.detail.filter { it.name !in checked.names }.map {
            Stated(
                Words.line(it.name) + if (it.blanked) " (what looks like a secret was blanked)" else "",
                it.value.ifEmpty { it.at }, it.values, cut = it.cut,
            )
        } + listOfNotNull(row.choices?.cap?.takeIf { it.isNotEmpty() }?.let { Stated("The longest time this server gives", Words.span(it), own = true) }),
        // A mishap report is the reporting agent's own words.
        unsignedSaid = row.reports.map { report ->
            Said(listOf("Report", report.type, report.project, report.session, report.at).filter { it.isNotEmpty() }.joinToString(", ") { iso(it) }, report.text)
        },
        mismatched = checked.mismatched,
        acts = acts,
        hash = item.hash.text,
    )
}

private fun said(line: Item.Line, label: String): Said = Said(
    label = label,
    text = line.value,
    cut = line.cut,
    altered = line.altered,
    differs = line.sum.isNotEmpty() && !line.cut && !line.altered,
)

private fun stated(line: Item.Line): Stated = Stated(
    label = Words.line(line.name),
    value = line.value.ifEmpty { line.at },
    values = line.values,
    cut = line.cut,
    plain = line.name in Words.plain,
    time = line.value.isEmpty() && line.at.isNotEmpty(),
)

/** Whether a decision the table says a phone signs can be signed on this very item. */
private fun signable(row: Row.Whole, decision: String): Boolean {
    // Another phone's pairing enrolls an approver key: the server's terminal decides that, whatever the item offers.
    if (row.item.kind == "device-pairing" && decision == "approve") {
        return try {
            row.item.line("device")?.value in setOf("relay", "key")
        } catch (_: Refused) {
            false
        }
    }
    return true
}

/** A handed value as a title: set apart, and when it is longer than [fold] characters, shortened with the count said. */
private fun shown(value: String, fold: Int): String {
    val (head, more) = if (fold > 0) folded(value, fold) else value to 0
    return iso(head) + if (more > 0) " ... and $more more characters" else ""
}

private fun title(item: Item, facts: Facts?, fold: Int): String = when {
    facts != null -> Wording.asks(facts)
    item.kind == "gates" && !item.question?.value.isNullOrEmpty() -> shown(item.question?.value.orEmpty(), fold)
    item.kind == "mishaps" -> "Mishap reports to review"
    item.kind == "proposals" -> "Gardener proposals to review"
    item.title.isEmpty() -> Words.kind(item.kind)
    else -> shown(item.title, fold)
}

/** Who asks. In a [list] the program is named shortly; the item's own screen has its path. */
private fun who(item: Item, facts: Facts?, list: Boolean): String {
    val name = facts?.session?.ifEmpty { null } ?: item.asker.name.ifEmpty { null }
    val account = facts?.account?.ifEmpty { null } ?: item.asker.account.ifEmpty { null }
    val program = facts?.agent?.ifEmpty { null } ?: item.asker.program.ifEmpty { null }?.let { if (list) programName(it) else it }
    return listOfNotNull(name?.let(::iso), account?.let { "account " + iso(it) }, program.takeIf { name == null }?.let(::iso))
        .joinToString(", ")
}

/** A version as Claude Code's own install names its binary by (internal/approval/anchor.go). */
private val VERSION = Regex("[0-9]+\\.[0-9]+\\.[0-9]+([-+.][0-9A-Za-z][0-9A-Za-z.+-]{0,24})?")

/**
 * A program's name for a row of the list, as the console has it: the last part of its path. Claude Code's own install
 * ends in a version, by which nobody knows it, so it gets its name; a path that ends in nothing with a letter in it is
 * told whole. The result is a handed value like the path itself: it goes through [iso].
 */
private fun programName(path: String): String {
    val parts = path.split('/')
    val last = parts.last()
    val above = parts.dropLast(1).takeLast(2)
    val claude = parts.size == 1 || (above.size == 2 && above[0].equals("claude", ignoreCase = true) && above[1] == "versions")
    return when {
        claude && VERSION.matches(last) -> "Claude Code $last"
        last.any(Char::isLetter) -> last
        else -> path
    }
}

/** An access request is drawn from its facts: what the server found out, not what the agent asked for. */
private fun accessLines(
    facts: Facts,
    said: MutableList<Said>,
    signed: MutableList<Stated>,
    reported: MutableList<Stated>,
) {
    // The facts hold the stored text, whole: the item's reason line is a shorter copy for the list.
    said += Said("The requester says", facts.reason)
    signed += Stated("Project", facts.project, plain = true)
    signed += Stated("Its level", facts.isolation)
    if (facts.kind == "grant" || facts.kind == "move") {
        val label = if (facts.kind == "move") "Moves from" else "Reached from"
        signed += if (facts.from.isEmpty()) Stated(label, "the global scope", own = true) else Stated(label, facts.from, plain = true)
    }
    signed += if (facts.accessChoices.isEmpty()) {
        Stated("An approval opens", Wording.access(facts.access), own = true)
    } else {
        Stated("An approval opens", "what you choose below: " + facts.accessChoices.joinToString(" or ") { Wording.access(it).lowercase() }, own = true)
    }
    if (facts.askedAccess.isNotEmpty()) signed += Stated("The agent asked for", Wording.access(facts.askedAccess), own = true)
    // A lock's own request says "no" here because it is nothing but the lock: that is never "not locked".
    signed += when {
        facts.locked -> Stated("The lock", "Approving opens the project's lock as well", own = true)
        facts.kind == "request" -> Stated("The lock", "This is the request to open the project's lock", own = true)
        facts.kind == "refresh" -> Stated("The lock", "This is the request to keep the project's lock open", own = true)
        else -> Stated("The lock", "Opens no lock", own = true)
    }
    if (facts.readWrite.isNotEmpty()) signed += Stated("Read and write means", facts.readWrite)
    facts.carry?.let { carry ->
        signed += if (carry.home.isEmpty()) Stated("The session's home", "the global scope", own = true) else Stated("The session's home", carry.home, plain = true)
        signed += Stated("It holds", values = carry.holds, plain = true)
        signed += Stated("It may write to", values = carry.writeTo, plain = true)
    }
    signed += if (facts.agent.isEmpty()) Stated("Agent", "unknown", own = true, part = "Who asks") else Stated("Agent", facts.agent, part = "Who asks")
    signed += if (facts.session.isEmpty()) Stated("Session", "none named", own = true) else Stated("Session", facts.session, mono = true, plain = true)
    signed += if (facts.account.isEmpty()) Stated("Account", "the owner's own", own = true) else Stated("Account", facts.account, plain = true)
    if (facts.pid in NO_PROCESS && facts.uid in NO_PROCESS && facts.program.isEmpty()) {
        // A server without peer_auth knows no process and writes 0 for it, and its user id 0 is no user: least of all
        // the administrator. Where it knows any one of the three, all of them stand as they were signed.
        signed += Stated("Process", "This server does not know which program asks, nor which account runs it", own = true)
    } else {
        signed += Stated("User id", facts.uid, mono = true)
        signed += Stated("Program", facts.program, mono = true, plain = true)
        signed += Stated("Process", facts.pid, mono = true)
    }
    signed += Stated("Request", facts.shortId, mono = true, part = "For the record")
    signed += Stated("Asked at", facts.requestedAt, time = true)
    signed += Stated("Runs out at", facts.expiresAt, time = true)
    signed += Stated("Facts digest", facts.digest, mono = true)
    if (facts.cwd.isNotEmpty()) reported += Stated("Directory", facts.cwd, mono = true, reported = true, plain = true)
    if (facts.repo.isNotEmpty()) reported += Stated("Repository", facts.repo, reported = true, plain = true)
    if (facts.model.isNotEmpty()) reported += Stated("Model", facts.model, reported = true, plain = true)
}

/** How the facts write a process, or a user, that the server does not know. */
private val NO_PROCESS = setOf("", "0")

private class Held(val names: Set<String>, val said: List<Said>, val stated: List<Stated>, val mismatched: List<String>)

/**
 * The lines of the detail that the phone holds to the sealed item, each by the rule its `check` names (the owner API's
 * reference, "What holds an item's detail"). A line that fails its rule is a fault: nothing of it is shown, and the
 * screen says that a line was left out. A line with no rule, or with one this app does not know, is unsigned.
 */
private fun held(row: Row.Whole): Held {
    val item = row.item
    val names = mutableSetOf<String>()
    val said = mutableListOf<Said>()
    val stated = mutableListOf<Stated>()
    val mismatched = mutableListOf<String>()
    fun line(name: String): Item.Line? = try {
        item.line(name)
    } catch (_: Refused) {
        null
    }

    /** A whole text against the sealed line of its name: by the line's sum, or letter for letter when it has none. */
    fun textHolds(extra: Extra, name: String): Boolean {
        val sealed = line(name) ?: return extra.value.isEmpty()
        return if (sealed.sum.isNotEmpty()) Hash.sum(listOf(extra.value)).text == sealed.sum else extra.value == sealed.value
    }

    fun take(extra: Extra, holds: Boolean, add: () -> Unit) {
        names += extra.name
        if (holds) add() else mismatched += Words.line(extra.name)
    }

    for (extra in row.detail) {
        val holds = try {
            when (extra.check to item.kind) {
                "body" to "step-approval" -> textHolds(extra, "body")
                "content" to "held" -> !extra.blanked && textHolds(extra, "content")
                "holds" to "gates" -> line("holds").let { sealed ->
                    if (sealed != null && sealed.sum.isNotEmpty()) Hash.sum(extra.values).text == sealed.sum else extra.values == sealed?.values.orEmpty()
                }
                "file" to "plan-approval" -> extra.bytes?.let { Hash.of(it).text == "sha256:" + line("sum")?.value } ?: false
                "declaration" to "lock-declarations" -> declarationHolds(row, ::line)
                else -> null
            }
        } catch (_: Refused) {
            false
        }
        when {
            holds == null -> {} // no rule, or one this app does not know: unsigned, and drawn so
            extra.check == "body" -> take(extra, holds) { said += Said("The whole text of the task", extra.value) }
            extra.check == "content" -> take(extra, holds) { said += Said("The whole content of the write", extra.value) }
            extra.check == "holds" -> take(extra, holds) { stated += Stated("Everything it holds", values = extra.values) }
            extra.check == "file" -> take(extra, holds) { said += Said("The plan's note, whole", noteText(extra.bytes)) }
            extra.name == "aliases" -> take(extra, holds) { stated += Stated("Also known as", values = extra.values) }
            else -> take(extra, holds) { stated += Stated("For the projects", values = extra.values, plain = true) }
        }
    }
    return Held(names, said, stated, mismatched)
}

/** A lock's aliases and projects hold together, a missing one as an empty list. */
private fun declarationHolds(row: Row.Whole, line: (String) -> Item.Line?): Boolean {
    val text = { name: String -> line(name)?.value.orEmpty() }
    val aliases = row.detail.firstOrNull { it.name == "aliases" && it.check == "declaration" }?.values.orEmpty()
    val projects = row.detail.firstOrNull { it.name == "projects" && it.check == "declaration" }?.values.orEmpty()
    val pairs = aliases.flatMap { it.split(' ', limit = 2) }
    val sum = Hash.sum(
        listOf(
            text("lock"), text("name"), text("host"), Hash.sum(line("refs")?.values.orEmpty()).text,
            text("slots").ifEmpty { "1" }, Hash.sum(pairs).text, Hash.sum(projects).text,
        ),
    ).text
    return sum == text("sum")
}

/** A note file as text. The bytes are held by their hash; what is no UTF-8 in them is shown as the mark of that. */
private fun noteText(bytes: ByteArray?): String = bytes?.let { String(it, Charsets.UTF_8) }.orEmpty()
