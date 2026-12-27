package com.arctop.seamless.phone.net

import android.annotation.SuppressLint
import com.arctop.seamless.phone.core.Leaf
import java.net.InetAddress
import java.net.Socket
import java.security.cert.CertificateException
import java.security.cert.CertificateExpiredException
import java.security.cert.CertificateNotYetValidException
import java.security.cert.X509Certificate
import java.util.Date
import javax.net.ssl.SSLEngine
import javax.net.ssl.X509ExtendedTrustManager

/** How a server's certificate is judged. It is set at pairing, and changes only by scanning the server's code again. */
sealed interface Trust {
    /**
     * At pairing, and when the code is scanned again: the certificate must be the one the code names. What the
     * system says of it then decides the mode ([Seen.system]).
     */
    data class Scanned(val leaf: Leaf) : Trust

    /** The system's authorities vouch for the chain and the name. A renewed certificate is another leaf, and passes. */
    data object System : Trust

    /** This exact certificate, within its dates. No authority and no name stands in for it. */
    data class Pinned(val leaf: Leaf) : Trust
}

/** What a connection showed, and passed: the certificate, and whether the system vouches for it. */
class Seen(val leaf: Leaf, val system: Boolean)

/** Why a server's certificate, or its TLS, was not taken. A [com.arctop.seamless.phone.link.NoReply] carries it as its cause. */
class CertificateRefused(val fault: Fault, cause: Throwable? = null) : CertificateException(fault.name, cause) {
    enum class Fault {
        /** Pinned: the server shows another certificate than the one this phone holds it to. */
        Changed,

        /** At a scan: the server shows another certificate than the code names. */
        NotScanned,

        /** Past its last day, by this phone's clock. */
        Expired,

        /** Before its first day, by this phone's clock. */
        NotYetValid,

        /** The system's authorities do not vouch for the chain. */
        Untrusted,

        /** An authority that a person or a device administrator added vouches for it. That is not taken. */
        UserAuthority,

        /** The certificate is for another name than the server's. */
        WrongName,

        /** The server says it does not serve the certificate this phone saw: something stands in between. */
        NotServed,

        /** No TLS 1.2 or newer, or the handshake failed before a certificate was judged. */
        Tls,
    }
}

/**
 * What the system says of a chain. On a phone it is Android's own judgment (AndroidTrust.kt); a test puts its own
 * authorities in its place.
 */
interface SystemTrust {
    /**
     * The chain as the system validated it for [host], the server's certificate first and the authority last. It
     * holds the name to the certificate as well. Throws [CertificateException] when the system does not vouch.
     */
    fun validate(chain: Array<X509Certificate>, authType: String, host: String): List<X509Certificate>

    /**
     * Whether the authority a validated chain ends in came with the system. Everything else is a no: one that was
     * added on this phone, one the phone's store of authorities does not know, a store that gives no answer.
     */
    fun shipped(authority: X509Certificate): Boolean
}

/**
 * Whether a certificate is for a host: by its subject alternative names alone, never by the common name.
 *
 * A name matches itself, and `*.rest` matches exactly one label before `rest`, when `rest` has a dot. An address in
 * numbers matches an address entry of the same bytes and no name. It is written out here, so that the rule is the
 * same on every phone and in the tests; the system's own check runs beside it, and both must pass.
 */
internal fun namesHost(certificate: X509Certificate, origin: Origin): Boolean {
    val names = try {
        certificate.subjectAlternativeNames ?: return false
    } catch (_: CertificateException) {
        return false
    }
    val host = origin.host
    if (origin.numeric) {
        val want = InetAddress.getByName(host).address
        return names.any { entry ->
            entry.size >= 2 && entry[0] == SAN_ADDRESS && (entry[1] as? String)?.let { text ->
                // The platform writes the entry in numbers; a text of another alphabet is no address, and is not
                // looked up.
                text.all { it in "0123456789abcdefABCDEF:." } && runCatching { InetAddress.getByName(text).address }
                    .getOrNull()?.contentEquals(want) == true
            } == true
        }
    }
    return names.any { entry ->
        entry.size >= 2 && entry[0] == SAN_NAME && (entry[1] as? String)?.let { matches(it.lowercase(), host) } == true
    }
}

private const val SAN_NAME = 2
private const val SAN_ADDRESS = 7

private fun matches(pattern: String, host: String): Boolean {
    if (pattern.isEmpty() || pattern.endsWith(".")) return false
    if (!pattern.startsWith("*.")) return '*' !in pattern && pattern == host
    val rest = pattern.substring(2)
    if ('*' in rest || '.' !in rest) return false
    val dot = host.indexOf('.')
    return dot > 0 && host.substring(dot + 1) == rest
}

/**
 * The one place a server's certificate is judged. A connection has a judge of its own, and the judge keeps what it
 * decided: the connection is used only when the judge was asked, said yes, and the session shows the certificate it
 * said yes to (Wire.kt).
 */
@SuppressLint("CustomX509TrustManager") // This is the pin and the mode of section 8 of the design: nothing is waved through.
internal class Judge(
    private val trust: Trust,
    private val origin: Origin,
    private val system: SystemTrust,
    private val now: () -> Date,
) : X509ExtendedTrustManager() {
    @Volatile
    var seen: Seen? = null
        private set

    @Volatile
    var refused: CertificateRefused? = null
        private set

    private fun judge(chain: Array<X509Certificate>?, authType: String?) {
        // Asked twice on one connection: a second handshake. It is judged again, and what stands is the last word.
        seen = null
        try {
            if (chain.isNullOrEmpty()) throw CertificateRefused(CertificateRefused.Fault.Tls)
            val leaf = Leaf.of(chain[0].encoded)
            seen = when (trust) {
                is Trust.Pinned -> {
                    if (leaf != trust.leaf) throw CertificateRefused(CertificateRefused.Fault.Changed)
                    inDates(chain[0])
                    Seen(leaf, system = false)
                }
                Trust.System -> {
                    vouched(chain, authType.orEmpty())
                    Seen(leaf, system = true)
                }
                is Trust.Scanned -> {
                    if (leaf != trust.leaf) throw CertificateRefused(CertificateRefused.Fault.NotScanned)
                    val system = try {
                        vouched(chain, authType.orEmpty())
                        true
                    } catch (_: CertificateRefused) {
                        false
                    }
                    // Not vouched for: it is held to by itself, and only while its dates hold.
                    if (!system) inDates(chain[0])
                    Seen(leaf, system)
                }
            }
        } catch (e: CertificateRefused) {
            refused = e
            throw e
        }
    }

    private fun inDates(certificate: X509Certificate) {
        try {
            certificate.checkValidity(now())
        } catch (e: CertificateExpiredException) {
            throw CertificateRefused(CertificateRefused.Fault.Expired, e)
        } catch (e: CertificateNotYetValidException) {
            throw CertificateRefused(CertificateRefused.Fault.NotYetValid, e)
        }
    }

    /** The system vouches for the chain and the name, by no authority that was added on this phone. */
    private fun vouched(chain: Array<X509Certificate>, authType: String) {
        if (!namesHost(chain[0], origin)) throw CertificateRefused(CertificateRefused.Fault.WrongName)
        val validated = try {
            system.validate(chain, authType, origin.host)
        } catch (e: CertificateException) {
            val dates = generateSequence<Throwable>(e) { it.cause }.take(8).toList()
            throw CertificateRefused(
                when {
                    dates.any { it is CertificateExpiredException } -> CertificateRefused.Fault.Expired
                    dates.any { it is CertificateNotYetValidException } -> CertificateRefused.Fault.NotYetValid
                    else -> CertificateRefused.Fault.Untrusted
                },
                e,
            )
        }
        if (validated.isEmpty() || !validated[0].encoded.contentEquals(chain[0].encoded)) {
            throw CertificateRefused(CertificateRefused.Fault.Untrusted)
        }
        // The chain must end in an authority that came with the system. The store says that it did, or the chain is
        // refused: no answer is a no.
        if (!system.shipped(validated.last())) throw CertificateRefused(CertificateRefused.Fault.UserAuthority)
    }

    override fun checkServerTrusted(chain: Array<X509Certificate>?, authType: String?) = judge(chain, authType)

    override fun checkServerTrusted(chain: Array<X509Certificate>?, authType: String?, socket: Socket?) = judge(chain, authType)

    override fun checkServerTrusted(chain: Array<X509Certificate>?, authType: String?, engine: SSLEngine?) = judge(chain, authType)

    private fun noClients(): Nothing = throw CertificateException("this phone is no server")

    override fun checkClientTrusted(chain: Array<X509Certificate>?, authType: String?) = noClients()

    override fun checkClientTrusted(chain: Array<X509Certificate>?, authType: String?, socket: Socket?) = noClients()

    override fun checkClientTrusted(chain: Array<X509Certificate>?, authType: String?, engine: SSLEngine?) = noClients()

    override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()
}
