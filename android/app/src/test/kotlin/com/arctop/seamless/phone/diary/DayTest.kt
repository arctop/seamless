package com.arctop.seamless.phone.diary

import com.arctop.seamless.phone.api.Reading
import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.work.Golden
import com.arctop.seamless.phone.work.Golden.with
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant
import java.time.ZoneId
import java.time.ZoneOffset

/** Which days lie beside one, and by which clock a day is told. */
class DayTest {
    private fun day(change: (Json) -> Json = { it }) = dayOf(Reading(change(Golden.read("diary"))))

    @Test
    fun theAnswerSaysWhichDaysAreBesideIt() {
        val near = beside("2026-12-24", day(), "", "")
        assertEquals("2026-12-23" to "2026-12-25", near.earlier to near.later)
    }

    @Test
    fun nothingIsAfterToday() {
        val today = day { it.with("today", value = Json.Bool(true)) }
        // Not even when the answer names one.
        assertEquals("", beside("", today, "", "").later)
        assertEquals("", beside("2026-12-26", null, "2026-12-26", "").later)
        assertEquals("", beside("2026-12-27", null, "2026-12-26", "").later)
        // Without an answer, and without a day that was ever called today, none is known.
        assertEquals("", beside("2026-12-24", null, "", "").later)
        assertEquals("2026-12-26", beside("2026-12-25", null, "2026-12-26", "").later)
        assertEquals("2026-12-24", beside("2026-12-25", null, "2026-12-26", "").earlier)
        assertEquals("" to "", beside("", null, "2026-12-26", "").let { it.earlier to it.later })
    }

    @Test
    fun goingBackEndsAtTheFirstDayWithARecord() {
        val on = { first: String? -> day { it.with("day", value = Json.Text("2026-12-24")).with("first", value = first?.let(Json::Text)) } }
        assertEquals("2026-12-23", beside("2026-12-24", on("2026-12-23"), "", "").earlier)
        assertEquals("", beside("2026-12-24", on("2026-12-24"), "", "").earlier)
        // A day before it, reached some other way, leads forward alone.
        assertEquals("" to "2026-12-25", beside("2026-12-24", on("2026-12-25"), "", "").let { it.earlier to it.later })
        // The answer in view says it before what an older one did.
        assertEquals("2026-12-23", beside("2026-12-24", on("2026-12-01"), "", "2026-12-24").earlier)
        assertEquals("", beside("2026-12-24", on(null), "", "2026-12-24").earlier)
        // Without an answer it is what the last one said, and without that going back does not end.
        assertEquals("", beside("2026-12-24", null, "", "2026-12-24").earlier)
        assertEquals("2026-12-23", beside("2026-12-24", null, "", "2026-12-23").earlier)
        assertEquals("2026-12-23", beside("2026-12-24", on(null), "", "").earlier)
        assertEquals("2026-12-23", beside("2026-12-24", null, "", "soon").earlier)
    }

    private fun clock(ahead: Int?, change: Pair<String, Int>? = null) = day {
        it.with("utc_offset", value = ahead?.let { seconds -> Json.Num("$seconds") })
            .with("clock_change", value = change?.let { (at, then) -> Golden.of("""{"at":"$at","utc_offset":$then}""") })
    }

    @Test
    fun theDaysClockIsTheServers() {
        val noon = Instant.parse("2026-12-24T12:00:00Z")
        assertEquals(ZoneOffset.ofHours(-5), DayClock.of(clock(-18_000))?.at(noon))
        assertEquals(ZoneOffset.ofHoursMinutes(5, 45), DayClock.of(clock(20_700))?.at(noon))
        // A server of the release before does not say, and what no clock on earth shows is not followed.
        assertEquals(null, DayClock.of(clock(null)))
        assertEquals(null, DayClock.of(clock(90_000)))
        assertEquals(null, DayClock.of(clock(0, "2026-12-24T01:00:00Z" to 90_000)))
        assertEquals(null, DayClock.of(clock(0, "soon" to 3_600)))
    }

    @Test
    fun onTheDayTheClockMovesItIsAnotherOneFromThenOn() {
        val clock = checkNotNull(DayClock.of(clock(7_200, "2026-10-25T01:00:00Z" to 3_600)))
        assertEquals(ZoneOffset.ofHours(2), clock.at(Instant.parse("2026-10-25T00:59:59Z")))
        assertEquals(ZoneOffset.ofHours(1), clock.at(Instant.parse("2026-10-25T01:00:00Z")))
    }

    @Test
    fun aPhoneInTheServersZoneIsNotToldThatTheTimesAreTheServers() {
        val berlin = ZoneId.of("Europe/Berlin")
        val there = { ahead: Int -> clock(ahead).let { day -> checkNotNull(DayClock.of(day)) to day } }
        assertTrue(there(3_600).let { (clock, day) -> clock.isThePhones(day, berlin) })
        assertFalse(there(3_600).let { (clock, day) -> clock.isThePhones(day, ZoneId.of("America/New_York")) })
        val moves = dayOf(Reading(Golden.read("diary").with("start", value = Json.Text("2026-10-24T22:00:00Z")).with("end", value = Json.Text("2026-10-25T23:00:00Z"))
            .with("utc_offset", value = Json.Num("7200")).with("clock_change", value = Golden.of("""{"at":"2026-10-25T01:00:00Z","utc_offset":3600}"""))))
        val clock = checkNotNull(DayClock.of(moves))
        assertTrue(clock.isThePhones(moves, berlin))
        // The same at midnight, and an hour off after the change.
        assertFalse(clock.isThePhones(moves, ZoneId.of("Africa/Johannesburg")))
    }

    @Test
    fun aSessionSaysWhatOfItWasNotRecorded() {
        val one = { unreported: Boolean, agent: Boolean ->
            SessionDay(Ref("session", "01JPH0NE0000000000000000S1", "planner", "", true, ""), "", "", "", "", "", Use(120, 2, 0, 0), unreported, agent)
        }
        assertEquals("2m busy, 2m of agent time, 0 model tokens", took(one(false, false)))
        assertEquals("2m busy, 2m of agent time, no token record", took(one(true, false)))
        assertEquals("2m of agent time, busy time not recorded, no token record", took(one(true, true)))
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
