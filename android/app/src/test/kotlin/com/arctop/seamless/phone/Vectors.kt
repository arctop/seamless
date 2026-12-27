package com.arctop.seamless.phone

import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.PublicKey
import com.arctop.seamless.phone.core.Signing
import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Signed
import java.io.File
import java.math.BigInteger
import java.security.AlgorithmParameters
import java.security.KeyFactory
import java.security.Signature
import java.security.spec.ECGenParameterSpec
import java.security.spec.ECParameterSpec
import java.security.spec.ECPrivateKeySpec
import java.security.spec.X509EncodedKeySpec

/** The owner API's golden answers, read where the server's tests write them (internal/ownerapi/golden): never a copy. */
internal object GoldenFiles {
    private val folder = File("../../internal/ownerapi/golden").also {
        check(it.isDirectory) { "${it.absolutePath} is no folder: the app's tests read the server's golden answers there" }
    }

    fun read(name: String): ByteArray = File(folder, name).readBytes()
}

/**
 * The server's own vectors, read where the server's tests write them (internal/phonemsg/testdata/vectors): never a
 * copy. The screens are tested on these items, and the bytes they sign are held to these messages.
 */
internal object Vectors {
    /** The tests run in android/app. */
    private val folder = File("../../internal/phonemsg/testdata/vectors").also {
        check(it.isDirectory) { "${it.absolutePath} is no folder: the screens' tests read the server's vectors there" }
    }

    private fun file(name: String): Json.Obj = Json.parse(File(folder, name).readBytes()) as Json.Obj

    private fun cases(file: Json.Obj, name: String = "cases"): List<Json.Obj> = (file.members.getValue(name) as Json.Arr).values.map { it as Json.Obj }
        .also { check(it.isNotEmpty()) }

    fun Json.text(name: String): String = ((this as Json.Obj).members.getValue(name) as Json.Text).value

    fun Json.at(name: String): Json = (this as Json.Obj).members.getValue(name)

    val items: Map<String, ByteArray> = cases(file("items.json")).associate { it.text("name") to Base64Url.decode(it.text("bytes")) }

    /** A request's facts, by the name of its item. */
    val facts: Map<String, ByteArray> = cases(file("facts.json")).associate { it.text("item") to Base64Url.decode(it.text("bytes")) }

    val entries: List<ByteArray> = cases(file("entries.json")).map { Base64Url.decode(it.text("bytes")) }

    /** The inputs a phone refuses, as what they are read as (item, facts, entry) and their bytes. */
    val refused: List<Triple<String, String, ByteArray>> =
        cases(file("refuse.json")).map { Triple(it.text("reads"), it.text("name"), Base64Url.decode(it.text("bytes"))) }

    private val pairing = file("pairing.json")

    /** The lines the server writes for a phone to find it, each with the origin and the leaf it names. */
    val pairingTexts: List<Json.Obj> = cases(pairing, "reads")

    /** Lines that are no pairing text, each with its one fault. */
    val noPairingTexts: List<Json.Obj> = cases(pairing, "refuse")

    /** One signed decision of the vectors. */
    class Decision(val name: String, val members: Json.Obj, val message: ByteArray, val signature: ByteArray) {
        val ids: List<String> = (members.at("items") as Json.Arr).values.map { it.text("id") }
        val hashes: List<String> = (members.at("items") as Json.Arr).values.map { it.text("hash") }
        val decision: String = members.text("decision")
        val params: Map<String, Json> = (members.at("params") as Json.Obj).members
        val bind: Map<String, String> = (members.at("bind") as Json.Obj).members.mapValues { (it.value as Json.Text).value }
    }

    private val messages = file("messages.json")

    val decisions: List<Decision> = cases(messages.at("decision") as Json.Obj).map {
        Decision(it.text("name"), it.at("members") as Json.Obj, Base64Url.decode(it.text("message")), Base64Url.decode(it.text("signature")))
    }

    fun decision(name: String): Decision = decisions.first { it.name == name }

    /** The one unlock of the vectors: its members and its bytes. */
    val unlock: Json.Obj = cases(messages.at("unlock") as Json.Obj).first()

    private val keys = file("keys.json")
    val approverKey: PublicKey = PublicKey.ofPoint(Base64Url.decode(keys.at("approver").text("public_key")))
    private val approverSecret = Base64Url.decode(keys.at("approver").text("private_key"))

    /** The item of this id whose bytes hash to [hash]: one id has two cases where the tier says otherwise about it. */
    fun itemNamed(id: String, hash: String): String = items.entries.first { (_, bytes) ->
        val item = com.arctop.seamless.phone.core.Item.read(bytes)
        item.id == id && item.hash.text == hash
    }.key

    fun thing(name: String, more: String = "", inside: String = "", beside: String = ""): FakeServer.Thing =
        FakeServer.Thing(items.getValue(name), facts[name], more, inside, beside)

    /** A server that holds these items, in this order. */
    fun server(vararg names: String): FakeServer = FakeServer().apply {
        for (name in names) things += thing(name)
        this.entries += Vectors.entries
    }

    /** A server that will answer one decision as the vectors have it: its ticket, its challenge and what it binds. */
    fun serverFor(case: Decision): FakeServer {
        val names = case.ids.zip(case.hashes).map { (id, hash) -> itemNamed(id, hash) }
        return server(*names.toTypedArray()).apply {
            ticket = case.members.text("ticket")
            challenge = case.members.text("challenge")
            stated[case.ids.first()] = case.bind
            check(device == case.members.text("device") && credential == case.members.text("credential"))
        }
    }

    fun verifies(message: ByteArray, signature: ByteArray): Boolean {
        val key = KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(approverKey.spki))
        return Signature.getInstance("SHA256withECDSA").run {
            initVerify(key)
            update(message)
            verify(signature)
        }
    }

    /** Signs as the phone's keystore would, with the vectors' published test key. */
    fun sign(message: ByteArray): ByteArray {
        val curve = AlgorithmParameters.getInstance("EC").apply { init(ECGenParameterSpec("secp256r1")) }
            .getParameterSpec(ECParameterSpec::class.java)
        val key = KeyFactory.getInstance("EC").generatePrivate(ECPrivateKeySpec(BigInteger(1, approverSecret), curve))
        return Signature.getInstance("SHA256withECDSA").run {
            initSign(key)
            update(message)
            sign()
        }
    }
}

/** The approver key in a test: it records every prompt, and signs with the vectors' test key unless told otherwise. */
internal class TestApprover(var answer: (ByteArray) -> Signed = { Signed.Signature(Vectors.sign(it)) }) : Approver {
    class Asked(val message: ByteArray, val title: String, val text: String)

    val asked = mutableListOf<Asked>()
    override val fingerprint: String = Vectors.approverKey.approverFingerprint.text

    override suspend fun sign(what: Signing): Signed {
        asked += Asked(what.message(), what.title, what.text)
        return answer(what.message())
    }
}
