package com.arctop.seamless.phone.rig

import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.Leaf
import com.arctop.seamless.phone.core.PairingMessage
import com.arctop.seamless.phone.core.PublicKey
import com.arctop.seamless.phone.core.SessionMessage
import com.arctop.seamless.phone.rig.TestServer.Companion.respond
import java.security.KeyFactory
import java.security.Signature
import java.security.spec.X509EncodedKeySpec
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicInteger
import kotlin.random.Random

/**
 * The server's half of pairing and sessions, as section 3 and 4 of the design have it, small enough for a test: it
 * verifies both pairing signatures and the session's signature over the messages built again, tells a phone's status
 * to a valid signature alone, and knows a token until it "restarts".
 */
class FakeApi {
    class Row(val name: String, val transport: PublicKey, val approver: PublicKey, val code: String) {
        @Volatile var status = "pending"
        @Volatile var credential = ""
    }

    val rows = ConcurrentHashMap<String, Row>()
    private val tokens = ConcurrentHashMap<String, String>()
    @Volatile private var secret = Random.nextLong()
    val pairs = AtomicInteger()
    val begins = AtomicInteger()
    val opens = AtomicInteger()
    val revokes = AtomicInteger()

    /** Every token a request carried, with the certificate of the connection it came on. */
    val bearers = java.util.concurrent.CopyOnWriteArrayList<Pair<String, Leaf>>()

    /** What `GET device` says the credential is, when a test wants the server to name another. */
    @Volatile var credentialTold: String? = null

    /** A server that takes every signature and never the news: it opens no session, and says nothing a phone can act on. */
    @Volatile var deaf = false

    /** The same for the transport key's fingerprint. */
    @Volatile var fingerprintTold: String? = null

    fun approve(device: String) {
        rows.getValue(device).apply {
            credential = "01CREDENTIAL" + device.takeLast(14)
            status = "active"
        }
    }

    fun revoke(device: String) {
        rows.getValue(device).status = "revoked"
        tokens.values.removeIf { it == device }
    }

    /** The process starts again: no token and no ticket of before is known. */
    fun restart() {
        tokens.clear()
        secret = Random.nextLong()
    }

    private fun verified(spki: ByteArray, message: ByteArray, signature: ByteArray): Boolean = try {
        Signature.getInstance("SHA256withECDSA").run {
            initVerify(KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(spki)))
            update(message)
            verify(signature)
        }
    } catch (_: Exception) {
        false
    }

    private fun no(status: Int, reason: String) = respond(status, """{"error":"no","reason":"$reason"}""")

    private fun members(body: ByteArray): Map<String, String> =
        (Json.parse(body) as Json.Obj).members.mapValues { (it.value as? Json.Text)?.value ?: "1" }

    private fun challenge(ticket: String, device: String): ByteArray =
        java.security.MessageDigest.getInstance("SHA-256").digest("$secret $ticket $device".toByteArray())

    fun answer(request: Request): ByteArray {
        request.bearer?.let { bearers += it to request.leaf }
        val path = request.path.removePrefix("/api/owner/v1/")
        return when (path) {
            "pair" -> {
                pairs.incrementAndGet()
                val m = members(request.body)
                if (m.keys != setOf("v", "name", "transport_key", "approver_key", "leaf", "sig_transport", "sig_approver", "app", "version", "security")) {
                    return no(400, "input")
                }
                if (m.getValue("leaf") != request.leaf.text) return no(403, "leaf")
                val transport = PublicKey.ofSpki(Base64Url.decode(m.getValue("transport_key")))
                val approver = PublicKey.ofPoint(Base64Url.decode(m.getValue("approver_key")))
                val message = PairingMessage(transport, approver, request.leaf, m.getValue("name")).bytes()
                val both = verified(transport.spki, message, Base64Url.decode(m.getValue("sig_transport"))) &&
                    verified(approver.spki, message, Base64Url.decode(m.getValue("sig_approver")))
                if (!both) return no(403, "signature")
                val device = "01PH0NE" + (1..19).map { "0123456789ABCDEFGHJKMNPQRSTVWXYZ".random() }.joinToString("")
                rows[device] = Row(m.getValue("name"), transport, approver, "ABCD-EFGH")
                respond(200, """{"device":"$device","code":"ABCD-EFGH","pending_until":"2030-01-01T00:00:00Z"}""")
            }
            "session/begin" -> {
                begins.incrementAndGet()
                val device = members(request.body).getValue("device")
                val ticket = "v1.2000000000." + Base64Url.encode(Random.nextBytes(16))
                respond(200, """{"ticket":"$ticket","challenge":"${Base64Url.encode(challenge(ticket, device))}"}""")
            }
            "session" -> {
                opens.incrementAndGet()
                if (deaf) return respond(500, """{"error":"try again"}""")
                val m = members(request.body)
                if (m.getValue("leaf") != request.leaf.text) return no(403, "leaf")
                val row = rows[m.getValue("device")] ?: return no(403, "signature")
                val message = SessionMessage(
                    m.getValue("device"), m.getValue("ticket"), challenge(m.getValue("ticket"), m.getValue("device")), request.leaf,
                ).bytes()
                if (!verified(row.transport.spki, message, Base64Url.decode(m.getValue("sig")))) return no(403, "signature")
                if (row.status != "active") return no(403, row.status)
                val token = "seamless_ps_" + Base64Url.encode(Random.nextBytes(32))
                tokens[token] = m.getValue("device")
                respond(200, """{"token":"$token","expires_at":"1999-01-01T00:00:00Z"}""")
            }
            else -> {
                val device = request.bearer?.let { tokens[it] } ?: return no(401, "session")
                val row = rows.getValue(device)
                when (path) {
                    "device" -> respond(
                        200,
                        """{"device":"$device","name":"${row.name}","fingerprint":"${fingerprintTold ?: row.transport.transportFingerprint.text}",""" +
                            """"approver_fingerprint":"${row.approver.approverFingerprint}","credential":"${credentialTold ?: row.credential}",""" +
                            """"app":"a","version":"1","security":"tee","session_expires_at":"2030-01-01T00:00:00Z"}""",
                    )
                    "device/revoke" -> {
                        revokes.incrementAndGet()
                        revoke(device)
                        respond(200, """{"device":"$device","status":"revoked"}""")
                    }
                    else -> respond(200, """{"path":"$path"}""")
                }
            }
        }
    }
}
