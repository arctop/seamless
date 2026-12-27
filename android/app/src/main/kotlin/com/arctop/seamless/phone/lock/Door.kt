package com.arctop.seamless.phone.lock

import android.content.Context
import android.hardware.biometrics.BiometricManager
import android.hardware.biometrics.BiometricPrompt
import android.os.CancellationSignal
import com.arctop.seamless.phone.R
import kotlinx.coroutines.suspendCancellableCoroutine
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.coroutines.resume

/** What became of one showing of the prompt. Only [Opened] opens anything. */
internal enum class Knock {
    Opened,

    /** Turned away, timed out, or taken away by the system. */
    TurnedAway,

    /** Too many wrong touches: Android takes none for half a minute. */
    LockedOut,

    /** Far too many: Android takes none until the phone's own PIN, pattern or password was entered on its lock screen. */
    Barred,

    /** The phone has no fingerprint and no face that Android counts as strong. */
    NoneEnrolled,

    /** The reader is missing, busy or not to be trusted for now. */
    NoReader,
}

/** The question who holds the phone. Cancelling the call takes the prompt away. */
internal fun interface Door {
    suspend fun knock(title: String, text: String): Knock
}

/**
 * Android's own prompt, for a strong (class 3) biometric alone. It offers no PIN and no pattern: who knows the phone's
 * PIN is exactly who this lock is for.
 *
 * It is shown without a CryptoObject, on purpose. A CryptoObject proves a touch to a key, and here there is nothing
 * for a key to release: the app keeps nothing of the owner's work on its disk that could be encrypted, and what the
 * lock guards is what this very process may draw and ask for. Whoever could forge the prompt's answer inside the
 * process could as well skip the question. A second key would prove nothing more, and signing with the approver key is
 * what must never happen here: this prompt has no key at hand, so its touch can approve nothing. It cannot serve a
 * decision afterwards either: the approver key takes a touch for each use, through a prompt bound to that one signature
 * (keys/Touch.kt), and no touch from before.
 */
internal class AndroidDoor(private val context: Context) : Door {
    override suspend fun knock(title: String, text: String): Knock = suspendCancellableCoroutine { caller ->
        val once = AtomicBoolean()
        fun end(answer: Knock) {
            if (once.compareAndSet(false, true)) caller.resume(answer)
        }
        val signal = CancellationSignal()
        caller.invokeOnCancellation { signal.cancel() }
        val main = context.mainExecutor
        val listener = object : BiometricPrompt.AuthenticationCallback() {
            override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult?) = end(Knock.Opened)

            override fun onAuthenticationError(code: Int, words: CharSequence?) = end(knockOf(code))

            // A touch that was not recognized: the prompt stays, and says so itself.
            override fun onAuthenticationFailed() = Unit
        }
        try {
            prompt(title, text) { end(Knock.TurnedAway) }.authenticate(signal, main, listener)
        } catch (_: RuntimeException) {
            end(Knock.NoReader)
        }
    }

    internal fun prompt(title: String, text: String, away: () -> Unit): BiometricPrompt = BiometricPrompt.Builder(context)
        .setTitle(title)
        .setDescription(text)
        .setAllowedAuthenticators(BiometricManager.Authenticators.BIOMETRIC_STRONG)
        .setConfirmationRequired(true)
        .setNegativeButton(context.getString(R.string.touch_cancel), context.mainExecutor) { _, _ -> away() }
        .build()

    internal companion object {
        /** What an error of the prompt means here. None of them opens; one this app does not know is a no. */
        fun knockOf(code: Int): Knock = when (code) {
            BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT -> Knock.LockedOut
            BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT_PERMANENT -> Knock.Barred
            BiometricPrompt.BIOMETRIC_ERROR_NO_BIOMETRICS -> Knock.NoneEnrolled
            BiometricPrompt.BIOMETRIC_ERROR_HW_UNAVAILABLE,
            BiometricPrompt.BIOMETRIC_ERROR_HW_NOT_PRESENT,
            BiometricPrompt.BIOMETRIC_ERROR_SECURITY_UPDATE_REQUIRED,
            -> Knock.NoReader
            else -> Knock.TurnedAway
        }
    }
}
