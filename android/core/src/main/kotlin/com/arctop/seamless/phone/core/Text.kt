package com.arctop.seamless.phone.core

/**
 * The text these bytes are, when they are valid UTF-8: no overlong form, no surrogate, nothing cut off.
 *
 * Checked by hand, so that a phone and the tests, which run on another virtual machine, agree about every byte.
 */
internal fun decodeUtf8(bytes: ByteArray): String {
    var at = 0
    while (at < bytes.size) {
        val lead = bytes[at].toInt() and 0xff
        val more = when (lead) {
            in 0x00..0x7f -> 0
            in 0xc2..0xdf -> 1
            in 0xe0..0xef -> 2
            in 0xf0..0xf4 -> 3
            else -> invalid(at)
        }
        if (more >= bytes.size - at) invalid(at)
        for (k in 1..more) {
            // The second byte's range leaves out what a shorter form says, the surrogates, and what is past U+10FFFF.
            val low = if (k > 1) 0x80 else when (lead) {
                0xe0 -> 0xa0
                0xf0 -> 0x90
                else -> 0x80
            }
            val high = if (k > 1) 0xbf else when (lead) {
                0xed -> 0x9f
                0xf4 -> 0x8f
                else -> 0xbf
            }
            if ((bytes[at + k].toInt() and 0xff) !in low..high) invalid(at)
        }
        at += more + 1
    }
    return String(bytes, Charsets.UTF_8)
}

private fun invalid(at: Int): Nothing = throw Refused(Fault.UTF8, "at byte $at: not UTF-8")

/** This text in UTF-8. Half a surrogate pair has no such form: it is refused, where the platform writes a `?`. */
internal fun String.utf8(): ByteArray {
    var at = 0
    while (at < length) {
        if (this[at].isSurrogate()) {
            if (this[at].isLowSurrogate() || at + 1 == length || !this[at + 1].isLowSurrogate()) {
                throw Refused(Fault.SURROGATE, "at character $at: half a surrogate pair")
            }
            at++
        }
        at++
    }
    return toByteArray(Charsets.UTF_8)
}
