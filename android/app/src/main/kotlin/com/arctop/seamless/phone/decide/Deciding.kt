package com.arctop.seamless.phone.decide

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import com.arctop.seamless.phone.api.OwnerApi
import com.arctop.seamless.phone.api.Refusal
import com.arctop.seamless.phone.api.Row
import com.arctop.seamless.phone.api.Why
import com.arctop.seamless.phone.core.Choice
import com.arctop.seamless.phone.core.Decisions
import com.arctop.seamless.phone.core.Entry
import com.arctop.seamless.phone.core.Hash
import com.arctop.seamless.phone.core.Item
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.Refused
import com.arctop.seamless.phone.core.UnlockMessage
import com.arctop.seamless.phone.home.Shelf
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Server
import com.arctop.seamless.phone.link.Signed
import com.arctop.seamless.phone.ui.reveal

/**
 * What stands on the screen now, by its hash. A decision is taken only for what stands here: a screen puts an item up
 * while it draws it, and takes it down when it leaves. Nothing else puts one up, so there is no way to a signature
 * that does not go through a screen that showed the item, and nothing stands here after the process was started anew.
 */
class Stage {
    private val up = mutableMapOf<String, Hash>()

    fun put(item: Item) {
        up[item.id] = item.hash
    }

    fun put(entry: Entry) {
        up[ENTRY + entry.id] = entry.sum
    }

    fun take(item: Item) {
        if (up[item.id] == item.hash) up.remove(item.id)
    }

    fun clear() = up.clear()

    fun shows(item: Item): Boolean = up[item.id] == item.hash

    fun shows(entry: Entry): Boolean = up[ENTRY + entry.id] == entry.sum

    private companion object {
        const val ENTRY = "entry "
    }
}

/** Where a decision is between the press and its end. */
sealed interface Phase {
    data object Idle : Phase

    data class Working(val step: Step) : Phase

    /**
     * It was decided, and the server said what became of it. In the demo nothing is [sent]: there is no server, no key
     * and no signature, and the screen says so.
     */
    data class Done(val label: String, val result: Map<String, String>, val sent: Boolean = true) : Phase

    /** It stopped. Nothing was decided, except where [why] says that this is not known. */
    data class Stopped(val why: Stop, val detail: String = "", val until: String = "") : Phase
}

enum class Step { Asking, Touch, Sending }

enum class Stop {
    /** The screen no longer shows what would have been signed. */
    NotShown,

    /** This app does not sign that decision, on that item, with those choices. */
    NotOffered,
    Changed,
    Gone,
    Paused,
    KeptOut,
    Page,
    Params,
    Offline,

    /** The answer to decide/begin binds something else than the screen showed. */
    AnswerDiffers,

    /** The answer names another phone or another key than this one. */
    OtherPhone,

    /** The owner turned the prompt away. */
    Cancelled,
    LockedOut,
    KeyEnded,
    Signature,

    /** The ticket ran out twice. */
    Ticket,

    /** The connection dropped after the signature left: whether it arrived is not known. */
    Unknown,

    /** Well signed, and the server will not carry it out as things stand. */
    Cannot,

    /** Too many requests at once: try again shortly. */
    Limit,
    NotPaired,
    Certificate,
    Other,
}

/** One decision as the owner made it on a screen. */
class Ask(
    val rows: List<Row.Whole>,
    val decision: String,
    val params: Map<String, Json> = emptyMap(),
    /** The entries the screen drew, for a decision on the review. */
    val entries: List<Entry> = emptyList(),
)

/** The words of the system's prompt. */
data class Prompt(val title: String, val text: String)

/**
 * The words of the prompt for a decision. They are made from the item's kind, its project and title, the request's
 * facts and the owner's own choices; never from anybody's own words (a reason, a question, a body), which could be
 * written to say anything.
 */
fun promptOf(ask: Ask): Prompt {
    val row = ask.rows.first()
    val item = row.item
    val facts = row.facts
    // The system draws these words its own way: handed values are written out here, and stand in no run of their own.
    fun plain(text: String) = reveal(text).text
    val label = Words.act(item.kind, ask.decision).let { if (Decisions.row(item.kind, ask.decision) == null) plain(ask.decision) else it }
    fun param(name: String) = (ask.params[name] as? Json.Text)?.value.orEmpty()
    return when {
        facts != null && ask.decision == "approve" -> Prompt(
            "Approve: " + Words.asks(facts, ::plain),
            listOf(Words.access(param("access"), ::plain), Words.duration(param("duration"), ::plain), plain(facts.session))
                .filter { it.isNotEmpty() }.joinToString(", "),
        )
        facts != null -> Prompt("$label: " + Words.asks(facts, ::plain), plain(facts.session))
        ask.rows.size > 1 -> Prompt("Approve ${ask.rows.size} proposed tasks", plain(item.project))
        item.kind == "proposals" -> {
            val count = (ask.params["entries"] as? Json.Arr)?.values?.size ?: 0
            Prompt("$label $count ${if (count == 1) "proposal" else "proposals"}", "The review of proposals")
        }
        else -> Prompt(
            label,
            listOf(Words.kinds[item.kind] ?: plain(item.kind), plain(item.project), plain(item.title)).filter { it.isNotEmpty() }.joinToString(", "),
        )
    }
}

/** What differs between a sheet that was read and the same item's sheet now, in the names of the screen. */
fun changes(old: Sheet, new: Sheet): List<String> {
    val out = mutableListOf<String>()
    if (old.warnings != new.warnings) out += "the warnings"
    if (old.title != new.title) out += "the title"
    fun <T> differing(a: List<T>, b: List<T>, label: (T) -> String) {
        val before = a.groupBy(label)
        val after = b.groupBy(label)
        for (name in (before.keys + after.keys)) if (before[name] != after[name]) out += name.lowercase()
    }
    differing(old.said, new.said) { it.label }
    differing(old.signed + old.reported + listOfNotNull(old.compare), new.signed + new.reported + listOfNotNull(new.compare)) { it.label }
    if (old.acts != new.acts) out += "what can be decided"
    return out.distinct()
}

/** What a press on a decision starts, and where it stands. */
interface Deciding {
    val phase: Phase
    val working: Boolean get() = phase is Phase.Working

    /** Back to the start: the owner read what was said. */
    fun reset()

    /** The press. It returns when the decision is made or has stopped; [phase] says which. */
    suspend fun decide(ask: Ask)
}

/** Opens a locked project on this phone, and locks it again. */
interface Unlocking {
    val phase: Phase

    /** The project [phase] is about. */
    val project: String

    fun reset()

    /** The press on "Open", on a row that named the project. */
    suspend fun open(name: String)

    /** Ends this phone's own unlock. What was read through it is dropped first, whatever the server answers. */
    suspend fun lockAgain(name: String)
}

/** The kinds of a request for access that this app knows. Another kind is drawn as it came, and is not approved from here. */
internal val ACCESS_KINDS = setOf("request", "refresh", "grant", "move")

/**
 * One prompt at a time on this phone. Whoever is about to ask for the owner's touch, for a decision or to open a
 * project, takes the turn at the press and leaves it at the end. It is used on one thread, the desk's.
 */
class Turn {
    private var taken = false

    /** True when the turn was free; it is the caller's from now on. */
    fun take(): Boolean {
        if (taken) return false
        taken = true
        return true
    }

    fun leave() {
        taken = false
    }
}

/** Takes one decision from the press to its end, with the phone's key. One at a time. */
class Decider(
    private val api: OwnerApi,
    private val approver: Approver,
    /** The server this phone is paired with now, from the phone's own storage; null when it is not. */
    private val server: () -> Server?,
    private val shelf: Shelf,
    private val stage: Stage,
    private val turn: Turn = Turn(),
) : Deciding {
    override var phase: Phase by mutableStateOf(Phase.Idle)
        private set

    override fun reset() {
        if (!working) phase = Phase.Idle
    }

    override suspend fun decide(ask: Ask) {
        if (working || !turn.take()) return
        phase = Phase.Working(Step.Asking)
        phase = try {
            run(ask, again = true)
        } catch (e: Refused) {
            // Something this app refuses on principle (half a surrogate pair in what was typed, a value out of form).
            Phase.Stopped(Stop.NotOffered, e.message.orEmpty())
        } finally {
            turn.leave()
        }
        // What the server holds now is read again after everything that may have moved it.
        val after = phase
        if (after is Phase.Done || (after is Phase.Stopped && after.why in setOf(Stop.Unknown, Stop.Gone))) shelf.refresh()
    }

    private fun onStage(ask: Ask): Boolean {
        val named = (ask.params["entries"] as? Json.Arr)?.values.orEmpty().map { (it as? Json.Text)?.value }
        return ask.rows.isNotEmpty() && ask.rows.all { stage.shows(it.item) } &&
            named.all { id -> ask.entries.any { it.id == id && stage.shows(it) } }
    }

    private suspend fun run(ask: Ask, again: Boolean): Phase {
        val server = server() ?: return Phase.Stopped(Stop.NotPaired)
        if (!onStage(ask)) return Phase.Stopped(Stop.NotShown)
        val items = ask.rows.map { it.item }
        // A kind of request this app does not know is not approved from it, whatever screen asked.
        val facts = ask.rows.first().facts
        if (ask.decision == "approve" && facts != null && facts.kind !in ACCESS_KINDS) {
            return Phase.Stopped(Stop.NotOffered, "a kind of request this phone does not know")
        }
        val choice = try {
            Choice(items, ask.decision, ask.params, ask.rows.first().facts, ask.entries)
        } catch (e: Refused) {
            return Phase.Stopped(Stop.NotOffered, e.message.orEmpty())
        }
        val begun = try {
            api.begin(items, ask.decision, ask.params)
        } catch (e: Refusal) {
            return refused(ask, e)
        }
        // The ids are this phone's own. An answer that names others is not signed for.
        if (begun.device != server.device || begun.credential != server.credential) return Phase.Stopped(Stop.OtherPhone)
        val message = try {
            choice.message(begun.ticket, server.device, server.credential)
        } catch (e: Refused) {
            return Phase.Stopped(Stop.AnswerDiffers, e.message.orEmpty())
        }
        if (!onStage(ask)) return Phase.Stopped(Stop.NotShown)
        phase = Phase.Working(Step.Touch)
        val prompt = promptOf(ask)
        val signature = when (val signed = approver.sign(message, prompt.title, prompt.text)) {
            is Signed.Signature -> signed.bytes
            Signed.Cancelled -> return Phase.Stopped(Stop.Cancelled)
            Signed.LockedOut -> return Phase.Stopped(Stop.LockedOut)
            Signed.KeyEnded -> return Phase.Stopped(Stop.KeyEnded)
        }
        phase = Phase.Working(Step.Sending)
        val done = try {
            api.decide(items, ask.decision, ask.params, begun.ticket.ticket, signature)
        } catch (e: Refusal) {
            return when {
                // The ticket ran out while the prompt stood: begin again, which asks for a new touch. Once.
                e.why == Why.Ticket && again -> {
                    phase = Phase.Working(Step.Asking)
                    run(ask, again = false)
                }
                e.why == Why.Offline || e.why == Why.Server -> Phase.Stopped(Stop.Unknown)
                else -> refused(ask, e)
            }
        }
        if (items.none { it.kind == "proposals" }) shelf.remove(items.map { it.id })
        return Phase.Done(Words.act(items.first().kind, ask.decision), done.result)
    }

    private suspend fun refused(ask: Ask, e: Refusal): Phase = when (e.why) {
        Why.Changed -> changed(ask, e)
        Why.Gone -> {
            shelf.remove(ask.rows.map { it.item.id })
            Phase.Stopped(Stop.Gone, if (e.reason == "locked") LOCKED else "")
        }
        Why.Paused -> {
            shelf.paused(e.until)
            Phase.Stopped(Stop.Paused, until = e.until)
        }
        Why.KeptOut -> Phase.Stopped(Stop.KeptOut)
        Why.Page -> Phase.Stopped(Stop.Page)
        Why.Params -> Phase.Stopped(Stop.Params)
        Why.Ticket -> Phase.Stopped(Stop.Ticket)
        Why.Signature -> Phase.Stopped(Stop.Signature)
        Why.Cannot -> Phase.Stopped(Stop.Cannot, cannotWords(e.reason))
        Why.Limit -> Phase.Stopped(Stop.Limit)
        Why.Offline -> Phase.Stopped(Stop.Offline)
        Why.Certificate -> Phase.Stopped(Stop.Certificate)
        Why.NotPaired -> Phase.Stopped(Stop.NotPaired)
        Why.Server, Why.Answer, Why.Other -> Phase.Stopped(Stop.Other)
    }

    /** The item moved: put it on the shelf as it is now, and say what is different. Nothing was written anywhere. */
    private suspend fun changed(ask: Ask, e: Refusal): Phase {
        val told = mutableListOf<String>()
        var gone = 0
        for (row in ask.rows) {
            val fresh = e.fresh.filterIsInstance<Row.Whole>().firstOrNull { it.item.id == row.item.id } ?: try {
                api.one(row.item.id) as? Row.Whole
            } catch (again: Refusal) {
                if (again.why != Why.Gone) return Phase.Stopped(if (again.why == Why.Offline) Stop.Offline else Stop.Other)
                null
            }
            if (fresh == null) {
                shelf.remove(listOf(row.item.id))
                gone++
                continue
            }
            if (fresh.item.hash == row.item.hash && fresh.facts?.hash == row.facts?.hash) continue
            shelf.replace(fresh)
            told += changes(sheetOf(row), sheetOf(fresh)).ifEmpty { listOf("something this screen does not show") }
        }
        if (gone == ask.rows.size) return Phase.Stopped(Stop.Gone)
        if (ask.entries.isNotEmpty() && told.isEmpty()) told += "the entries"
        if (gone > 0) told += "$gone no longer wait"
        return Phase.Stopped(Stop.Changed, told.distinct().joinToString(", "))
    }
}

/** Opens a locked project with the phone's key. */
class Unlocker(
    private val api: OwnerApi,
    private val approver: Approver,
    private val server: () -> Server?,
    private val shelf: Shelf,
    private val turn: Turn = Turn(),
) : Unlocking {
    override var phase: Phase by mutableStateOf(Phase.Idle)
        private set

    override var project: String by mutableStateOf("")
        private set

    override fun reset() {
        if (phase !is Phase.Working) phase = Phase.Idle
    }

    override suspend fun open(name: String) {
        if (phase is Phase.Working || !turn.take()) return
        project = name
        phase = Phase.Working(Step.Asking)
        phase = try {
            opened(name)
        } catch (e: Refusal) {
            stopped(e)
        } catch (e: Refused) {
            Phase.Stopped(Stop.AnswerDiffers, e.message.orEmpty())
        } finally {
            turn.leave()
        }
        if (phase is Phase.Done) {
            shelf.openedHere(name)
            shelf.refresh()
        }
    }

    private suspend fun opened(name: String): Phase {
        val server = server() ?: return Phase.Stopped(Stop.NotPaired)
        if (shelf.queue?.locked?.contains(name) != true) return Phase.Stopped(Stop.NotShown)
        val begun = api.unlockBegin(name)
        // The ids are this phone's own, and the project is the one whose name was pressed: an answer that says
        // otherwise is not signed for.
        if (begun.device != server.device || begun.credential != server.credential) return Phase.Stopped(Stop.OtherPhone)
        if (begun.project != name || begun.challenge.isEmpty() || begun.unlock.isEmpty()) return Phase.Stopped(Stop.AnswerDiffers)
        val message = UnlockMessage(server.device, server.credential, name, begun.unlock, begun.challenge).bytes()
        phase = Phase.Working(Step.Touch)
        val signature = when (val signed = approver.sign(message, "Open " + reveal(name).text, "On this phone, until it locks again.")) {
            is Signed.Signature -> signed.bytes
            Signed.Cancelled -> return Phase.Stopped(Stop.Cancelled)
            Signed.LockedOut -> return Phase.Stopped(Stop.LockedOut)
            Signed.KeyEnded -> return Phase.Stopped(Stop.KeyEnded)
        }
        phase = Phase.Working(Step.Sending)
        val opened = api.unlock(name, begun.unlock, signature)
        return Phase.Done("Opened", mapOf("expires_at" to opened.until))
    }

    override suspend fun lockAgain(name: String) {
        if (phase is Phase.Working) return
        project = name
        shelf.dropLocked(name)
        phase = try {
            api.lockAgain(name)
            shelf.ended(name)
            Phase.Idle
        } catch (e: Refusal) {
            stopped(e)
        }
        shelf.refresh()
    }

    private fun stopped(e: Refusal): Phase = when (e.why) {
        Why.Paused -> {
            shelf.paused(e.until)
            Phase.Stopped(Stop.Paused, until = e.until)
        }
        Why.Limit -> Phase.Stopped(Stop.Limit)
        Why.KeptOut -> Phase.Stopped(Stop.KeptOut)
        Why.Gone -> Phase.Stopped(Stop.Gone)
        Why.Offline -> Phase.Stopped(Stop.Offline)
        Why.Signature -> Phase.Stopped(Stop.Signature)
        Why.Ticket -> Phase.Stopped(Stop.Ticket)
        Why.Certificate -> Phase.Stopped(Stop.Certificate)
        Why.NotPaired -> Phase.Stopped(Stop.NotPaired)
        else -> Phase.Stopped(Stop.Other)
    }
}

/** The detail of a [Stop.Gone] whose item lies in a project that locked again. */
internal const val LOCKED = "locked"

/** Why the server will not carry out a well-signed decision, by its fixed word. */
fun cannotWords(reason: String): String = when (reason) {
    "held" -> "a live claim holds the gate."
    "stale" -> "what the held write would change was changed after it was held, and releasing it would undo that. Discard it instead."
    "never" -> "no proof approves this request. Deny it."
    "off" -> "the service this decision needs does not run on this server."
    "failed" -> "none of the entries named could be carried out. The console's page says why."
    else -> "the console's page says why."
}

/** What a stop is called on the screen. Every one says whether anything was signed or decided. */
fun stopWords(stop: Stop, detail: String = "", until: String = ""): String = when (stop) {
    Stop.NotShown -> "This screen no longer shows what would have been signed. Nothing was signed."
    Stop.NotOffered -> "This app does not sign that. Nothing was signed."
    Stop.Changed -> "It changed since you read it: $detail. It is shown as it is now. Nothing was signed: read it again."
    Stop.Gone -> if (detail == LOCKED) {
        "Its project is locked again on this phone. Nothing was signed. Open the project to see what waits in it."
    } else {
        "This no longer waits. It was decided somewhere else, or withdrawn. Nothing was signed here."
    }
    Stop.Paused -> "This phone's decisions are paused${if (until.isEmpty()) "" else " until $until"}: too many signatures failed. " +
        "Reading goes on, and the desk decides as always."
    Stop.KeptOut -> "This server keeps phones away from its locked projects. Decide this on the console or in a terminal."
    Stop.Page -> "A phone does not make this decision. It is made on the console's page."
    Stop.Params -> "The server did not take these choices. Nothing was decided."
    Stop.Offline -> "No connection to the server. Nothing was signed."
    Stop.AnswerDiffers -> "The server's answer is not what this screen shows. Nothing was signed."
    Stop.OtherPhone -> "The server's answer names another phone or key than this one. Nothing was signed."
    Stop.Cancelled -> "You turned the prompt away. Nothing was signed."
    Stop.LockedOut -> "Too many tries: Android takes no fingerprint for a while. Nothing was signed."
    Stop.KeyEnded -> "This phone's approver key has ended, because a fingerprint or a face was added. Nothing was signed. " +
        "The phone unpairs itself; pair it again at the server's terminal."
    Stop.Signature -> "The server did not accept the signature. Nothing was decided."
    Stop.Ticket -> "The server's ticket ran out twice. Nothing was decided. Try again."
    Stop.Unknown -> "The connection dropped after you signed. It is not known whether the decision arrived: the list is read again."
    Stop.Cannot -> "You signed it, and the server will not carry it out as things stand: $detail Nothing was written, and it still waits."
    Stop.Limit -> "The server takes no more requests from this phone for a moment. Nothing was signed. Try again shortly."
    Stop.NotPaired -> "This phone is not paired any more. Nothing was signed."
    Stop.Certificate -> "The server's certificate changed. Nothing was signed. Scan the server's code again."
    Stop.Other -> "The server refused, and did not say why in words this app knows. Nothing was decided."
}
