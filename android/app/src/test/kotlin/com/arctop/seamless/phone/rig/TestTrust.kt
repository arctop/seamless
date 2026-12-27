package com.arctop.seamless.phone.rig

import com.arctop.seamless.phone.net.SystemTrust
import java.security.KeyStore
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import java.util.concurrent.atomic.AtomicInteger
import javax.net.ssl.TrustManagerFactory
import javax.net.ssl.X509TrustManager

/**
 * The system's judgment in a test: the authorities are [system], and [added] are those a person put on the phone. A
 * platform that trusted the added ones as well is what [trustsAdded] plays: the judge must refuse them by itself.
 * [strangers] are authorities the platform vouches for and the phone's store knows nothing of.
 */
class TestTrust(
    private val system: List<X509Certificate>,
    private val added: List<X509Certificate> = emptyList(),
    private val trustsAdded: Boolean = false,
    private val strangers: List<X509Certificate> = emptyList(),
) : SystemTrust {
    val asked = AtomicInteger()

    override fun validate(chain: Array<X509Certificate>, authType: String, host: String): List<X509Certificate> {
        asked.incrementAndGet()
        val roots = system + (if (trustsAdded) added else emptyList()) + strangers
        if (roots.isEmpty()) throw CertificateException("no authority")
        val store = KeyStore.getInstance(KeyStore.getDefaultType()).apply { load(null) }
        roots.forEachIndexed { i, root -> store.setCertificateEntry("root$i", root) }
        val manager = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm()).apply { init(store) }
            .trustManagers.filterIsInstance<X509TrustManager>().single()
        manager.checkServerTrusted(chain, authType)
        val root = roots.first { it.subjectX500Principal == chain.last().issuerX500Principal }
        return chain.toList().filter { it != root } + root
    }

    /** As the phone's store answers: only what came with the system, and exactly that certificate. */
    override fun shipped(authority: X509Certificate): Boolean = authority in system
}
