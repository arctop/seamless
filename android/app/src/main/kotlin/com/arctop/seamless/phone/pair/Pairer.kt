package com.arctop.seamless.phone.pair

import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Trouble
import kotlinx.coroutines.flow.StateFlow

/** Why a step of pairing did not go through. The screen's words follow from it. */
enum class Failure {
    /** The name is not one the server takes. */
    Name,

    /** No connection to the server. */
    Offline,

    /** The server shows another certificate than the code names. */
    OtherCertificate,

    /** The server's certificate is past its last day or before its first, by this phone's clock. */
    CertificateDates,

    /** The connection is not TLS this app takes, or something stands between this phone and the server. */
    Connection,

    /** This phone would keep a key outside its secure hardware. */
    Hardware,

    /** No screen lock, or no fingerprint or face that Android counts as strong. */
    NoBiometric,

    /** The prompt was turned away. */
    Cancelled,

    /** Too many wrong touches: Android takes none for a while. */
    LockedOut,

    /** The server pairs no phone: the feature is off there, or the server is older. */
    NoPhones,

    /** The server no longer speaks the version of the owner API this app was built for: the app needs an update. */
    Version,

    /** Too many tries from this network in a minute. */
    Limit,

    /** The server said no, for a reason this app has no words for. */
    Refused,

    /** This phone is paired already, or waits to be. */
    Paired,

    /** The code is another server's than the one this phone is paired with. */
    OtherServer,

    /** The server at that certificate does not know this phone. */
    NotKnown,

    /** There is nothing to do this for. */
    NotPaired,

    /** The pairing record on this phone must be set aside first. */
    Unreadable,
}

/**
 * What was typed as a name, made to fit the server's rule: lower-case letters, digits, `-`, `_` and `.`. Upper case
 * becomes lower case, a space becomes `-`, and anything else is left out. The screen says so when this changed what
 * was typed.
 */
fun fitName(typed: String): String = typed.lowercase().mapNotNull { c ->
    when {
        c in 'a'..'z' || c in '0'..'9' || c == '-' || c == '_' || c == '.' -> c
        c == ' ' -> '-'
        else -> null
    }
}.joinToString("").take(253)

/** What the pairing screens ask of the pairing half. */
interface Pairer {
    val standing: StateFlow<Standing>

    val trouble: StateFlow<Trouble?>

    /** A name the server would take for this phone. */
    fun validName(name: String): Boolean

    /** True once the server said that it will stop speaking this app's version of its API: the app needs an update. */
    val needsUpdate: StateFlow<Boolean>

    /**
     * Pairs with the server [code] names, as [name]: checks its certificate, makes both keys, signs with both (the
     * approver key's signature takes a touch, under [title] and [text]) and asks. Null when the phone now waits
     * ([Standing.Waiting]) for the step in a terminal on the server.
     */
    suspend fun pair(code: PairingText, name: String, title: String, text: String): Failure?

    /** Asks the server once whether the waiting pairing was approved. Null when it could ask. */
    suspend fun look(): Failure?

    /** Holds the paired server to the certificate [code] names. The keys stay as they are. Null when it is done. */
    suspend fun rescan(code: PairingText): Failure?

    /** Gives up the waiting pairing, or sets an unreadable record and its keys aside. */
    suspend fun forget()

    /** Unpairs this phone, here at once and at the server as soon as it can be told. */
    suspend fun unpair()
}
