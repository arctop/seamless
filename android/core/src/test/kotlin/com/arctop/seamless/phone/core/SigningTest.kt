package com.arctop.seamless.phone.core

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.lang.reflect.Modifier

/**
 * What the approver key is handed: bytes and words that one object wrote together. A prompt cannot say one thing over
 * a message that says another, and what is not one of the three messages cannot be handed over at all. That every
 * vector's message comes out of it to the byte is [VectorsTest]'s.
 */
class SigningTest {
    private fun cp(code: Int): String = String(Character.toChars(code))

    private fun sealed(name: String): String =
        String(Vectors.cases("items.json").single { it.text("name") == name }.bytes("bytes"))

    private val ticket = Ticket("01PH0NE0000000000000000009", ByteArray(32), emptyMap())

    /** The plan of the vectors under another title: what an agent might have written there. */
    private fun plan(title: String): Item {
        val text = sealed("plan")
        val member = Regex("\"title\":\"[^\"]*\"")
        assertEquals("the plan has one title", 1, member.findAll(text).count())
        return Item.read(text.replace(member) { "\"title\":\"$title\"" }.toByteArray())
    }

    private val device = "01PH0NE0000000000000000001"
    private val credential = "01PH0NE0000000000000000002"

    @Test
    fun aDecisionsPromptIsWrittenFromTheChoiceThatIsSigned() {
        // A plan's approval binds nothing beside the item: the choice makes the whole message by itself.
        val choice = Choice(listOf(plan("Ship the site")), "approve")
        val signing = choice.signing(ticket, device, credential)
        assertArrayEquals(choice.message(ticket, device, credential), signing.message())
        assertEquals("Approve the plan", signing.title)
        assertTrue(signing.text, signing.text.startsWith("Plan to approve, ") && signing.text.endsWith(", Ship the site"))
        // An answer the choice refuses gets no words either: there is nothing to sign under them.
        val other = Ticket(ticket.ticket, ticket.challenge, mapOf("more" to ""))
        assertEquals(Fault.ANSWER, refused("an answer that binds more") { choice.signing(other, device, credential) }.fault)
    }

    @Test
    fun aHandedValueInAPromptShowsWhatItHides() {
        val turned = plan("ab" + cp(0x202e) + "cd" + cp(0x200b))
        assertEquals("ab" + cp(0x202e) + "cd" + cp(0x200b), turned.title)
        val signing = Choice(listOf(turned), "approve").signing(ticket, device, credential)
        assertTrue(signing.text, signing.text.endsWith(", ab<U+202E>cd<U+200B>"))
        assertTrue((signing.title + signing.text).codePoints().noneMatch(::hides))
    }

    /** The conversation of the vectors with other texts in its sealed lines and its asker: whoever wrote those chose them. */
    private fun conversation(vararg values: Pair<String, String>): Item {
        var text = sealed("conversation")
        for ((name, value) in values) {
            val member = if (name == "asker") Regex("(\"asker\":\\{\"account\":\"[^\"]*\",\"name\":)\"[^\"]*\"")
            else Regex("(\"name\":\"$name\",\"sum\":\"[^\"]*\",\"value\":)\"[^\"]*\"")
            assertEquals("the conversation has one $name", 1, member.findAll(text).count())
            text = text.replace(member) { it.groupValues[1] + "\"$value\"" }
        }
        return Item.read(text.toByteArray())
    }

    private val suggested = "01MA0000000000000000000002"
    private val unnamed = "01MA0000000000000000000003"

    private fun opened(item: Item, with: String, duration: String, release: String): Signing {
        val params = mapOf("counterpart" to with, "duration" to duration, "release" to release).mapValues { Json.Text(it.value) }
        val answer = Ticket(ticket.ticket, ticket.challenge, mapOf("open" to "sha256:" + "ab".repeat(32)))
        val choice = Choice(listOf(item), "open", params)
        return choice.signing(answer, device, credential).also { assertArrayEquals(choice.message(answer, device, credential), it.message()) }
    }

    @Test
    fun aConversationsPromptNamesTheProjectsTheTimeWhatMayCrossAndBothSessions() {
        val item = conversation("requester_home" to "example-ops", "asker" to "cc/one", "suggested_name" to "cc/two")
        val words = opened(item, suggested, "2h", "no")
        assertEquals("Open a conversation", words.title)
        assertEquals("example-finance with example-ops, 2 hours, words only, between cc/one and cc/two", words.text)
        // Whether content may cross is the choice that matters most: each answer has words of its own.
        assertEquals(
            "example-finance with example-ops, This session, content may cross, between cc/one and cc/two",
            opened(item, suggested, "session", "yes").text,
        )
        // Without a home the requester works in the global scope.
        assertTrue(opened(conversation("requester_home" to ""), suggested, "1h", "no").text.contains(" with the global scope, 1 hour, "))
    }

    @Test
    fun aSessionNobodySignedTheNameOfIsNamedByTheIdThatIsSigned() {
        // The name beside a session of the server's live list is no part of the message. Its id is.
        val item = conversation("asker" to "cc/one", "suggested_name" to "cc/two")
        assertTrue(opened(item, unnamed, "1h", "no").text.endsWith(", between cc/one and session $unnamed"))
    }

    @Test
    fun oddCharactersInAConversationsNamesAreWrittenOut() {
        val item = conversation("requester_home" to "ex" + cp(0x202e) + "ops", "asker" to "cc/" + cp(0x200b) + "one", "suggested_name" to "cc/" + cp(0x05d0))
        val words = opened(item, suggested, "4h", "no").text
        assertTrue(words, words.contains(" with ex<U+202E>ops, 4 hours, words only, between cc/<U+200B>one and cc/" + cp(0x05d0)))
        assertTrue(words.codePoints().noneMatch(::hides))
    }

    @Test
    fun aLongNameIsShortenedInViewAndTakesNothingAfterItAway() {
        val long = "example-" + "x".repeat(200) + cp(0x202e) + "tail"
        val item = conversation("requester_home" to long, "asker" to long, "suggested_name" to long)
        val words = opened(item, suggested, "2h", "yes").text
        val short = "example-" + "x".repeat(16) + "...<U+202E>tail (213 characters)"
        assertEquals("example-finance with $short, 2 hours, content may cross, between $short and $short", words)
        // One that fits is whole.
        val fits = "a".repeat(48)
        assertTrue(opened(conversation("asker" to fits), suggested, "2h", "yes").text.contains(" between $fits and "))
    }

    @Test
    fun aDeniedConversationIsNamedOnce() {
        val item = conversation("requester_home" to "example-ops", "asker" to "cc/one")
        val words = Choice(listOf(item), "deny").signing(ticket, device, credential)
        assertEquals("Deny a conversation", words.title)
        assertEquals("example-finance with example-ops, asked for by cc/one", words.text)
    }

    @Test
    fun anUnlockAndAPairingSayWhatTheirMessagesSay() {
        val unlock = UnlockMessage(
            device, credential, "example" + cp(0x200b) + "-ops",
            "01PH0NE0000000000000000003", ByteArray(32),
        )
        val open = unlock.signing()
        assertArrayEquals(unlock.bytes(), open.message())
        assertEquals("Open example<U+200B>-ops", open.title)
        assertEquals("On this phone, until it locks again.", open.text)

        val keys = Vectors.file("keys.json")
        val pairing = PairingMessage(
            PublicKey.ofSpki(keys.at("transport").bytes("public_key")), PublicKey.ofPoint(keys.at("approver").bytes("public_key")),
            Leaf.of(keys.at("certificate").bytes("der")), "phone-one",
        )
        val pair = pairing.signing()
        assertArrayEquals(pairing.bytes(), pair.message())
        assertEquals("Pair this phone", pair.title)
        assertEquals("Sign the pairing as phone-one with this phone's approver key.", pair.text)
    }

    @Test
    fun theBytesAreNobodysToChange() {
        val handed = ByteArray(4) { 7 }
        val signing = Signing(handed, "t", "x")
        handed.fill(0)
        signing.message().fill(1)
        assertArrayEquals(ByteArray(4) { 7 }, signing.message())
    }

    @Test
    fun threeWaysMakeOneAndNoFourth() {
        // Kotlin holds `internal` for the app's own code. This holds the declarations to it: a later change that adds
        // a second constructor, a subclass or another maker in these classes is a red test and not a silent one.
        assertEquals(1, Signing::class.java.declaredConstructors.size)
        assertTrue(Modifier.isFinal(Signing::class.java.modifiers))
        val makers = listOf(Choice::class.java, UnlockMessage::class.java, PairingMessage::class.java, SessionMessage::class.java)
            .flatMap { owner -> owner.declaredMethods.filter { it.returnType == Signing::class.java }.map { owner.simpleName + "." + it.name } }
        assertEquals(listOf("Choice.signing", "UnlockMessage.signing", "PairingMessage.signing"), makers)
    }
}
