package com.arctop.seamless.phone.core

/**
 * The one encoder a phone needs: the RFC 8785 form of strings, lists and objects.
 *
 * Members stand in the order of their names' UTF-16 code units, which is how Kotlin compares strings. Only `"`, `\`
 * and the characters below U+0020 are escaped. A signed message holds no number, no boolean and no null, so there is
 * no way to write one, and nothing for two encoders to disagree about.
 */
internal fun canonical(value: Json): String = buildString { write(value) }

private fun StringBuilder.write(value: Json) {
    when (value) {
        is Json.Text -> quote(value.value)
        is Json.Arr -> {
            append('[')
            value.values.forEachIndexed { i, one ->
                if (i > 0) append(',')
                write(one)
            }
            append(']')
        }
        is Json.Obj -> {
            append('{')
            value.members.keys.sorted().forEachIndexed { i, name ->
                if (i > 0) append(',')
                quote(name)
                append(':')
                write(value.members.getValue(name))
            }
            append('}')
        }
        is Json.Num, is Json.Bool, Json.Null ->
            throw Refused(Fault.TYPE, "a signed message holds strings, lists and objects alone")
    }
}

internal fun StringBuilder.quote(text: String) {
    append('"')
    for (c in text) {
        when (c) {
            '"' -> append("\\\"")
            '\\' -> append("\\\\")
            '\b' -> append("\\b")
            '\t' -> append("\\t")
            '\n' -> append("\\n")
            '\u000c' -> append("\\f")
            '\r' -> append("\\r")
            in '\u0000'..'\u001f' -> append("\\u00").append(HEX[c.code shr 4]).append(HEX[c.code and 15])
            else -> append(c)
        }
    }
    append('"')
}

internal const val HEX = "0123456789abcdef"
