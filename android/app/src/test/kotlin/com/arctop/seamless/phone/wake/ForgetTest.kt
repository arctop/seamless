package com.arctop.seamless.phone.wake

import com.arctop.seamless.phone.net.Connector
import com.arctop.seamless.phone.net.Limits
import com.arctop.seamless.phone.pair.PairingText
import com.arctop.seamless.phone.rig.Certs
import com.arctop.seamless.phone.rig.FakeApi
import com.arctop.seamless.phone.rig.FakeVault
import com.arctop.seamless.phone.rig.TestServer
import com.arctop.seamless.phone.rig.TestTrust
import com.arctop.seamless.phone.session.About
import com.arctop.seamless.phone.session.PhoneLink
import com.arctop.seamless.phone.session.RecordFile
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.net.InetAddress

/** `DELETE push` over the real link: the session's token, TLS, no body, and an answer without one. */
class ForgetTest {
    @get:Rule
    val folder = TemporaryFolder()

    @Test
    fun aRegistrationIsForgottenInASessionAndTheAnswerHasNoBody() = runBlocking {
        val api = FakeApi()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val server = TestServer(Certs.server(null, listOf("whatever")), null, { request ->
            if (request.method == "DELETE") "HTTP/1.1 204 No Content\r\n\r\n".toByteArray() else api.answer(request)
        })
        val connector = Connector(TestTrust(emptyList()), Limits(connect = 5000, handshake = 20_000, idle = 20_000, total = 30_000)) { listOf(InetAddress.getLoopbackAddress()) }
        val link = PhoneLink(FakeVault(), connector, RecordFile(folder.root), About("app.test", "1.0"), scope) { 0L }
        try {
            link.start().join()
            val code = PairingText.parse("seamless-pair:1?url=https%3A%2F%2Fserver.test%3A${server.port}&leaf=${server.leaf}")
            assertNull(link.pair(code, "phone-one", "Pair", "Sign"))
            api.approve(api.rows.keys.single())
            assertNull(link.look())
            val reply = link.delete("push")
            assertEquals(204, reply.status)
            assertEquals(0, reply.body.size)
            val request = server.requests.last()
            assertEquals("DELETE" to "/api/owner/v1/push", request.method to request.path)
            assertTrue(request.bearer!!.startsWith("seamless_ps_"))
            assertNull(request.headers["content-length"])
        } finally {
            server.close()
            scope.cancel()
        }
    }
}
