package com.arctop.seamless.phone.session

import com.arctop.seamless.phone.keys.Vault
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.link.NoReply
import com.arctop.seamless.phone.link.Signed
import com.arctop.seamless.phone.link.Standing
import com.arctop.seamless.phone.net.CertificateRefused
import com.arctop.seamless.phone.net.Connector
import com.arctop.seamless.phone.net.Limits
import com.arctop.seamless.phone.net.SystemTrust
import com.arctop.seamless.phone.pair.Failure
import com.arctop.seamless.phone.pair.PairingText
import com.arctop.seamless.phone.link.Trouble
import com.arctop.seamless.phone.rig.Certs
import com.arctop.seamless.phone.rig.FakeApi
import com.arctop.seamless.phone.rig.FakeVault
import com.arctop.seamless.phone.rig.Identity
import com.arctop.seamless.phone.rig.TestServer
import com.arctop.seamless.phone.rig.TestTrust
import com.arctop.seamless.phone.rig.signing
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File
import java.io.IOException
import java.net.InetAddress
import java.net.ServerSocket
import java.security.KeyFactory
import java.security.Signature
import java.security.spec.X509EncodedKeySpec

/** Pairing, sessions and their ends, against the server's rules in small (rig/FakeApi.kt) behind real TLS. */
class PhoneLinkTest {
    @get:Rule
    val folder = TemporaryFolder()

    private val authority = Certs.authority()
    private val api = FakeApi()
    private val vault = FakeVault()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private val open = mutableListOf<TestServer>()
    private var mono = 0L

    /** The phone's clock, in seconds. */
    private var wall = 1_800_000_000L

    @After
    fun close() {
        open.forEach { it.close() }
        scope.cancel()
    }

    private fun server(identity: Identity = Certs.server(null, listOf("whatever")), at: Int = 0) =
        TestServer(identity, null, api::answer, at).also { open += it }

    private fun link(
        directory: File = folder.root,
        vault: Vault = this.vault,
        trust: SystemTrust = TestTrust(listOf(authority.certificate)),
    ): PhoneLink {
        val connector = Connector(trust, Limits(connect = 2000, handshake = 5000, idle = 5000, total = 10_000)) { listOf(InetAddress.getLoopbackAddress()) }
        return PhoneLink(vault, connector, RecordFile(directory), About("app.test", "1.0"), scope, { wall }) { mono }
            .also { runBlocking { it.start().join() } }
    }

    private fun code(server: TestServer) = PairingText.parse("seamless-pair:1?url=https%3A%2F%2Fserver.test%3A${server.port}&leaf=${server.leaf}")

    /** Pairs [link] with [server], says yes in the "terminal", and returns the device. */
    private fun pair(link: PhoneLink, server: TestServer): String = runBlocking {
        assertNull(link.pair(code(server), "phone-one"))
        val device = api.rows.keys.single()
        api.approve(device)
        assertNull(link.look())
        device
    }

    private fun why(block: suspend () -> Unit): NoReply = assertThrows(NoReply::class.java) { runBlocking { block() } }

    @Test
    fun aPhonePairsWaitsAndIsPairedOnceTheTerminalSaidYes() = runBlocking {
        val server = server()
        val link = link()
        assertEquals(Standing.NotPaired(), link.standing.value)
        assertNull(link.pair(code(server), "phone-one"))
        val device = api.rows.keys.single()
        val row = api.rows.getValue(device)
        // What the phone shows is computed from its own keys, and is what the server computes from what it got.
        assertEquals(
            Standing.Waiting("https://server.test:${server.port}", "phone-one", "ABCD-EFGH", row.transport.transportFingerprint.text, row.approver.approverFingerprint.text),
            link.standing.value,
        )
        assertEquals("one touch, for the approver key's signature", 1, vault.prompts.get())
        assertNull(link.look())
        assertTrue("it waits until the terminal said yes", link.standing.value is Standing.Waiting)
        assertEquals(NoReply.Why.NotPaired, why { link.get("needs") }.why)
        api.approve(device)
        assertNull(link.look())
        val paired = link.standing.value as Standing.Paired
        assertEquals(device, paired.server.device)
        assertEquals(row.credential, paired.server.credential)
        assertEquals("the phone's own word, from its own key", row.transport.transportFingerprint.text, paired.server.fingerprint)
        assertEquals("phone-one", paired.server.name)
        assertTrue("a certificate nobody vouches for is held to by itself", paired.server.pinned)
        assertEquals(row.approver.approverFingerprint.text, link.fingerprint)
        assertEquals(200, link.get("needs").status)
        // And a start from the disk finds the same.
        assertEquals(paired, link().standing.value)
    }

    @Test
    fun theSystemsWordMakesSystemMode() {
        val server = server(Certs.server(authority, listOf("server.test")))
        val link = link()
        pair(link, server)
        assertFalse((link.standing.value as Standing.Paired).server.pinned)
    }

    @Test
    fun howeverManyCallersWaitOneSessionIsOpened() = runBlocking {
        val server = server()
        pair(link(), server)
        // A process that just started holds no token.
        val link = link()
        val before = api.opens.get()
        val replies = (1..20).map { async(Dispatchers.Default) { link.get("needs").status } }.awaitAll()
        assertEquals(List(20) { 200 }, replies)
        assertEquals(1, api.opens.get() - before)
        // The server starts again and knows no token: every caller is told 401, and again one session is opened.
        api.restart()
        val again = api.opens.get()
        assertEquals(List(20) { 200 }, (1..20).map { async(Dispatchers.Default) { link.get("needs").status } }.awaitAll())
        assertEquals(1, api.opens.get() - again)
    }

    @Test
    fun aSessionLastsItsMinutesByAClockThatOnlyGoesForward() = runBlocking {
        val server = server()
        val link = link()
        pair(link, server)
        // The server's "expires_at" is a day in 1999 (rig/FakeApi.kt): it is not held against this phone's date.
        assertEquals(200, link.get("needs").status)
        val opened = api.opens.get()
        mono += 13 * 60_000
        assertEquals(200, link.get("needs").status)
        assertEquals(opened, api.opens.get())
        mono += 2 * 60_000
        assertEquals(200, link.get("needs").status)
        assertEquals("past its time another is opened, silently", opened + 1, api.opens.get())
    }

    @Test
    fun aTokenNeverGoesToAnotherCertificate() = runBlocking {
        val server = server(Certs.server(authority, listOf("server.test")))
        val link = link()
        pair(link, server)
        assertEquals(200, link.get("needs").status)
        val old = server.leaf
        val first = api.bearers.map { it.first }.toSet().single()
        // The server's certificate is renewed: another leaf, and the system vouches for it too.
        server.identity = Certs.server(authority, listOf("server.test"))
        assertEquals(200, link.get("needs").status)
        assertTrue("the old token never met the new certificate", api.bearers.none { it.first == first && it.second != old })
        assertTrue("and the new one never the old", api.bearers.none { it.first != first && it.second == old })
        assertTrue(api.bearers.any { it.second == server.leaf })
        // The new certificate is remembered, and said once.
        assertTrue(link.certificateRenewed.value)
        assertTrue(link.standing.value is Standing.Paired)
        link.renewalSeen()
        assertFalse(link().certificateRenewed.value)
    }

    @Test
    fun pinnedModeStopsAtAnotherCertificateUntilTheCodeIsScannedAgain() = runBlocking {
        val server = server()
        val link = link()
        val device = pair(link, server)
        assertEquals(200, link.get("needs").status)
        val keys = vault.ids()
        val seen = server.requests.size
        val old = server.leaf
        server.identity = Certs.server(null, listOf("whatever"))
        val refused = why { link.get("needs") }
        assertEquals(NoReply.Why.Certificate, refused.why)
        assertEquals(CertificateRefused.Fault.Changed, (refused.cause as CertificateRefused).fault)
        assertTrue(link.standing.value is Standing.OtherCertificate)
        assertEquals("not one request went to the other certificate", seen, server.requests.size)
        assertTrue(api.bearers.all { it.second == old })
        // A start from the disk is held to the old certificate all the same.
        assertEquals(NoReply.Why.Certificate, why { link().get("needs") }.why)
        // Another server's code is not this server's.
        val other = server()
        assertEquals(Failure.OtherServer, link.rescan(code(other)))
        // The server's new code: the pin moves, and the keys stay.
        assertNull(link.rescan(code(server)))
        assertEquals(Standing.Paired::class, link.standing.value::class)
        assertEquals(200, link.get("needs").status)
        assertEquals(keys, vault.ids())
        assertEquals(1, vault.prompts.get())
        assertEquals(device, (link.standing.value as Standing.Paired).server.device)
    }

    @Test
    fun aPhoneRevokedOnTheServerUnpairsItself() = runBlocking {
        val server = server()
        val link = link()
        val device = pair(link, server)
        assertEquals(200, link.get("needs").status)
        api.revoke(device)
        assertEquals(NoReply.Why.NotPaired, why { link.get("needs") }.why)
        assertEquals(Standing.NotPaired(Ended.Revoked), link.standing.value)
        assertTrue("both keys are gone", vault.ids().isEmpty())
        assertEquals(Standing.NotPaired(Ended.Revoked), link().standing.value)
        assertEquals(Signed.Cancelled, link.sign(signing()))
    }

    @Test
    fun aNewFingerprintEndsTheKeyAndThePhoneUnpairsItself() = runBlocking {
        val server = server()
        val link = link()
        val device = pair(link, server)
        vault.ended = true
        link.foreground().join()
        assertEquals(Standing.NotPaired(Ended.KeyEnded), link.standing.value)
        assertEquals("the server was told, by the transport key", 1, api.revokes.get())
        assertEquals("revoked", api.rows.getValue(device).status)
        assertTrue(vault.ids().isEmpty())
        assertEquals(NoReply.Why.NotPaired, why { link.get("needs") }.why)
    }

    @Test
    fun aKeyThatEndedWhileTheServerIsAwayIsToldLater() = runBlocking {
        val server = server()
        val at = server.port
        val link = link()
        val device = pair(link, server)
        val id = vault.ids().single()
        server.close()
        vault.ended = true
        link.foreground().join()
        // Here, at once: nothing is shown and nothing can be signed, whatever the network does.
        assertEquals(Standing.NotPaired(Ended.KeyEnded), link.standing.value)
        assertEquals(NoReply.Why.NotPaired, why { link.get("needs") }.why)
        assertEquals(Signed.Cancelled, link.sign(signing()))
        assertTrue("the transport key is kept, to tell the server", vault.hasTransport(id))
        assertNull("the approver key is not", vault.keys(id))
        assertEquals("active", api.rows.getValue(device).status)
        // The server is back, and the app starts again.
        server(server.identity, at)
        val later = link()
        assertEquals(Standing.NotPaired(Ended.KeyEnded), later.standing.value)
        assertEquals(1, api.revokes.get())
        assertEquals("revoked", api.rows.getValue(device).status)
        assertTrue(vault.ids().isEmpty())
    }

    @Test
    fun aSecondPhoneWithTheFirstOnesRecordOpensNoSession() = runBlocking {
        val server = server()
        pair(link(), server)
        val id = vault.ids().single()
        val begun = api.begins.get()
        val came = server.connections.get()
        // The record alone, on a phone that has none of the keys.
        val copy = folder.newFolder("second")
        File(folder.root, "pairing.json").copyTo(File(copy, "pairing.json"))
        val second = link(copy, FakeVault())
        assertEquals(Standing.NotPaired(), second.standing.value)
        assertEquals(Trouble.KeysMissing, second.trouble.value)
        assertEquals(NoReply.Why.NotPaired, why { second.get("needs") }.why)
        assertEquals(Signed.Cancelled, second.sign(signing()))
        assertEquals("it never spoke to the server", came, server.connections.get())
        // The record, and keys of its own under the same name: the server knows another key.
        val third = folder.newFolder("third")
        File(folder.root, "pairing.json").copyTo(File(third, "pairing.json"))
        val forged = FakeVault().apply { make(id) }
        val impostor = link(third, forged)
        val tokens = api.bearers.size
        assertEquals(NoReply.Why.Closed, why { impostor.get("needs") }.why)
        assertEquals(Trouble.NotKnown, impostor.trouble.value)
        assertTrue(api.begins.get() > begun)
        assertEquals("no token was ever given to it", tokens, api.bearers.size)
    }

    @Test
    fun anUnreadableRecordUnpairsNothingByItself() = runBlocking {
        val server = server()
        pair(link(), server)
        val file = File(folder.root, "pairing.json")
        val broken = file.readText().dropLast(7)
        file.writeText(broken)
        val keys = vault.ids()
        val link = link()
        assertEquals(Standing.NotPaired(), link.standing.value)
        assertEquals(Trouble.Unreadable, link.trouble.value)
        assertEquals("the file is as it was", broken, file.readText())
        assertEquals("the keys are as they were", keys, vault.ids())
        assertEquals(Failure.Unreadable, link.pair(code(server), "phone-two"))
        assertEquals(NoReply.Why.NotPaired, why { link.get("needs") }.why)
        // The owner's word sets both aside.
        link.forget()
        assertNull(link.trouble.value)
        assertFalse(file.exists())
        assertTrue(vault.ids().isEmpty())
    }

    @Test
    fun anOfflinePhoneKeepsItsPairing() = runBlocking {
        val server = server()
        val link = link()
        pair(link, server)
        server.close()
        assertEquals(NoReply.Why.Offline, why { link.get("needs") }.why)
        assertTrue(link.standing.value is Standing.Paired)
        assertEquals(1, vault.ids().size)
    }

    @Test
    fun aConnectionDroppedBeforeACertificateStoodIsNoConnectionAndNoWordOnTheCertificate() = runBlocking {
        val server = server()
        val link = link()
        pair(link, server)
        val line = code(server)
        server.close()
        // What a tunnel or a forwarded port does while the server behind it is down: it takes the connection, hears
        // the phone's first words, and hangs up.
        ServerSocket(server.port, 50, InetAddress.getLoopbackAddress()).use { tunnel ->
            Thread {
                while (true) {
                    val phone = try {
                        tunnel.accept()
                    } catch (_: IOException) {
                        break
                    }
                    phone.use {
                        it.getInputStream().read()
                        while (it.getInputStream().available() > 0) it.getInputStream().skip(it.getInputStream().available().toLong())
                    }
                }
            }.apply { isDaemon = true }.start()
            assertEquals(NoReply.Why.Offline, why { link.get("needs") }.why)
            assertTrue(link.standing.value is Standing.Paired)
            // And to a phone that pairs, or that scans the code again, the server is away.
            assertEquals(Failure.Offline, link.rescan(line))
            assertEquals(Failure.Offline, link(folder.newFolder(), FakeVault()).pair(line, "phone-two"))
        }
    }

    @Test
    fun oneTouchIsOneSignatureAndTheWaysItEndsAreToldApart() = runBlocking {
        val server = server()
        val link = link()
        val device = pair(link, server)
        val what = signing()
        val message = what.message()
        val signed = link.sign(what) as Signed.Signature
        val key = KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(api.rows.getValue(device).approver.spki))
        assertTrue(Signature.getInstance("SHA256withECDSA").run { initVerify(key); update(message); verify(signed.bytes) })
        assertEquals(2, vault.prompts.get())
        vault.touch = Signed.Cancelled
        assertEquals(Signed.Cancelled, link.sign(what))
        vault.touch = Signed.LockedOut
        assertEquals(Signed.LockedOut, link.sign(what))
        assertTrue("neither unpairs the phone", link.standing.value is Standing.Paired)
        vault.ended = true
        assertEquals(Signed.KeyEnded, link.sign(what))
        assertEquals(Standing.NotPaired(Ended.KeyEnded), link.standing.value)
    }

    @Test
    fun aPairingThatCannotGoOnSendsNothingAndLeavesNoKey() = runBlocking {
        val server = server()
        val link = link()
        assertEquals(Failure.Name, link.pair(code(server), "Phone One"))
        assertEquals(0, server.connections.get())
        // The server shows another certificate than the code names.
        val other = server()
        val wrong = PairingText.parse("seamless-pair:1?url=https%3A%2F%2Fserver.test%3A${server.port}&leaf=${other.leaf}")
        assertEquals(Failure.OtherCertificate, link.pair(wrong, "phone-one"))
        assertEquals(0, vault.prompts.get())
        // A key outside the secure hardware.
        vault.software = true
        assertEquals(Failure.Hardware, link.pair(code(server), "phone-one"))
        vault.software = false
        // The touch is turned away.
        vault.touch = Signed.Cancelled
        assertEquals(Failure.Cancelled, link.pair(code(server), "phone-one"))
        vault.touch = Signed.LockedOut
        assertEquals(Failure.LockedOut, link.pair(code(server), "phone-one"))
        assertEquals("the server was asked for no pairing", 0, api.pairs.get())
        assertTrue("only which versions it speaks", server.requests.all { it.method == "GET" && it.path.endsWith("/hello") })
        assertTrue(vault.ids().isEmpty())
        assertEquals(Standing.NotPaired(), link.standing.value)
        // A server that no longer speaks this app's version of its API: no key is made for it.
        vault.touch = null
        val newer = TestServer(Certs.server(null, listOf("x")), null, { TestServer.respond(200, """{"versions":[2,3],"ending":[]}""") }).also { open += it }
        assertEquals(Failure.Version, link.pair(code(newer), "phone-one"))
        assertEquals("hello", newer.requests.single().path.substringAfterLast('/'))
        assertTrue(vault.ids().isEmpty())
        // A server that pairs no phone.
        val plain = TestServer(Certs.server(null, listOf("x")), null, { TestServer.respond(404, "{}") }).also { open += it }
        assertEquals(Failure.NoPhones, link.pair(code(plain), "phone-one"))
        assertTrue(vault.ids().isEmpty())
    }

    @Test
    fun aPairingThatWasNotApprovedEnds() = runBlocking {
        val server = server()
        for (word in listOf("denied", "expired", "gone")) {
            val link = link()
            assertNull(link.pair(code(server), "phone-one"))
            val device = (link.standing.value as Standing.Waiting).let { api.rows.keys.single() }
            if (word == "gone") api.rows.remove(device) else api.rows.getValue(device).status = word
            assertNull(link.look())
            assertEquals(word, Standing.NotPaired(Ended.NotApproved), link.standing.value)
            assertTrue(vault.ids().isEmpty())
            api.rows.clear()
        }
        // Given up on the phone: the name was taken, say, which only the terminal tells.
        val link = link()
        assertNull(link.pair(code(server), "phone-one"))
        link.forget()
        assertEquals(Standing.NotPaired(), link.standing.value)
        assertTrue(vault.ids().isEmpty())
    }

    @Test
    fun aServerThatNamesAnotherCredentialEndsThePairing() = runBlocking {
        val server = server()
        val link = link()
        val device = pair(link, server)
        assertEquals(200, link.get("needs").status)
        api.credentialTold = "01ANOTHERCREDENTIAL"
        mono += 20 * 60_000
        assertEquals(NoReply.Why.NotPaired, why { link.get("needs") }.why)
        assertEquals(Standing.NotPaired(Ended.Revoked), link.standing.value)
        // It is no update: the phone leaves, and says so.
        kotlinx.coroutines.delay(1500)
        assertEquals("revoked", api.rows.getValue(device).status)
    }

    @Test
    fun aServerThatTellsAnotherFingerprintOfThisPhonesKeyEndsThePairing() = runBlocking {
        val server = server()
        val link = link()
        pair(link, server)
        val own = (link.standing.value as Standing.Paired).server.fingerprint
        api.fingerprintTold = "AAAA-BBBB-CCCC-DDDD"
        mono += 20 * 60_000
        assertEquals(NoReply.Why.NotPaired, why { link.get("needs") }.why)
        // What the server said is never shown as this phone's fingerprint: the pairing is over.
        assertEquals(Standing.NotPaired(Ended.Revoked), link.standing.value)
        assertTrue(own != "AAAA-BBBB-CCCC-DDDD")
    }

    @Test
    fun unpairingHereTellsTheServer() = runBlocking {
        val server = server()
        val link = link()
        val device = pair(link, server)
        link.unpair()
        assertEquals(Standing.NotPaired(Ended.Unpaired), link.standing.value)
        assertEquals("revoked", api.rows.getValue(device).status)
        assertTrue(vault.ids().isEmpty())
    }

    @Test
    fun aScanAgainLeavesThePairingWholeUntilTheNewCertificateStands() = runBlocking {
        val server = server()
        val link = link()
        val device = pair(link, server)
        assertEquals(200, link.get("needs").status)
        val keys = vault.ids()
        val old = server.leaf
        // Another certificate at the same address, with a code of its own, and behind it somebody who says that this
        // phone is revoked. One word from there is not the end of the pairing.
        server.identity = Certs.server(null, listOf("whatever"))
        api.revoke(device)
        assertEquals(Failure.NotKnown, link.rescan(code(server)))
        val record = (RecordFile(folder.root).read() as Read.Whole).record
        assertEquals("held to the certificate it was held to", old, record.pairing!!.reach.leaf)
        assertEquals(device, record.pairing!!.device)
        assertTrue(record.leaving.isEmpty())
        assertEquals("both keys stay", keys, vault.ids())
        assertTrue(link.standing.value is Standing.Paired)
        // And nothing of that server's stays: the next request goes to the old certificate or nowhere.
        val seen = api.bearers.size
        assertEquals(NoReply.Why.Certificate, why { link.get("needs") }.why)
        assertEquals("no token went to the other certificate", seen, api.bearers.size)
    }

    private fun leaving(): List<Leaving> = (RecordFile(folder.root).read() as Read.Whole).record.leaving

    @Test
    fun thePairingIsSignedUnderWordsThatNameThePhoneAsTheMessageDoes() {
        pair(link(), server())
        assertEquals(listOf("Pair this phone" to "Sign the pairing as phone-one with this phone's approver key."), vault.said.toList())
    }

    @Test
    fun aServerThatNeverTakesTheNewsGetsFiveSignaturesAndThenTheKeyGoes() = runBlocking {
        val server = server()
        val link = link()
        pair(link, server)
        api.deaf = true
        val before = api.opens.get()
        link.unpair()
        assertEquals("told once, at once", before + 1, api.opens.get())
        assertEquals(listOf(1), leaving().map { it.tries })
        assertEquals("the transport key waits for the next try", 1, vault.ids().size)
        // Every start asks again, with a fresh signature: four more times, and no sixth.
        repeat(3) { link() }
        assertEquals(listOf(4), leaving().map { it.tries })
        assertEquals(1, vault.ids().size)
        link()
        assertEquals(before + 5, api.opens.get())
        assertTrue("the entry is dropped", leaving().isEmpty())
        assertTrue("and its key deleted", vault.ids().isEmpty())
        link()
        assertEquals("nothing is asked after that", before + 5, api.opens.get())
    }

    @Test
    fun aServerThatIsNotReachedUsesNoTryAndIsLetGoAfterAWeek() = runBlocking {
        val server = server()
        val link = link()
        pair(link, server)
        val ended = wall
        server.close()
        link.unpair()
        assertEquals(listOf(ended to 0), leaving().map { it.since to it.tries })
        // Days of starts with no server there: no signature was made, so none of them was a try.
        repeat(8) {
            wall += 20 * 60 * 60
            link()
        }
        assertEquals(listOf(ended to 0), leaving().map { it.since to it.tries })
        assertEquals(1, vault.ids().size)
        wall = ended + 7 * 24 * 60 * 60
        link()
        assertTrue("a week after the end the entry is dropped", leaving().isEmpty())
        assertTrue("and its key deleted", vault.ids().isEmpty())
    }

    @Test
    fun aClockSetBackBuysNoTimeAndAnEntryWithoutADateGetsOne() = runBlocking {
        val server = server()
        val link = link()
        pair(link, server)
        server.close()
        link.unpair()
        // A record of the version before: the entry has no date. The next start gives it one.
        val file = RecordFile(folder.root)
        val record = (file.read() as Read.Whole).record
        file.write(record.copy(leaving = record.leaving.map { it.copy(since = 0) }))
        wall += 100
        link()
        assertEquals(listOf(wall), leaving().map { it.since })
        // The clock goes back by more than a day: the date says nothing any more, and the end comes now.
        wall -= 2 * 24 * 60 * 60
        link()
        assertTrue(leaving().isEmpty())
        assertTrue(vault.ids().isEmpty())
    }

    @Test
    fun aStreamsLinesComeThroughTheSession() = runBlocking {
        val server = server()
        val link = link()
        pair(link, server)
        assertEquals(listOf("""{"path":"stream"}"""), link.lines("stream").toList())
        assertEquals("text/event-stream", server.requests.last().headers["accept"])
        assertTrue(server.requests.last().bearer!!.startsWith("seamless_ps_"))
    }
}
