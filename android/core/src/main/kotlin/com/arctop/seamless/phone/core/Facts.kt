package com.arctop.seamless.phone.core

/**
 * What the server found out about one access request, from the bytes a decision binds the hash of.
 *
 * Draw the access from here, never from the item: the item says what the agent asked for, this what an approval opens.
 */
class Facts private constructor(
    /** The hash of the bytes as they were handed over. */
    val hash: Hash,
    /** The access an approval opens, unless [accessChoices] offers others. */
    val access: String,
    /** When there are any, the owner chooses one, and nothing is chosen for them. */
    val accessChoices: List<String>,
    val account: String,
    val agent: String,
    val askedAccess: String,
    val carry: Carry?,
    val cwd: String,
    val digest: String,
    val expiresAt: String,
    /** The project a grant or a move is from. Empty for a move out of the global scope. */
    val from: String,
    val id: String,
    val isolation: String,
    /** `request`, `refresh`, `grant` or `move`. */
    val kind: String,
    /**
     * A grant or a move opens the project's lock as well. False for a lock's own request, which is nothing but the
     * lock: never draw that as "not locked".
     */
    val locked: Boolean,
    val model: String,
    val pid: String,
    val program: String,
    val project: String,
    val readWrite: String,
    /** The requester's own words. */
    val reason: String,
    val repo: String,
    val requestedAt: String,
    val session: String,
    val sessionId: String,
    val shortId: String,
    val uid: String,
    val warnings: List<Warning>,
) {
    /** What the request says the session holds already. */
    data class Carry(
        /** The home project; empty is the global scope. */
        val home: String,
        val holds: List<String>,
        val writeTo: List<String>,
    )

    /** Show [text], and decide by [code] alone: the text may be worded anew at any time. */
    data class Warning(val code: String, val text: String)

    /** What the owner may choose between: [accessChoices], or [access] alone. */
    val offeredAccess: List<String> get() = accessChoices.ifEmpty { listOf(access) }

    /** Whether these are the facts of this item. */
    fun areOf(item: Item): Boolean = id == item.thing && project == item.project

    companion object {
        private val VERSION = Json.Text("1")
        private val MEMBERS = setOf(
            "access", "access_choices", "account", "agent", "asked_access", "carry", "cwd", "digest", "expires_at",
            "from", "id", "isolation", "kind", "locked", "model", "pid", "program", "project", "read_write", "reason",
            "repo", "requested_at", "session", "session_id", "short_id", "uid", "v", "warnings",
        )
        private val CARRY = setOf("holds", "home", "write_to")
        private val WARNING = setOf("code", "text")

        /** Reads one request's facts, whole or not at all (throws [Refused]). */
        fun read(bytes: ByteArray): Facts {
            val form = Form(sealedObject(bytes), "a request's facts", VERSION, MEMBERS)
            return Facts(
                hash = Hash.of(bytes),
                access = form.text("access"),
                accessChoices = form.texts("access_choices"),
                account = form.text("account"),
                agent = form.text("agent"),
                askedAccess = form.text("asked_access"),
                carry = if (form.isEmpty("carry")) null else carry(form.value("carry")),
                cwd = form.text("cwd"),
                digest = form.text("digest"),
                expiresAt = form.text("expires_at"),
                from = form.text("from"),
                id = form.text("id"),
                isolation = form.text("isolation"),
                kind = form.text("kind"),
                locked = form.yes("locked"),
                model = form.text("model"),
                pid = form.text("pid"),
                program = form.text("program"),
                project = form.text("project"),
                readWrite = form.text("read_write"),
                reason = form.text("reason"),
                repo = form.text("repo"),
                requestedAt = form.text("requested_at"),
                session = form.text("session"),
                sessionId = form.text("session_id"),
                shortId = form.text("short_id"),
                uid = form.text("uid"),
                warnings = form.list("warnings").map(::warning),
            )
        }

        private fun carry(value: Json): Carry {
            val form = Form(value, "what a request carries", names = CARRY)
            return Carry(home = form.text("home"), holds = form.texts("holds"), writeTo = form.texts("write_to"))
        }

        private fun warning(value: Json): Warning {
            val form = Form(value, "a request's warning", names = WARNING)
            return Warning(code = form.text("code"), text = form.text("text"))
        }
    }
}
