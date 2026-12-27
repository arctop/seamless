package com.arctop.seamless.phone.core

/**
 * The bytes the phone's two keys sign. There are four messages and no fifth, and nothing else in this app builds one.
 * The approver key is handed none of them bare: it signs a [Signing], which three of them make.
 *
 * Each is a tag of its own in ASCII, one zero byte, and the canonical form of an object that has every member. The
 * signature over it is ECDSA P-256 over SHA-256 (`SHA256withECDSA`), in DER. The server builds the same bytes from its
 * own state. Its half is internal/phonemsg; the vectors hold the two together.
 */
private fun message(tag: String, vararg members: Pair<String, Json>): ByteArray =
    tag.toByteArray(Charsets.US_ASCII) + 0 + canonical(Json.Obj(mapOf(*members))).utf8()

private fun text(value: String): Json = Json.Text(value)

private fun text(value: ByteArray): Json = Json.Text(Base64Url.encode(value))

/** These two keys belong together, on a phone of this name, and saw this certificate. Both keys sign it. */
class PairingMessage(
    val transportKey: PublicKey,
    val approverKey: PublicKey,
    val leaf: Leaf,
    val name: String,
) {
    fun bytes(): ByteArray = message(
        "seamless phone pairing v1",
        "approver_key" to text(approverKey.point),
        "leaf" to text(leaf.text),
        "name" to text(name),
        "transport_key" to text(transportKey.spki),
    )

    /** The approver key's half: these bytes, under a prompt that names the phone as the message does. */
    fun signing(): Signing = Signing(
        bytes(),
        "Pair this phone",
        "Sign the pairing as ${reveal(name).text} with this phone's approver key.",
    )
}

/** Open a session on this connection. The transport key signs it, with no prompt. */
class SessionMessage(
    val device: String,
    val ticket: String,
    val challenge: ByteArray,
    /** The certificate the phone saw on this very connection. */
    val leaf: Leaf,
) {
    fun bytes(): ByteArray = message(
        "seamless phone session v1",
        "challenge" to text(challenge),
        "device" to text(device),
        "leaf" to text(leaf.text),
        "ticket" to text(ticket),
    )
}

/** Open this locked project on this phone. The approver key signs it, for one touch. */
class UnlockMessage(
    val device: String,
    val credential: String,
    val project: String,
    /** The id of the unlock that waits. */
    val unlock: String,
    val challenge: ByteArray,
) {
    fun bytes(): ByteArray = message(
        "seamless phone unlock v1",
        "challenge" to text(challenge),
        "credential" to text(credential),
        "device" to text(device),
        "project" to text(project),
        "unlock" to text(unlock),
    )

    /** These bytes, under a prompt that names the project as the message does. */
    fun signing(): Signing = Signing(bytes(), "Open " + reveal(project).text, "On this phone, until it locks again.")
}

/**
 * The owner's one decision. The approver key signs it, for one touch.
 *
 * It is internal on purpose: [Choice] makes it, from what was shown.
 */
internal fun decisionMessage(
    bind: Map<String, String>,
    challenge: ByteArray,
    credential: String,
    decision: String,
    device: String,
    items: List<Item>,
    params: Map<String, Json>,
    ticket: String,
): ByteArray = message(
    "seamless phone decision v1",
    "bind" to Json.Obj(bind.mapValues { text(it.value) }),
    "challenge" to text(challenge),
    "credential" to text(credential),
    "decision" to text(decision),
    "device" to text(device),
    "items" to Json.Arr(items.map { Json.Obj(mapOf("hash" to text(it.hash.text), "id" to text(it.id))) }),
    "params" to Json.Obj(params),
    "ticket" to text(ticket),
)
