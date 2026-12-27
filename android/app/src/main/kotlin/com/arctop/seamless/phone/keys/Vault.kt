package com.arctop.seamless.phone.keys

import com.arctop.seamless.phone.core.PublicKey
import com.arctop.seamless.phone.core.Signing
import com.arctop.seamless.phone.link.Signed

// The two keys of a pairing, as the rest of the app sees them. On a phone they live in Android's keystore
// (AndroidVault.kt), in its secure hardware, and never leave it; a test puts keys of its own behind the same words.

/** The public halves of a pairing's two keys, and where the approver key lives. */
class Made(
    val transport: PublicKey,
    val approver: PublicKey,
    /** "strongbox" or "tee": what the server is told, and shows as told. */
    val security: String,
)

/** Whether the approver key can still sign. */
enum class Health {
    Alive,

    /** Android ended it for good: a fingerprint or a face was added, or the last one was removed. */
    Ended,

    /** One of the two keys is not on this phone. */
    Missing,
}

/** A key was made outside the secure hardware, or not as it was asked for. Both keys are gone again. */
class KeyRefused(val faults: List<String>) : Exception("a key is not what was asked for: " + faults.joinToString("; "))

/** This phone cannot hold an approver key now: it has no screen lock, or no fingerprint or face that Android counts as strong. */
class NoBiometric(cause: Throwable) : Exception("no strong biometric is enrolled", cause)

interface Vault {
    /**
     * Makes both keys of a new pairing, named by [id]. Throws [KeyRefused] when a key is outside the secure
     * hardware or lacks a property it was asked to have, and [NoBiometric] when the phone has none to bind the
     * approver key to. Either way no key is left.
     */
    fun make(id: String): Made

    /** The public halves of the transport key and the approver key, or null when either is gone. */
    fun keys(id: String): Pair<PublicKey, PublicKey>?

    /** A signature by the transport key over SHA-256 of [message], ASN.1. No prompt. */
    fun signTransport(id: String, message: ByteArray): ByteArray

    /** Asked with no prompt and no signature. */
    fun health(id: String): Health

    /** One prompt under [what]'s words, one signature by the approver key over SHA-256 of its message, ASN.1. */
    suspend fun signApprover(id: String, what: Signing): Signed

    /** The approver key alone goes: what is left can still tell the server that this phone leaves. */
    fun deleteApprover(id: String)

    /** Both keys go. */
    fun delete(id: String)

    /** Every pairing that has a key here. */
    fun ids(): Set<String>
}
