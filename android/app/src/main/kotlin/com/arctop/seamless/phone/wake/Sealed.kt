package com.arctop.seamless.phone.wake

import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.PublicKey
import java.nio.ByteBuffer
import java.security.KeyFactory
import java.security.KeyPairGenerator
import java.security.SecureRandom
import java.security.spec.ECGenParameterSpec
import java.security.spec.PKCS8EncodedKeySpec
import java.security.spec.X509EncodedKeySpec
import javax.crypto.Cipher
import javax.crypto.KeyAgreement
import javax.crypto.Mac
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

/** What the server encrypts a push with, base64url: the phone's public point and its secret. Told to the server alone. */
data class PushKeys(val p256dh: String, val auth: String) {
    override fun toString(): String = "PushKeys"
}

/**
 * The keys of one registration for pushes: a P-256 pair and a 16-byte secret, as RFC 8291 has them.
 *
 * The private half is in the app's own memory and in a file that no backup takes (KeptFile), not in the keystore: the
 * keystore agrees keys only from Android 12 on, this app runs on 11, and one way for every phone is worth more here. It
 * guards a kind, an id and a time against the push service, and never any content: a push holds none. Whoever could
 * read the app's files could read those three. The keys that sign are other keys, and stay in the secure hardware.
 */
internal class PhoneKeys private constructor(private val private: ByteArray, private val point: ByteArray, private val secret: ByteArray) {
    val public: PushKeys get() = PushKeys(Base64Url.encode(point), Base64Url.encode(secret))

    /** The private half as the file keeps it (PKCS #8). */
    val kept: String get() = Base64Url.encode(private)

    /**
     * The message in [body]: `aes128gcm` (RFC 8188) with the keys of RFC 8291, in one record. Null for anything that is
     * not one whole message to these keys.
     */
    fun open(body: ByteArray): ByteArray? = try {
        require(body.size in HEAD + TAG + 1..LONGEST) { "not a push's size" }
        val salt = body.copyOf(SALT)
        val recordSize = ByteBuffer.wrap(body, SALT, 4).int.toUInt()
        require(body[SALT + 4].toInt() == POINT) { "not a P-256 point's length" }
        val server = body.copyOfRange(SALT + 5, HEAD)
        val record = body.copyOfRange(HEAD, body.size)
        // More would be a second record, and a push is one.
        require(record.size.toUInt() <= recordSize) { "more than one record" }

        val shared = KeyAgreement.getInstance("ECDH").run {
            init(KeyFactory.getInstance("EC").generatePrivate(PKCS8EncodedKeySpec(private)))
            // The platform refuses a point that is not on the curve.
            doPhase(KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(PublicKey.ofPoint(server).spki)), true)
            generateSecret()
        }
        val input = derive(secret, shared, "WebPush: info\u0000".toByteArray() + point + server, 32)
        val key = derive(salt, input, "Content-Encoding: aes128gcm\u0000".toByteArray(), 16)
        val nonce = derive(salt, input, "Content-Encoding: nonce\u0000".toByteArray(), 12)
        val plain = Cipher.getInstance("AES/GCM/NoPadding").run {
            init(Cipher.DECRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(8 * TAG, nonce))
            doFinal(record)
        }
        // The message, the mark of a last record, and zeros.
        val end = plain.indexOfLast { it != 0.toByte() }
        require(end >= 0 && plain[end] == LAST) { "not a last record" }
        plain.copyOf(end)
    } catch (_: Exception) {
        null
    }

    companion object {
        private const val SALT = 16
        private const val POINT = 65
        private const val TAG = 16

        /** The salt, the record size, the point's length and the point. */
        private const val HEAD = SALT + 4 + 1 + POINT
        private const val LAST: Byte = 2

        /** The most a push service has to carry (RFC 8030). */
        private const val LONGEST = 4096

        /** HKDF (RFC 5869) with SHA-256, for at most one block. */
        private fun derive(salt: ByteArray, input: ByteArray, info: ByteArray, size: Int): ByteArray =
            mac(mac(salt, input), info + 1).copyOf(size)

        private fun mac(key: ByteArray, text: ByteArray): ByteArray = Mac.getInstance("HmacSHA256").run {
            init(SecretKeySpec(key, "HmacSHA256"))
            doFinal(text)
        }

        fun make(): PhoneKeys {
            val pair = KeyPairGenerator.getInstance("EC").run {
                initialize(ECGenParameterSpec("secp256r1"))
                generateKeyPair()
            }
            return PhoneKeys(pair.private.encoded, PublicKey.ofSpki(pair.public.encoded).point, ByteArray(16).also(SecureRandom()::nextBytes))
        }

        fun of(kept: String, public: PushKeys): PhoneKeys? = try {
            PhoneKeys(Base64Url.decode(kept), Base64Url.decode(public.p256dh), Base64Url.decode(public.auth))
        } catch (_: Exception) {
            null
        }
    }
}
