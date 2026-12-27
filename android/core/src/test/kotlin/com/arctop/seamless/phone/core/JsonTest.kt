package com.arctop.seamless.phone.core

import java.nio.ByteBuffer
import java.nio.charset.CharacterCodingException
import java.nio.charset.CodingErrorAction
import org.junit.Assert.assertEquals
import org.junit.Test

/** What the vectors do not reach: the rest of RFC 8259, and every shape of UTF-8. */
class JsonTest {
    private fun parse(text: String): Json = Json.parse(text.toByteArray())

    @Test
    fun readsWhatJsonAllows() {
        assertEquals(Json.Null, parse(" \t\r\nnull\n"))
        assertEquals(Json.Arr(listOf(Json.Bool(true), Json.Bool(false))), parse("[true , false]"))
        assertEquals(Json.Arr(emptyList()), parse("[ ]"))
        assertEquals(Json.Obj(emptyMap()), parse("{ }"))
        for (number in listOf("0", "-0", "7", "-12", "0.93", "1e5", "1E+5", "2.50e-3", "1e-400")) {
            assertEquals(Json.Num(number), parse(number))
        }
        // Every escape there is, a pair among them; and a name spelled with one is the name.
        val escaped = Json.Text("\"\\/\b\u000c\n\r\t\u00e9\u2028\ud83d\ude00")
        assertEquals(escaped, parse(""""\"\\\/\b\f\n\r\t\u00E9\u2028\ud83D\uDE00""""))
        assertEquals(Json.Text("\ud83d\ude00\u007f\uffff"), parse("\"\ud83d\ude00\u007f\uffff\""))
        assertEquals(Json.Obj(mapOf("a" to Json.Num("1"))), parse("""{"\u0061":1}"""))
        // A member keeps to its own object: one name in two objects is no second member.
        parse("""{"a":{"a":1},"b":[{"a":1},{"a":2}]}""")
    }

    @Test
    fun refusesWhatJsonDoesNot() {
        val syntax = listOf(
            "", " ", "nul", "nullx", "True", "undefined", "NaN", "Infinity", "'a'", "01", "+1", ".5", "1.", "1.e2",
            "1e", "1e+", "-", "- 1", "0x10", "1 2", "[1,]", "[,1]", "[1 2]", "[", "]", "{", "{\"a\"}", "{\"a\":}",
            "{\"a\":1,}", "{,}", "{\"a\" 1}", "{a:1}", "{1:1}", "{\"a\":1", "\"", "\"a", "\"\\\"", "\"\\", "\"\\x41\"",
            "\"\\u12\"", "\"\\u12g4\"", "\"\\u-123\"", "\"\\U0041\"", "\"\n\"", "\"\u0000\"", "\"\u001f\"", "/**/1",
            "1//", "\ufeff1", "\u00a01", "\u000b1", "\ud83d\ude00", "\uffff",
        )
        for (text in syntax) assertEquals(text, Fault.SYNTAX, refused("`$text`") { parse(text) }.fault)

        val surrogate = listOf(
            "\"\\ud800\"", "\"\\udc00\"", "\"\\ud800\\ud800\"", "\"\\ud800a\"", "\"\\ud800\\n\"", "\"\\ud800\\u0041\"",
            "\"\\ude00\\ud83d\"", "{\"\\ud800\":1}",
        )
        for (text in surrogate) assertEquals(text, Fault.SURROGATE, refused(text) { parse(text) }.fault)

        assertEquals(Fault.DUPLICATE, refused("a second a") { parse("""[{"a":1,"b":2,"\u0061":1}]""") }.fault)
        assertEquals(Fault.DUPLICATE, refused("a second null") { parse("""{"a":null,"a":null}""") }.fault)
        assertEquals(Fault.NUMBER, refused("1e400") { parse("1e400") }.fault)
        assertEquals(Fault.NUMBER, refused("-1e400") { parse("[-1e400]") }.fault)
    }

    @Test
    fun nestsAsDeepAsTheServerAndNoDeeper() {
        fun nested(levels: Int) = "[".repeat(levels) + "]".repeat(levels)
        parse(nested(Json.MAX_DEPTH))
        assertEquals(Fault.DEPTH, refused("too deep") { parse(nested(Json.MAX_DEPTH + 1)) }.fault)
        assertEquals(Fault.DEPTH, refused("far too deep") { parse("{\"a\":".repeat(1_000_000)) }.fault)
    }

    /** Every byte, every pair, and every longer sequence at the edges of each range, against the platform's decoder. */
    @Test
    fun takesTheUtf8ThePlatformsStrictDecoderTakes() {
        val edges = listOf(0x00, 0x22, 0x7f, 0x80, 0x81, 0x8f, 0x90, 0x9f, 0xa0, 0xbf, 0xc0, 0xc2, 0xff)
        fun check(vararg bytes: Int) {
            val input = ByteArray(bytes.size) { bytes[it].toByte() }
            val theirs = try {
                Charsets.UTF_8.newDecoder().onMalformedInput(CodingErrorAction.REPORT)
                    .onUnmappableCharacter(CodingErrorAction.REPORT).decode(ByteBuffer.wrap(input)).toString()
            } catch (_: CharacterCodingException) {
                null
            }
            val ours = try {
                decodeUtf8(input)
            } catch (refusal: Refused) {
                assertEquals(Fault.UTF8, refusal.fault)
                null
            }
            assertEquals(bytes.joinToString(" ") { it.toString(16) }, theirs, ours)
        }
        for (a in 0..0xff) {
            check(a)
            for (b in 0..0xff) check(a, b)
        }
        for (a in 0xc0..0xff) for (b in edges) for (c in edges) {
            check(a, b, c)
            for (d in edges) {
                check(a, b, c, d)
                check(0x41, a, b, c, d)
            }
        }
    }

    @Test
    fun aRefusalNeverRepeatsWhatItRefuses() {
        for (text in listOf("""{"secret":1,"secret":2}""", """{"secret":1,}""", """{"v":1,"secret":1}""")) {
            for (read in listOf<(ByteArray) -> Any>(Json::parse, Item::read)) {
                val refusal = try {
                    read(text.toByteArray())
                    continue
                } catch (refusal: Refused) {
                    refusal
                }
                assertEquals(refusal.message, false, refusal.message.orEmpty().contains("secret"))
            }
        }
    }
}
