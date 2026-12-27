package com.arctop.seamless.phone.net

import java.net.Inet6Address
import java.net.InetAddress

/**
 * A server's address as this app takes one: https, a host, a port, and nothing else. No user, no path, no query.
 *
 * It has one spelling, the one the server prints: lower case, no dot at the end, no zero before a number. So the
 * address on the disk, the one on the screen and the one the pairing code named are the same text.
 */
class Origin private constructor(
    /** The whole address, https://host[:port], as it was written. */
    val url: String,
    /** The host without the brackets of an IPv6 address. */
    val host: String,
    val port: Int,
) {
    /** What the Host header says: the address without its scheme. */
    val authority: String get() = url.substring(SCHEME.length)

    /** Whether the host is an address in numbers: such a host is sent no server name, and matched as an address. */
    val numeric: Boolean get() = ':' in host || isIpv4(host)

    override fun equals(other: Any?): Boolean = other is Origin && other.url == url

    override fun hashCode(): Int = url.hashCode()

    override fun toString(): String = url

    /** An address this app does not take. The message says what was wanted and never repeats what was written. */
    class Refused(message: String) : Exception(message)

    companion object {
        private const val SCHEME = "https://"

        fun parse(text: String): Origin {
            if (!text.startsWith(SCHEME)) throw Refused("an address starts with https://")
            val authority = text.substring(SCHEME.length)
            if (authority.isEmpty() || authority.length > 300) throw Refused("an address names a host")
            if (authority.any { it == '/' || it == '?' || it == '#' || it == '@' || it == '\\' || it <= ' ' || it > '~' }) {
                throw Refused("an address is https, a host and a port: no user, no path, nothing after it")
            }
            val host: String
            val rest: String
            if (authority.startsWith("[")) {
                val end = authority.indexOf(']')
                if (end < 0) throw Refused("an IPv6 address stands in brackets")
                host = authority.substring(1, end)
                rest = authority.substring(end + 1)
                if (!isIpv6(host)) throw Refused("not an IPv6 address")
            } else {
                val colon = authority.indexOf(':')
                host = if (colon < 0) authority else authority.substring(0, colon)
                rest = if (colon < 0) "" else authority.substring(colon)
                if (!isIpv4(host) && !isName(host)) throw Refused("not a host name")
            }
            val port = when {
                rest.isEmpty() -> 443
                rest[0] != ':' -> throw Refused("after the host comes a port, or nothing")
                else -> port(rest.substring(1))
            }
            return Origin(text, host, port)
        }

        private fun port(text: String): Int {
            val right = text.length in 1..5 && text.all { it in '0'..'9' } && text[0] != '0'
            val port = if (right) text.toInt() else 0
            if (port !in 1..65535) throw Refused("a port is a number from 1 to 65535")
            return port
        }

        internal fun isIpv4(host: String): Boolean {
            val parts = host.split('.')
            return parts.size == 4 && parts.all { part ->
                part.length in 1..3 && part.all { it in '0'..'9' } && (part.length == 1 || part[0] != '0') && part.toInt() <= 255
            }
        }

        private fun isIpv6(host: String): Boolean {
            // Hex digits, colons and the dots of an IPv4 tail: no zone, no upper case. The platform parses a text of
            // this alphabet without asking any name server.
            if (host.length !in 2..45 || ':' !in host || host.any { it !in "0123456789abcdef:." }) return false
            return try {
                InetAddress.getByName(host) is Inet6Address
            } catch (_: Exception) {
                false
            }
        }

        private fun isName(host: String): Boolean {
            if (host.length !in 1..253) return false
            val labels = host.split('.')
            // A name that ends in a number is an address written wrongly, and resolvers disagree about those.
            if (labels.last().all { it in '0'..'9' }) return false
            return labels.all { label ->
                label.length in 1..63 && label.all { it in 'a'..'z' || it in '0'..'9' || it == '-' } &&
                    label.first() != '-' && label.last() != '-'
            }
        }
    }
}
