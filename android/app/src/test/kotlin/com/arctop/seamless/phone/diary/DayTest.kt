package com.arctop.seamless.phone.diary

import com.arctop.seamless.phone.api.Reading
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.work.Golden
import com.arctop.seamless.phone.work.Golden.with
import org.junit.Assert.assertEquals
import org.junit.Test
import java.time.ZoneId
import java.time.ZoneOffset

/** Which days lie beside one, and by which clock a day is told. */
class DayTest {
    private fun day(change: (Json) -> Json = { it }) = dayOf(Reading(change(Golden.read("diary"))))

    @Test
    fun theAnswerSaysWhichDaysAreBesideIt() {
        val near = beside("2026-12-24", day(), "")
        assertEquals("2026-12-23" to "2026-12-25", near.earlier to near.later)
    }

    @Test
    fun nothingIsAfterToday() {
        val today = day { it.with("today", value = Json.Bool(true)) }
        // Not even when the answer names one.
        assertEquals("", beside("", today, "").later)
        assertEquals("", beside("2026-12-26", null, "2026-12-26").later)
        assertEquals("", beside("2026-12-27", null, "2026-12-26").later)
        // Without an answer, and without a day that was ever called today, none is known.
        assertEquals("", beside("2026-12-24", null, "").later)
        assertEquals("2026-12-26", beside("2026-12-25", null, "2026-12-26").later)
        assertEquals("2026-12-24", beside("2026-12-25", null, "2026-12-26").earlier)
        assertEquals("" to "", beside("", null, "2026-12-26").let { it.earlier to it.later })
    }

    @Test
    fun theDaysClockIsTheServers() {
        val berlin = ZoneId.of("Europe/Berlin")
        val there = day { it.with("start", value = Json.Text("2026-12-23T23:00:00Z")).with("end", value = Json.Text("2026-12-24T23:00:00Z")) }
        assertEquals(berlin, zoneOf(there, berlin))
        assertEquals(ZoneOffset.ofHours(1), zoneOf(there, ZoneId.of("America/New_York")))
        assertEquals(ZoneOffset.UTC, zoneOf(day(), berlin))
        // What no clock on earth shows is not followed.
        assertEquals(berlin, zoneOf(day { it.with("start", value = Json.Text("2026-12-20T00:00:00Z")) }, berlin))
        assertEquals(berlin, zoneOf(day { it.with("start", value = Json.Text("soon")) }, berlin))
    }

    @Test
    fun aSwipeTurnsThePageWhenItGoesFarOrIsQuick() {
        assertEquals(-1, turned(100f, 0f, 88f))
        assertEquals(1, turned(-100f, -50f, 88f))
        assertEquals(0, turned(60f, 200f, 88f))
        // A flick, and a finger that drifted a little.
        assertEquals(1, turned(-30f, -900f, 88f))
        assertEquals(0, turned(-10f, -900f, 88f))
        // To one side, then thrown back: the owner thought better of it.
        assertEquals(0, turned(100f, -900f, 88f))
        assertEquals(0, turned(30f, -900f, 88f))
    }

    @Test
    fun figuresAreTheConsoles() {
        assertEquals(listOf("0m", "under 1m", "1m", "59m", "1h", "3h 34m"), listOf(0L, 12, 31, 3540, 3600, 12840).map(::lasted))
        assertEquals(
            listOf("999", "1k", "12.4k", "1M", "48.2M", "1.3B", "1234B"),
            listOf(999L, 1000, 12_400, 999_950, 48_200_000, 1_284_000_000, 1_234_000_000_000).map(::compact),
        )
    }
}
