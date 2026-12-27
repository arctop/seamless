package com.arctop.seamless.phone.net

import android.net.http.X509TrustManagerExtensions
import java.security.KeyStore
import java.security.Principal
import java.security.cert.Certificate
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import javax.net.ssl.HttpsURLConnection
import javax.net.ssl.SSLSession
import javax.net.ssl.SSLSessionContext
import javax.net.ssl.TrustManagerFactory
import javax.net.ssl.X509TrustManager

/**
 * Android's own judgment of a chain, asked three ways, and all three must agree.
 *
 * 1. The platform's default trust manager. It follows this app's network security config
 *    (res/xml/network_security_config.xml): the system's authorities and no other.
 * 2. The platform's default check of the name against the certificate.
 * 3. Whether an authority of the validated chain was added on this phone ([userAdded]). With the config of 1 that
 *    cannot be: it is asked all the same, so that a config that changes cannot open this by itself.
 */
internal class AndroidTrust : SystemTrust {
    private val platform: X509TrustManagerExtensions by lazy {
        val factory = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm())
        factory.init(null as KeyStore?)
        X509TrustManagerExtensions(factory.trustManagers.filterIsInstance<X509TrustManager>().single())
    }

    override fun validate(chain: Array<X509Certificate>, authType: String, host: String): List<X509Certificate> {
        val validated = platform.checkServerTrusted(chain, authType, host)
        val named = try {
            HttpsURLConnection.getDefaultHostnameVerifier().verify(host, Shown(chain))
        } catch (_: RuntimeException) {
            // A check that asks the session for more than the certificates gets no answer, and that is a no.
            false
        }
        if (!named) throw CertificateException("the certificate is for another name")
        return validated
    }

    override fun userAdded(authority: X509Certificate): Boolean = platform.isUserAddedCertificate(authority)
}

/**
 * A session that says one thing: which certificates the server showed. The platform's check of a name asks a session
 * for exactly that, and the judge runs before the real session is finished.
 */
internal class Shown(private val chain: Array<X509Certificate>) : SSLSession {
    override fun getPeerCertificates(): Array<Certificate> = Array(chain.size) { chain[it] }

    private fun none(): Nothing = throw UnsupportedOperationException("this session only names the certificates")

    override fun getId(): ByteArray = none()
    override fun getSessionContext(): SSLSessionContext = none()
    override fun getCreationTime(): Long = none()
    override fun getLastAccessedTime(): Long = none()
    override fun invalidate() = none()
    override fun isValid(): Boolean = none()
    override fun putValue(name: String?, value: Any?) = none()
    override fun getValue(name: String?): Any = none()
    override fun removeValue(name: String?) = none()
    override fun getValueNames(): Array<String> = none()
    override fun getLocalCertificates(): Array<Certificate> = none()

    @Suppress("OVERRIDE_DEPRECATION", "DEPRECATION")
    override fun getPeerCertificateChain(): Array<javax.security.cert.X509Certificate> = none()
    override fun getPeerPrincipal(): Principal = none()
    override fun getLocalPrincipal(): Principal = none()
    override fun getCipherSuite(): String = none()
    override fun getProtocol(): String = none()
    override fun getPeerHost(): String = none()
    override fun getPeerPort(): Int = none()
    override fun getPacketBufferSize(): Int = none()
    override fun getApplicationBufferSize(): Int = none()
}
