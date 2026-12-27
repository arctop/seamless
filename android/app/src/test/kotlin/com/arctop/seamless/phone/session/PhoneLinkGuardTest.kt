package com.arctop.seamless.phone.session

import com.arctop.seamless.phone.core.Signing
import com.arctop.seamless.phone.keys.Health
import com.arctop.seamless.phone.keys.Vault
import com.arctop.seamless.phone.link.NoReply
import com.arctop.seamless.phone.link.Signed
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.link.Trouble
import com.arctop.seamless.phone.net.Connector
import com.arctop.seamless.phone.net.Limits
import com.arctop.seamless.phone.pair.PairingText
import com.arctop.seamless.phone.rig.Certs
import com.arctop.seamless.phone.rig.FakeApi
import com.arctop.seamless.phone.rig.FakeVault
import com.arctop.seamless.phone.rig.TestServer
import com.arctop.seamless.phone.rig.TestTrust
import com.arctop.seamless.phone.rig.signing
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineExceptionHandler
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.net.InetAddress
import java.security.KeyFactory
import java.security.ProviderException
import java.security.Signature
import java.security.spec.X509EncodedKeySpec
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicInteger

/** What the link does when the key could not be looked at, and when a second prompt is asked for under the first. */
class PhoneLinkGuardTest {
    @get:Rule
    val folder = TemporaryFolder()

    private val authority = Certs.authority()
    private val api = FakeApi()
    private val keys = FakeVault()
    private val uncaught = CopyOnWriteArrayList<Throwable>()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default + CoroutineExceptionHandler { _, e -> uncaught += e })
    private val open = mutableListOf<TestServer>()

    @After
    fun close() {
        open.forEach { it.close() }
        scope.cancel()
    }

    /** A keystore that can stop answering, and a prompt that can stay up. */
    private inner class Odd : Vault by keys {
        @Volatile var noHealth = false
        @Volatile var noIds = false
        @Volatile var noKeys = false
        @Volatile var hold: CompletableDeferred<Unit>? = null
        val up = AtomicInteger()
        val most = AtomicInteger()
        val handed = CopyOnWriteArrayList<ByteArray>()

        override fun health(id: String): Health = if (noHealth) throw ProviderException("the keystore gave no answer") else keys.health(id)

        override fun keys(id: String) = if (noKeys) throw ProviderException("the keystore gave no answer") else keys.keys(id)

        override fun ids(): Set<String> = if (noIds) throw ProviderException("the keystore gave no answer") else keys.ids()

        override suspend fun signApprover(id: String, what: Signing): Signed {
            val wait = hold ?: return keys.signApprover(id, what)
            most.accumulateAndGet(up.incrementAndGet(), ::maxOf)
            handed += what.message()
            wait.await()
            up.decrementAndGet()
            return keys.signApprover(id, what)
        }
    }

    private val odd = Odd()

    private fun link(): PhoneLink {
        val connector = Connector(TestTrust(listOf(authority.certificate)), Limits(connect = 2000, handshake = 5000, idle = 5000, total = 10_000)) {
            listOf(InetAddress.getLoopbackAddress())
        }
        return PhoneLink(odd, connector, RecordFile(folder.root), About("app.test", "1.0"), scope) { 0L }.also { runBlocking { it.start().join() } }
    }

    private fun paired(): Pair<PhoneLink, String> {
        val server = TestServer(Certs.server(null, listOf("whatever")), null, api::answer, 0).also { open += it }
        val link = link()
        val code = PairingText.parse("seamless-pair:1?url=https%3A%2F%2Fserver.test%3A${server.port}&leaf=${server.leaf}")
        return runBlocking {
            assertNull(link.pair(code, "phone-one"))
            val device = api.rows.keys.single()
            api.approve(device)
            assertNull(link.look())
            assertTrue(link.standing.value is Standing.Paired)
            link to device
        }
    }

    private fun until(done: () -> Boolean) = runBlocking { withTimeout(10_000) { while (!done()) delay(10) } }

    private fun verifies(device: String, message: ByteArray, signature: ByteArray): Boolean = Signature.getInstance("SHA256withECDSA").run {
        initVerify(KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(api.rows.getValue(device).approver.spki)))
        update(message)
        verify(signature)
    }

    private fun served(link: PhoneLink): Boolean = try {
        runBlocking { link.get("needs").status == 200 }
    } catch (e: NoReply) {
        assertEquals(NoReply.Why.NotPaired, e.why)
        false
    }

    @Test
    fun aKeystoreThatGivesNoAnswerAtAReturnIsSaidAndNothingIsServedUntilALookWentThrough() {
        val (link, _) = paired()
        val prompts = keys.prompts.get()
        odd.noHealth = true
        runBlocking { link.foreground().join() }
        assertTrue("nothing ends uncaught: on a phone that would end the app", uncaught.isEmpty())
        assertEquals(Trouble.NoKeystore, link.trouble.value)
        assertEquals(Standing.NotPaired(), link.standing.value)
        assertTrue("no request goes out before the key was looked at", !served(link))
        assertEquals(Signed.Cancelled, runBlocking { link.sign(signing()) })
        assertEquals("and no prompt came up", prompts, keys.prompts.get())
        // Nothing was deleted: the next return looks again, and the pairing is what it was.
        odd.noHealth = false
        runBlocking { link.foreground().join() }
        assertNull(link.trouble.value)
        assertTrue(link.standing.value is Standing.Paired)
        assertTrue(served(link))
    }

    @Test
    fun aStartThatCouldNotLookAtTheKeyServesNothingAndSignsNothing() {
        paired()
        val prompts = keys.prompts.get()
        odd.noIds = true
        val again = link()
        assertEquals(Trouble.NoKeystore, again.trouble.value)
        assertEquals(Standing.NotPaired(), again.standing.value)
        assertTrue(!served(again))
        assertEquals(Signed.Cancelled, runBlocking { again.sign(signing()) })
        assertEquals(prompts, keys.prompts.get())
        assertThrows(NoReply::class.java) { runBlocking { again.post("decide", "{}".toByteArray()) } }
    }

    @Test
    fun aSecondSignWhileAPromptIsUpIsTurnedAway() {
        val (link, device) = paired()
        val hold = CompletableDeferred<Unit>()
        odd.hold = hold
        runBlocking {
            val first = signing("example-one")
            val one = scope.async { link.sign(first) }
            until { odd.up.get() == 1 }
            assertEquals("the second gets no prompt", Signed.Cancelled, withTimeout(5000) { link.sign(signing()) })
            assertEquals(1, odd.most.get())
            hold.complete(Unit)
            val signed = one.await() as Signed.Signature
            assertTrue(verifies(device, first.message(), signed.bytes))
            // And the next one, alone again, is taken.
            odd.hold = null
            assertTrue(link.sign(signing()) is Signed.Signature)
        }
    }

    @Test
    fun theTouchSignsTheBytesAsTheyWereHandedOver() {
        val (link, device) = paired()
        val hold = CompletableDeferred<Unit>()
        odd.hold = hold
        val what = signing("example-ops")
        val shown = what.message()
        runBlocking {
            val touch = scope.async { link.sign(what) }
            until { odd.handed.size == 1 }
            // Whoever holds the bytes may write over them: every reader has a copy of its own, and so has the key.
            what.message().fill(0)
            odd.handed.single().fill(0)
            hold.complete(Unit)
            val signed = touch.await() as Signed.Signature
            assertTrue("what :core made is what was signed", verifies(device, shown, signed.bytes))
        }
    }

    @Test
    fun theFingerprintAScreenAsksForIsNeverAnException() {
        val (link, _) = paired()
        assertTrue(link.fingerprint != null)
        odd.noKeys = true
        assertNull(link.fingerprint)
    }
}
