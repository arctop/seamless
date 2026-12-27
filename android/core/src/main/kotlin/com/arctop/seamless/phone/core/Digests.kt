package com.arctop.seamless.phone.core

import java.security.MessageDigest
import java.util.Base64

/** Binary values as JSON holds them: base64url without padding, and one way to write each. */
object Base64Url {
    fun encode(bytes: ByteArray): String = Base64.getUrlEncoder().withoutPadding().encodeToString(bytes)

    /** The bytes [text] stands for. Refused: padding, another alphabet, and bits left over that are not zero. */
    fun decode(text: String): ByteArray {
        val bytes = try {
            Base64.getUrlDecoder().decode(text)
        } catch (_: IllegalArgumentException) {
            throw Refused(Fault.VALUE, "not base64url")
        }
        // The platform's decoder takes padding and stray bits. Only the one right spelling encodes back to itself.
        if (encode(bytes) != text) throw Refused(Fault.VALUE, "not base64url without padding")
        return bytes
    }
}

internal fun sha256(bytes: ByteArray): ByteArray = MessageDigest.getInstance("SHA-256").digest(bytes)

private fun hex(bytes: ByteArray): String = buildString(bytes.size * 2) {
    for (b in bytes) append(HEX[b.toInt() shr 4 and 15]).append(HEX[b.toInt() and 15])
}

private fun isDigest(text: String): Boolean = text.length == 64 && text.all { it in HEX }

/** A SHA-256 as the messages write it: `sha256:` and 64 lowercase hex digits. */
@JvmInline
value class Hash private constructor(val text: String) {
    /** The 32 bytes. */
    val digest: ByteArray
        get() = ByteArray(32) { i ->
            val at = PREFIX.length + 2 * i
            (HEX.indexOf(text[at]) * 16 + HEX.indexOf(text[at + 1])).toByte()
        }

    override fun toString(): String = text

    companion object {
        private const val PREFIX = "sha256:"

        /** The hash of these very bytes: hash what was handed over, never a copy written again. */
        fun of(bytes: ByteArray): Hash = Hash(PREFIX + hex(sha256(bytes)))

        fun parse(text: String): Hash {
            if (!text.startsWith(PREFIX) || !isDigest(text.substring(PREFIX.length))) {
                throw Refused(Fault.VALUE, "not a sha256 hash")
            }
            return Hash(text)
        }

        /** The sum over texts: each one's length in bytes, a colon, and the text, so that no two lists run together. */
        fun sum(members: List<String>): Hash {
            val digest = MessageDigest.getInstance("SHA-256")
            for (member in members) {
                val bytes = member.utf8()
                digest.update("${bytes.size}:".toByteArray(Charsets.US_ASCII))
                digest.update(bytes)
            }
            return Hash(PREFIX + hex(digest.digest()))
        }

        /**
         * The hash an approval of proposed tasks binds, over each task's id and content hash in the order given.
         *
         * `"v":1` is the one place where a phone writes a number.
         */
        fun batch(tasks: List<Pair<String, Hash>>): Hash = of(batchBytes(tasks).utf8())

        internal fun batchBytes(tasks: List<Pair<String, Hash>>): String = buildString {
            append("{\"tasks\":[")
            tasks.forEachIndexed { i, (id, hash) ->
                if (i > 0) append(',')
                append("{\"hash\":")
                quote(hash.text)
                append(",\"id\":")
                quote(id)
                append('}')
            }
            append("],\"v\":1}")
        }
    }
}

/** A server certificate's fingerprint: the bare 64 hex digits of the SHA-256 of its DER form. */
@JvmInline
value class Leaf private constructor(val text: String) {
    override fun toString(): String = text

    companion object {
        fun of(der: ByteArray): Leaf = Leaf(hex(sha256(der)))

        fun parse(text: String): Leaf {
            if (!isDigest(text)) throw Refused(Fault.VALUE, "not a certificate's fingerprint")
            return Leaf(text)
        }
    }
}

/**
 * A key's fingerprint as both ends show it: the first 80 bits of a SHA-256, 16 symbols of Crockford's base32 in four
 * groups.
 */
@JvmInline
value class Fingerprint private constructor(val text: String) {
    override fun toString(): String = text

    companion object {
        private const val SYMBOLS = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

        fun of(hash: Hash): Fingerprint {
            val digest = hash.digest
            return Fingerprint(
                buildString {
                    for (i in 0 until 16) {
                        if (i > 0 && i % 4 == 0) append('-')
                        var symbol = 0
                        for (bit in 5 * i until 5 * i + 5) {
                            symbol = symbol * 2 + (digest[bit / 8].toInt() shr (7 - bit % 8) and 1)
                        }
                        append(SYMBOLS[symbol])
                    }
                },
            )
        }

        fun parse(text: String): Fingerprint {
            val right = text.length == 19 &&
                text.withIndex().all { (i, c) -> if (i % 5 == 4) c == '-' else c in SYMBOLS }
            if (!right) throw Refused(Fault.VALUE, "not a key's fingerprint")
            return Fingerprint(text)
        }
    }
}

/** A P-256 public key, in the two forms the server knows a phone's keys by. */
class PublicKey private constructor(private val raw: ByteArray) {
    /** The raw uncompressed point, 65 bytes: how the approver key is written. */
    val point: ByteArray get() = raw.copyOf()

    /** The DER SubjectPublicKeyInfo: how the transport key is written. */
    val spki: ByteArray get() = SPKI + raw

    /** The fingerprint of this key as an approver key: over the point. */
    val approverFingerprint: Fingerprint get() = Fingerprint.of(Hash.of(raw))

    /** The fingerprint of this key as a transport key: over the SubjectPublicKeyInfo. */
    val transportFingerprint: Fingerprint get() = Fingerprint.of(Hash.of(spki))

    companion object {
        private const val POINT_SIZE = 65

        /** All that stands before the point of an uncompressed P-256 key: ecPublicKey, prime256v1, the bit string. */
        private val SPKI = Base64Url.decode("MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgA")

        fun ofPoint(point: ByteArray): PublicKey {
            if (point.size != POINT_SIZE || point[0] != 4.toByte()) {
                throw Refused(Fault.VALUE, "not an uncompressed P-256 point")
            }
            return PublicKey(point.copyOf())
        }

        /** From the form a keystore hands out (`java.security.PublicKey.getEncoded`). */
        fun ofSpki(der: ByteArray): PublicKey {
            if (der.size != SPKI.size + POINT_SIZE || !der.copyOf(SPKI.size).contentEquals(SPKI)) {
                throw Refused(Fault.VALUE, "not a P-256 SubjectPublicKeyInfo")
            }
            return ofPoint(der.copyOfRange(SPKI.size, der.size))
        }
    }
}
