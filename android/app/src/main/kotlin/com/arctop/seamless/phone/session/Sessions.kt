package com.arctop.seamless.phone.session

import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.SessionMessage
import com.arctop.seamless.phone.net.Answer
import com.arctop.seamless.phone.net.Connector
import com.arctop.seamless.phone.net.Malformed
import com.arctop.seamless.phone.net.Members
import com.arctop.seamless.phone.net.Stop
import com.arctop.seamless.phone.net.Token
import com.arctop.seamless.phone.net.blocking
import com.arctop.seamless.phone.net.body
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.io.IOException

/** The owner API's root. This app speaks version 1 of it, and names it in every path. */
internal const val API = "/api/owner/v1"

/** The most this app reads of an answer about a pairing or a session. */
internal const val SMALL = 16 shl 10

/**
 * The server opened no session, or refused a pairing. [word] is its own fixed word: for a phone that proved its key,
 * what it is now (pending, denied, expired, revoked); otherwise signature, ticket, leaf, limit, or another.
 */
class SessionRefused(val word: String, val status: Int) : IOException("the server refused: $word ($status)")

internal fun refusal(answer: Answer): SessionRefused =
    SessionRefused(Members.orNull(answer.body)?.text("reason")?.take(32).orEmpty(), answer.status)

/**
 * This phone's session at the server: a token it gets for a signature by the transport key, with no prompt.
 *
 * The token is kept here, in memory, and nowhere else. It is good for 15 minutes at the server and is never
 * renewed: when it is too old, or the server no longer knows it, another is opened, silently. However many callers
 * wait, one opening runs, and the others take what it brought.
 *
 * Time is counted on a clock that only goes forward. The phone's date decides nothing here, and the server's
 * "expires_at" is not compared with it: a phone whose clock is wrong opens sessions as any other.
 */
internal class Sessions(
    private val connector: Connector,
    private val sign: (keys: String, message: ByteArray) -> ByteArray,
    private val mono: () -> Long,
) {
    private class Held(val token: Token, val device: String, val since: Long)

    private val opening = Mutex()

    @Volatile
    private var held: Held? = null

    /** Forgets the token. The server is not told: it forgets by itself. */
    fun drop() {
        held = null
    }

    /** Forgets this token, when it is still the one held. */
    fun drop(token: Token) {
        if (held?.token === token) held = null
    }

    private fun young(device: String): Token? = held?.takeIf { it.device == device && mono() - it.since < LIFE }?.token

    /**
     * The token to use: the one held, or a new one. [check] runs on a new one before anybody gets it, and a token
     * it throws over is never held.
     */
    suspend fun token(reach: Reach, device: String, keys: String, check: (Token, Stop) -> Unit): Token {
        young(device)?.let { return it }
        return opening.withLock {
            young(device) ?: blocking { stop -> open(reach, device, keys, stop).also { check(it, stop) } }
                .also { held = Held(it, device, mono()) }
        }
    }

    /**
     * Begins, signs and opens: two requests, each on a connection of its own. What is signed names the certificate
     * of the very connection the signature is sent on, so a signature caught on one connection opens nothing on
     * another. Throws [SessionRefused] with the server's word.
     */
    fun open(reach: Reach, device: String, keys: String, stop: Stop): Token {
        var refused: SessionRefused? = null
        repeat(2) {
            val begun = connector.connect(reach.origin, reach.trust, stop).use { wire ->
                wire.exchange("POST", "$API/session/begin", body("device" to device), limit = SMALL)
            }
            if (begun.status != 200) throw refusal(begun)
            val ticket = Members(begun.body)
            if (ticket.names != setOf("ticket", "challenge")) throw Malformed("not a ticket")
            val challenge = Base64Url.decode(ticket.need("challenge"))
            var token: Token? = null
            val opened = connector.connect(reach.origin, reach.trust, stop).use { wire ->
                val message = SessionMessage(device, ticket.need("ticket"), challenge, wire.leaf).bytes()
                val answer = wire.exchange(
                    "POST", "$API/session",
                    body(
                        "device" to device, "ticket" to ticket.need("ticket"), "leaf" to wire.leaf.text,
                        "sig" to Base64Url.encode(sign(keys, message)),
                    ),
                    limit = SMALL,
                )
                if (answer.status == 200) {
                    val secret = Members(answer.body).need("token")
                    if (!FORM.matches(secret)) throw Malformed("not a session token")
                    token = Token(secret, wire.leaf)
                }
                answer
            }
            token?.let { return it }
            val no = refusal(opened)
            // A ticket from before the server restarted fails as a signature does: once more, from the start.
            if (no.word != "signature" && no.word != "ticket") throw no
            refused = no
        }
        throw refused ?: IOException("no session")
    }

    private companion object {
        /** A minute less than the server gives: a request on its way is not caught by the end. */
        const val LIFE = 14 * 60_000L

        val FORM = Regex("^seamless_ps_[A-Za-z0-9_-]{43}$")
    }
}
