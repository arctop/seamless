package com.arctop.seamless.phone.net

import java.io.Closeable
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertTrue
import org.junit.Test

/** A connection that is ended from the thread the screens are drawn on. */
class StopTest {
    private val closed = CountDownLatch(1)

    /** Closes as a TLS socket does on Android: it writes to the network, and the main thread may not. */
    private val connection = Thread.currentThread().let { main ->
        Closeable {
            check(Thread.currentThread() !== main) { "the network on the main thread" }
            closed.countDown()
        }
    }

    private fun wasClosed() = assertTrue("the connection is closed", closed.await(10, TimeUnit.SECONDS))

    @Test
    fun aStopFromTheMainThreadClosesOnAnother() {
        Stop().apply { hold(connection) }.stop()
        wasClosed()
    }

    @Test
    fun aCallerThatGoesAwayClosesOnAnother() = runBlocking {
        val held = CountDownLatch(1)
        val over = CountDownLatch(1)
        val job = launch(start = CoroutineStart.UNDISPATCHED) {
            blocking { stop ->
                stop.hold(connection)
                held.countDown()
                over.await(10, TimeUnit.SECONDS)
            }
        }
        assertTrue(held.await(10, TimeUnit.SECONDS))
        job.cancelAndJoin()
        wasClosed()
        over.countDown()
    }
}
