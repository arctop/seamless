package com.arctop.seamless.phone.net

import com.arctop.seamless.phone.rig.Certs
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class OriginTest {
    @Test
    fun anAddressIsHttpsAHostAndAPort() {
        val plain = Origin.parse("https://seamless.example.test")
        assertEquals("seamless.example.test", plain.host)
        assertEquals(443, plain.port)
        assertEquals("seamless.example.test", plain.authority)
        assertFalse(plain.numeric)
        val numbered = Origin.parse("https://192.168.1.20:8443")
        assertEquals(8443, numbered.port)
        assertTrue(numbered.numeric)
        val six = Origin.parse("https://[fd00::1]:8443")
        assertEquals("fd00::1", six.host)
        assertEquals("[fd00::1]:8443", six.authority)
        assertTrue(six.numeric)
        assertEquals("https://localhost:8630", Origin.parse("https://localhost:8630").url)
    }

    @Test
    fun anythingElseIsRefused() {
        val bad = listOf(
            "http://seamless.example.test", "HTTPS://seamless.example.test", "seamless.example.test", "https://",
            "https://owner@seamless.example.test", "https://owner:secret@seamless.example.test",
            "https://seamless.example.test/", "https://seamless.example.test/console", "https://seamless.example.test?x=1",
            "https://seamless.example.test#x", "https://Seamless.example.test", "https://seamless.example.test.",
            "https://seamless..test", "https://-a.test", "https://a-.test", "https://seamless.example.test:0",
            "https://seamless.example.test:65536", "https://seamless.example.test:08443", "https://seamless.example.test:",
            "https://seamless.example.test:84a", "https://1.2.3", "https://1.2.3.4.5", "https://01.2.3.4", "https://256.1.1.1",
            "https://[fd00::1", "https://[fd00::1%eth0]", "https://[FD00::1]", "https://[1.2.3.4]", "https://fd00::1",
            "https://a b.test", "https://a\u00e9.test", "https://seamless.example.test\\x", " https://seamless.example.test",
        )
        for (text in bad) assertThrows(text, Origin.Refused::class.java) { Origin.parse(text) }
    }

    @Test
    fun aCertificateNamesAHostByItsAlternativeNamesAlone() {
        fun names(certificate: List<String>, host: String, common: String = "server") =
            namesHost(Certs.server(null, certificate, common = common).certificate, Origin.parse("https://$host"))
        assertTrue(names(listOf("seamless.example.test"), "seamless.example.test"))
        assertTrue(names(listOf("other.test", "Seamless.Example.test"), "seamless.example.test"))
        assertFalse(names(listOf("other.test"), "seamless.example.test"))
        assertFalse("the common name names nothing", names(emptyList(), "seamless.example.test", common = "seamless.example.test"))
        assertFalse(names(listOf("other.test"), "seamless.example.test", common = "seamless.example.test"))
        // A star stands for one label, in front, and never for a whole registry.
        assertTrue(names(listOf("*.example.test"), "seamless.example.test"))
        assertFalse(names(listOf("*.example.test"), "example.test"))
        assertFalse(names(listOf("*.example.test"), "a.seamless.example.test"))
        assertFalse(names(listOf("*.test"), "example.test"))
        assertFalse(names(listOf("sea*.example.test"), "seamless.example.test"))
        assertFalse(names(listOf("seamless.*.test"), "seamless.example.test"))
        // An address is matched as an address, never as a name.
        assertTrue(names(listOf("192.168.1.20"), "192.168.1.20"))
        assertFalse(names(listOf("192.168.1.21"), "192.168.1.20"))
        assertTrue(names(listOf("fd00::1"), "[fd00:0:0:0:0:0:0:1]"))
        assertFalse(names(listOf("seamless.example.test"), "192.168.1.20"))
    }
}
