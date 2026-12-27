package com.arctop.seamless.phone.pair

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class PairingTextTest {
    private val leaf = "0123456789abcdef".repeat(4)

    @Test
    fun theServersLineIsRead() {
        // As internal/devices.PairingText writes it: the origin through Go's url.QueryEscape.
        val read = PairingText.parse("seamless-pair:1?url=https%3A%2F%2Fseamless.example.test%3A8443&leaf=$leaf")
        assertEquals("https://seamless.example.test:8443", read.origin.url)
        assertEquals(leaf, read.leaf.text)
        assertEquals("https://[fd00::1]:8443", PairingText.parse("seamless-pair:1?url=https%3A%2F%2F%5Bfd00%3A%3A1%5D%3A8443&leaf=$leaf").origin.url)
        // Pasted with a line end around it.
        assertEquals("https://a.test", PairingText.parse("  seamless-pair:1?url=https%3A%2F%2Fa.test&leaf=$leaf\n").origin.url)
    }

    @Test
    fun anythingElseIsRefusedWhole() {
        val url = "https%3A%2F%2Fseamless.example.test"
        val bad = listOf(
            "",
            "seamless-pair:2?url=$url&leaf=$leaf",
            "seamless-pair://1?url=$url&leaf=$leaf",
            "Seamless-Pair:1?url=$url&leaf=$leaf",
            "seamless-pair:1?leaf=$leaf&url=$url",
            "seamless-pair:1?url=$url&leaf=$leaf&more=1",
            "seamless-pair:1?url=$url&leaf=${leaf.uppercase()}",
            "seamless-pair:1?url=$url&leaf=${leaf.dropLast(1)}",
            "seamless-pair:1?url=$url&leaf=${leaf}0",
            "seamless-pair:1?url=$url",
            "seamless-pair:1?url=http%3A%2F%2Fseamless.example.test&leaf=$leaf",
            "seamless-pair:1?url=https%3A%2F%2Fowner%40seamless.example.test&leaf=$leaf",
            "seamless-pair:1?url=https%3A%2F%2Fseamless.example.test%2Fconsole&leaf=$leaf",
            "seamless-pair:1?url=https%3A%2F%2Fseamless.example.test%2F&leaf=$leaf",
            "seamless-pair:1?url=https%3A%2F%2Fseamless.example.test%3Fa%3Db&leaf=$leaf",
            // Signs that were left as they are, or written in the other case: not the server's spelling.
            "seamless-pair:1?url=https://seamless.example.test&leaf=$leaf",
            "seamless-pair:1?url=https%3a%2f%2fseamless.example.test&leaf=$leaf",
            "seamless-pair:1?url=https%3A%2F%2Fseamless%2Eexample.test&leaf=$leaf",
            "seamless-pair:1?url=https%3A%2F%2Fseamless.example.test%&leaf=$leaf",
            "seamless-pair:1?url=https%3A%2F%2Fseamless.example.test%0A&leaf=$leaf",
            "seamless-pair:1?url=https%3A%2F%2Fseamless.example.test+&leaf=$leaf",
            "seamless-pair:1?url=$url&leaf=$leaf extra",
            "seamless-pair:1?url=$url &leaf=$leaf",
        )
        for (text in bad) assertThrows(text, PairingText.Refused::class.java) { PairingText.parse(text) }
    }
}
