package com.arctop.seamless.phone.core

/**
 * What this app does with each decision, and the members its message has.
 *
 * This is compiled in and never taken from an answer: a server cannot talk a phone into signing a decision that is not
 * here. A test holds it to the server's own table (`decisions.json`).
 */
object Decisions {
    /** The most proposed tasks one signature approves. */
    const val APPROVALS_MAX: Int = 200

    /** The most entries of the review one signature decides. */
    const val ENTRIES_MAX: Int = 50

    enum class Phone {
        /** The approver key signs it. */
        SIGNS,

        /** Only the console's own page decides it, in the browser. */
        PAGE,
    }

    enum class Kind { TEXT, LIST }

    /** Something the owner chose or wrote. */
    data class Param(val name: String, val kind: Kind = Kind.TEXT)

    enum class From {
        /** The phone computes it from what it showed, and stops when the answer says otherwise. */
        PHONE,

        /** The server alone knows it. */
        ANSWER,
    }

    /** Something the decision is bound to beside the item's hash. */
    data class Bind(val name: String, val from: From)

    data class Row(
        val kind: String,
        val decision: String,
        val phone: Phone = Phone.SIGNS,
        val params: List<Param> = emptyList(),
        val bind: List<Bind> = emptyList(),
    )

    private val entries = Param("entries", Kind.LIST)

    val rows: List<Row> = listOf(
        Row(
            "access", "approve",
            params = listOf(Param("access"), Param("duration")),
            bind = listOf(Bind("challenge", From.ANSWER), Bind("facts", From.PHONE)),
        ),
        Row("access", "deny", bind = listOf(Bind("challenge", From.ANSWER))),
        Row("held", "release"),
        Row("held", "discard"),
        Row("lock-declarations", "approve"),
        Row("lock-declarations", "discard"),
        Row("gates", "clear", params = listOf(Param("note")), bind = listOf(Bind("mark", From.PHONE))),
        Row("step-approval", "approve", bind = listOf(Bind("batch", From.PHONE))),
        Row("warrant-signature", "sign", phone = Phone.PAGE),
        Row("warrant-signature", "decline"),
        Row("plan-approval", "approve"),
        Row("claims-lapsed", "release"),
        Row("claims-unclaimed", "release"),
        Row(
            "board-conversation", "open",
            params = listOf(Param("counterpart"), Param("duration"), Param("release")),
            bind = listOf(Bind("open", From.ANSWER)),
        ),
        Row("board-conversation", "deny"),
        Row(
            "device-pairing", "approve",
            bind = listOf(Bind("fingerprint", From.PHONE), Bind("in_place", From.PHONE), Bind("key", From.ANSWER)),
        ),
        Row("device-pairing", "deny"),
        Row("mishaps", "mark-reviewed", params = listOf(Param("through"))),
        Row("proposals", "apply", params = listOf(entries), bind = listOf(Bind("entries", From.PHONE))),
        Row("proposals", "dismiss", params = listOf(entries), bind = listOf(Bind("entries", From.PHONE))),
    )

    /** The row of a decision, or null for one this app does not know and so does not offer. */
    fun row(kind: String, decision: String): Row? = rows.find { it.kind == kind && it.decision == decision }
}
