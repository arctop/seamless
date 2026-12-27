package com.arctop.seamless.phone.link

import com.arctop.seamless.phone.core.Signing
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.StateFlow

// What the two halves of the app share. The pairing half (B2) implements it: the keys, the checked connection, the
// sessions. The screens (B3) are drawn against it, with a fake in their tests. Nothing here decides or draws.

/** The server this phone belongs to, as the pairing half keeps it. */
data class Server(
    /** The origin, https://host[:port]. */
    val url: String,
    /** This phone's device id there, and the name it was paired under. */
    val device: String,
    /** The approver credential's id there, as the server told it when the pairing became active. */
    val credential: String,
    /** The transport key's fingerprint, as the server's terminal shows it. */
    val fingerprint: String,
    val name: String,
    /** True when the connection is held to one exact certificate, false when the system's authorities vouch for it. */
    val pinned: Boolean,
)

/** Where this phone stands. */
sealed interface Standing {
    /** Read from the disk, or a check of the approver key: draw nothing yet. */
    data object Starting : Standing

    /** It belongs to no server. [why] says what ended a pairing it had, null for none. */
    data class NotPaired(val why: Ended? = null) : Standing

    /** It asked, and waits for the one step in a terminal on the server. */
    data class Waiting(val server: String, val name: String, val code: String, val transport: String, val approver: String) : Standing

    data class Paired(val server: Server) : Standing

    /** The server shows another certificate than the one this phone holds it to: scan its code again. */
    data class OtherCertificate(val server: Server) : Standing
}

/** Why a pairing ended. */
enum class Ended {
    /** Revoked on the server, or unpaired there. */
    Revoked,

    /** A fingerprint or face was added on this phone: Android ended the approver key for good. */
    KeyEnded,

    /** The owner unpaired it here. */
    Unpaired,

    /** The waiting time ran out, or the pairing was denied. */
    NotApproved,
}

/** One answer of the server: its status and its whole body, at most the size the link allows. */
class Reply(val status: Int, val body: ByteArray)

/** Why there is no answer. */
class NoReply(val why: Why, cause: Throwable? = null) : Exception(why.name, cause) {
    enum class Why { Offline, Certificate, NotPaired, TooLarge, Closed }
}

/**
 * The checked connection to the paired server. A path is relative to /api/owner/v1/, as in "needs". The session is the
 * link's own business: it opens one when it needs one, on a connection that shows the certificate it signed, and a
 * caller never sees a token. Nothing is written to disk.
 */
interface Link {
    val standing: StateFlow<Standing>

    /** Throws [NoReply]. */
    suspend fun get(path: String): Reply

    /** Throws [NoReply]. [body] is JSON. */
    suspend fun post(path: String, body: ByteArray): Reply

    /** Throws [NoReply]. */
    suspend fun delete(path: String): Reply

    /** The lines of a stream as they come, until it ends or the collector stops. Throws [NoReply]. */
    fun lines(path: String): Flow<String>
}

/** What became of the owner's touch. */
sealed interface Signed {
    /** ASN.1 ECDSA over SHA-256 of the message, by the approver key. */
    class Signature(val bytes: ByteArray) : Signed

    /** The owner turned the prompt away, or it timed out. Nothing was signed. */
    data object Cancelled : Signed

    /** Too many wrong touches: Android takes none for a while. */
    data object LockedOut : Signed

    /** The key is gone (a new fingerprint): the phone unpairs itself, and [Link.standing] says so. */
    data object KeyEnded : Signed
}

/** The approver key. One call is one prompt is one signature. */
interface Approver {
    /**
     * Signs what :core made of a decision, an unlock or the pairing, under the words :core wrote from the same
     * values. Nothing else can be handed to the key: there are no bytes and no words of a caller's here.
     */
    suspend fun sign(what: Signing): Signed

    /** The approver key's fingerprint, as the server's terminal shows it too; null on a phone without one. */
    val fingerprint: String?
}
