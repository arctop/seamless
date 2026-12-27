package com.arctop.seamless.phone.keys

import android.content.Context
import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyInfo
import android.security.keystore.KeyPermanentlyInvalidatedException
import android.security.keystore.KeyProperties
import android.security.keystore.StrongBoxUnavailableException
import com.arctop.seamless.phone.core.PublicKey
import com.arctop.seamless.phone.core.Signing
import com.arctop.seamless.phone.link.Signed
import java.security.InvalidAlgorithmParameterException
import java.security.KeyFactory
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.PrivateKey
import java.security.Signature
import java.security.spec.ECGenParameterSpec

/**
 * The keys in Android's keystore. Both are P-256, sign with SHA-256 and nothing else, were made on this phone, and
 * cannot be taken out of it.
 *
 * | | Transport key | Approver key |
 * |---|---|---|
 * | Released by | nothing | a strong (class 3) biometric, at every use: never a PIN, never for a time |
 * | A biometric is added | unaffected | ended for good |
 * | StrongBox | not asked for | asked for; made again without it where there is none |
 *
 * After each is made, the keystore is asked what it made ([KeyInfo]). A key outside the trusted execution
 * environment and StrongBox, or one without a property above, is deleted, and the pairing stops. No attestation is
 * asked for: the server trusts none.
 */
internal class AndroidVault(
    private val context: Context,
    private val hardware: Hardware = Hardware.Required,
) : Vault {
    /** Where a key must live. There is one answer in the app; the other exists for the emulator of the tests. */
    internal enum class Hardware {
        Required,

        /** For the instrumented tests alone: an emulator's keystore is software. Nothing in the app names this. */
        NotOnAnEmulatorUnderTest,
    }

    private val store: KeyStore by lazy { KeyStore.getInstance(PROVIDER).apply { load(null) } }
    private val touch = Touch(context)

    private fun transport(id: String) = "$PREFIX$id.transport"

    private fun approver(id: String) = "$PREFIX$id.approver"

    private fun spec(alias: String): KeyGenParameterSpec.Builder =
        KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN)
            .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
            .setDigests(KeyProperties.DIGEST_SHA256)

    private fun generate(spec: KeyGenParameterSpec): java.security.PublicKey =
        KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, PROVIDER).apply { initialize(spec) }.generateKeyPair().public

    private fun approverSpec(alias: String, strongBox: Boolean): KeyGenParameterSpec = spec(alias)
        .setUserAuthenticationRequired(true)
        // 0: at every use. A strong biometric alone: no device credential stands in for it.
        .setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG)
        // The default, said out loud: a new fingerprint ends the key.
        .setInvalidatedByBiometricEnrollment(true)
        .setIsStrongBoxBacked(strongBox)
        .build()

    override fun make(id: String): Made {
        require(id.isNotEmpty() && id.all { it in 'a'..'z' || it in '0'..'9' }) { "not a pairing's id" }
        try {
            val transport = generate(spec(transport(id)).setUserAuthenticationRequired(false).build())
            val approver = try {
                generate(approverSpec(approver(id), strongBox = true))
            } catch (_: StrongBoxUnavailableException) {
                generate(approverSpec(approver(id), strongBox = false))
            }
            val about = info(approver(id))
            val faults = faults("the transport key", info(transport(id)), approver = false) + faults("the approver key", about, approver = true)
            if (faults.isNotEmpty()) throw KeyRefused(faults)
            return Made(PublicKey.ofSpki(transport.encoded), PublicKey.ofSpki(approver.encoded), security(about))
        } catch (e: Exception) {
            delete(id)
            // The keystore says this in its own words: no screen lock, or no biometric to bind the key to.
            if (e is InvalidAlgorithmParameterException || e is IllegalStateException) throw NoBiometric(e)
            throw e
        }
    }

    private fun private(alias: String): PrivateKey? = store.getKey(alias, null) as? PrivateKey

    private fun info(alias: String): KeyInfo {
        val key = private(alias) ?: throw KeyRefused(listOf("the keystore does not hold the key it made"))
        return KeyFactory.getInstance(key.algorithm, PROVIDER).getKeySpec(key, KeyInfo::class.java)
    }

    /** What the keystore says of a key, held to what was asked. */
    private fun faults(what: String, info: KeyInfo, approver: Boolean): List<String> = buildList {
        fun want(right: Boolean, fault: String) {
            if (!right) add("$what $fault")
        }
        if (hardware == Hardware.Required) want(secure(info), "is outside the secure hardware")
        want(info.origin == KeyProperties.ORIGIN_GENERATED, "was not made on this phone")
        want(info.keySize == 256, "is no 256-bit key")
        want(info.purposes == KeyProperties.PURPOSE_SIGN, "does more than sign")
        want(info.digests.contentEquals(arrayOf(KeyProperties.DIGEST_SHA256)), "signs with more than SHA-256")
        want(info.isUserAuthenticationRequired == approver, if (approver) "needs no biometric" else "needs a biometric")
        if (approver) {
            want(info.userAuthenticationValidityDurationSeconds <= 0, "stays open for a time after a touch")
            want(info.userAuthenticationType == KeyProperties.AUTH_BIOMETRIC_STRONG, "opens to more than a strong biometric")
            want(info.isInvalidatedByBiometricEnrollment, "outlives a new fingerprint")
            if (hardware == Hardware.Required) {
                want(info.isUserAuthenticationRequirementEnforcedBySecureHardware, "has its biometric checked outside the secure hardware")
            }
        }
    }

    private fun level(info: KeyInfo): Int? = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) info.securityLevel else null

    /** In the trusted execution environment or StrongBox: no "unknown, but secure" passes for either. */
    private fun secure(info: KeyInfo): Boolean = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
        info.securityLevel == KeyProperties.SECURITY_LEVEL_TRUSTED_ENVIRONMENT || info.securityLevel == KeyProperties.SECURITY_LEVEL_STRONGBOX
    } else {
        @Suppress("DEPRECATION")
        info.isInsideSecureHardware
    }

    private fun security(approver: KeyInfo): String = when (level(approver)) {
        // Android 11 does not say which of the two: the lesser one is reported.
        KeyProperties.SECURITY_LEVEL_STRONGBOX -> "strongbox"
        else -> "tee"
    }

    override fun keys(id: String): Pair<PublicKey, PublicKey>? {
        if (private(transport(id)) == null || private(approver(id)) == null) return null
        val transport = store.getCertificate(transport(id))?.publicKey ?: return null
        val approver = store.getCertificate(approver(id))?.publicKey ?: return null
        return PublicKey.ofSpki(transport.encoded) to PublicKey.ofSpki(approver.encoded)
    }

    override fun signTransport(id: String, message: ByteArray): ByteArray {
        val key = private(transport(id)) ?: throw IllegalStateException("this phone holds no transport key")
        return Signature.getInstance(ALGORITHM).run {
            initSign(key)
            update(message)
            sign()
        }
    }

    override fun health(id: String): Health {
        if (private(transport(id)) == null) return Health.Missing
        val key = private(approver(id)) ?: return Health.Missing
        return try {
            // No prompt and no signature: the keystore says here, and only here, that the key has ended.
            Signature.getInstance(ALGORITHM).initSign(key)
            Health.Alive
        } catch (_: KeyPermanentlyInvalidatedException) {
            Health.Ended
        }
    }

    override suspend fun signApprover(id: String, what: Signing): Signed {
        val key = private(approver(id)) ?: return Signed.KeyEnded
        return touch.sign(key, what.message(), what.title, what.text)
    }

    override fun deleteApprover(id: String) {
        if (store.containsAlias(approver(id))) store.deleteEntry(approver(id))
    }

    override fun delete(id: String) {
        for (alias in listOf(transport(id), approver(id))) if (store.containsAlias(alias)) store.deleteEntry(alias)
    }

    override fun ids(): Set<String> = store.aliases().asSequence().filter { it.startsWith(PREFIX) }
        .map { it.removePrefix(PREFIX).substringBeforeLast('.') }.toSet()

    internal companion object {
        const val PROVIDER = "AndroidKeyStore"
        const val ALGORITHM = "SHA256withECDSA"
        const val PREFIX = "seamless.phone."
    }
}
