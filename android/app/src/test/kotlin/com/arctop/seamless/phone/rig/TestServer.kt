package com.arctop.seamless.phone.rig

import com.arctop.seamless.phone.core.Leaf
import java.io.ByteArrayOutputStream
import java.io.Closeable
import java.io.InputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicInteger
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocket

/** One request as a server read it. */
class Request(val method: String, val path: String, val headers: Map<String, String>, val body: ByteArray, val leaf: Leaf) {
    val bearer: String? get() = headers["authorization"]?.removePrefix("Bearer ")
}

/**
 * A TLS server inside the test: it shows [identity] (which a test may change between connections), reads one request
 * per connection and answers what [answer] returns, byte for byte.
 */
class TestServer(
    @Volatile var identity: Identity,
    private val protocols: Array<String>? = null,
    @Volatile var answer: (Request) -> ByteArray = { respond(200, "{}") },
    at: Int = 0,
) : Closeable {
    private val listener = ServerSocket(at, 50, InetAddress.getLoopbackAddress())
    val port: Int get() = listener.localPort
    val requests = CopyOnWriteArrayList<Request>()

    /** Connections that came, and handshakes that went through. */
    val connections = AtomicInteger()
    val handshakes = AtomicInteger()

    val leaf: Leaf get() = Leaf.of(identity.certificate.encoded)

    private val acceptor: Thread

    @Volatile
    private var closed = false

    init {
        val tls = SSLContext.getInstance("TLS").provider.name
        check(tls == "SunJSSE") { "TLS comes from $tls here, not from Java: see src/test/resources/robolectric.properties" }
        acceptor = Thread {
            while (true) {
                val socket = try {
                    listener.accept()
                } catch (_: Exception) {
                    break
                }
                if (closed) {
                    socket.close()
                    break
                }
                connections.incrementAndGet()
                Thread { serve(socket) }.apply { isDaemon = true }.start()
            }
        }.apply {
            isDaemon = true
            start()
        }
    }

    private fun serve(plain: Socket) {
        try {
            val shown = identity
            val socket = shown.context().socketFactory.createSocket(plain, null, plain.port, true) as SSLSocket
            socket.useClientMode = false
            protocols?.let { socket.enabledProtocols = it }
            socket.soTimeout = 10_000
            socket.startHandshake()
            handshakes.incrementAndGet()
            val request = read(socket.inputStream, Leaf.of(shown.certificate.encoded)) ?: return
            requests += request
            socket.outputStream.write(answer(request))
            socket.outputStream.flush()
            socket.close()
        } catch (e: Exception) {
            // Some tests mean a connection to fail. In the others, the report of the test then says why it did.
            e.printStackTrace()
        } finally {
            try {
                plain.close()
            } catch (_: Exception) {
            }
        }
    }

    private fun read(input: InputStream, leaf: Leaf): Request? {
        val head = ByteArrayOutputStream()
        while (!head.toString("ISO-8859-1").endsWith("\r\n\r\n")) {
            val b = input.read()
            if (b < 0) return null
            head.write(b)
        }
        val lines = head.toString("ISO-8859-1").trimEnd().split("\r\n")
        val (method, path) = lines[0].split(' ')
        val headers = lines.drop(1).associate { it.substringBefore(':').lowercase() to it.substringAfter(':').trim() }
        val body = ByteArray(headers["content-length"]?.toInt() ?: 0)
        var at = 0
        while (at < body.size) at += input.read(body, at, body.size - at).also { if (it < 0) return null }
        return Request(method, path, headers, body, leaf)
    }

    /**
     * After it nobody is answered. By Java's source (NioSocketImpl, read and not reproduced), a listener closed while a
     * thread waits in accept may still hand that thread one connection more, on Linux: it is hung up, and the thread is
     * waited for.
     */
    override fun close() {
        closed = true
        listener.close()
        acceptor.join(10_000)
    }

    companion object {
        /** A whole answer with its length. */
        fun respond(status: Int, body: String, vararg headers: String): ByteArray = respond(status, body.toByteArray(), *headers)

        fun respond(status: Int, body: ByteArray, vararg headers: String): ByteArray =
            ("HTTP/1.1 $status X\r\n" + headers.joinToString("") { "$it\r\n" } + "Content-Length: ${body.size}\r\n\r\n").toByteArray() + body

        /** An answer in chunks. */
        fun chunked(status: Int, vararg chunks: String): ByteArray = ("HTTP/1.1 $status X\r\nTransfer-Encoding: chunked\r\n\r\n" +
            chunks.joinToString("") { "${it.toByteArray().size.toString(16)}\r\n$it\r\n" } + "0\r\n\r\n").toByteArray()
    }
}
