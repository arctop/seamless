package com.arctop.seamless.phone

import android.content.Intent
import android.os.Build
import android.os.SystemClock
import android.security.keystore.KeyInfo
import android.util.Base64
import com.arctop.seamless.phone.core.Leaf
import com.arctop.seamless.phone.core.UnlockMessage
import com.arctop.seamless.phone.keys.AndroidVault
import com.arctop.seamless.phone.keys.Health
import com.arctop.seamless.phone.keys.KeyRefused
import com.arctop.seamless.phone.keys.NoBiometric
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.link.NoReply
import com.arctop.seamless.phone.link.Signed
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.lock.ChoiceFile
import com.arctop.seamless.phone.net.AndroidTrust
import com.arctop.seamless.phone.net.CertificateRefused
import com.arctop.seamless.phone.net.Connector
import com.arctop.seamless.phone.net.Shown
import com.arctop.seamless.phone.net.Trust
import com.arctop.seamless.phone.pair.PairingText
import com.arctop.seamless.phone.session.About
import com.arctop.seamless.phone.session.PhoneLink
import com.arctop.seamless.phone.session.RecordFile
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeoutOrNull
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.ByteArrayInputStream
import java.security.KeyFactory
import java.security.KeyStore
import java.security.PrivateKey
import java.security.Signature
import java.security.SignatureException
import java.security.cert.CertificateException
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.security.spec.X509EncodedKeySpec
import javax.net.ssl.HttpsURLConnection

/**
 * The keys, the prompt and Android's own TLS, on a phone or an emulator.
 *
 * [keystore] and [untouched] need nothing else. The others are steps of one walk against a server, run one by one by
 * whoever holds the server's terminal and the sensor: `line` is the server's pairing line, `cert` its certificate
 * (DER, base64), `name` the phone's name. Each step starts the pairing half anew from the disk, as a start of the
 * app does.
 *
 * An emulator keeps its keys in software, so the app itself refuses to pair on one ([keystore] shows it). The walk
 * goes on with the one switch that exists for it, [AndroidVault.Hardware.NotOnAnEmulatorUnderTest]; every other rule
 * holds as on a phone.
 */
class OnDeviceTest {
    private val rig = Rig.instance
    private val context = rig.targetContext
    private val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }

    private fun argument(name: String): String = Rig.arguments.getString(name) ?: throw AssertionError("this step needs -e $name")

    private fun vault() = AndroidVault(context, AndroidVault.Hardware.NotOnAnEmulatorUnderTest)

    private fun link(): PhoneLink = PhoneLink(
        vault(), Connector(AndroidTrust()), RecordFile(context.noBackupFilesDir), About(context.packageName, "under-test"),
        CoroutineScope(SupervisorJob() + Dispatchers.Default), mono = SystemClock::elapsedRealtime,
    ).also { runBlocking { it.start().join() } }

    /** The prompt is shown to an app in front only. */
    private fun front() {
        rig.startActivitySync(Intent(context, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    }

    private fun aliases(): List<String> = store.aliases().toList().filter { it.startsWith("seamless.phone.") }

    private fun info(alias: String): KeyInfo {
        val key = store.getKey(alias, null) as PrivateKey
        return KeyFactory.getInstance(key.algorithm, "AndroidKeyStore").getKeySpec(key, KeyInfo::class.java)
    }

    private fun verified(spki: ByteArray, message: ByteArray, signature: ByteArray): Boolean =
        Signature.getInstance("SHA256withECDSA").run {
            initVerify(KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(spki)))
            update(message)
            verify(signature)
        }

    @Test
    fun keystore() {
        Rig.say("ANDROID sdk=${Build.VERSION.SDK_INT} model=${Build.MODEL} build=${Build.FINGERPRINT}")
        // The app's own rule first: what does this device's keystore make, and is it taken?
        val strict = AndroidVault(context)
        val outcome = try {
            "made, security=" + strict.make("strict0").security
        } catch (e: KeyRefused) {
            "refused: " + e.faults
        } catch (e: NoBiometric) {
            "no biometric: " + e.cause
        }
        Rig.say("STRICT $outcome")
        strict.delete("strict0")
        assertTrue("a refused key is left nowhere", aliases().none { "strict0" in it })
        val vault = vault()
        val made = try {
            vault.make("probe0")
        } catch (e: NoBiometric) {
            Rig.say("LENIENT no biometric: ${e.cause}")
            throw e
        }
        for (which in listOf("transport", "approver")) {
            val about = info("seamless.phone.probe0.$which")
            val level = if (Build.VERSION.SDK_INT >= 31) about.securityLevel.toString() else "n/a"
            @Suppress("DEPRECATION")
            val inside = about.isInsideSecureHardware
            Rig.say(
                "KEY $which level=$level inside=$inside auth=${about.isUserAuthenticationRequired} " +
                    "type=${about.userAuthenticationType} seconds=${about.userAuthenticationValidityDurationSeconds} " +
                    "enrollment=${about.isInvalidatedByBiometricEnrollment} enforced=${about.isUserAuthenticationRequirementEnforcedBySecureHardware} " +
                    "origin=${about.origin} purposes=${about.purposes} digests=${about.digests.toList()} size=${about.keySize}",
            )
        }
        Rig.say("LENIENT security=${made.security} transport=${made.transport.transportFingerprint} approver=${made.approver.approverFingerprint}")
        assertEquals(Health.Alive, vault.health("probe0"))
        assertEquals(made.transport.transportFingerprint, vault.keys("probe0")!!.first.transportFingerprint)
        assertTrue("probe0" in vault.ids())
        vault.delete("probe0")
        assertEquals(Health.Missing, vault.health("probe0"))
        assertNull(vault.keys("probe0"))
    }

    @Test
    fun untouched() {
        val vault = vault()
        val made = vault.make("probe1")
        try {
            val message = "a message".toByteArray()
            // The transport key signs with no prompt.
            assertTrue(verified(made.transport.spki, message, vault.signTransport("probe1", message)))
            // The approver key starts a signature with no prompt, which is how the app learns that it lives, and
            // finishes none without a touch.
            val key = store.getKey("seamless.phone.probe1.approver", null) as PrivateKey
            val signature = Signature.getInstance("SHA256withECDSA")
            signature.initSign(key)
            signature.update(message)
            val refused = assertThrows(SignatureException::class.java) { signature.sign() }
            Rig.say("UNTOUCHED the approver key signed nothing: $refused / ${refused.cause}")
            // Neither key can be taken out.
            assertNull(key.encoded)
            assertNull((store.getKey("seamless.phone.probe1.transport", null) as PrivateKey).encoded)
        } finally {
            vault.delete("probe1")
        }
    }

    /** Needs the camera permission: `adb shell pm grant <the app> android.permission.CAMERA`. */
    @Test
    fun camera() {
        val read = java.util.concurrent.LinkedBlockingQueue<String>()
        var frames = 0
        var size = ""
        val camera = com.arctop.seamless.phone.pair.CameraFrames(
            context,
            { luma, width, height ->
                frames++
                size = "${width}x$height, ${luma.size} bytes, ${luma.toSet().size} shades"
                if (luma.size == width * height && frames >= 3) "what the decoder read" else null
            },
        ) { read += it }
        camera.start(null)
        val text = read.poll(20, java.util.concurrent.TimeUnit.SECONDS)
        camera.close()
        Rig.say("CAMERA frames=$frames of $size; handed on: $text")
        assertEquals("what the decoder read", text)
    }

    @Test
    fun trust() {
        val line = PairingText.parse(argument("line"))
        val certificate = CertificateFactory.getInstance("X.509")
            .generateCertificate(ByteArrayInputStream(Base64.decode(argument("cert"), Base64.DEFAULT))) as X509Certificate
        val system = AndroidTrust()
        // Android's own word on a certificate nobody vouches for.
        val no = assertThrows(CertificateException::class.java) { system.validate(arrayOf(certificate), "ECDHE_ECDSA", line.origin.host) }
        Rig.say("TRUST the system does not vouch: $no")
        // The phone's store of authorities: a certificate it does not hold did not come with the system, and every one
        // it holds under an alias of the system's did. This is the part only a device shows: the aliases' form.
        assertFalse(system.shipped(certificate))
        val store = java.security.KeyStore.getInstance("AndroidCAStore").apply { load(null) }
        val aliases = store.aliases().toList()
        val ofSystem = aliases.filter { it.startsWith("system:") }
        Rig.say("TRUST the store holds ${aliases.size} authorities, ${ofSystem.size} of the system's; others: ${(aliases - ofSystem.toSet()).take(3)}")
        assertTrue(ofSystem.isNotEmpty())
        assertTrue(system.shipped(store.getCertificate(ofSystem.first()) as X509Certificate))
        // Android's own check of a name takes the session that only names the certificates.
        val verifier = HttpsURLConnection.getDefaultHostnameVerifier()
        assertTrue(verifier.verify(line.origin.host, Shown(arrayOf(certificate))))
        assertFalse(verifier.verify("other.example.test", Shown(arrayOf(certificate))))
        Rig.say("TRUST the platform's name check is ${verifier.javaClass.name}")
        val connector = Connector(system)
        // Pinned: this certificate and no other. Several in a row: each is judged, none takes up an earlier session.
        repeat(3) {
            val wire = connector.connect(line.origin, Trust.Pinned(line.leaf))
            assertEquals(line.leaf, wire.leaf)
            Rig.say("TRUST pinned connection $it answered ${wire.exchange("GET", "/api/owner/v1/device").status}")
        }
        val other = Leaf.parse("0".repeat(64))
        assertEquals(CertificateRefused.Fault.Changed, assertThrows(CertificateRefused::class.java) { connector.connect(line.origin, Trust.Pinned(other)) }.fault)
        assertEquals(CertificateRefused.Fault.NotScanned, assertThrows(CertificateRefused::class.java) { connector.connect(line.origin, Trust.Scanned(other)) }.fault)
        // System mode does not take it; scanned, it is held to by itself.
        assertEquals(CertificateRefused.Fault.Untrusted, assertThrows(CertificateRefused::class.java) { connector.connect(line.origin, Trust.System) }.fault)
        val scanned = connector.connect(line.origin, Trust.Scanned(line.leaf))
        assertFalse(scanned.system)
        scanned.close()
        Rig.say("TRUST pinned, scanned and system mode behave on this device's TLS")
    }

    @Test
    fun pair() {
        front()
        val link = link()
        assertEquals(Standing.NotPaired::class, link.standing.value::class)
        // Whoever runs this touches the sensor when the prompt is up.
        val failure = runBlocking { link.pair(PairingText.parse(argument("line")), argument("name")) }
        assertNull(failure)
        val waiting = link.standing.value as Standing.Waiting
        Rig.say("WAITING name=${waiting.name} code=${waiting.code} transport=${waiting.transport} approver=${waiting.approver} server=${waiting.server}")
        assertNull(runBlocking { link.look() })
        assertTrue("it waits for the terminal", link.standing.value is Standing.Waiting)
    }

    @Test
    fun cancelled() {
        front()
        val link = link()
        // Nobody touches the sensor: the test turns the prompt away itself, by leaving.
        val failure = runBlocking {
            withTimeoutOrNull(6000) { link.pair(PairingText.parse(argument("line")), argument("name")) }
        }
        Rig.say("CANCELLED pair returned $failure, standing ${link.standing.value}")
        runBlocking { delay(1000) }
        assertEquals(Standing.NotPaired::class, link.standing.value::class)
        assertTrue("no key is left", aliases().isEmpty())
    }

    @Test
    fun paired() {
        val link = link()
        // The start asks the server by itself while the phone waits: it may be paired already.
        if (link.standing.value is Standing.Waiting) assertNull(runBlocking { link.look() })
        val paired = link.standing.value as Standing.Paired
        Rig.say("PAIRED device=${paired.server.device} credential=${paired.server.credential} pinned=${paired.server.pinned} approver=${link.fingerprint}")
        val reply = runBlocking { link.get("device") }
        assertEquals(200, reply.status)
        Rig.say("DEVICE ${String(reply.body).trim()}")
        // One touch, one signature, by the approver key, over exactly these bytes. The app lock would ask for a touch of
        // its own as the app comes to the front: it is off for this pairing here.
        ChoiceFile(context.noBackupFilesDir).write(paired.server.device)
        front()
        val what = UnlockMessage(paired.server.device, paired.server.credential, "example-ops", "01PH0NE0000000000000000003", ByteArray(32)).signing()
        val message = what.message()
        val signed = runBlocking { link.sign(what) }
        Rig.say("SIGNED ${signed::class.simpleName}")
        val spki = vault().keys(vault().ids().single())!!.second.spki
        assertTrue(verified(spki, message, (signed as Signed.Signature).bytes))
    }

    @Test
    fun reopen() {
        val link = link()
        assertTrue(link.standing.value is Standing.Paired)
        val reply = runBlocking { link.get("device") }
        assertEquals(200, reply.status)
        Rig.say("REOPEN ${String(reply.body).trim()}")
    }

    @Test
    fun revoked() {
        val link = link()
        val why = assertThrows(NoReply::class.java) { runBlocking { link.get("device") } }
        assertEquals(NoReply.Why.NotPaired, why.why)
        assertEquals(Standing.NotPaired(Ended.Revoked), link.standing.value)
        assertTrue("both keys are gone", aliases().isEmpty())
        Rig.say("REVOKED the phone unpaired itself")
    }

    @Test
    fun keydead() {
        // A fingerprint was added since the last step. The start alone, with no prompt, finds the key ended.
        val before = vault().ids()
        assertEquals(1, before.size)
        Rig.say("KEYDEAD health before the start: ${vault().health(before.single())}")
        val link = link()
        assertEquals(Standing.NotPaired(Ended.KeyEnded), link.standing.value)
        assertEquals(Signed.Cancelled, runBlocking { link.sign(UnlockMessage("01PH0NE0000000000000000001", "01PH0NE0000000000000000002", "example-ops", "01PH0NE0000000000000000003", ByteArray(32)).signing()) })
        runBlocking { delay(3000) }
        assertTrue("the server was told, and both keys are gone", aliases().isEmpty())
        Rig.say("KEYDEAD the phone unpaired itself and told the server")
    }
}
