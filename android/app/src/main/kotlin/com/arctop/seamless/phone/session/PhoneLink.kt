package com.arctop.seamless.phone.session

import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.PairingMessage
import com.arctop.seamless.phone.core.Signing
import com.arctop.seamless.phone.keys.Health
import com.arctop.seamless.phone.keys.KeyRefused
import com.arctop.seamless.phone.keys.NoBiometric
import com.arctop.seamless.phone.keys.Vault
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.NoReply
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.link.Server
import com.arctop.seamless.phone.link.Signed
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Trouble
import com.arctop.seamless.phone.link.Upkeep
import com.arctop.seamless.phone.net.Answer
import com.arctop.seamless.phone.net.CertificateRefused
import com.arctop.seamless.phone.net.Connector
import com.arctop.seamless.phone.net.Lines
import com.arctop.seamless.phone.net.Malformed
import com.arctop.seamless.phone.net.Members
import com.arctop.seamless.phone.net.Seen
import com.arctop.seamless.phone.net.Stop
import com.arctop.seamless.phone.net.Token
import com.arctop.seamless.phone.net.TooLarge
import com.arctop.seamless.phone.net.Trust
import com.arctop.seamless.phone.net.blocking
import com.arctop.seamless.phone.net.body
import com.arctop.seamless.phone.pair.Failure
import com.arctop.seamless.phone.pair.Pairer
import com.arctop.seamless.phone.pair.PairingText
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.io.EOFException
import java.io.IOException
import java.security.SecureRandom

/** What the app says of itself when it pairs. The server shows it as told, and trusts none of it. */
class About(val app: String, val version: String)

/**
 * The pairing half of the app: the keys, the record on the disk, the judged connection and the session, behind the
 * three things the rest of the app is given: a [Link], an [Approver] and a [Pairer].
 *
 * One lock ([gate]) stands before the record and the standing. Reading the disk, the check of the approver key and
 * every change of the pairing hold it; a request waits for it, so none goes out before the key was looked at.
 */
class PhoneLink internal constructor(
    private val vault: Vault,
    private val connector: Connector,
    private val disk: RecordFile,
    private val about: About,
    private val scope: CoroutineScope,
    /** The phone's clock, in seconds. It dates the end of a pairing here and nothing else ([farewell]). */
    private val wall: () -> Long = { System.currentTimeMillis() / 1000 },
    mono: () -> Long,
) : Link, Approver, Upkeep, Pairer {
    private val gate = Mutex()
    private val leaving = Mutex()
    private val prompting = Mutex()

    /** How often each pairing's transport key signed in this process: what tells a try that a server got from one it did not. */
    private val signs = ConcurrentHashMap<String, Int>()
    private val sessions = Sessions(
        connector,
        { id, message ->
            signs.merge(id, 1, Int::plus)
            vault.signTransport(id, message)
        },
        mono,
    )

    @Volatile
    private var record = Record()

    private val state = MutableStateFlow<Standing>(Standing.Starting)
    private val troubles = MutableStateFlow<Trouble?>(null)
    private val renewals = MutableStateFlow(false)
    private val updates = MutableStateFlow(false)

    override val standing: StateFlow<Standing> get() = state
    override val trouble: StateFlow<Trouble?> get() = troubles
    override val needsUpdate: StateFlow<Boolean> get() = updates

    override val certificateRenewed: StateFlow<Boolean> get() = renewals

    /** Read as a screen is drawn, so a keystore that gives no answer is no fingerprint, never an exception. */
    override val fingerprint: String?
        get() = try {
            record.pairing?.let { vault.keys(it.keys) }?.second?.approverFingerprint?.text
        } catch (_: Exception) {
            null
        }

    // -----------------------------------------------------------------------------------------------------------------
    // The start, and every return to the foreground.

    /** Reads the disk and looks at the approver key. Until it is through, the standing is [Standing.Starting]. */
    fun start(): Job = scope.launch {
        gate.withLock {
            try {
                begin()
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                // The keystore or the disk gave no answer. Nothing is concluded and nothing is changed: the phone
                // shows nothing of a server until a start goes through.
                troubles.value = Trouble.NoKeystore
                state.value = Standing.NotPaired()
            }
        }
        after()
    }

    private suspend fun begin() {
        run {
            when (val read = blocking { disk.read() }) {
                Read.Unreadable -> {
                    // Decided: an unreadable record unpairs nothing and deletes nothing. The phone shows itself as
                    // not paired, says why, and the owner's own "pair again" sets record and keys aside (forget).
                    troubles.value = Trouble.Unreadable
                    state.value = Standing.NotPaired()
                }
                is Read.Whole -> {
                    record = read.record
                    renewals.value = record.renewed
                    // Keys no pairing names: made for a pairing that never reached the disk.
                    val named = setOfNotNull(record.pairing?.keys) + record.leaving.map { it.keys }
                    blocking { (vault.ids() - named).forEach(vault::delete) }
                    look(record.pairing)
                }
            }
        }
    }

    /** The app is in front again: the approver key is looked at before anything else is asked or signed. */
    fun foreground(): Job = scope.launch {
        if (state.value == Standing.Starting) return@launch
        gate.withLock {
            when (troubles.value) {
                Trouble.Unreadable -> Unit
                // The start did not go through: it is tried again, whole.
                Trouble.NoKeystore -> try {
                    troubles.value = null
                    begin()
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    troubles.value = Trouble.NoKeystore
                }
                else -> try {
                    look(record.pairing)
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    // The keystore gave no answer about the key. Nothing is concluded and nothing is deleted; until a
                    // look goes through the phone shows nothing of a server, asks it nothing and signs nothing.
                    sessions.drop()
                    troubles.value = Trouble.NoKeystore
                    state.value = Standing.NotPaired()
                }
            }
        }
        after()
    }

    /** The key could not be looked at (start or return): the pairing is not used until it was. */
    private fun unlooked(): Boolean = troubles.value == Trouble.NoKeystore

    private suspend fun after() {
        farewell()
        if (record.pairing?.waiting == true) look()
    }

    /** Looks at the keys of [pairing], with no prompt, and sets the standing. The caller holds the gate. */
    private suspend fun look(pairing: Pairing?) {
        when (if (pairing == null) Health.Alive else blocking { vault.health(pairing.keys) }) {
            Health.Alive -> show()
            // A fingerprint or a face was added: Android ended the key. The phone unpairs itself.
            Health.Ended -> end(Ended.KeyEnded, tell = true)
            Health.Missing -> {
                // A record without its keys: it came from another phone, or the keys were removed. It names a
                // pairing this phone cannot prove, so it is no pairing here. The server cannot be told: that takes
                // the transport key.
                sessions.drop()
                blocking { vault.delete(pairing!!.keys) }
                save(record.copy(pairing = null, ended = null))
                troubles.value = Trouble.KeysMissing
                show()
            }
        }
    }

    /** The standing the record says. The caller holds the gate. */
    private fun show() {
        val pairing = record.pairing
        val now = state.value
        state.value = when {
            pairing == null -> Standing.NotPaired(record.ended)
            pairing.waiting -> {
                val keys = vault.keys(pairing.keys)
                Standing.Waiting(
                    pairing.reach.url, pairing.name, pairing.code,
                    keys?.first?.transportFingerprint?.text.orEmpty(), keys?.second?.approverFingerprint?.text.orEmpty(),
                )
            }
            now is Standing.OtherCertificate && now.server == server(pairing) -> now
            else -> Standing.Paired(server(pairing))
        }
    }

    /** The fingerprint is this phone's own word: computed from its transport key, never taken from an answer. */
    private fun server(pairing: Pairing) = Server(
        pairing.reach.url, pairing.device, pairing.credential,
        vault.keys(pairing.keys)?.first?.transportFingerprint?.text.orEmpty(), pairing.name, pairing.reach.pinned,
    )

    private suspend fun save(next: Record) {
        blocking { disk.write(next) }
        record = next
        renewals.value = next.renewed
    }

    /**
     * Ends the pairing here, at once: the session is dropped, the approver key deleted, the record cleared. With
     * [tell] the transport key stays until the server was told ([farewell]); without it both keys go now. The caller
     * holds the gate.
     */
    private suspend fun end(why: Ended?, tell: Boolean) {
        val pairing = record.pairing ?: return
        sessions.drop()
        if (tell && !pairing.waiting) {
            val all = record.leaving + Leaving(pairing.reach, pairing.device, pairing.keys, since = wall())
            val kept = all.takeLast(MOST_LEAVING)
            blocking {
                vault.deleteApprover(pairing.keys)
                (all - kept.toSet()).forEach { vault.delete(it.keys) }
            }
            save(record.copy(pairing = null, ended = why, leaving = kept, renewed = false))
        } else {
            blocking { vault.delete(pairing.keys) }
            save(record.copy(pairing = null, ended = why, renewed = false))
        }
        state.value = Standing.NotPaired(why)
    }

    /**
     * Tells each server this phone left that it did (`device/revoke`, which the transport key can still ask), then
     * deletes that key. A server that cannot be reached is asked again at the next start and the next return, but not
     * for ever: [LEAVING_SECONDS] after the pairing ended here, or once the key signed [LEAVING_TRIES] times for a
     * server that did not take the news, the key is deleted and the entry dropped, told or not. Such a phone stays
     * listed on its server until the owner revokes it there; its keys are gone all the same.
     */
    private suspend fun farewell() {
        if (!leaving.tryLock()) return
        try {
            for (listed in record.leaving) {
                // The try is written down before anything is asked: an app that is ended in the middle has used it.
                val one = gate.withLock { counted(listed.keys) } ?: continue
                val before = signs[one.keys] ?: 0
                val told = try {
                    blocking { stop ->
                        val token = sessions.open(one.reach, one.device, one.keys, stop)
                        connector.connect(one.reach.origin, one.reach.trust, stop).use { wire ->
                            wire.leaf == token.leaf && wire.exchange("POST", "$API/device/revoke", body(), token, SMALL).status == 200
                        }
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: SessionRefused) {
                    // The server has no such phone any more: there is nobody to tell.
                    e.word in GONE
                } catch (_: IllegalStateException) {
                    // No transport key: nothing can be said.
                    true
                } catch (_: Exception) {
                    false
                }
                val signed = (signs[one.keys] ?: 0) != before
                gate.withLock {
                    when {
                        told || (signed && one.tries >= LEAVING_TRIES) -> forgotten(one.keys)
                        // Nothing was signed: no server was reached, and that was no try. The date ends those.
                        !signed -> leavingAs(one.keys) { it.copy(tries = it.tries - 1) }
                    }
                }
            }
        } finally {
            leaving.unlock()
        }
    }

    /**
     * Counts one try for the entry of [keys] and answers it as it now stands; or ends it, when its time or its tries
     * are over, and answers null: then nothing is asked. The caller holds the gate.
     */
    private suspend fun counted(keys: String): Leaving? {
        val one = record.leaving.find { it.keys == keys } ?: return null
        val now = wall()
        // An entry of a record that had no date yet gets this one.
        val since = if (one.since == 0L) now else one.since
        // A date more than a day ahead of the clock says nothing about how long ago it was: the clock was set back,
        // and a clock set back must not buy more time.
        if (one.tries >= LEAVING_TRIES || now - since >= LEAVING_SECONDS || since - now > DAY) {
            forgotten(keys)
            return null
        }
        return one.copy(since = since, tries = one.tries + 1).also { next -> leavingAs(keys) { next } }
    }

    /** The caller holds the gate. */
    private suspend fun leavingAs(keys: String, change: (Leaving) -> Leaving) {
        save(record.copy(leaving = record.leaving.map { if (it.keys == keys) change(it) else it }))
    }

    /** The end of a leaving entry: its key is deleted, and it is dropped. The caller holds the gate. */
    private suspend fun forgotten(keys: String) {
        blocking { vault.delete(keys) }
        save(record.copy(leaving = record.leaving.filterNot { it.keys == keys }))
        signs.remove(keys)
    }

    // -----------------------------------------------------------------------------------------------------------------
    // Link.

    override suspend fun get(path: String): Reply = call("GET", path, null)

    override suspend fun post(path: String, body: ByteArray): Reply = call("POST", path, body)

    override suspend fun delete(path: String): Reply = call("DELETE", path, null)

    private suspend fun paired(): Pairing =
        gate.withLock { record.pairing?.takeUnless { it.waiting || unlooked() } } ?: throw NoReply(NoReply.Why.NotPaired)

    /**
     * A session for [pairing]: the one held, or a new one. A new one is held to what this phone knows before anyone
     * uses it: the server must name this device, this credential and both of this phone's keys.
     */
    private suspend fun session(pairing: Pairing): Token {
        val token = sessions.token(pairing.reach, pairing.device, pairing.keys) { token, stop -> known(pairing, pairing.reach, token, stop) }
        if (token.leaf != pairing.reach.leaf) {
            // System mode, and the server answered a session signed over another certificate than the remembered
            // one: it was renewed. It is remembered, and "This phone" says so once.
            gate.withLock {
                val now = record.pairing
                if (now != null && now.device == pairing.device && now.reach.leaf != token.leaf) {
                    save(record.copy(pairing = now.copy(reach = now.reach.copy(leaf = token.leaf)), renewed = true))
                }
            }
        }
        return token
    }

    /**
     * Asks the server what it holds of this phone, in a session just opened, and returns the credential's id.
     * Throws [Disowned] when it names another device, credential or key than this phone's.
     */
    private fun known(pairing: Pairing, reach: Reach, token: Token, stop: Stop): String {
        val answer = connector.connect(reach.origin, reach.trust, stop).use { wire ->
            if (wire.leaf != token.leaf) throw CertificateRefused(CertificateRefused.Fault.Changed)
            wire.exchange("GET", "$API/device", null, token, SMALL)
        }
        if (answer.status != 200) throw refusal(answer)
        val told = Members(answer.body)
        val keys = vault.keys(pairing.keys) ?: throw Disowned()
        val credential = told.need("credential")
        val same = told.need("device") == pairing.device &&
            told.need("fingerprint") == keys.first.transportFingerprint.text &&
            told.need("approver_fingerprint") == keys.second.approverFingerprint.text &&
            credential.isNotEmpty() && credential.length <= 64 && credential.all { it in 'A'..'Z' || it in 'a'..'z' || it in '0'..'9' || it == '-' || it == '_' } &&
            (pairing.credential.isEmpty() || pairing.credential == credential)
        if (!same) throw Disowned()
        return credential
    }

    /** The server names another device, credential or key than this phone's: the pairing is over. */
    private class Disowned : IOException("the server holds something else of this phone than the phone does")

    private suspend fun call(method: String, path: String, body: ByteArray?): Reply {
        val pairing = paired()
        try {
            var last: Answer? = null
            repeat(3) {
                val now = gate.withLock { record.pairing?.takeIf { it.device == pairing.device && !unlooked() } } ?: throw NoReply(NoReply.Why.NotPaired)
                val token = session(now)
                val answer = blocking { stop ->
                    connector.connect(now.reach.origin, now.reach.trust, stop).use { wire ->
                        // Another certificate than the one the session was opened on (a renewal, in system mode): the
                        // token is not sent. It is dropped, and a session is opened on what the server shows now.
                        if (wire.leaf != token.leaf) null else wire.exchange(method, "$API/$path", body, token)
                    }
                }
                if (answer == null || answer.status == 401) {
                    // 401: the server does not know the token. It ended, the server restarted, or the phone was
                    // revoked; opening another tells which.
                    sessions.drop(token)
                    last = answer
                    return@repeat
                }
                reached(now)
                // 410: the server stopped speaking this version. The answer goes on as it is, and the app says so.
                if (answer.status == 410) updates.value = true
                return Reply(answer.status, answer.body)
            }
            // Another certificate at every turn than the one the session was opened on.
            return last?.let { Reply(it.status, it.body) } ?: throw NoReply(NoReply.Why.Certificate)
        } catch (e: Exception) {
            throw failed(e, pairing)
        }
    }

    override fun lines(path: String): Flow<String> = flow {
        val pairing = paired()
        val stop = Stop()
        try {
            // What the collector throws passes through untouched: only the connection's own failures are named.
            val lines = try {
                stream(pairing, path, stop)
            } catch (e: Exception) {
                throw failed(e, pairing)
            }
            reached(pairing)
            while (true) {
                val line = try {
                    blocking(stop) { lines.next() }
                } catch (e: Exception) {
                    throw failed(e, pairing)
                }
                emit(line ?: break)
            }
        } finally {
            // Whatever ends the collector ends the connection.
            stop.stop()
        }
    }

    private suspend fun stream(pairing: Pairing, path: String, stop: Stop): Lines {
        repeat(2) {
            val now = gate.withLock { record.pairing?.takeIf { it.device == pairing.device && !unlooked() } } ?: throw NoReply(NoReply.Why.NotPaired)
            val token = session(now)
            val opened = blocking(stop) { inner ->
                val wire = connector.connect(now.reach.origin, now.reach.trust, inner)
                if (wire.leaf != token.leaf) {
                    wire.close()
                    null
                } else {
                    wire.stream("$API/$path", token)
                }
            }
            if (opened != null && opened.status == 200) return opened
            opened?.close()
            sessions.drop(token)
            if (opened != null && opened.status != 401) throw Malformed("no stream: the server answered ${opened.status}")
        }
        throw Malformed("no stream: the server takes no session")
    }

    /** An answer came over a judged connection: a standing that said otherwise is over. */
    private fun reached(pairing: Pairing) {
        val now = state.value
        if (now is Standing.OtherCertificate && now.server.device == pairing.device) state.value = Standing.Paired(now.server)
        if (troubles.value == Trouble.NotKnown) troubles.value = null
    }

    /**
     * The handshake ended before a certificate was judged. A tunnel or a forwarded port does that while the server
     * behind it is down: it takes the connection, then drops it. It is no connection, and no word on the certificate.
     */
    private fun unjudged(e: CertificateRefused): Boolean = e.fault == CertificateRefused.Fault.Tls

    /** What a failed request means for the pairing, and what its caller is told. */
    private suspend fun failed(e: Exception, pairing: Pairing): NoReply = when (e) {
        is CancellationException -> throw e
        is NoReply -> e
        is CertificateRefused -> {
            if (e.fault == CertificateRefused.Fault.Changed) {
                gate.withLock {
                    val now = record.pairing
                    if (now != null && now.device == pairing.device && !now.waiting) state.value = Standing.OtherCertificate(server(now))
                }
            }
            NoReply(if (unjudged(e)) NoReply.Why.Offline else NoReply.Why.Certificate, e)
        }
        is Disowned -> {
            gate.withLock { if (record.pairing?.device == pairing.device) end(Ended.Revoked, tell = true) }
            scope.launch { farewell() }
            NoReply(NoReply.Why.NotPaired, e)
        }
        is SessionRefused -> when (e.word) {
            // Told to this phone's own signature alone: the phone was revoked, at the server or from it.
            "revoked", "denied", "expired" -> {
                gate.withLock { if (record.pairing?.device == pairing.device) end(Ended.Revoked, tell = false) }
                NoReply(NoReply.Why.NotPaired, e)
            }
            "leaf" -> NoReply(NoReply.Why.Certificate, CertificateRefused(CertificateRefused.Fault.NotServed, e))
            "signature" -> {
                // The server does not know this phone's key. Nothing is deleted on that word: the owner unpairs.
                troubles.value = Trouble.NotKnown
                NoReply(NoReply.Why.Closed, e)
            }
            else -> NoReply(NoReply.Why.Closed, e)
        }
        is TooLarge -> NoReply(NoReply.Why.TooLarge, e)
        is Malformed, is EOFException -> NoReply(NoReply.Why.Closed, e)
        is IOException -> NoReply(NoReply.Why.Offline, e)
        else -> NoReply(NoReply.Why.Closed, e)
    }

    // -----------------------------------------------------------------------------------------------------------------
    // Approver.

    override suspend fun sign(what: Signing): Signed {
        // One prompt at a time. A second one would take the first one's place on the screen, under a finger that is
        // already on its way: it is turned away, and its caller asks again.
        if (!prompting.tryLock()) return Signed.Cancelled
        try {
            // What :core made, and nothing of the caller's: the bytes are its own copy, and the words are written
            // from the values in them.
            return signOne(what)
        } finally {
            prompting.unlock()
        }
    }

    private suspend fun signOne(what: Signing): Signed {
        val pairing = gate.withLock { record.pairing?.takeUnless { it.waiting || unlooked() } } ?: return Signed.Cancelled
        val signed = vault.signApprover(pairing.keys, what)
        if (signed is Signed.Signature) return signed
        // No signature: the key may be why. It is looked at now, and a key that ended unpairs the phone.
        var ended = false
        gate.withLock {
            if (record.pairing?.device == pairing.device && blocking { vault.health(pairing.keys) } != Health.Alive) {
                look(record.pairing)
                ended = true
            }
        }
        if (!ended) return if (signed is Signed.KeyEnded) Signed.Cancelled else signed
        scope.launch { farewell() }
        return Signed.KeyEnded
    }

    // -----------------------------------------------------------------------------------------------------------------
    // Pairer.

    override fun validName(name: String): Boolean = name.length in 1..253 && name.split('.').all { label ->
        label.isNotEmpty() && label.first() != '-' && label.last() != '-' &&
            label.all { it in 'a'..'z' || it in '0'..'9' || it == '-' || it == '_' }
    }

    override suspend fun pair(code: PairingText, name: String): Failure? = gate.withLock {
        if (troubles.value == Trouble.Unreadable || troubles.value == Trouble.NoKeystore) return Failure.Unreadable
        if (record.pairing != null) return Failure.Paired
        if (!validName(name)) return Failure.Name
        val trust = Trust.Scanned(code.leaf)
        val id = ByteArray(8).also(SecureRandom()::nextBytes).joinToString("") { "%02x".format(it) }
        try {
            // The server must show the certificate the code names, before a key is made for it.
            // The same connection asks which versions of its API the server speaks: one that no longer speaks this
            // app's is not paired with. A server that answers something else is asked to pair, and says no itself.
            val seen = blocking { stop ->
                connector.connect(code.origin, trust, stop).use { wire ->
                    val hello = wire.exchange("GET", "$API/hello", limit = SMALL)
                    val told = if (hello.status == 200) Members.orNull(hello.body) else null
                    val versions = told?.numbers("versions")
                    if (hello.status == 410 || (versions != null && VERSION !in versions)) throw Stopped(Failure.Version)
                    updates.value = told?.numbers("ending")?.contains(VERSION) == true
                    Seen(wire.leaf, wire.system)
                }
            }
            val made = blocking { vault.make(id) }
            // One message for both keys. The approver key's prompt says the name that is in it (:core writes both).
            val message = PairingMessage(made.transport, made.approver, seen.leaf, name)
            val byTransport = blocking { vault.signTransport(id, message.bytes()) }
            val byApprover = when (val touched = vault.signApprover(id, message.signing())) {
                is Signed.Signature -> touched.bytes
                Signed.LockedOut -> throw Stopped(Failure.LockedOut)
                else -> throw Stopped(Failure.Cancelled)
            }
            val answer = blocking { stop ->
                connector.connect(code.origin, trust, stop).use { wire ->
                    // The same certificate, judged the same way, as a moment ago.
                    if (wire.leaf != seen.leaf || wire.system != seen.system) throw CertificateRefused(CertificateRefused.Fault.Changed)
                    wire.exchange(
                        "POST", "$API/pair",
                        body(
                            "name" to name,
                            "transport_key" to Base64Url.encode(made.transport.spki),
                            "approver_key" to Base64Url.encode(made.approver.point),
                            "leaf" to seen.leaf.text,
                            "sig_transport" to Base64Url.encode(byTransport),
                            "sig_approver" to Base64Url.encode(byApprover),
                            "app" to about.app, "version" to about.version, "security" to made.security,
                            version = true,
                        ),
                        limit = SMALL,
                    )
                }
            }
            if (answer.status != 200) {
                throw Stopped(
                    when (answer.status) {
                        404 -> Failure.NoPhones
                        410 -> Failure.Version
                        429 -> Failure.Limit
                        else -> when (refusal(answer).word) {
                            "leaf" -> Failure.Connection
                            else -> Failure.Refused
                        }
                    },
                )
            }
            val told = Members(answer.body)
            if (told.names != setOf("device", "code", "pending_until")) throw Malformed("not a pairing's answer")
            val device = told.need("device")
            val shown = told.need("code")
            if (!RecordFile.DEVICE.matches(device) || !CODE.matches(shown)) throw Malformed("not a pairing's answer")
            save(record.copy(pairing = Pairing(Reach(code.origin.url, !seen.system, seen.leaf), device, name, id, shown, ""), ended = null, renewed = false))
            troubles.value = null
            show()
            null
        } catch (e: CancellationException) {
            withContext(NonCancellable) { blocking { vault.delete(id) } }
            throw e
        } catch (e: Exception) {
            blocking { vault.delete(id) }
            failure(e)
        }
    }

    /** A step of pairing that ends with words of its own. */
    private class Stopped(val failure: Failure) : Exception(failure.name)

    private fun failure(e: Exception): Failure = when (e) {
        is Stopped -> e.failure
        is KeyRefused -> Failure.Hardware
        is NoBiometric -> Failure.NoBiometric
        is CertificateRefused -> when (e.fault) {
            CertificateRefused.Fault.NotScanned, CertificateRefused.Fault.Changed -> Failure.OtherCertificate
            CertificateRefused.Fault.Expired, CertificateRefused.Fault.NotYetValid -> Failure.CertificateDates
            else -> if (unjudged(e)) Failure.Offline else Failure.Connection
        }
        is SessionRefused -> when (e.word) {
            "signature" -> Failure.NotKnown
            "limit" -> Failure.Limit
            "leaf" -> Failure.Connection
            else -> Failure.Refused
        }
        is Malformed, is EOFException, is TooLarge -> Failure.Refused
        is IOException -> Failure.Offline
        else -> Failure.Refused
    }

    override suspend fun look(): Failure? {
        val pairing = gate.withLock { record.pairing?.takeIf { it.waiting && !unlooked() } } ?: return Failure.NotPaired
        return try {
            var credential = ""
            val token = sessions.token(pairing.reach, pairing.device, pairing.keys) { token, stop ->
                credential = known(pairing, pairing.reach, token, stop)
            }
            // A session opened: the step in the terminal was taken. From here on the phone is paired.
            gate.withLock {
                if (record.pairing == pairing) {
                    save(record.copy(pairing = pairing.copy(code = "", credential = credential, reach = pairing.reach.copy(leaf = token.leaf))))
                    show()
                }
            }
            null
        } catch (e: CancellationException) {
            throw e
        } catch (e: SessionRefused) {
            when (e.word) {
                "pending" -> null
                // Denied, timed out, or the waiting row is gone (a newer one took its place): it was not approved.
                in GONE -> {
                    gate.withLock { if (record.pairing == pairing) end(Ended.NotApproved, tell = false) }
                    null
                }
                else -> failure(e)
            }
        } catch (_: Disowned) {
            gate.withLock { if (record.pairing == pairing) end(Ended.NotApproved, tell = false) }
            null
        } catch (e: Exception) {
            failure(e)
        }
    }

    override suspend fun rescan(code: PairingText): Failure? = gate.withLock {
        val pairing = record.pairing?.takeUnless { it.waiting } ?: return Failure.NotPaired
        if (code.origin.url != pairing.reach.url) return Failure.OtherServer
        // Until the server at the scanned certificate has shown that it knows this phone, the pairing stays whole:
        // the record, both keys and the certificate it is held to. Nothing that server says before that ends it.
        var stood = false
        try {
            val seen = blocking { stop -> connector.connect(code.origin, Trust.Scanned(code.leaf), stop).use { Seen(it.leaf, it.system) } }
            val reach = Reach(pairing.reach.url, !seen.system, seen.leaf)
            // Before the phone holds itself to this certificate, the server behind it must know this phone: its
            // device, its credential and both of its keys. The keys stay as they are.
            sessions.drop()
            blocking { stop -> known(pairing, reach, sessions.open(reach, pairing.device, pairing.keys, stop), stop) }
            save(record.copy(pairing = pairing.copy(reach = reach), renewed = false))
            stood = true
            state.value = Standing.Paired(server(record.pairing!!))
            troubles.value = null
            null
        } catch (e: CancellationException) {
            throw e
        } catch (e: SessionRefused) {
            // "Revoked" from a server that has proved nothing yet is one word of anybody's who shows that
            // certificate: it does not unpair this phone. The server the phone is held to says it, or the owner does.
            if (e.word in setOf("revoked", "denied", "expired")) Failure.NotKnown else failure(e)
        } catch (_: Disowned) {
            Failure.NotKnown
        } catch (e: Exception) {
            failure(e)
        } finally {
            // A session that was opened at a certificate the phone is not held to is not kept.
            if (!stood) sessions.drop()
        }
    }

    override suspend fun forget() {
        gate.withLock {
            if (troubles.value == Trouble.Unreadable) {
                // The owner's word: the record nobody can read and every key of this app go, and the phone starts
                // from nothing. A pairing they stood for stays at the server until it is revoked there.
                blocking {
                    disk.discard()
                    vault.ids().forEach(vault::delete)
                }
                record = Record()
                troubles.value = null
                show()
            } else if (record.pairing?.waiting == true) {
                end(null, tell = false)
            } else if (record.pairing == null) {
                troubles.value = null
            }
        }
    }

    override suspend fun unpair() {
        gate.withLock { end(Ended.Unpaired, tell = true) }
        farewell()
    }

    override suspend fun renewalSeen() {
        gate.withLock { if (record.renewed) save(record.copy(renewed = false)) }
    }

    private companion object {
        const val MOST_LEAVING = 4

        private const val DAY = 24 * 60 * 60L

        /** How long a server this phone left is still told so: a week from the end of the pairing here. */
        const val LEAVING_SECONDS = 7 * DAY

        /** How often the transport key signs for a server that does not take the news, at most. */
        const val LEAVING_TRIES = 5

        /** The version of the owner API this app speaks, as hello writes it. */
        const val VERSION = "1"

        /** A phone's code as the server prints it. */
        val CODE = Regex("^[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$")

        /** Words that say the server has no such phone to open a session for, now or ever again. */
        val GONE = setOf("revoked", "denied", "expired", "signature")
    }
}
