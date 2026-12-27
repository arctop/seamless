package com.arctop.seamless.phone.core

/**
 * One item that waits on the owner, from the bytes the server sealed.
 *
 * There is no other way to make one: [hash] is always the hash of the bytes the fields were read from. Draw what is
 * signed from this and, for an access request, from [Facts]; whatever else an answer says is not signed.
 */
class Item private constructor(
    /** The hash of the bytes as they were handed over: what a decision binds. */
    val hash: Hash,
    /** [kind], a colon and [thing]: what a decision names. */
    val id: String,
    val kind: String,
    val thing: String,
    /** The project, or empty when it belongs to none. */
    val project: String,
    val since: String,
    val title: String,
    /** A gate's mark; empty for every other kind. */
    val mark: String,
    val blocks: Boolean,
    val asker: Asker,
    val question: Line?,
    val evidence: List<Line>,
    val decisions: List<Offered>,
) {
    data class Asker(val session: String, val name: String, val account: String, val program: String)

    /** One line of evidence. */
    data class Line(
        val name: String,
        val value: String,
        val values: List<String>,
        val at: String,
        /** Somebody's own words, not the server's. */
        val words: Boolean,
        /** There is more than is shown. */
        val cut: Boolean,
        /** Hidden characters were dropped from what is shown. */
        val altered: Boolean,
        /** The sum over the whole stored text, where the line does not hold it as it is; else empty. */
        val sum: String,
    )

    /** A decision the item offers. What this app does with it is [Decisions]' to say, never the item's. */
    data class Offered(
        val name: String,
        val proof: String,
        val over: String,
        val also: String,
        val takes: List<String>,
    )

    fun offers(decision: String): Boolean = decisions.any { it.name == decision }

    /** The one line of this name, or null. Refused when there are two: they could say two things. */
    fun line(name: String): Line? {
        val lines = evidence.filter { it.name == name }
        if (lines.size > 1) throw Refused(Fault.VALUE, "an item: two lines are named $name")
        return lines.firstOrNull()
    }

    companion object {
        private val VERSION = Json.Num("1")
        private val MEMBERS = setOf(
            "asker", "blocks", "decisions", "evidence", "id", "kind", "mark", "project", "question", "since", "thing",
            "title", "v",
        )
        private val ASKER = setOf("account", "name", "program", "session")
        private val LINE = setOf("altered", "at", "cut", "name", "sum", "value", "values", "words")
        private val OFFERED = setOf("also", "name", "over", "proof", "takes")

        /** Reads one sealed item, whole or not at all (throws [Refused]). */
        fun read(bytes: ByteArray): Item {
            val form = Form(sealedObject(bytes), "an item", VERSION, MEMBERS)
            val asker = Form(form.value("asker"), "an item's asker", names = ASKER)
            val item = Item(
                hash = Hash.of(bytes),
                id = form.text("id"),
                kind = form.text("kind"),
                thing = form.text("thing"),
                project = form.text("project"),
                since = form.text("since"),
                title = form.text("title"),
                mark = form.text("mark"),
                blocks = form.bool("blocks"),
                asker = Asker(
                    session = asker.text("session"),
                    name = asker.text("name"),
                    account = asker.text("account"),
                    program = asker.text("program"),
                ),
                question = if (form.isEmpty("question")) null else line(form.value("question")),
                evidence = form.list("evidence").map(::line),
                decisions = form.list("decisions").map(::offered),
            )
            // A decision names the id; the screen shows the kind and the thing. They are one statement or none.
            if (item.id != "${item.kind}:${item.thing}") {
                throw Refused(Fault.VALUE, "an item: its id is not of its kind and thing")
            }
            return item
        }

        private fun line(value: Json): Line {
            val form = Form(value, "an item's line", names = LINE)
            return Line(
                name = form.text("name"),
                value = form.text("value"),
                values = form.texts("values"),
                at = form.text("at"),
                words = form.bool("words"),
                cut = form.bool("cut"),
                altered = form.bool("altered"),
                sum = form.text("sum"),
            )
        }

        private fun offered(value: Json): Offered {
            val form = Form(value, "an item's decision", names = OFFERED)
            return Offered(
                name = form.text("name"),
                proof = form.text("proof"),
                over = form.text("over"),
                also = form.text("also"),
                takes = form.texts("takes"),
            )
        }
    }
}
