package com.arctop.seamless.phone.wake

import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.Json
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test
import java.io.File
import java.security.KeyPairGenerator
import java.security.spec.ECGenParameterSpec
import java.time.Instant

/** What the server's own sender makes, read where its test writes it (internal/push/testdata/wakes.json): never a copy. */
internal object Sent {
    class One(val kind: String, val message: ByteArray, val body: ByteArray)

    private val file = Json.parse(File("../../internal/push/testdata/wakes.json").readBytes()) as Json.Obj

    private fun Json.text(name: String): String = ((this as Json.Obj).members[name] as? Json.Text)?.value.orEmpty()

    private fun one(value: Json) = One(value.text("kind"), value.text("message").toByteArray(), Base64Url.decode(value.text("body")))

    val wakes: List<One> = (file.members.getValue("wakes") as Json.Arr).values.map(::one)
    val longest: One = one(file.members.getValue("longest"))

    private val phone = file.members.getValue("phone")
    val public = PushKeys(phone.text("p256dh"), phone.text("auth"))
    val private: String = phone.text("private_key")
    val keys: PhoneKeys get() = PhoneKeys.of(private, public)!!
}

class WakeTest {
    private val id = "01MAQ0000000000000000000AA"
    private val good = """{"id":"$id","kind":"access","ts":"2026-12-26T09:30:00.000000000Z","v":1}"""

    private fun read(text: String) = Wake.read(text.toByteArray())

    @Test
    fun everyWakeTheServerSendsIsOpenedAndRead() {
        assertEquals("the kinds this app knows are the ones the server wakes for", Sent.wakes.map { it.kind }.toSet(), Wake.KINDS)
        for (one in Sent.wakes) {
            val message = Sent.keys.open(one.body)
            assertArrayEquals(one.kind, one.message, message)
            val wake = Wake.read(message!!)!!
            assertEquals(one.kind, wake.kind)
            assertEquals("2026-12-26T12:00", wake.at.toString().take(16))
            assertEquals("one length for every kind", Sent.wakes[0].body.size, one.body.size)
        }
        // As long as a message can be, it opens; it is no wake.
        assertEquals(255, Sent.keys.open(Sent.longest.body)!!.size)
        assertNull(Wake.read(Sent.longest.message))
    }

    /** RFC 8291, section 5: the published body comes out as the published text, with the published keys. */
    @Test
    fun thePublishedExampleOpens() {
        val body = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_y" +
            "l95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
        assertEquals("When I grow up, I want to be a watermelon", String(Sent.keys.open(Base64Url.decode(body))!!))
    }

    @Test
    fun aMessageThatIsNotExactlyAWakeIsNone() {
        val read = read(good)!!
        assertEquals(id, read.id)
        assertEquals(Instant.parse("2026-12-26T09:30:00Z"), read.at)
        val ts = "\"ts\":\"2026-12-26T09:30:00.000000000Z\""
        val refused = mapOf(
            "nothing" to "",
            "a missing member" to """{"id":"$id","kind":"access",$ts}""",
            "another missing member" to """{"id":"$id",$ts,"v":1}""",
            "an extra member" to """{"id":"$id","item":"access:$id","kind":"access",$ts,"v":1}""",
            "an extra member at the end" to good.dropLast(1) + ""","w":1}""",
            "a doubled member" to """{"id":"$id","kind":"access","kind":"access",$ts,"v":1}""",
            "another version" to good.replace("\"v\":1", "\"v\":2"),
            "a longer version" to good.replace("\"v\":1", "\"v\":10"),
            "a version of another type" to good.replace("\"v\":1", "\"v\":\"1\""),
            "an id of another type" to good.replace("\"$id\"", "1"),
            "a kind of another type" to good.replace("\"access\"", "[\"access\"]"),
            "a time of another type" to good.replace(ts, "\"ts\":1766741400"),
            "a kind the server does not wake for" to good.replace("access", "mishaps"),
            "a kind nobody has" to good.replace("access", "anything"),
            "an id that is no ULID" to good.replace(id, "access:$id"),
            "an id that is too short" to good.replace(id, id.dropLast(1)),
            "an id past the last ULID" to good.replace(id, "8" + id.drop(1)),
            "an id with a letter no ULID has" to good.replace(id, id.dropLast(1) + "U"),
            "a day no calendar has" to good.replace("2026-12-26", "2026-12-36"),
            "a time without its fraction" to good.replace(".000000000Z", "Z"),
            "another order" to """{"kind":"access","id":"$id",$ts,"v":1}""",
            "a space" to good.replace(",", ", "),
            "something after it" to "$good ",
            "two of them" to good + good,
        )
        for ((what, text) in refused) assertNull(what, read(text))
        assertNull("too long", read(good.dropLast(1).padEnd(255, ' ') + "}"))
        assertNull("far too long", Wake.read(ByteArray(1 shl 20) { '{'.code.toByte() }))
    }

    @Test
    fun aBodyThatIsNotOneWholeMessageToThisPhoneIsNotOpened() {
        val body = Sent.wakes[0].body
        assertNotNull(Sent.keys.open(body))
        fun changed(at: Int, to: Int = body[at].toInt() xor 1) = body.copyOf().also { it[at] = to.toByte() }
        val refused = mapOf(
            "nothing" to ByteArray(0),
            "its head alone" to body.copyOf(86),
            "cut short" to body.copyOf(body.size - 1),
            "longer" to body + 0,
            "another salt" to changed(0),
            "a record size too small for it" to body.copyOf().also { it[18] = 0; it[19] = 64 },
            "another key length" to changed(20, 64),
            "a point off the curve" to changed(60),
            "a compressed point" to changed(21, 2),
            "another message" to changed(100),
            "another tag" to changed(body.size - 1),
            "too long to be a push" to body.copyOf(4097),
        )
        for ((what, one) in refused) assertNull(what, Sent.keys.open(one))
        assertNull("for another phone", PhoneKeys.make().open(body))
        assertNull("another secret", PhoneKeys.of(Sent.private, Sent.public.copy(auth = PhoneKeys.make().public.auth))!!.open(body))
    }

    @Test
    fun aRecordThatDoesNotSayItIsTheLastIsNotOpened() {
        // Sealed here with the phone's own derivation: what a sender that breaks the rule of one record would send.
        assertArrayEquals("message".toByteArray(), Sent.keys.open(Sealing.body(Sent.public, "message".toByteArray() + 2 + 0 + 0)))
        assertNull("more records to come", Sent.keys.open(Sealing.body(Sent.public, "message".toByteArray() + 1)))
        assertNull("no end mark", Sent.keys.open(Sealing.body(Sent.public, ByteArray(20))))
    }

    @Test
    fun everyRegistrationHasKeysOfItsOwnAndTheyComeBackFromTheFile() {
        val one = PhoneKeys.make()
        val other = PhoneKeys.make()
        assertNotEquals(one.public.p256dh, other.public.p256dh)
        assertNotEquals(one.public.auth, other.public.auth)
        assertEquals("what the server takes: an uncompressed point and 16 bytes", listOf(87, 22), listOf(one.public.p256dh.length, one.public.auth.length))
        val body = Sealing.body(one.public, good.toByteArray() + 2)
        assertArrayEquals(good.toByteArray(), PhoneKeys.of(one.kept, one.public)!!.open(body))
        assertNull(PhoneKeys.of("", PushKeys("", ""))?.open(body))
        assertEquals("no log line holds them", "PushKeys", one.public.toString())
    }
}

/** The sender's half of RFC 8291, for keys a test has just made. The vectors hold it, and the phone's half, to the server's. */
internal object Sealing {
    fun body(phone: PushKeys, record: ByteArray): ByteArray {
        val pair = KeyPairGenerator.getInstance("EC").apply { initialize(ECGenParameterSpec("secp256r1")) }.generateKeyPair()
        val server = com.arctop.seamless.phone.core.PublicKey.ofSpki(pair.public.encoded).point
        val point = Base64Url.decode(phone.p256dh)
        val shared = javax.crypto.KeyAgreement.getInstance("ECDH").run {
            init(pair.private)
            val spki = com.arctop.seamless.phone.core.PublicKey.ofPoint(point).spki
            doPhase(java.security.KeyFactory.getInstance("EC").generatePublic(java.security.spec.X509EncodedKeySpec(spki)), true)
            generateSecret()
        }
        fun mac(key: ByteArray, text: ByteArray) = javax.crypto.Mac.getInstance("HmacSHA256").run {
            init(javax.crypto.spec.SecretKeySpec(key, "HmacSHA256"))
            doFinal(text)
        }
        val salt = ByteArray(16) { it.toByte() }
        val prk = mac(salt, mac(mac(Base64Url.decode(phone.auth), shared), "WebPush: info\u0000".toByteArray() + point + server + 1))
        val key = mac(prk, "Content-Encoding: aes128gcm\u0000".toByteArray() + 1).copyOf(16)
        val nonce = mac(prk, "Content-Encoding: nonce\u0000".toByteArray() + 1).copyOf(12)
        val sealed = javax.crypto.Cipher.getInstance("AES/GCM/NoPadding").run {
            init(javax.crypto.Cipher.ENCRYPT_MODE, javax.crypto.spec.SecretKeySpec(key, "AES"), javax.crypto.spec.GCMParameterSpec(128, nonce))
            doFinal(record)
        }
        return salt + byteArrayOf(0, 0, 16, 0, 65) + server + sealed
    }
}
