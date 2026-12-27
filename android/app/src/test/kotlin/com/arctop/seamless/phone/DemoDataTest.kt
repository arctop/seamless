package com.arctop.seamless.phone

import com.arctop.seamless.phone.Vectors.text
import com.arctop.seamless.phone.core.Base64Url
import com.arctop.seamless.phone.demo.DemoData
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Test

/** The demo's made-up items are the server's own vectors, byte for byte: this holds the copy in the app to them. */
class DemoDataTest {
    @Test
    fun theDemosItemsAreTheVectorsItems() {
        assertEquals(Vectors.items.keys.toList(), DemoData.items.map { it.name })
        for (one in DemoData.items) {
            assertArrayEquals(one.name, Vectors.items.getValue(one.name), Base64Url.decode(one.sealed))
            assertArrayEquals(one.name, Vectors.facts[one.name], one.facts?.let { Base64Url.decode(it) })
        }
        assertEquals(Vectors.entries.size, DemoData.entries.size)
        Vectors.entries.zip(DemoData.entries).forEach { (bytes, text) -> assertArrayEquals(bytes, Base64Url.decode(text)) }
    }

    @Test
    fun theDemosIdsAreTheVectorsIds() {
        val members = Vectors.decisions.first().members
        assertEquals(members.text("device"), DemoData.DEVICE)
        assertEquals(members.text("credential"), DemoData.CREDENTIAL)
    }
}
