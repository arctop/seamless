package com.arctop.seamless.phone.link

import kotlinx.coroutines.flow.StateFlow

// What "This phone" shows and does beside the standing. The pairing half (B2) implements it on the same object as
// the Link; the screens (B3) draw it. Each value below says what the owner should be told.

/** Something about this phone's pairing that [Standing] has no word for. One at a time; null when there is none. */
enum class Trouble {
    /**
     * The pairing record on this phone cannot be read. Nothing was deleted, and the standing is [Standing.NotPaired].
     *
     * Tell the owner: the record cannot be read; the phone may still be listed on the server's Devices page, where it
     * can be revoked; pairing again sets the record and the old keys aside. The pairing screens offer that step.
     */
    Unreadable,

    /**
     * The record named a pairing and this phone holds no keys for it: the record came from another phone, or Android
     * removed the keys. The phone is not paired, and the server could not be told.
     *
     * Tell the owner: this phone is not paired; if it is still listed on the server's Devices page, revoke it there.
     */
    KeysMissing,

    /**
     * The server refuses this phone's signature: it knows no phone with this key. The standing stays
     * [Standing.Paired], nothing was deleted, and every request fails until the owner acts.
     *
     * Tell the owner: the server does not know this phone; unpair it here ([Upkeep.unpair]) and pair again.
     */
    NotKnown,

    /**
     * Android's keystore, or the disk, gave no answer when the app started. Nothing was changed; the standing is
     * [Standing.NotPaired] until a start goes through, and the next return to the app tries again.
     *
     * Tell the owner: the app shows nothing for now; close it and open it again, or restart the phone.
     */
    NoKeystore,
}

/** The pairing's upkeep: what went wrong with it, what changed under it, and the way out of it. */
interface Upkeep {
    val trouble: StateFlow<Trouble?>

    /**
     * True when the server's certificate was renewed and the owner was not told yet. It happens only where the
     * system's authorities vouch for the server ([Server.pinned] false): the new certificate was accepted and is
     * remembered.
     *
     * Tell the owner once, on "This phone": the server's certificate was renewed. Then call [renewalSeen].
     */
    val certificateRenewed: StateFlow<Boolean>

    /** The owner was told of the renewal: [certificateRenewed] is false again, also after a restart. */
    suspend fun renewalSeen()

    /**
     * True once the server said that it will stop speaking the version of its API this app was built for, or has
     * stopped (an answer of status 410).
     *
     * Tell the owner: this app needs an update to go on working with the server.
     */
    val needsUpdate: StateFlow<Boolean>

    /**
     * Unpairs this phone. Here it takes effect at once: the session is dropped, the approver key deleted, and the
     * standing is [Standing.NotPaired] with [Ended.Unpaired]. The server is told as soon as it can be reached, now or
     * at a later start; until then its Devices page still lists the phone, which can sign nothing.
     *
     * Ask the owner first: pairing again takes the step in a terminal on the server.
     */
    suspend fun unpair()
}
