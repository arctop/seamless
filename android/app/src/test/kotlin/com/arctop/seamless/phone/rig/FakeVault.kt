package com.arctop.seamless.phone.rig

import com.arctop.seamless.phone.core.PublicKey
import com.arctop.seamless.phone.core.Signing
import com.arctop.seamless.phone.keys.Health
import com.arctop.seamless.phone.keys.KeyRefused
import com.arctop.seamless.phone.keys.Made
import com.arctop.seamless.phone.keys.Vault
import com.arctop.seamless.phone.link.Signed
import java.security.KeyPair
import java.security.Signature
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicInteger

/** Keys in the test's own memory, behind the words the keystore's keys are used by. */
class FakeVault : Vault {
    private val transport = ConcurrentHashMap<String, KeyPair>()
    private val approver = ConcurrentHashMap<String, KeyPair>()

    /** What the next touch does. */
    @Volatile
    var touch: Signed? = null

    /** A new fingerprint was added: the approver keys have ended. */
    @Volatile
    var ended = false

    /** The keystore would keep a key outside the secure hardware. */
    @Volatile
    var software = false

    val prompts = AtomicInteger()
    val transportSignatures = AtomicInteger()

    private fun sign(keys: KeyPair, message: ByteArray): ByteArray = Signature.getInstance("SHA256withECDSA").run {
        initSign(keys.private)
        update(message)
        sign()
    }

    override fun make(id: String): Made {
        if (software) throw KeyRefused(listOf("the approver key is outside the secure hardware"))
        transport[id] = Certs.keys()
        approver[id] = Certs.keys()
        return Made(PublicKey.ofSpki(transport.getValue(id).public.encoded), PublicKey.ofSpki(approver.getValue(id).public.encoded), "tee")
    }

    override fun keys(id: String): Pair<PublicKey, PublicKey>? {
        val one = transport[id] ?: return null
        val other = approver[id] ?: return null
        return PublicKey.ofSpki(one.public.encoded) to PublicKey.ofSpki(other.public.encoded)
    }

    override fun signTransport(id: String, message: ByteArray): ByteArray {
        transportSignatures.incrementAndGet()
        return sign(transport[id] ?: throw IllegalStateException("no transport key"), message)
    }

    /** The words of every prompt, as the system would have drawn them. */
    val said = java.util.concurrent.CopyOnWriteArrayList<Pair<String, String>>()

    override fun health(id: String): Health = when {
        transport[id] == null || approver[id] == null -> Health.Missing
        ended -> Health.Ended
        else -> Health.Alive
    }

    override suspend fun signApprover(id: String, what: Signing): Signed {
        val keys = approver[id] ?: return Signed.KeyEnded
        if (ended) return Signed.KeyEnded
        prompts.incrementAndGet()
        said += what.title to what.text
        return touch ?: Signed.Signature(sign(keys, what.message()))
    }

    override fun deleteApprover(id: String) {
        approver.remove(id)
    }

    override fun delete(id: String) {
        transport.remove(id)
        approver.remove(id)
    }

    override fun ids(): Set<String> = transport.keys + approver.keys

    fun hasTransport(id: String) = transport.containsKey(id)
}
