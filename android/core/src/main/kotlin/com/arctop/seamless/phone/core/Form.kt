package com.arctop.seamless.phone.core

/**
 * One object of a known form: it has exactly [names], or it is refused.
 *
 * [version] is what the member `v` must be, in a form that has one. It is looked at first, so that a newer form is
 * told from a broken one.
 */
internal class Form(value: Json, private val what: String, version: Json? = null, names: Set<String>) {
    private val members: Map<String, Json> = (value as? Json.Obj ?: refuse(Fault.TYPE, "want an object")).members

    init {
        if (version != null) {
            val v = members["v"] ?: refuse(Fault.MISSING_MEMBER, "it names no version")
            if (v != version) refuse(Fault.VERSION, "a version this app does not know")
        }
        if (members.keys.any { it !in names }) refuse(Fault.UNKNOWN_MEMBER, "a member this app does not know")
        names.find { it !in members }?.let { refuse(Fault.MISSING_MEMBER, "no member $it") }
    }

    private fun refuse(fault: Fault, why: String): Nothing = throw Refused(fault, "$what: $why")

    fun value(name: String): Json = members.getValue(name)

    fun text(name: String): String =
        (value(name) as? Json.Text ?: refuse(Fault.TYPE, "$name is no string")).value

    fun bool(name: String): Boolean =
        (value(name) as? Json.Bool ?: refuse(Fault.TYPE, "$name is no boolean")).value

    fun list(name: String): List<Json> =
        (value(name) as? Json.Arr ?: refuse(Fault.TYPE, "$name is no list")).values

    fun texts(name: String): List<String> =
        list(name).map { (it as? Json.Text ?: refuse(Fault.TYPE, "$name holds something else than strings")).value }

    /** A flag as the facts write one. */
    fun yes(name: String): Boolean = when (text(name)) {
        "yes" -> true
        "no" -> false
        else -> refuse(Fault.VALUE, "$name is neither yes nor no")
    }

    /** Whether the member is `{}`: how a form says that there is nothing to say. */
    fun isEmpty(name: String): Boolean = value(name) == Json.Obj(emptyMap())
}

/** What sealed bytes hold: one object and nothing around it, whitespace included. */
internal fun sealedObject(bytes: ByteArray): Json {
    val value = Json.parse(bytes)
    if (value !is Json.Obj) throw Refused(Fault.TYPE, "want an object")
    if (bytes.first() != '{'.code.toByte() || bytes.last() != '}'.code.toByte()) {
        throw Refused(Fault.SYNTAX, "something stands around the object")
    }
    return value
}
