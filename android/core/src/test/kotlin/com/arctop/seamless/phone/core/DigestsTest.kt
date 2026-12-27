package com.arctop.seamless.phone.core

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Test

class DigestsTest {
    private fun str(text: String): Json = Json.Text(text)

    @Test
    fun encodesAsRfc8785Does() {
        // The names of RFC 8785, section 3.2.3: in the order of their UTF-16 code units, not of their code points.
        val names = listOf("\u20ac", "\r", "\ufb33", "1", "\ud83d\ude00", "\u0080", "\u00f6")
        assertEquals(
            "{\"\\r\":\"\",\"1\":\"\",\"\u0080\":\"\",\"\u00f6\":\"\",\"\u20ac\":\"\"," +
                "\"\ud83d\ude00\":\"\",\"\ufb33\":\"\"}",
            canonical(Json.Obj(names.associateWith { str("") })),
        )
        assertEquals(
            "\"\\u0000\\u0007\\b\\t\\n\\u000b\\f\\r\\u000e\\u001f \\\"\\\\/\u007f\u0080\u2028\"",
            canonical(str("\u0000\u0007\b\t\n\u000b\u000c\r\u000e\u001f \"\\/\u007f\u0080\u2028")),
        )
        val nested = listOf(Json.Arr(emptyList()), Json.Obj(emptyMap()), Json.Arr(listOf(str("a"), str("b"))))
        assertEquals("[[],{},[\"a\",\"b\"]]", canonical(Json.Arr(nested)))
    }

    @Test
    fun aMessageHoldsNoNumberNoFlagAndNoHalfCharacter() {
        for (value in listOf(Json.Num("1"), Json.Bool(true), Json.Null)) {
            val holds = Json.Obj(mapOf("a" to Json.Arr(listOf(value))))
            assertEquals(Fault.TYPE, refused("$value") { canonical(holds) }.fault)
        }
        for (name in listOf("\ud83d", "\ude00", "\ude00\ud83d", "a\ud83db", "\ud83d\ud83d\ude00")) {
            val message = UnlockMessage("device", "credential", name, "unlock", ByteArray(32))
            assertEquals(Fault.SURROGATE, refused("half a pair") { message.bytes() }.fault)
            assertEquals(Fault.SURROGATE, refused("half a pair") { Hash.sum(listOf(name)) }.fault)
        }
        assertArrayEquals("\ud83d\ude00".toByteArray(), "\ud83d\ude00".utf8())
    }

    @Test
    fun base64urlHasOneSpelling() {
        for (size in 0..66) {
            val bytes = ByteArray(size) { (it * 37 + 251).toByte() }
            assertArrayEquals(bytes, Base64Url.decode(Base64Url.encode(bytes)))
        }
        assertEquals("-_8", Base64Url.encode(byteArrayOf(-5, -1)))
        // Padding, the other alphabet, bits left over, a length no bytes have, whitespace.
        for (text in listOf("-_8=", "+/8", "-_9", "-", "-_8-_", "-_ 8", "-_8\n", " ", "=")) {
            assertEquals(text, Fault.VALUE, refused("`$text`") { Base64Url.decode(text) }.fault)
        }
    }

    @Test
    fun hashesFingerprintsAndKeysHaveOneForm() {
        val hex = "0123456789abcdef".repeat(4)
        assertEquals("sha256:$hex", Hash.parse("sha256:$hex").text)
        assertEquals(hex, Hash.parse("sha256:$hex").digest.joinToString("") { "%02x".format(it) })
        val noHash = listOf(
            "", hex, "sha256:", "sha256:" + hex.uppercase(), "sha256:${hex}0", "sha256:" + hex.drop(1), "SHA256:$hex",
            "sha256:$hex ",
        )
        for (text in noHash) {
            assertEquals(text, Fault.VALUE, refused("`$text`") { Hash.parse(text) }.fault)
        }
        assertEquals(hex, Leaf.parse(hex).text)
        for (text in listOf("", "sha256:$hex", hex.uppercase(), hex + "0")) {
            assertEquals(text, Fault.VALUE, refused("`$text`") { Leaf.parse(text) }.fault)
        }
        assertEquals("5F8V-P324-N2BW-62KT", Fingerprint.parse("5F8V-P324-N2BW-62KT").text)
        val noFingerprint = listOf(
            "", "5F8VP324N2BW62KT", "5f8v-p324-n2bw-62kt", "5F8V-P324-N2BW-62KU", "5F8V-P324-N2BW-62K",
            "5F8V-P324-N2BW-62KT-", "5F8V-P324-N2BW 62KT",
        )
        for (text in noFingerprint) {
            assertEquals(text, Fault.VALUE, refused("`$text`") { Fingerprint.parse(text) }.fault)
        }
        val point = ByteArray(65).also { it[0] = 4 }
        val spki = PublicKey.ofPoint(point).spki
        assertArrayEquals(point, PublicKey.ofSpki(spki).point)
        for (bad in listOf(ByteArray(0), ByteArray(65), point.copyOf(64), point.copyOf(66))) {
            assertEquals(Fault.VALUE, refused("a point of ${bad.size}") { PublicKey.ofPoint(bad) }.fault)
        }
        // Another curve's identifier, a compressed point, one byte more.
        val changed = listOf(22, 26).map { at -> spki.copyOf().also { it[at] = (it[at] + 1).toByte() } }
        for (bad in changed + listOf(spki + 0, spki.copyOf(90))) {
            assertEquals(Fault.VALUE, refused("a key of ${bad.size}") { PublicKey.ofSpki(bad) }.fault)
        }
    }
}
