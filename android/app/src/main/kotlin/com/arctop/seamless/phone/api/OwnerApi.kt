package com.arctop.seamless.phone.api

import com.arctop.seamless.phone.core.Entry
import com.arctop.seamless.phone.core.Facts
import com.arctop.seamless.phone.core.Fault
import com.arctop.seamless.phone.core.Item
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.Ticket
import com.arctop.seamless.phone.diary.Day
import com.arctop.seamless.phone.work.Plan
import com.arctop.seamless.phone.work.Plans
import com.arctop.seamless.phone.work.Task
import com.arctop.seamless.phone.work.Tasks
import kotlinx.coroutines.flow.Flow

// The owner API's answers, typed (the reference is the server's: docs, "Owner API v1"). Two kinds of thing come back,
// and the types keep them apart: what was read from sealed bytes (an Item, its Facts, an Entry: :core read and hashed
// them, and a decision binds the hash), and what the answer says beside them (Extra, Report, Choices, a count, a
// name), which no signature covers. Nothing here is kept: not on disk, not in a saved state, and no answer is cached.

/** One line of an item's detail: what the one-item read adds beside the sealed bytes. No part of the item's hash. */
class Extra(
    val name: String,
    /** The line as text, as stored: lines kept, nothing made visible. */
    val value: String = "",
    val values: List<String> = emptyList(),
    val at: String = "",
    /** A line that is bytes (a plan's note file). */
    val bytes: ByteArray? = null,
    val cut: Boolean = false,
    /** Invalid UTF-8 was replaced: the line is not the stored bytes. */
    val altered: Boolean = false,
    /** What looks like a secret was blanked, as on the console. */
    val blanked: Boolean = false,
    /** The rule by which the phone holds this line to the sealed item, or empty: then no signature covers it. */
    val check: String = "",
)

/** One mishap report of the review. Unsigned. */
data class Report(val at: String, val type: String, val project: String, val session: String, val text: String)

/** A session a board conversation may be opened with. Unsigned. */
data class Counterpart(val session: String, val name: String, val project: String)

/** What the server offers for the parameters the owner chooses. Unsigned. */
data class Choices(val durations: List<String>, val cap: String, val counterparts: List<Counterpart>)

/** One thing that waits on the owner, as the server answered it. */
sealed interface Row {
    /** Read whole from its sealed bytes. */
    class Whole(
        val item: Item,
        /** The locked project this was read through an unlock of, or empty: such a row is dropped when the unlock ends. */
        val through: String = "",
        /** The item was read for itself (GET item): what follows is from that answer, and absent in a row of the list. */
        val read: Boolean = false,
        /** An access request's facts, from their own sealed bytes; null for every other kind. */
        val facts: Facts? = null,
        /** The live detail. Each line says how it is held, or that it is unsigned. */
        val detail: List<Extra> = emptyList(),
        val reports: List<Report> = emptyList(),
        val choices: Choices? = null,
        /** The item's page on the console, as a path under the origin this phone paired with; empty for none. */
        val page: String = "",
        /**
         * How many older mishap reports wait beside [reports], which holds the newest: marking them as reviewed marks
         * these too. 0 also from a server of an earlier release, which does not say.
         */
        val reportsMore: Int = 0,
        /** An access request that the server's key alone can approve too: the server has no peer_auth. Unsigned. */
        val advisory: Boolean = false,
    ) : Row {
        fun extra(name: String): Extra? = detail.firstOrNull { it.name == name }
    }

    /**
     * Bytes this app refused, or an item the server could not seal. Nothing of it is shown and nothing can be signed;
     * the desk decides it.
     */
    class Unread(val fault: Fault?) : Row
}

/** Something that waits where this phone cannot look: its kind and when, and no more. */
data class Reduced(val kind: String, val id: String, val at: String)

/** A locked project this phone reads until [until]. */
data class Opened(val project: String, val until: String)

/** The queue: what the desk's Home lists, in its order, with its count, from one call. */
class Queue(
    /** The desk's number: what blocks an agent or a plan. The server counts it; the phone never does. */
    val count: Int,
    val rows: List<Row>,
    val reduced: List<Reduced>,
    /** The locked projects this phone has not opened, by name. */
    val locked: List<String>,
    val open: List<Opened>,
    /** Where the stream of wakes goes on from, so that nothing is missed between this list and the stream. */
    val cursor: String = "",
)

/** The entries of the review, each from its own sealed bytes. */
class Review(
    val entries: List<Entry>,
    /** How many entries this app refused to read. */
    val unread: Int,
    /** There are more than the server sent. */
    val more: Boolean,
)

/** The answer to a decision begun. [device] and [credential] are what the server says: compared, never copied. */
class Begun(val ticket: Ticket, val device: String, val credential: String)

/** What became of a decision, in the server's fixed names. */
class Done(val result: Map<String, String>)

class UnlockBegun(val unlock: String, val project: String, val challenge: ByteArray, val device: String, val credential: String)

/** Why the server, or the way to it, said no. */
enum class Why {
    /** The item is not what was shown any more. */
    Changed,

    /** It no longer waits, or this phone cannot see it. */
    Gone,

    /** Too many signatures failed: this phone decides and unlocks nothing for a while. */
    Paused,

    /** The server keeps phones away from its locked projects. */
    KeptOut,

    /** A decision a phone does not make. */
    Page,

    /** The choices were not the ones the decision takes. */
    Params,

    /** The ticket ran out, or was used. */
    Ticket,

    /** The signature did not verify. */
    Signature,

    /** Well signed, and the server will not carry it out as things stand. [Refusal.reason] says which way. */
    Cannot,

    /** A bound was reached: try again shortly. */
    Limit,

    /** The server failed or ran out of time. */
    Server,

    Offline,

    /** The server shows another certificate. */
    Certificate,

    NotPaired,

    /** An answer this app cannot read. */
    Answer,

    Other,
}

class Refusal(
    val why: Why,
    /** The server's fixed word, where it gave one. */
    val reason: String = "",
    /** The server's words for a person. Not frozen: shown, never matched. */
    val words: String = "",
    /** For [Why.Paused]: until when, as the server said it. */
    val until: String = "",
    /** For [Why.Changed]: the items as they are now, when the answer carried them. */
    val fresh: List<Row> = emptyList(),
    cause: Throwable? = null,
) : Exception(why.name, cause)

/** Every call throws [Refusal], and nothing else. */
interface OwnerApi {
    /** The whole list, every page of it, as one reading. */
    suspend fun queue(): Queue

    /** One item read for itself, as it is now: with its facts, its detail and what is offered for its choices. */
    suspend fun one(id: String): Row

    suspend fun review(): Review

    suspend fun begin(items: List<Item>, decision: String, params: Map<String, Json>): Begun

    suspend fun decide(items: List<Item>, decision: String, params: Map<String, Json>, ticket: String, signature: ByteArray): Done

    suspend fun unlockBegin(project: String): UnlockBegun

    suspend fun unlock(project: String, unlock: String, signature: ByteArray): Opened

    suspend fun lockAgain(project: String)

    /**
     * One element whenever something may have changed, from [after] on. It carries nothing: a wake is a hint to read
     * again. The flow ends when the server ends the stream; open another.
     */
    fun wakes(after: String): Flow<Unit>

    /**
     * One page of the Work board's plans. A null [project] asks for every one, "" for the global scope. An empty
     * [shipped] asks for the plans still open, and 24h, 7d, 30d or all for the shipped ones of that window.
     */
    suspend fun plans(project: String?, shipped: String, after: String, limit: Int): Plans

    suspend fun plan(project: String, slug: String): Plan

    /** One page of the tasks outside a plan, with the plan steps that wait on the owner. [project] as for [plans]. */
    suspend fun tasks(project: String?, after: String, limit: Int): Tasks

    suspend fun task(id: String): Task

    /** One local day of the server, or today for "". */
    suspend fun diary(day: String): Day
}
