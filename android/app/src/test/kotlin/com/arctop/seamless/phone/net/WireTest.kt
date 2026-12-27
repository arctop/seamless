package com.arctop.seamless.phone.net

import com.arctop.seamless.phone.core.Leaf
import com.arctop.seamless.phone.rig.Certs
import com.arctop.seamless.phone.rig.Identity
import com.arctop.seamless.phone.rig.TestServer
import com.arctop.seamless.phone.rig.TestServer.Companion.chunked
import com.arctop.seamless.phone.rig.TestServer.Companion.respond
import com.arctop.seamless.phone.rig.TestTrust
import java.security.KeyStore
import java.security.KeyStoreException
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.net.InetAddress
import java.net.SocketTimeoutException
import java.security.Security
import java.util.Date

/** The connection, against a TLS server that runs inside the test. */
class WireTest {
    private val authority = Certs.authority()
    private val open = mutableListOf<TestServer>()

    private fun server(identity: Identity, protocols: Array<String>? = null, answer: (com.arctop.seamless.phone.rig.Request) -> ByteArray = { respond(200, "{}") }) =
        TestServer(identity, protocols, answer).also { open += it }

    private fun connector(trust: SystemTrust = TestTrust(listOf(authority.certificate)), limits: Limits = Limits(), now: () -> Date = ::Date) =
        Connector(trust, limits, now) { listOf(InetAddress.getLoopbackAddress()) }

    private fun origin(server: TestServer, host: String = "server.test") = Origin.parse("https://$host:${server.port}")

    private fun fault(block: () -> Unit): CertificateRefused.Fault = assertThrows(CertificateRefused::class.java) { block() }.fault

    @After
    fun close() = open.forEach { it.close() }

    @Test
    fun aPinnedCertificatePassesAndCarriesOneRequest() {
        val server = server(Certs.server(null, listOf("another.name"))) { respond(200, """{"a":"b"}""") }
        val wire = connector().connect(origin(server), Trust.Pinned(server.leaf))
        assertEquals(server.leaf, wire.leaf)
        assertFalse(wire.system)
        val answer = wire.exchange("GET", "/api/owner/v1/needs")
        assertEquals(200, answer.status)
        assertEquals("""{"a":"b"}""", String(answer.body))
        val request = server.requests.single()
        assertEquals("GET", request.method)
        assertEquals("/api/owner/v1/needs", request.path)
        assertEquals("server.test:${server.port}", request.headers["host"])
        assertEquals("close", request.headers["connection"])
        assertNull("no cookie, ever", request.headers["cookie"])
        assertNull(request.headers["authorization"])
        // The connection is spent.
        assertThrows(IllegalStateException::class.java) { wire.exchange("GET", "/api/owner/v1/needs") }
    }

    @Test
    fun pinnedModeRefusesAnotherLeafAndSendsNothing() {
        val server = server(Certs.server(authority, listOf("server.test")))
        val other = Leaf.of(Certs.server(authority, listOf("server.test")).certificate.encoded)
        // The certificate is one the authority vouches for, for the right name. It is still not the pinned one.
        assertEquals(CertificateRefused.Fault.Changed, fault { connector().connect(origin(server), Trust.Pinned(other)) })
        assertEquals(0, server.handshakes.get())
        assertTrue(server.requests.isEmpty())
    }

    @Test
    fun aPinnedCertificateIsHeldToItsDates() {
        val day = 86_400_000L
        val past = server(Certs.server(null, listOf("server.test"), Date(System.currentTimeMillis() - 9 * day), Date(System.currentTimeMillis() - day)))
        assertEquals(CertificateRefused.Fault.Expired, fault { connector().connect(origin(past), Trust.Pinned(past.leaf)) })
        val future = server(Certs.server(null, listOf("server.test"), Date(System.currentTimeMillis() + day), Date(System.currentTimeMillis() + 9 * day)))
        assertEquals(CertificateRefused.Fault.NotYetValid, fault { connector().connect(origin(future), Trust.Pinned(future.leaf)) })
        // The dates are read against this phone's clock, and nothing else: a clock set back takes the first again.
        connector(now = { Date(System.currentTimeMillis() - 5 * day) }).connect(origin(past), Trust.Pinned(past.leaf)).close()
        assertTrue(past.requests.isEmpty() && future.requests.isEmpty())
    }

    @Test
    fun systemModeTakesAChainOfTheSystemsForTheRightName() {
        val server = server(Certs.server(authority, listOf("server.test")))
        val wire = connector().connect(origin(server), Trust.System)
        assertTrue(wire.system)
        assertEquals(200, wire.exchange("GET", "/api/owner/v1/needs").status)
    }

    @Test
    fun systemModeRefusesAWrongName() {
        val server = server(Certs.server(authority, listOf("other.test"), common = "server.test"))
        // The common name says server.test, and no check reads it.
        assertEquals(CertificateRefused.Fault.WrongName, fault { connector().connect(origin(server), Trust.System) })
        assertTrue(server.requests.isEmpty())
    }

    @Test
    fun systemModeRefusesAnAuthorityTheSystemDoesNotHave() {
        val stranger = Certs.authority("Somebody else")
        val server = server(Certs.server(stranger, listOf("server.test")))
        assertEquals(CertificateRefused.Fault.Untrusted, fault { connector().connect(origin(server), Trust.System) })
        val self = server(Certs.server(null, listOf("server.test")))
        assertEquals(CertificateRefused.Fault.Untrusted, fault { connector().connect(origin(self), Trust.System) })
    }

    @Test
    fun systemModeRefusesAnAuthorityThatWasAddedOnThePhone() {
        val added = Certs.authority("Added by a person")
        val server = server(Certs.server(added, listOf("server.test")))
        // A platform that does not trust added authorities says no by itself.
        assertEquals(
            CertificateRefused.Fault.Untrusted,
            fault { connector(TestTrust(listOf(authority.certificate), listOf(added.certificate))).connect(origin(server), Trust.System) },
        )
        // One that does is overruled: the judge asks where the authority came from.
        val lax = TestTrust(listOf(authority.certificate), listOf(added.certificate), trustsAdded = true)
        assertEquals(CertificateRefused.Fault.UserAuthority, fault { connector(lax).connect(origin(server), Trust.System) })
        assertTrue(server.requests.isEmpty())
    }

    @Test
    fun systemModeRefusesAnAuthorityThePhonesStoreDoesNotKnow() {
        // The platform vouches, and nothing says the authority was added: but the store does not say that it came
        // with the system either, and only that opens system mode.
        val stranger = Certs.authority("Known to nobody")
        val server = server(Certs.server(stranger, listOf("server.test")))
        val trust = TestTrust(listOf(authority.certificate), strangers = listOf(stranger.certificate))
        assertEquals(CertificateRefused.Fault.UserAuthority, fault { connector(trust).connect(origin(server), Trust.System) })
        assertTrue(server.requests.isEmpty())
        // The same server is paired with all the same, pinned to its certificate: scanned, it is not system mode.
        connector(trust).connect(origin(server), Trust.Scanned(server.leaf)).use { assertFalse(it.system) }
    }

    @Test
    fun theStoreOfAuthoritiesPassesOnlyWhatItHoldsUnderAnAliasOfTheSystems() {
        val shipped = Certs.authority("Came with the system").certificate
        val added = Certs.authority("Added by a person").certificate
        val absent = Certs.authority("Not in the store").certificate
        val store = KeyStore.getInstance(KeyStore.getDefaultType()).apply {
            load(null)
            setCertificateEntry("system:01234567.0", shipped)
            setCertificateEntry("user:89abcdef.0", added)
        }
        val authorities = Authorities { store }
        assertTrue(authorities.shipped(shipped))
        assertFalse("added on the phone", authorities.shipped(added))
        assertFalse("the store does not hold it", authorities.shipped(absent))
        // An alias of another form is no word of the system's.
        val renamed = KeyStore.getInstance(KeyStore.getDefaultType()).apply {
            load(null)
            setCertificateEntry("01234567.0", shipped)
        }
        assertFalse(Authorities { renamed }.shipped(shipped))
        // A store that cannot be opened, or that throws, is a no and never an exception.
        assertFalse(Authorities { throw KeyStoreException("AndroidCAStore not found") }.shipped(shipped))
        assertFalse(Authorities { KeyStore.getInstance(KeyStore.getDefaultType()) }.shipped(shipped))
    }

    @Test
    fun aScannedCertificateMustBeTheOneShownAndItsModeIsWhatTheSystemSays() {
        val vouched = server(Certs.server(authority, listOf("server.test")))
        assertTrue(connector().connect(origin(vouched), Trust.Scanned(vouched.leaf)).system)
        val self = server(Certs.server(null, listOf("whatever")))
        assertFalse(connector().connect(origin(self), Trust.Scanned(self.leaf)).system)
        // An authority added on the phone makes no system mode: the certificate is held to by itself.
        val added = Certs.authority("Added by a person")
        val under = server(Certs.server(added, listOf("server.test")))
        val lax = TestTrust(listOf(authority.certificate), listOf(added.certificate), trustsAdded = true)
        assertFalse(connector(lax).connect(origin(under), Trust.Scanned(under.leaf)).system)
        // Another certificate than the code names, whoever vouches for it.
        assertEquals(CertificateRefused.Fault.NotScanned, fault { connector().connect(origin(vouched), Trust.Scanned(self.leaf)) })
        // Held to by itself, it must be within its dates.
        val day = 86_400_000L
        val past = server(Certs.server(null, listOf("server.test"), Date(System.currentTimeMillis() - 9 * day), Date(System.currentTimeMillis() - day)))
        assertEquals(CertificateRefused.Fault.Expired, fault { connector().connect(origin(past), Trust.Scanned(past.leaf)) })
    }

    @Test
    fun everyConnectionIsJudgedAndNoneTakesUpAnEarlierSession() {
        val server = server(Certs.server(authority, listOf("server.test")))
        val trust = TestTrust(listOf(authority.certificate))
        val connector = connector(trust)
        repeat(4) { connector.connect(origin(server), Trust.System).exchange("GET", "/api/owner/v1/needs") }
        assertEquals("the system is asked at every connection", 4, trust.asked.get())
        assertEquals(4, server.handshakes.get())
    }

    @Test
    fun aRedirectIsAnAnswerAndIsNotFollowed() {
        val elsewhere = server(Certs.server(authority, listOf("server.test")))
        val server = server(Certs.server(authority, listOf("server.test"))) {
            respond(302, "", "Location: https://server.test:${elsewhere.port}/api/owner/v1/needs", "Set-Cookie: a=b")
        }
        val token = Token("seamless_ps_" + "A".repeat(43), server.leaf)
        val answer = connector().connect(origin(server), Trust.System).exchange("GET", "/api/owner/v1/needs", token = token)
        assertEquals(302, answer.status)
        assertEquals(1, server.requests.size)
        assertEquals(0, elsewhere.connections.get())
    }

    @Test
    fun aTokenGoesOnlyToTheCertificateItWasOpenedOn() {
        val server = server(Certs.server(authority, listOf("server.test")))
        val elsewhere = Leaf.of(Certs.server(authority, listOf("server.test")).certificate.encoded)
        val wire = connector().connect(origin(server), Trust.System)
        assertThrows(IllegalStateException::class.java) {
            wire.exchange("GET", "/api/owner/v1/needs", token = Token("seamless_ps_" + "A".repeat(43), elsewhere))
        }
        Thread.sleep(200)
        assertTrue("nothing was written", server.requests.isEmpty())
        // On its own certificate it goes, in the one header.
        val good = Token("seamless_ps_" + "B".repeat(43), server.leaf)
        connector().connect(origin(server), Trust.System).exchange("GET", "/api/owner/v1/needs", token = good)
        assertEquals("seamless_ps_" + "B".repeat(43), server.requests.single().bearer)
    }

    @Test
    fun aBodyOverTheLimitIsRefusedBeforeItIsRead() {
        val limits = Limits(body = 1000)
        val sized = server(Certs.server(null, listOf("x"))) { respond(200, ByteArray(1001)) }
        assertThrows(TooLarge::class.java) { connector(limits = limits).connect(origin(sized), Trust.Pinned(sized.leaf)).exchange("GET", "/a") }
        val chunks = server(Certs.server(null, listOf("x"))) { chunked(200, "a".repeat(600), "b".repeat(600)) }
        assertThrows(TooLarge::class.java) { connector(limits = limits).connect(origin(chunks), Trust.Pinned(chunks.leaf)).exchange("GET", "/a") }
        val huge = server(Certs.server(null, listOf("x"))) { "HTTP/1.1 200 X\r\nContent-Length: 99999999999\r\n\r\n".toByteArray() }
        assertThrows(TooLarge::class.java) { connector().connect(origin(huge), Trust.Pinned(huge.leaf)).exchange("GET", "/a") }
        val fits = server(Certs.server(null, listOf("x"))) { chunked(200, "a".repeat(600), "b".repeat(400)) }
        assertEquals(1000, connector(limits = limits).connect(origin(fits), Trust.Pinned(fits.leaf)).exchange("GET", "/a").body.size)
    }

    @Test
    fun anAnswerThatIsNoPlainHttpIsRefused() {
        val bad = listOf(
            "HTTP/1.1 200 X\r\n\r\nbody until the connection ends",
            "HTTP/1.0 200 X\r\nContent-Length: 0\r\n\r\n",
            "HTTP/1.1 200 X\r\nContent-Length: 1\r\nContent-Length: 2\r\n\r\nab",
            "HTTP/1.1 200 X\r\nContent-Length: 2\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n",
            "HTTP/1.1 200 X\r\nTransfer-Encoding: gzip, chunked\r\n\r\n0\r\n\r\n",
            "HTTP/1.1 200 X\nContent-Length: 0\n\n",
            "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 X\r\nContent-Length: 0\r\n\r\n",
            "HTTP/1.1 200 X\r\nContent-Length: -1\r\n\r\n",
            "HTTP/1.1 200 X\r\n folded: x\r\nContent-Length: 0\r\n\r\n",
            "HTTP/1.1 200 X\r\nTransfer-Encoding: chunked\r\n\r\n5;ext=1\r\nhello\r\n0\r\n\r\n",
        )
        for (answer in bad) {
            val server = server(Certs.server(null, listOf("x"))) { answer.toByteArray() }
            assertThrows(answer, Malformed::class.java) { connector().connect(origin(server), Trust.Pinned(server.leaf)).exchange("GET", "/a") }
        }
        val cut = server(Certs.server(null, listOf("x"))) { "HTTP/1.1 200 X\r\nContent-Length: 10\r\n\r\nshort".toByteArray() }
        assertThrows(java.io.IOException::class.java) { connector().connect(origin(cut), Trust.Pinned(cut.leaf)).exchange("GET", "/a") }
    }

    @Test
    fun aPathThatCouldHideALineIsNeverWritten() {
        val server = server(Certs.server(null, listOf("x")))
        for (path in listOf("/a\r\nX: y", "/a b", "a", "/a/../b", "/a//b", "/a#b", "/\u00e9")) {
            assertThrows(path, IllegalArgumentException::class.java) {
                connector().connect(origin(server), Trust.Pinned(server.leaf)).exchange("GET", path)
            }
        }
        Thread.sleep(200)
        assertTrue(server.requests.isEmpty())
    }

    @Test
    fun aServerThatSaysNothingIsLeftAfterTheTimeAllowed() {
        val silent = server(Certs.server(null, listOf("x"))) {
            Thread.sleep(5000)
            respond(200, "{}")
        }
        val limits = Limits(idle = 300, total = 600)
        val began = System.nanoTime()
        assertThrows(SocketTimeoutException::class.java) { connector(limits = limits).connect(origin(silent), Trust.Pinned(silent.leaf)).exchange("GET", "/a") }
        assertTrue((System.nanoTime() - began) / 1_000_000 < 3000)
    }

    @Test
    fun onlyTls12AndNewerIsSpoken() {
        // The test's own Java refuses older TLS too. For this one server it is told not to, so that the refusal
        // seen here is the app's.
        val before = Security.getProperty("jdk.tls.disabledAlgorithms")
        Security.setProperty("jdk.tls.disabledAlgorithms", "")
        try {
            val old = server(Certs.server(null, listOf("x")), arrayOf("TLSv1.1"))
            assertEquals(CertificateRefused.Fault.Tls, fault { connector().connect(origin(old), Trust.Pinned(old.leaf)) })
            assertTrue(old.requests.isEmpty())
            val current = server(Certs.server(null, listOf("x")), arrayOf("TLSv1.2"))
            connector().connect(origin(current), Trust.Pinned(current.leaf)).exchange("GET", "/a")
        } finally {
            Security.setProperty("jdk.tls.disabledAlgorithms", before)
        }
    }

    @Test
    fun aStreamComesLineByLine() {
        val server = server(Certs.server(null, listOf("x"))) { chunked(200, "one\ntw", "o\r\n\nlast") }
        val lines = connector().connect(origin(server), Trust.Pinned(server.leaf)).stream("/api/owner/v1/stream", null)
        assertEquals(200, lines.status)
        assertEquals(listOf("one", "two", "", "last", null), List(5) { lines.next() })
        assertEquals("text/event-stream", server.requests.single().headers["accept"])
        val long = server(Certs.server(null, listOf("x"))) { chunked(200, "a".repeat(200)) }
        val refused = connector(limits = Limits(line = 100)).connect(origin(long), Trust.Pinned(long.leaf)).stream("/s", null)
        assertThrows(TooLarge::class.java) { refused.next() }
        val denied = server(Certs.server(null, listOf("x"))) { respond(401, "{}") }
        val none = connector().connect(origin(denied), Trust.Pinned(denied.leaf)).stream("/s", null)
        assertEquals(401, none.status)
        assertNull(none.next())
    }
}
