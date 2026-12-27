package com.arctop.seamless.phone.net

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.asExecutor
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlin.coroutines.resumeWithException

/** Threads that may wait on the network. */
internal val threads = Dispatchers.IO.asExecutor()

/**
 * Runs [block], which waits on the network or the keystore, on a thread that may wait. A caller that goes away stops
 * it through [Stop], which closes the connection under it; whatever the block then returns is dropped.
 *
 * A block hands back plain values only, never a connection: one handed to a caller that has gone would stay open.
 */
internal suspend fun <T> blocking(stop: Stop = Stop(), block: (Stop) -> T): T = suspendCancellableCoroutine { caller ->
    caller.invokeOnCancellation { stop.stop() }
    try {
        threads.execute { caller.resumeWith(runCatching { block(stop) }) }
    } catch (e: RuntimeException) {
        caller.resumeWithException(e)
    }
}
