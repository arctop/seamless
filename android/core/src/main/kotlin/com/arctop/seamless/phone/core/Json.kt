package com.arctop.seamless.phone.core

/**
 * A JSON value, read strictly.
 *
 * The platform's parsers keep one of two members of a name, repair broken UTF-8, or let a comment through. What the
 * owner reads and what the server checks would then be two things, so none of them is used here.
 */
sealed interface Json {
    data class Text(val value: String) : Json

    /** A number as it was written: nothing here counts with one. */
    data class Num(val literal: String) : Json

    data class Bool(val value: Boolean) : Json

    data object Null : Json

    data class Arr(val values: List<Json>) : Json

    /** An object, its members in the order they were written. */
    data class Obj(val members: Map<String, Json>) : Json

    companion object {
        /** The deepest nesting that is read: the server's own bound (jcs.MaxDepth). */
        const val MAX_DEPTH: Int = 1000

        /**
         * Reads one JSON value (RFC 8259), with whitespace around it as that allows.
         *
         * Refused: invalid UTF-8, a byte order mark, a lone surrogate, a second member of one name (also one spelled
         * with an escape), a number outside the double range, more than [MAX_DEPTH] levels, anything after the value.
         */
        fun parse(bytes: ByteArray): Json = Parser(decodeUtf8(bytes)).document()
    }
}

private class Parser(private val text: String) {
    private var at = 0

    fun document(): Json {
        space()
        val value = value(0)
        space()
        if (at != text.length) syntax("nothing after the value")
        return value
    }

    private fun syntax(want: String): Nothing = throw Refused(Fault.SYNTAX, "at character $at: want $want")

    /** The character here, or one no JSON has when the text has ended. */
    private fun peek(): Char = if (at < text.length) text[at] else '\uffff'

    private fun space() {
        while (peek() == ' ' || peek() == '\t' || peek() == '\n' || peek() == '\r') at++
    }

    private fun value(depth: Int): Json = when (peek()) {
        '{' -> obj(depth + 1)
        '[' -> arr(depth + 1)
        '"' -> Json.Text(string())
        '-', in '0'..'9' -> number()
        't' -> word("true", Json.Bool(true))
        'f' -> word("false", Json.Bool(false))
        'n' -> word("null", Json.Null)
        else -> syntax("a value")
    }

    private fun word(word: String, value: Json): Json {
        if (!text.startsWith(word, at)) syntax("a value")
        at += word.length
        return value
    }

    private fun deeper(depth: Int) {
        if (depth > Json.MAX_DEPTH) throw Refused(Fault.DEPTH, "at character $at: more than ${Json.MAX_DEPTH} levels")
        at++
        space()
    }

    private fun obj(depth: Int): Json {
        deeper(depth)
        val members = LinkedHashMap<String, Json>()
        if (peek() == '}') {
            at++
            return Json.Obj(members)
        }
        while (true) {
            space()
            if (peek() != '"') syntax("a member's name")
            val from = at
            val name = string()
            space()
            if (peek() != ':') syntax("a colon")
            at++
            space()
            val value = value(depth)
            if (members.put(name, value) != null) {
                throw Refused(Fault.DUPLICATE, "at character $from: a second member of one name")
            }
            space()
            when (peek()) {
                ',' -> at++
                '}' -> {
                    at++
                    return Json.Obj(members)
                }
                else -> syntax("a comma or the end of the object")
            }
        }
    }

    private fun arr(depth: Int): Json {
        deeper(depth)
        val values = ArrayList<Json>()
        if (peek() == ']') {
            at++
            return Json.Arr(values)
        }
        while (true) {
            space()
            values += value(depth)
            space()
            when (peek()) {
                ',' -> at++
                ']' -> {
                    at++
                    return Json.Arr(values)
                }
                else -> syntax("a comma or the end of the list")
            }
        }
    }

    private fun digits() {
        if (peek() !in '0'..'9') syntax("a digit")
        while (peek() in '0'..'9') at++
    }

    private fun number(): Json {
        val from = at
        if (peek() == '-') at++
        if (peek() == '0') at++ else digits()
        if (peek() == '.') {
            at++
            digits()
        }
        if (peek() == 'e' || peek() == 'E') {
            at++
            if (peek() == '+' || peek() == '-') at++
            digits()
        }
        val literal = text.substring(from, at)
        if (literal.toDouble().isInfinite()) {
            throw Refused(Fault.NUMBER, "at character $from: a number outside the double range")
        }
        return Json.Num(literal)
    }

    private fun string(): String {
        at++
        val out = StringBuilder()
        while (true) {
            if (at >= text.length) syntax("the end of a string")
            val c = text[at]
            when {
                c == '"' -> {
                    at++
                    return out.toString()
                }
                c == '\\' -> escape(out)
                c < ' ' -> syntax("a control character to be escaped")
                else -> {
                    out.append(c)
                    at++
                }
            }
        }
    }

    private fun escape(out: StringBuilder) {
        val from = at
        at++
        val c = peek()
        at++
        when (c) {
            '"', '\\', '/' -> out.append(c)
            'b' -> out.append('\b')
            'f' -> out.append('\u000c')
            'n' -> out.append('\n')
            'r' -> out.append('\r')
            't' -> out.append('\t')
            'u' -> {
                val unit = unit()
                out.append(unit)
                if (!unit.isSurrogate()) return
                // An escaped half is a character only with the other half, escaped, right after it.
                if (unit.isLowSurrogate() || !text.startsWith("\\u", at)) lone(from)
                at += 2
                val low = unit()
                if (!low.isLowSurrogate()) lone(from)
                out.append(low)
            }
            else -> {
                at = from
                syntax("an escape JSON has")
            }
        }
    }

    private fun lone(from: Int): Nothing =
        throw Refused(Fault.SURROGATE, "at character $from: an escape of half a surrogate pair")

    /** Four hex digits, as the UTF-16 code unit they name. */
    private fun unit(): Char {
        var unit = 0
        repeat(4) {
            val digit = when (val c = peek()) {
                in '0'..'9' -> c - '0'
                in 'a'..'f' -> c - 'a' + 10
                in 'A'..'F' -> c - 'A' + 10
                else -> syntax("four hex digits")
            }
            unit = unit * 16 + digit
            at++
        }
        return unit.toChar()
    }
}
