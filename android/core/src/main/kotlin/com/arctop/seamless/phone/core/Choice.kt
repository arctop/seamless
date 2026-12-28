package com.arctop.seamless.phone.core

/** What the server answers when a decision begins: one ticket for one signature. */
class Ticket(
    val ticket: String,
    val challenge: ByteArray,
    /** The values the server binds. The phone computes the ones it can and compares; it copies none of those. */
    val bind: Map<String, String>,
)

/**
 * One decision as the owner made it on the screen, and the only way to the message that says so.
 *
 * It is made from what was drawn: the items, an access request's facts, the entries. Everything is checked against
 * [Decisions] before a ticket is asked for, and the ticket's answer against what was shown before anything is signed.
 * Either fails with [Refused].
 *
 * @param items one item, or for proposed tasks up to [Decisions.APPROVALS_MAX] in the order of their ids.
 * @param params what the owner chose or wrote, exactly the row's members.
 * @param facts an access request's facts, when it is approved.
 * @param entries the entries that were drawn, among them every one that `params` names.
 */
class Choice(
    val items: List<Item>,
    val decision: String,
    val params: Map<String, Json> = emptyMap(),
    private val facts: Facts? = null,
    private val entries: List<Entry> = emptyList(),
) {
    private val item: Item = items.firstOrNull() ?: refuse("on nothing")
    private val row: Decisions.Row = Decisions.row(item.kind, decision) ?: refuse("one this app does not know")

    /** What the phone binds by itself, by the member's name. */
    private val own: Map<String, String>

    init {
        if (row.phone != Decisions.Phone.SIGNS) refuse("one that only the console's page takes")
        val most = if (item.kind == "step-approval") Decisions.APPROVALS_MAX else 1
        if (items.size > most) refuse("on more than $most of its kind")
        if (items.any { it.kind != item.kind }) refuse("on items of more than one kind")
        if (!ascending(items.map { it.id })) refuse("on items that are not in the order of their ids")
        if (items.any { !it.offers(decision) }) refuse("one the item does not offer")
        checkParams()
        // Another phone's pairing enrolls an approver key: that is the terminal's to decide, whatever an item offers.
        if (item.kind == "device-pairing" && device() !in setOf("relay", "key")) refuse("on a device no phone pairs")
        own = row.bind.filter { it.from == Decisions.From.PHONE }.associate { it.name to compute(it.name) }
    }

    private fun checkParams() {
        if (params.keys != row.params.map { it.name }.toSet()) refuse("with other choices than it takes")
        for (param in row.params) {
            when (param.kind) {
                Decisions.Kind.TEXT -> text(param.name)
                Decisions.Kind.LIST -> list(param.name)
            }
        }
        if (item.kind == "access" && decision == "approve") {
            val shown = facts ?: refuse("without the request's facts")
            if (!shown.areOf(item)) refuse("with the facts of another request")
            if (text("access") !in shown.offeredAccess) refuse("with an access the request does not offer")
            // A move that opens no lock is for good: it has no time to choose, and the server takes "session" alone.
            if (shown.kind == "move" && !shown.locked && text("duration") != "session") refuse("with a time for a move that is for good")
        }
        if ("release" in params && text("release") !in setOf("yes", "no")) refuse("with a flag that is no flag")
        if ("through" in params && !TIME.matches(text("through"))) refuse("with a time in another form")
        if ("entries" in params) {
            val named = list("entries")
            if (named.size !in 1..Decisions.ENTRIES_MAX) refuse("on none or too many of the entries")
            if (!ascending(named)) refuse("on entries that are not in the order of their ids")
        }
    }

    private fun text(name: String): String =
        (params.getValue(name) as? Json.Text ?: refuse("with a choice that is no text")).value

    private fun list(name: String): List<String> =
        (params.getValue(name) as? Json.Arr ?: refuse("with a choice that is no list")).values
            .map { (it as? Json.Text ?: refuse("with a list of something else than texts")).value }

    private fun device(): String = item.line("device")?.value.orEmpty()

    private fun compute(name: String): String = when (name) {
        "facts" -> checkNotNull(facts).hash.text
        "mark" -> item.mark
        "batch" -> Hash.batch(
            items.map { it.thing to Hash.parse(it.line("content_hash")?.value ?: refuse("on a task with no hash")) },
        ).text
        "fingerprint" ->
            Fingerprint.parse(item.line("fingerprint")?.value ?: refuse("on a key with no fingerprint")).text
        "in_place" -> if (item.line("in_place")?.value == "yes") "yes" else "no"
        "entries" -> Hash.sum(
            list("entries").flatMap { id ->
                val entry = entries.singleOrNull { it.id == id } ?: refuse("on an entry that was not shown")
                listOf(id, entry.sum.text)
            },
        ).text
        else -> error("no value for $name") // a row and this list are written together; the tests take every row
    }

    /**
     * The bytes the approver key signs, once the answer agrees with what was shown.
     *
     * @param device this phone's id, from its own storage and not from the answer.
     * @param credential the approver key's id, from there too.
     */
    fun message(answer: Ticket, device: String, credential: String): ByteArray {
        if (answer.bind.keys != row.bind.map { it.name }.toSet()) otherwise("it binds other members")
        for ((name, value) in own) {
            if (answer.bind.getValue(name) != value) otherwise("$name is not what was shown")
        }
        for (bind in row.bind) {
            if (bind.from == Decisions.From.ANSWER) checkStated(bind.name, answer.bind.getValue(bind.name))
        }
        return decisionMessage(
            bind = answer.bind,
            challenge = answer.challenge,
            credential = credential,
            decision = decision,
            device = device,
            items = items,
            params = params,
            ticket = answer.ticket,
        )
    }

    /**
     * What the approver key signs for this decision, once the answer agrees with what was shown: the bytes of
     * [message], under words this same choice writes. There is no other way from a decision to the key.
     */
    fun signing(answer: Ticket, device: String, credential: String): Signing {
        val (title, text) = words()
        return Signing(message(answer, device, credential), title, text)
    }

    /**
     * The words of the prompt. They are made from the item's kind, its project and title, the request's facts and the
     * owner's own choices; never from anybody's own words (a reason, a question, a body), which could be written to
     * say anything. The system draws them its own way: handed values are written out, and stand in no run of their own.
     */
    private fun words(): Pair<String, String> {
        fun plain(text: String) = reveal(text).text
        fun param(name: String) = (params[name] as? Json.Text)?.value.orEmpty()
        val label = Wording.act(item.kind, decision, ::plain)
        return when {
            facts != null && decision == "approve" -> Pair(
                "Approve: " + Wording.asks(facts, ::plain),
                listOf(Wording.access(param("access"), ::plain), Wording.duration(param("duration"), ::plain), plain(facts.session))
                    .filter { it.isNotEmpty() }.joinToString(", "),
            )
            facts != null -> Pair("$label: " + Wording.asks(facts, ::plain), plain(facts.session))
            items.size > 1 -> Pair("Approve ${items.size} proposed tasks", plain(item.project))
            item.kind == "proposals" -> {
                val count = (params["entries"] as? Json.Arr)?.values?.size ?: 0
                Pair("$label $count ${if (count == 1) "proposal" else "proposals"}", "The review of proposals")
            }
            item.kind == "board-conversation" -> talk(label, param("counterpart"), param("duration"), param("release"))
            else -> Pair(
                label,
                listOf(Wording.kinds[item.kind] ?: plain(item.kind), plain(item.project), plain(item.title))
                    .filter { it.isNotEmpty() }.joinToString(", "),
            )
        }
    }

    /**
     * The words over a board conversation: everything its signature decides, what matters most first, since the system
     * gives a prompt a few lines. The projects, how long, whether content may cross, and then the two sessions. All of it
     * is signed: the choices are members of the message, and the rest is in the item whose hash is one. The session it is
     * opened with is signed by its id. It has a name here only when the item itself gives it one: the names of the
     * server's live list are not signed, and stay on the screen.
     */
    private fun talk(label: String, counterpart: String, duration: String, release: String): Pair<String, String> {
        fun line(name: String) = item.line(name)?.value.orEmpty()
        fun plain(text: String) = reveal(text).text
        val projects = brief(item.project) + " with " + line("requester_home").let { if (it.isEmpty()) "the global scope" else brief(it) }
        val asker = brief(item.asker.name.ifEmpty { "session " + item.asker.session })
        if (decision != "open") return Pair("$label a conversation", "$projects, asked for by $asker")
        val named = if (counterpart == line("suggested")) line("suggested_name") else ""
        val other = brief(named.ifEmpty { "session $counterpart" })
        return Pair(
            "$label a conversation",
            "$projects, ${Wording.duration(duration, ::plain)}, ${Wording.crossing(release)}, between $asker and $other",
        )
    }

    /** What the server alone knows is held to its form, and a device's key to the fingerprint on the screen. */
    private fun checkStated(name: String, value: String) {
        when (name) {
            "challenge" -> if (Base64Url.decode(value).size != 32) otherwise("the request's challenge is not 32 bytes")
            "open" -> Hash.parse(value)
            "key" -> {
                if (value.isEmpty() != (device() == "key")) otherwise("only a key device has no key")
                if (value.isNotEmpty() && Fingerprint.of(Hash.parse(value)).text != own["fingerprint"]) {
                    otherwise("the key is not the one whose fingerprint was shown")
                }
            }
            else -> error("no form for $name")
        }
    }

    private companion object {
        val TIME = Regex("""\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{9}Z""")

        fun ascending(ids: List<String>): Boolean = ids.zipWithNext().all { (a, b) -> a < b }

        fun refuse(why: String): Nothing = throw Refused(Fault.DECISION, "a decision $why")

        fun otherwise(why: String): Nothing = throw Refused(Fault.ANSWER, "the answer to a decision: $why")
    }
}
