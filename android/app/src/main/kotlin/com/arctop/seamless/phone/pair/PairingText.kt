package com.arctop.seamless.phone.pair

import com.arctop.seamless.phone.core.Leaf
import com.arctop.seamless.phone.net.Origin

/**
 * What the server shows for a phone to scan, or for its owner to type: where the server is, and which certificate it
 * must show there.
 *
 *     seamless-pair:1?url=<the https origin, percent-encoded>&leaf=<64 hex digits>
 *
 * Nothing in it is secret, and nothing in it is trusted: it only says what to hold the server to. It has one
 * spelling, the server's own, and anything else is refused whole: another scheme than https, a user, a path, a
 * third member, the members the other way round, a sign that was left unencoded.
 */
class PairingText private constructor(val origin: Origin, val leaf: Leaf) {
    /** The text again, as the server writes it. */
    val text: String get() = PREFIX + encode(origin.url) + LEAF + leaf.text

    /** Not a pairing text. The message says what was wanted, and never repeats what was read. */
    class Refused(message: String) : Exception(message)

    companion object {
        private const val PREFIX = "seamless-pair:1?url="
        private const val LEAF = "&leaf="
        private const val PLAIN = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.~"
        private const val HEX = "0123456789ABCDEF"

        /** [text] as it was scanned, typed or pasted: space around it is dropped, and nothing else is forgiven. */
        fun parse(text: String): PairingText {
            val line = text.trim(' ', '\t', '\r', '\n')
            if (!line.startsWith(PREFIX)) throw Refused("a pairing text starts with $PREFIX")
            val at = line.indexOf(LEAF, PREFIX.length)
            if (at < 0) throw Refused("a pairing text names the server's certificate")
            val origin = try {
                Origin.parse(decode(line.substring(PREFIX.length, at)))
            } catch (e: Origin.Refused) {
                throw Refused(e.message.orEmpty())
            }
            val leaf = try {
                Leaf.parse(line.substring(at + LEAF.length))
            } catch (_: com.arctop.seamless.phone.core.Refused) {
                throw Refused("the certificate's fingerprint is 64 hex digits in lower case, and the text ends with it")
            }
            val read = PairingText(origin, leaf)
            // One meaning, one spelling: what was read, written again, is the text.
            if (read.text != line) throw Refused("not the way the server writes a pairing text")
            return read
        }

        private fun decode(encoded: String): String = buildString {
            var at = 0
            while (at < encoded.length) {
                val c = encoded[at]
                when {
                    c in PLAIN -> append(c)
                    c == '%' && at + 2 < encoded.length && encoded[at + 1] in HEX && encoded[at + 2] in HEX -> {
                        append((HEX.indexOf(encoded[at + 1]) * 16 + HEX.indexOf(encoded[at + 2])).toChar())
                        at += 2
                    }
                    else -> throw Refused("the server's address is percent-encoded")
                }
                at++
            }
        }

        private fun encode(plain: String): String = buildString {
            for (c in plain) {
                if (c in PLAIN) append(c) else append('%').append(HEX[c.code shr 4 and 15]).append(HEX[c.code and 15])
            }
        }
    }
}
