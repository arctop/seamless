package com.arctop.seamless.phone.net

import com.arctop.seamless.phone.core.Leaf
import java.io.ByteArrayOutputStream
import java.io.Closeable
import java.io.EOFException
import java.io.IOException
import java.io.InputStream
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.Proxy
import java.net.Socket
import java.net.SocketTimeoutException
import java.nio.ByteBuffer
import java.nio.charset.CharacterCodingException
import java.nio.charset.CodingErrorAction
import java.util.Date
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLException
import javax.net.ssl.SSLSocket
import javax.net.ssl.TrustManager

// The connection to the server: one TCP connection, one TLS handshake, one request, one answer, and it is closed.
//
// There is no connection kept for a second request, no session of TLS taken up again, no proxy, no redirect followed,
// no cookie and no cache: each of those is a way for a request to reach something that was never judged. A handshake
// of its own for every request costs a few milliseconds on the network this app is for, and it makes one sentence
// true that the rest stands on: the certificate a request went to is the one judged a moment before, by the Judge
// that belongs to that connection.

/** A session's token, and the certificate of the connection it was opened on. It goes to no other. */
class Token(internal val secret: String, val leaf: Leaf) {
    override fun toString(): String = "Token(leaf=$leaf)"
}

/** How long and how much. Times in milliseconds, sizes in bytes. */
class Limits(
    val connect: Int = 10_000,
    val handshake: Int = 10_000,
    /** The longest silence inside one answer. */
    val idle: Int = 20_000,
    /** One request and its whole answer. */
    val total: Long = 45_000,
    val head: Int = 16 shl 10,
    val body: Int = 4 shl 20,
    /** One line of a stream, and the longest silence a stream may keep: the server beats every 25 seconds. */
    val line: Int = 1 shl 20,
    val streamIdle: Int = 60_000,
)

/** An answer that is no HTTP this app reads, or one that ended early. */
class Malformed(message: String) : IOException(message)

/** An answer larger than the caller takes. Nothing of it is handed on. */
class TooLarge : IOException("the answer is larger than this app takes")

/**
 * A way to end a blocked connection from outside, for a caller that went away.
 *
 * Whoever calls [stop] is often the main thread: the app left the screen, or a screen was closed. Closing TLS writes to
 * the network, which Android ends the app for on that thread, so the closing is done on one that may wait.
 */
class Stop {
    private var stopped = false
    private var held: Closeable? = null

    @Synchronized
    internal fun hold(resource: Closeable) {
        if (stopped) {
            quietly(resource)
            throw IOException("stopped")
        }
        held = resource
    }

    @Synchronized
    fun stop() {
        stopped = true
        held?.let { threads.execute { quietly(it) } }
    }
}

internal fun quietly(resource: Closeable) {
    try {
        resource.close()
    } catch (_: IOException) {
    }
}

/** One answer: its status and its whole body. */
class Answer(val status: Int, val body: ByteArray)

/** Makes connections. Each one is judged by itself. */
class Connector(
    private val system: SystemTrust,
    private val limits: Limits = Limits(),
    private val now: () -> Date = ::Date,
    private val resolve: (String) -> List<InetAddress> = { InetAddress.getAllByName(it).toList() },
) {
    /**
     * Connects and shakes hands. What comes back showed a certificate that [trust] takes, over TLS 1.2 or newer.
     *
     * Throws [CertificateRefused] when the certificate or the TLS is not taken, [IOException] when there is no
     * connection to judge.
     */
    fun connect(origin: Origin, trust: Trust, stop: Stop = Stop()): Wire {
        val addresses = if (origin.numeric) listOf(InetAddress.getByName(origin.host)) else resolve(origin.host)
        var failed: IOException = IOException("the host has no address")
        for (address in addresses.take(4)) {
            // Straight to the server: a proxy the system knows of is not asked.
            val plain = Socket(Proxy.NO_PROXY)
            try {
                stop.hold(plain)
                plain.tcpNoDelay = true
                plain.connect(InetSocketAddress(address, origin.port), limits.connect)
            } catch (e: IOException) {
                quietly(plain)
                failed = e
                continue
            }
            return secure(plain, origin, trust, stop)
        }
        throw failed
    }

    private fun secure(plain: Socket, origin: Origin, trust: Trust, stop: Stop): Wire {
        val judge = Judge(trust, origin, system, now)
        var socket: SSLSocket? = null
        try {
            // A context of its own: it has no earlier session to take up again, so the handshake is a whole one and
            // the judge is asked. A session taken up again would show a certificate nobody looked at today.
            val context = SSLContext.getInstance("TLS")
            context.init(null, arrayOf<TrustManager>(judge), null)
            socket = context.socketFactory.createSocket(plain, origin.host, origin.port, true) as SSLSocket
            stop.hold(socket)
            socket.soTimeout = limits.handshake
            val protocols = socket.supportedProtocols.filter { it in PROTOCOLS }
            val suites = socket.enabledCipherSuites.filter(::strong)
            if (protocols.isEmpty() || suites.isEmpty()) throw CertificateRefused(CertificateRefused.Fault.Tls)
            socket.enabledProtocols = protocols.toTypedArray()
            socket.enabledCipherSuites = suites.toTypedArray()
            socket.startHandshake()
            val wire = Wire(socket, origin, judge, limits)
            wire.held()
            return wire
        } catch (e: Exception) {
            quietly(socket ?: plain)
            // What the judge said wins over how the platform wrapped it.
            throw judge.refused ?: when (e) {
                is CertificateRefused -> e
                is SSLException -> CertificateRefused(CertificateRefused.Fault.Tls, e)
                else -> e
            }
        }
    }

    private companion object {
        val PROTOCOLS = setOf("TLSv1.2", "TLSv1.3")

        /** No suite without a certificate, without encryption, or with a cipher that is broken. */
        fun strong(suite: String): Boolean =
            listOf("_anon_", "_NULL_", "_EXPORT", "_RC4_", "_DES_", "_3DES_", "_MD5").none { it in suite }
    }
}

/** One judged connection. It carries one request. */
class Wire internal constructor(
    private val socket: SSLSocket,
    private val origin: Origin,
    private val judge: Judge,
    private val limits: Limits,
) : Closeable {
    private val seen: Seen = judge.seen ?: throw CertificateRefused(CertificateRefused.Fault.Tls)
    private var used = false

    /** The certificate this connection showed. */
    val leaf: Leaf get() = seen.leaf

    /** Whether the system's authorities vouch for it. */
    val system: Boolean get() = seen.system

    /**
     * Holds the connection to what was judged: TLS 1.2 or newer, and the session shows, now, the certificate the
     * judge said yes to. It is asked after the handshake and again before a request is written.
     */
    internal fun held() {
        val session = socket.session
        val shown = try {
            session.peerCertificates
        } catch (e: SSLException) {
            throw CertificateRefused(CertificateRefused.Fault.Tls, e)
        }
        val judged = judge.seen
        val same = judged != null && judged.leaf == seen.leaf && shown.isNotEmpty() && Leaf.of(shown[0].encoded) == seen.leaf
        if (!same || session.protocol !in setOf("TLSv1.2", "TLSv1.3")) throw CertificateRefused(CertificateRefused.Fault.Tls)
    }

    private fun send(method: String, target: String, accept: String, body: ByteArray?, token: Token?) {
        check(!used) { "a connection carries one request" }
        used = true
        require(validTarget(target)) { "not a path of the owner API" }
        // The one place a token is written. It goes to the certificate it was opened on, or nowhere.
        if (token != null) {
            check(token.leaf == seen.leaf) { "a token goes only to the certificate it was opened on" }
            require(token.secret.all { it in TOKEN }) { "not a token" }
        }
        held()
        val head = buildString {
            append(method).append(' ').append(target).append(" HTTP/1.1\r\n")
            append("Host: ").append(origin.authority).append("\r\n")
            append("Accept: ").append(accept).append("\r\n")
            append("Accept-Encoding: identity\r\n")
            append("Connection: close\r\n")
            append("User-Agent: seamless-phone\r\n")
            if (token != null) append("Authorization: Bearer ").append(token.secret).append("\r\n")
            if (body != null) {
                append("Content-Type: application/json\r\n")
                append("Content-Length: ").append(body.size).append("\r\n")
            }
            append("\r\n")
        }.toByteArray(Charsets.US_ASCII)
        val out = socket.outputStream
        out.write(if (body == null) head else head + body)
        out.flush()
    }

    /** One request and its whole answer, of at most [limit] bytes. The connection is closed after it. */
    fun exchange(method: String, target: String, body: ByteArray? = null, token: Token? = null, limit: Int = limits.body): Answer {
        try {
            send(method, target, "application/json", body, token)
            val deadline = System.nanoTime() + limits.total * 1_000_000
            val source = Source(socket.inputStream) {
                val left = (deadline - System.nanoTime()) / 1_000_000
                if (left <= 0) throw SocketTimeoutException("the answer took too long")
                socket.soTimeout = minOf(left, limits.idle.toLong()).toInt().coerceAtLeast(1)
            }
            val head = Head.read(source, limits.head)
            val input = head.body(source, limit.toLong())
            val all = ByteArrayOutputStream()
            val piece = ByteArray(8192)
            while (true) {
                val n = input.read(piece)
                if (n < 0) break
                if (all.size() + n > limit) throw TooLarge()
                all.write(piece, 0, n)
            }
            return Answer(head.status, all.toByteArray())
        } finally {
            close()
        }
    }

    /**
     * One GET whose answer is read line by line, for as long as it comes. With a status other than 200 there are no
     * lines. The caller closes it.
     */
    fun stream(target: String, token: Token?): Lines {
        try {
            send("GET", target, "text/event-stream", null, token)
            val source = Source(socket.inputStream) { socket.soTimeout = limits.streamIdle }
            val head = Head.read(source, limits.head)
            return Lines(head.status, if (head.status == 200) head.body(source, Long.MAX_VALUE) else null, limits.line, this)
        } catch (e: Exception) {
            close()
            throw e
        }
    }

    override fun close() = quietly(socket)

    private companion object {
        const val TOKEN = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
        const val PATH = "$TOKEN.~/%=&+,:@"

        /** A path from the root, with at most one query, of plain characters: no line end can hide in it. */
        fun validTarget(target: String): Boolean {
            val path = target.substringBefore('?')
            val query = target.substringAfter('?', "")
            return path.startsWith("/") && path.length <= 2048 && path.all { it in PATH } && query.all { it in PATH } &&
                path.split('/').none { it == "." || it == ".." } && "//" !in path
        }
    }
}

/** The lines of a stream. */
class Lines internal constructor(
    val status: Int,
    private val input: InputStream?,
    private val longest: Int,
    private val wire: Wire,
) : Closeable {
    private val piece = ByteArray(8192)
    private var at = 0
    private var end = 0

    /** The next line without its end, or null when the stream ended. Text that is no UTF-8 ends it as [Malformed]. */
    fun next(): String? {
        val input = input ?: return null
        val line = ByteArrayOutputStream()
        while (true) {
            if (at == end) {
                val n = input.read(piece)
                if (n < 0) return if (line.size() == 0) null else text(line.toByteArray())
                at = 0
                end = n
            }
            val b = piece[at++]
            if (b == '\n'.code.toByte()) {
                val bytes = line.toByteArray()
                val cut = if (bytes.isNotEmpty() && bytes.last() == '\r'.code.toByte()) bytes.size - 1 else bytes.size
                return text(bytes.copyOf(cut))
            }
            if (line.size() >= longest) throw TooLarge()
            line.write(b.toInt())
        }
    }

    private fun text(bytes: ByteArray): String = try {
        Charsets.UTF_8.newDecoder().onMalformedInput(CodingErrorAction.REPORT).onUnmappableCharacter(CodingErrorAction.REPORT)
            .decode(ByteBuffer.wrap(bytes)).toString()
    } catch (_: CharacterCodingException) {
        throw Malformed("a line of the stream is no UTF-8")
    }

    override fun close() = wire.close()
}

/** Bytes from the server, a buffer at a time. [tick] runs before each read: it sets how long that read may take. */
internal class Source(private val input: InputStream, private val tick: () -> Unit) {
    private val buffer = ByteArray(8192)
    private var at = 0
    private var end = 0

    private fun fill(): Boolean {
        tick()
        val n = input.read(buffer, 0, buffer.size)
        if (n <= 0) return false
        at = 0
        end = n
        return true
    }

    /** One line that ends in CR LF, without them, of at most [longest] bytes. */
    fun line(longest: Int): String {
        val out = StringBuilder()
        while (true) {
            if (at == end && !fill()) throw EOFException("the answer ended inside a line")
            val c = (buffer[at++].toInt() and 0xff).toChar()
            if (c == '\n') {
                if (out.isEmpty() || out.last() != '\r') throw Malformed("a line ends in CR LF")
                out.setLength(out.length - 1)
                return out.toString()
            }
            if (out.length >= longest) throw Malformed("a line of the answer's head is too long")
            out.append(c)
        }
    }

    fun read(into: ByteArray, from: Int, count: Int): Int {
        if (count == 0) return 0
        if (at == end && !fill()) return -1
        val n = minOf(count, end - at)
        buffer.copyInto(into, from, at, at + n)
        at += n
        return n
    }
}

/** An answer's status line and headers. */
internal class Head private constructor(val status: Int, private val headers: Map<String, String>) {
    /** The body as its framing says: a length, or chunks. An answer that only ends with the connection is refused. */
    fun body(source: Source, limit: Long): InputStream {
        val chunked = headers["transfer-encoding"]
        val length = headers["content-length"]
        return when {
            status < 200 -> throw Malformed("an answer before the answer")
            status == 204 || status == 304 -> Sized(source, 0)
            chunked != null -> {
                if (length != null || !chunked.equals("chunked", ignoreCase = true)) throw Malformed("a transfer encoding this app does not read")
                Chunked(source)
            }
            length != null -> {
                if (length.length !in 1..12 || length.any { it !in '0'..'9' }) throw Malformed("the length is no number")
                if (length.toLong() > limit) throw TooLarge()
                Sized(source, length.toLong())
            }
            // Cut off by anyone on the way, it would look whole.
            else -> throw Malformed("the answer says neither its length nor that it comes in chunks")
        }
    }

    companion object {
        private const val NAME = "!#$%&'*+-.^_`|~0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

        fun read(source: Source, longest: Int): Head {
            var left = longest
            fun line(): String = source.line(left).also { left -= it.length + 2 }
            val first = line()
            val right = first.length >= 12 && first.startsWith("HTTP/1.1 ") && first.substring(9, 12).all { it in '0'..'9' } &&
                (first.length == 12 || first[12] == ' ')
            if (!right) throw Malformed("not an HTTP/1.1 answer")
            val headers = HashMap<String, String>()
            while (true) {
                val one = line()
                if (one.isEmpty()) break
                val colon = one.indexOf(':')
                if (colon <= 0 || one.substring(0, colon).any { it !in NAME }) throw Malformed("not a header")
                val name = one.substring(0, colon).lowercase()
                val value = one.substring(colon + 1).trim(' ', '\t')
                // Two lengths, or two encodings: two readers would cut the body in two places.
                if (headers.put(name, value) != null && (name == "content-length" || name == "transfer-encoding")) {
                    throw Malformed("the answer says its length twice")
                }
                if (headers.size > 100) throw Malformed("too many headers")
            }
            return Head(first.substring(9, 12).toInt(), headers)
        }
    }
}

private class Sized(private val source: Source, private var left: Long) : InputStream() {
    override fun read(): Int = ByteArray(1).let { if (read(it, 0, 1) < 0) -1 else it[0].toInt() and 0xff }

    override fun read(b: ByteArray, off: Int, len: Int): Int {
        if (left == 0L) return -1
        val n = source.read(b, off, minOf(len.toLong(), left).toInt())
        if (n < 0) throw EOFException("the answer ended before its length")
        left -= n
        return n
    }
}

private class Chunked(private val source: Source) : InputStream() {
    private var left = 0L
    private var done = false

    override fun read(): Int = ByteArray(1).let { if (read(it, 0, 1) < 0) -1 else it[0].toInt() and 0xff }

    override fun read(b: ByteArray, off: Int, len: Int): Int {
        if (done) return -1
        if (left == 0L) {
            val size = source.line(16)
            if (size.length !in 1..8 || size.any { it !in "0123456789abcdefABCDEF" }) throw Malformed("not a chunk's size")
            left = size.toLong(16)
            if (left == 0L) {
                // What follows the last chunk is read and dropped: at most a few lines.
                var lines = 0
                while (source.line(1024).isNotEmpty()) if (++lines > 16) throw Malformed("too many trailers")
                done = true
                return -1
            }
        }
        val n = source.read(b, off, minOf(len.toLong(), left).toInt())
        if (n < 0) throw EOFException("the answer ended inside a chunk")
        left -= n
        if (left == 0L && source.line(2).isNotEmpty()) throw Malformed("a chunk ends in CR LF")
        return n
    }
}
