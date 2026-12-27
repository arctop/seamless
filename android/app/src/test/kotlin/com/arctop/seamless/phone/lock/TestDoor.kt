package com.arctop.seamless.phone.lock

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.withContext

/** The prompt in the test's hands: it stands until the test answers it, unless [answer] is there already. */
internal class TestDoor(var answer: Knock? = null) : Door {
    val asked = mutableListOf<Pair<String, String>>()

    /** The prompts that were taken away while they stood. */
    var gone = 0

    /** An answer that was on its way already is handed on, whether or not anybody still waits. */
    var late = false
    private var standing: CompletableDeferred<Knock>? = null

    override suspend fun knock(title: String, text: String): Knock {
        asked += title to text
        answer?.let { return it }
        val one = CompletableDeferred<Knock>().also { standing = it }
        if (late) return withContext(NonCancellable) { one.await() }
        try {
            return one.await()
        } catch (e: CancellationException) {
            gone++
            throw e
        }
    }

    fun say(knock: Knock) {
        standing!!.complete(knock)
    }
}
