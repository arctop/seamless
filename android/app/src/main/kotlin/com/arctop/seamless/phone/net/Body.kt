package com.arctop.seamless.phone.net

import com.arctop.seamless.phone.core.Json

/** A request's body: one JSON object of strings, in the order given. [version] adds the member `"v":1` in front. */
internal fun body(vararg members: Pair<String, String>, version: Boolean = false): ByteArray = buildString {
    append('{')
    if (version) append("\"v\":1")
    members.forEachIndexed { i, (name, value) ->
        if (i > 0 || version) append(',')
        quote(name)
        append(':')
        quote(value)
    }
    append('}')
}.toByteArray(Charsets.UTF_8)

private fun StringBuilder.quote(text: String) {
    append('"')
    for (c in text) {
        when {
            c == '"' -> append("\\\"")
            c == '\\' -> append("\\\\")
            c < ' ' || c.isSurrogate() || c == '\u007f' -> append("\\u").append(c.code.toString(16).padStart(4, '0'))
            else -> append(c)
        }
    }
    append('"')
}

/** An answer's body as one JSON object, read strictly (duplicate members, broken UTF-8 and stray bytes refuse it). */
internal class Members(bytes: ByteArray) {
    private val members: Map<String, Json> = (Json.parse(bytes) as? Json.Obj ?: throw Malformed("the answer is no JSON object")).members

    /** The names it has. */
    val names: Set<String> get() = members.keys

    /** A member that is a string, or null when it is absent or something else. */
    fun text(name: String): String? = (members[name] as? Json.Text)?.value

    /** A member that is a list of numbers, each as it was written; null when it is absent or something else. */
    fun numbers(name: String): List<String>? =
        (members[name] as? Json.Arr)?.values?.map { (it as? Json.Num)?.literal ?: return null }

    /** The member, which must be there and a string of at most [longest] characters. */
    fun need(name: String, longest: Int = 512): String =
        text(name)?.takeIf { it.length <= longest } ?: throw Malformed("the answer has no usable member $name")

    companion object {
        /** The answer's members when it is one JSON object; null for anything else, as a refusal's body may be. */
        fun orNull(bytes: ByteArray): Members? = try {
            Members(bytes)
        } catch (_: Exception) {
            null
        }
    }
}
