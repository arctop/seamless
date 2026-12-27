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
