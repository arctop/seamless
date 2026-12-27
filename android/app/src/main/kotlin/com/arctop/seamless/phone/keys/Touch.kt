package com.arctop.seamless.phone.keys

import android.content.Context
import android.hardware.biometrics.BiometricManager
import android.hardware.biometrics.BiometricPrompt
import android.os.CancellationSignal
import android.security.keystore.KeyPermanentlyInvalidatedException
import com.arctop.seamless.phone.R
import com.arctop.seamless.phone.link.Signed
import kotlinx.coroutines.suspendCancellableCoroutine
import java.security.InvalidKeyException
import java.security.PrivateKey
import java.security.Signature
import java.security.SignatureException
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.coroutines.resume

/**
 * The owner's touch. One call shows Android's own prompt once, and a touch it takes releases the key for one
 * signature: the prompt is bound to this very signature (a CryptoObject), so the touch can sign nothing else.
 *
 * A strong (class 3) biometric alone: the prompt offers no PIN and no pattern. It is the platform's prompt, drawn by
 * the system outside this app.
 */
internal class Touch(private val context: Context) {
    suspend fun sign(key: PrivateKey, handed: ByteArray, title: String, text: String): Signed {
        // The bytes as they are when the prompt comes up: the touch signs these, whatever becomes of the caller's array.
        val message = handed.copyOf()
        val signature = try {
            Signature.getInstance(AndroidVault.ALGORITHM).apply { initSign(key) }
        } catch (_: KeyPermanentlyInvalidatedException) {
            return Signed.KeyEnded
        } catch (_: InvalidKeyException) {
            return Signed.KeyEnded
        }
        return suspendCancellableCoroutine { caller ->
            val once = AtomicBoolean()
            fun end(result: Signed) {
                if (once.compareAndSet(false, true)) caller.resume(result)
            }
            val signal = CancellationSignal()
            caller.invokeOnCancellation { signal.cancel() }
            val main = context.mainExecutor
            val listener = object : BiometricPrompt.AuthenticationCallback() {
                override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult?) {
                    // The signature the system hands back is the one this prompt was shown for. No other is used.
                    val released = result?.cryptoObject?.signature
                    if (released !== signature) return end(Signed.Cancelled)
                    end(
                        try {
                            released.update(message)
                            Signed.Signature(released.sign())
                        } catch (_: SignatureException) {
                            Signed.Cancelled
                        },
                    )
                }

                override fun onAuthenticationError(code: Int, words: CharSequence?) {
                    end(
                        when (code) {
                            BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT, BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT_PERMANENT -> Signed.LockedOut
                            // No biometric is left on the phone: the key that needed one has ended with the last.
                            BiometricPrompt.BIOMETRIC_ERROR_NO_BIOMETRICS -> Signed.KeyEnded
                            else -> Signed.Cancelled
                        },
                    )
                }

                // A touch that was not recognized: the prompt stays, and says so itself.
                override fun onAuthenticationFailed() = Unit
            }
            main.execute {
                try {
                    BiometricPrompt.Builder(context)
                        .setTitle(title)
                        .setDescription(text)
                        .setAllowedAuthenticators(BiometricManager.Authenticators.BIOMETRIC_STRONG)
                        .setConfirmationRequired(true)
                        .setNegativeButton(context.getString(R.string.touch_cancel), main) { _, _ -> end(Signed.Cancelled) }
                        .build()
                        .authenticate(BiometricPrompt.CryptoObject(signature), signal, main, listener)
                } catch (_: RuntimeException) {
                    end(Signed.Cancelled)
                }
            }
        }
    }
}
