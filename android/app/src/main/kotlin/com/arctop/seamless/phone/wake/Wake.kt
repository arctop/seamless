package com.arctop.seamless.phone.wake

import java.time.Instant
import java.time.format.DateTimeParseException

/**
 * What a push says once it is decrypted: that something of a kind began to wait, when, and the id of the wake row. It
 * is a hint to open the app and never a fact to show.
 *
 * The server writes it one way (internal/push, payload: the canonical JSON of exactly these four members), so it is
 * read one way: byte for byte in that form, or not at all. That leaves no room for a missing, an extra or a second
 * member, another version, a value of another type, or a space, and none for a message longer than the form.
 */
internal class Wake private constructor(val id: String, val kind: String, val at: Instant) {
    companion object {
        /** The kinds that wait on the owner, as the server names them (internal/ownerneeds, Kinds). */
        val KINDS = setOf(
            "access", "held", "lock-declarations", "gates", "step-approval", "warrant-signature", "plan-approval",
            "claims-lapsed", "claims-unclaimed", "board-conversation", "device-pairing",
        )

        /** A ULID: 26 symbols of Crockford's base32, the first of them at most 7. */
        private const val ID = "[0-7][0-9A-HJKMNP-TV-Z]{25}"
        private const val TIME = """\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{9}Z"""
        private val FORM = Regex("""\{"id":"($ID)","kind":"([a-z-]+)","ts":"($TIME)","v":1\}""")

        /** The wake in [message], or null when it is none. */
        fun read(message: ByteArray): Wake? {
            val (id, kind, ts) = FORM.matchEntire(String(message, Charsets.US_ASCII))?.destructured ?: return null
            if (kind !in KINDS) return null
            return try {
                Wake(id, kind, Instant.parse(ts))
            } catch (_: DateTimeParseException) {
                null
            }
        }
    }
}
