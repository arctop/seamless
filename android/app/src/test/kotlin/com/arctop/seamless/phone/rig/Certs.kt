package com.arctop.seamless.phone.rig

import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.math.BigInteger
import java.net.InetAddress
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.Signature
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.security.spec.ECGenParameterSpec
import java.text.SimpleDateFormat
import java.util.Date
import java.util.TimeZone
import java.util.concurrent.atomic.AtomicLong
import javax.net.ssl.KeyManagerFactory
import javax.net.ssl.SSLContext

// Certificates for the tests, made in the test: no key is kept in this repository. The few lines of DER below write
// an X.509 certificate with the extensions a server's certificate and an authority's have, and nothing else.

private fun tlv(tag: Int, content: ByteArray): ByteArray {
    val out = ByteArrayOutputStream()
    out.write(tag)
    when {
        content.size < 0x80 -> out.write(content.size)
        content.size < 0x100 -> out.write(byteArrayOf(0x81.toByte(), content.size.toByte()))
        else -> out.write(byteArrayOf(0x82.toByte(), (content.size shr 8).toByte(), content.size.toByte()))
    }
    out.write(content)
    return out.toByteArray()
}

private fun cat(vararg parts: ByteArray): ByteArray = parts.fold(ByteArray(0)) { all, one -> all + one }

private fun seq(vararg parts: ByteArray) = tlv(0x30, cat(*parts))

private fun oid(dotted: String): ByteArray {
    val arcs = dotted.split('.').map { it.toLong() }
    val out = ByteArrayOutputStream()
    out.write((arcs[0] * 40 + arcs[1]).toInt())
    for (arc in arcs.drop(2)) {
        val groups = generateSequence(arc) { it shr 7 }.takeWhile { it > 0 }.map { (it and 0x7f).toInt() }.toList().ifEmpty { listOf(0) }
        groups.reversed().forEachIndexed { i, group -> out.write(if (i < groups.size - 1) group or 0x80 else group) }
    }
    return tlv(0x06, out.toByteArray())
}

private fun time(date: Date): ByteArray {
    val format = SimpleDateFormat("yyyyMMddHHmmss'Z'").apply { timeZone = TimeZone.getTimeZone("UTC") }
    return tlv(0x18, format.format(date).toByteArray(Charsets.US_ASCII))
}

private fun name(common: String) = seq(tlv(0x31, seq(oid("2.5.4.3"), tlv(0x0c, common.toByteArray()))))

private fun extension(id: String, critical: Boolean, value: ByteArray) =
    seq(oid(id), if (critical) tlv(0x01, byteArrayOf(0xff.toByte())) else ByteArray(0), tlv(0x04, value))

private val ECDSA_SHA256 = seq(oid("1.2.840.10045.4.3.2"))
private val serial = AtomicLong(1000)

/** A key and the certificate that names it, with the chain a server would show. */
class Identity(val keys: KeyPair, val certificate: X509Certificate, val chain: List<X509Certificate>) {
    /** A TLS context that serves this identity. */
    fun context(): SSLContext {
        val store = KeyStore.getInstance("PKCS12").apply { load(null) }
        store.setKeyEntry("server", keys.private, CharArray(0), chain.toTypedArray())
        val managers = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm()).apply { init(store, CharArray(0)) }
        return SSLContext.getInstance("TLS").apply { init(managers.keyManagers, null, null) }
    }
}

object Certs {
    private const val DAY = 86_400_000L

    fun keys(): KeyPair = KeyPairGenerator.getInstance("EC").apply { initialize(ECGenParameterSpec("secp256r1")) }.generateKeyPair()

    private fun certificate(
        subject: String, subjectKeys: KeyPair, issuer: String, issuerKeys: KeyPair, from: Date, until: Date, extensions: List<ByteArray>,
    ): X509Certificate {
        val body = seq(
            tlv(0xa0, tlv(0x02, byteArrayOf(2))),
            tlv(0x02, BigInteger.valueOf(serial.incrementAndGet()).toByteArray()),
            ECDSA_SHA256,
            name(issuer),
            seq(time(from), time(until)),
            name(subject),
            subjectKeys.public.encoded,
            tlv(0xa3, seq(*extensions.toTypedArray())),
        )
        val signature = Signature.getInstance("SHA256withECDSA").run {
            initSign(issuerKeys.private)
            update(body)
            sign()
        }
        val der = seq(body, ECDSA_SHA256, tlv(0x03, byteArrayOf(0) + signature))
        return CertificateFactory.getInstance("X.509").generateCertificate(ByteArrayInputStream(der)) as X509Certificate
    }

    /** An authority that signs servers' certificates. */
    fun authority(common: String = "Test authority"): Identity {
        val keys = keys()
        val now = System.currentTimeMillis()
        val certificate = certificate(
            common, keys, common, keys, Date(now - DAY), Date(now + 30 * DAY),
            listOf(
                extension("2.5.29.19", true, seq(tlv(0x01, byteArrayOf(0xff.toByte())))),
                extension("2.5.29.15", true, tlv(0x03, byteArrayOf(1, 0x06))),
            ),
        )
        return Identity(keys, certificate, listOf(certificate))
    }

    /**
     * A server's certificate for [names] (names, or addresses in numbers), signed by [authority], or by itself when
     * there is none. [common] is its common name, which no check may read.
     */
    fun server(
        authority: Identity?,
        names: List<String>,
        from: Date = Date(System.currentTimeMillis() - DAY),
        until: Date = Date(System.currentTimeMillis() + 10 * DAY),
        common: String = "server",
    ): Identity {
        val keys = keys()
        val alternative = names.map { one ->
            if (one.all { it in "0123456789." } || ':' in one) tlv(0x87, InetAddress.getByName(one).address) else tlv(0x82, one.toByteArray())
        }
        val extensions = buildList {
            add(extension("2.5.29.19", true, seq()))
            add(extension("2.5.29.15", true, tlv(0x03, byteArrayOf(7, 0x80.toByte()))))
            add(extension("2.5.29.37", false, seq(oid("1.3.6.1.5.5.7.3.1"))))
            if (alternative.isNotEmpty()) add(extension("2.5.29.17", false, seq(*alternative.toTypedArray())))
        }
        val issuer = authority?.certificate?.subjectX500Principal?.name?.removePrefix("CN=") ?: common
        val certificate = certificate(common, keys, issuer, authority?.keys ?: keys, from, until, extensions)
        return Identity(keys, certificate, listOf(certificate) + (authority?.chain ?: emptyList()))
    }
}
