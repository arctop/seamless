package com.arctop.seamless.phone.core

/**
 * One thing the approver key may sign, and the words of the prompt it is signed under.
 *
 * Only this module makes one, and in three ways and no fourth: [Choice.signing] for a decision, [UnlockMessage.signing]
 * for an unlock and [PairingMessage.signing] for the pairing. Each writes the bytes and the words from the same values,
 * so a prompt cannot say one thing over a message that says another, and bytes that are none of the three messages
 * have no way to the key. The words are the system's to draw, its own way: every handed value in them has its hidden
 * characters written out ([reveal]), and none of them is anybody's own words (a reason, a question, a body).
 */
class Signing internal constructor(message: ByteArray, val title: String, val text: String) {
    private val bytes: ByteArray = message.copyOf()

    /** The exact bytes to sign. A copy each time: nothing done to one changes what the next reader signs. */
    fun message(): ByteArray = bytes.copyOf()
}

/**
 * The app's words for what a decision is about, where a prompt and a screen must say the same: the kinds, the
 * decisions, an access request's question and the owner's two choices on it. [Choice] writes the prompt from them, and
 * the screens draw with them.
 *
 * `wrap` sets a word this app does not know apart: [iso] on a screen; in a prompt, which the system draws another way,
 * the value with its hidden characters written out and no run of its own.
 */
object Wording {
    val kinds: Map<String, String> = mapOf(
        "access" to "Access request",
        "held" to "Held write",
        "lock-declarations" to "Lock declaration",
        "gates" to "Question",
        "step-approval" to "Proposed task",
        "warrant-signature" to "Warrant",
        "plan-approval" to "Plan to approve",
        "claims-lapsed" to "Claim lapsed",
        "claims-unclaimed" to "In progress, nobody holds it",
        "board-conversation" to "Conversation",
        "device-pairing" to "Device pairing",
        "mishaps" to "Mishaps to review",
        "proposals" to "Gardener proposals",
    )

    private val acts = mapOf(
        "access" to mapOf("approve" to "Approve", "deny" to "Deny"),
        // Where two decisions stand side by side each is one word: the page above them says what they are about.
        "held" to mapOf("release" to "Release", "discard" to "Discard"),
        "lock-declarations" to mapOf("approve" to "Approve", "discard" to "Discard"),
        "gates" to mapOf("clear" to "Answer and release"),
        "step-approval" to mapOf("approve" to "Approve the task"),
        "warrant-signature" to mapOf("sign" to "Sign", "decline" to "Decline"),
        "plan-approval" to mapOf("approve" to "Approve the plan"),
        "claims-lapsed" to mapOf("release" to "Release the claim"),
        "claims-unclaimed" to mapOf("release" to "Reopen the task"),
        "board-conversation" to mapOf("open" to "Open", "deny" to "Deny"),
        "device-pairing" to mapOf("approve" to "Approve", "deny" to "Deny"),
        "mishaps" to mapOf("mark-reviewed" to "Mark as reviewed"),
        "proposals" to mapOf("apply" to "Apply", "dismiss" to "Dismiss"),
    )

    fun act(kind: String, decision: String, wrap: (String) -> String = ::iso): String =
        acts[kind]?.get(decision) ?: wrap(decision)

    fun access(word: String, wrap: (String) -> String = ::iso): String = when (word) {
        "read-only" -> "Read only"
        "read-write" -> "Read and write"
        else -> wrap(word)
    }

    fun duration(word: String, wrap: (String) -> String = ::iso): String = when (word) {
        "session" -> "This session"
        "1h" -> "1 hour"
        "2h" -> "2 hours"
        "4h" -> "4 hours"
        else -> wrap(word)
    }

    /** Whether content may cross the fence with a conversation: anything but a yes is a no. */
    fun crossing(release: String): String = if (release == "yes") "content may cross" else "words only"

    /** What an access request asks, from its facts: a sentence of the app's with the server's names set apart in it. */
    fun asks(facts: Facts, wrap: (String) -> String = ::iso): String = when (facts.kind) {
        "request" -> "Open ${wrap(facts.project)}"
        "refresh" -> "Renew ${wrap(facts.project)}"
        "grant" -> "Reach ${wrap(facts.project)} from ${if (facts.from.isEmpty()) "the global scope" else wrap(facts.from)}"
        "move" -> "Move into ${wrap(facts.project)}"
        else -> "${wrap(facts.kind)}: ${wrap(facts.project)}"
    }
}
