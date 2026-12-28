package com.arctop.seamless.phone.api

import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.core.Item
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.Reply
import com.arctop.seamless.phone.link.Standing
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.emptyFlow
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Test

/** Which of the wake rows that name no item wait inside a locked project: the row itself does not say. */
class HiddenTest {
    private val ulid = "01JPH0NE0000000000000000C1"
    private val locked = listOf("example-legal")

    private fun sealed(kind: String, thing: String, since: String): ByteArray = (
        """{"asker":{"account":"","name":"","program":"","session":""},"blocks":true,"decisions":[],"evidence":[],""" +
            """"id":"$kind:$thing","kind":"$kind","mark":"","project":"example-hr","question":{},"since":"$since",""" +
            """"thing":"$thing","title":"t","v":1}"""
        ).toByteArray()

    private fun listed(kind: String, thing: String, since: String): Row = Row.Whole(Item.read(sealed(kind, thing, since)))

    private fun wake(id: String, kind: String, at: String) = Reduced(kind, id, at)

    @Test
    fun aConversationThatStandsInTheListIsNotSaidToWaitInALockedProject() {
        // The server names the item of no conversation, whatever project it is in.
        val row = listed("board-conversation", ulid, "2026-12-26T11:00:00Z")
        assertEquals(emptyList<Reduced>(), hidden(listOf(wake("r1", "board-conversation", "2026-12-26T11:00:00.5Z")), listOf(row), locked))
    }

    @Test
    fun theOneBesideItInALockedProjectIs() {
        val row = listed("board-conversation", ulid, "2026-12-26T11:00:00Z")
        val before = wake("r0", "board-conversation", "2026-12-26T09:00:00Z")
        val own = wake("r1", "board-conversation", "2026-12-26T11:00:01Z")
        val after = wake("r2", "board-conversation", "2026-12-26T12:00:00Z")
        // A row that is older than the listed one's wait cannot be its own.
        assertEquals(listOf(before), hidden(listOf(before, own), listOf(row), locked))
        assertEquals(listOf(before, after), hidden(listOf(before, own, after), listOf(row), locked))
        assertEquals(listOf(before), hidden(listOf(before), listOf(row), locked))
    }

    @Test
    fun aThingWhoseIdIsNoUlidIsNotEither() {
        val row = listed("plan-approval", "a-note-of-its-own", "2026-12-26T11:00:00Z")
        assertEquals(emptyList<Reduced>(), hidden(listOf(wake("r1", "plan-approval", "2026-12-26T11:00:01Z")), listOf(row), locked))
    }

    @Test
    fun aRowOfAKindTheServerNamesStaysHidden() {
        // The server names the listed gate in a row of its own, so the row without a name is another gate's.
        val row = listed("gates", ulid, "2026-12-26T11:00:00Z")
        val other = wake("r1", "gates", "2026-12-26T11:20:00Z")
        assertEquals(listOf(other), hidden(listOf(other), listOf(row), locked))
        assertEquals(listOf(other), hidden(listOf(other), emptyList(), locked))
    }

    @Test
    fun nothingIsHiddenWhereNoProjectIsClosed() {
        assertEquals(emptyList<Reduced>(), hidden(listOf(wake("r1", "gates", "2026-12-26T11:20:00Z")), emptyList(), emptyList()))
    }

    @Test
    fun theListIsReadThatWay() = runBlocking {
        val item = "board-conversation:$ulid"
        val bytes = Base64Url.encode(sealed("board-conversation", ulid, "2026-12-26T11:00:00Z"))
        val server = object : Link {
            override val standing = MutableStateFlow<Standing>(Standing.NotPaired())

            override suspend fun get(path: String) = Reply(
                200,
                """{"count":1,"state":"s","items":[{"id":"$item","blocks":true,"sealed":"$bytes"}],"locked":["example-legal"],"unlocked":[],
                    "wake":{"cursor":"r2","waiting":[{"id":"r1","kind":"board-conversation","ts":"2026-12-26T11:00:01Z"},
                    {"id":"r2","kind":"gates","ts":"2026-12-26T11:20:00Z"}]}}""".toByteArray(),
            )

            override suspend fun post(path: String, body: ByteArray) = Reply(404, ByteArray(0))

            override suspend fun delete(path: String) = Reply(404, ByteArray(0))

            override fun lines(path: String): Flow<String> = emptyFlow()
        }
        val queue = LinkApi(server).queue()
        assertEquals(listOf(item), queue.rows.map { (it as Row.Whole).item.id })
        assertEquals(listOf(wake("r2", "gates", "2026-12-26T11:20:00Z")), queue.reduced)
    }
}
