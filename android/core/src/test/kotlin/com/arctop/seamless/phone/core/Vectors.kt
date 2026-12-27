package com.arctop.seamless.phone.core

import java.io.File
import java.security.KeyFactory
import java.security.Signature
import java.security.spec.X509EncodedKeySpec
import org.junit.Assert.assertTrue
import org.junit.Assert.fail

/**
 * The server's own vectors, read where the server's tests write them: internal/phonemsg/testdata/vectors.
 *
 * Never a copy. A file that is missing, empty or without cases fails the test that asks for it: nothing is skipped.
 */
internal object Vectors {
    /** Every vector file. A new one is a test this client does not have yet, and [VectorsTest] says so. */
    val FILES = setOf(
        "decisions.json", "digests.json", "entries.json", "facts.json", "items.json", "keys.json", "messages.json",
        "pairing.json", "refuse.json",
    )

    /** The folder, as the build names it (core/build.gradle.kts). */
    val folder: File = File(checkNotNull(System.getProperty("seamless.vectors")) { "seamless.vectors names no folder" })

    fun file(name: String): Json.Obj {
        val file = File(folder, name)
        assertTrue("$file is no file", file.isFile)
        val bytes = file.readBytes()
        assertTrue("$name is not ASCII alone", bytes.all { it == '\n'.code.toByte() || it in 0x20..0x7e })
        return Json.parse(bytes) as Json.Obj
    }

    /** The cases of a list in a file, at least one. */
    fun cases(of: Json.Obj, name: String): List<Json.Obj> {
        val cases = of.at(name).list()
        if (cases.isEmpty()) fail("$name holds no case")
        return cases.map { it as Json.Obj }
    }

    fun cases(file: String): List<Json.Obj> = cases(file(file), "cases")
}

internal fun Json.at(name: String): Json =
    checkNotNull((this as Json.Obj).members[name]) { "the vector has no member $name" }

internal fun Json.list(): List<Json> = (this as Json.Arr).values

internal fun Json.text(): String = (this as Json.Text).value

internal fun Json.text(name: String): String = at(name).text()

internal fun Json.bytes(name: String): ByteArray = Base64Url.decode(text(name))

internal fun Json.texts(name: String): List<String> = at(name).list().map { it.text() }

/** Whether [signature] is this key's over [message], as the server checks it. A phone signs and never verifies. */
internal fun PublicKey.verifies(message: ByteArray, signature: ByteArray): Boolean {
    val key = KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(spki))
    return Signature.getInstance("SHA256withECDSA").run {
        initVerify(key)
        update(message)
        verify(signature)
    }
}

/** What [read] refuses. */
internal fun refused(what: String, read: () -> Unit): Refused {
    try {
        read()
    } catch (refusal: Refused) {
        return refusal
    }
    throw AssertionError("$what was not refused")
}
