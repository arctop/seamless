package ownerapi

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/diary"
)

// TestDiary_TheClockIsTheServers: a day says how far the server's clock is
// ahead of UTC when it starts, and on the day that clock changes when it does
// and to what, so that no hour of the day has to be guessed.
func TestDiary_TheClockIsTheServers(t *testing.T) {
	const hour = 3600
	for _, tc := range []struct {
		zone, day string
		hours     int
		offset    int
		change    *ClockChange
	}{
		{"UTC", "2026-12-24", 24, 0, nil},
		{"Europe/Berlin", "2026-12-24", 24, hour, nil},
		{"Europe/Berlin", "2026-07-01", 24, 2 * hour, nil},
		{"Europe/Berlin", "2026-03-29", 23, hour, &ClockChange{At: "2026-03-29T01:00:00Z", UTCOffset: 2 * hour}},
		{"Europe/Berlin", "2026-10-25", 25, 2 * hour, &ClockChange{At: "2026-10-25T01:00:00Z", UTCOffset: hour}},
		{"Europe/Berlin", "2026-10-26", 24, hour, nil},
		{"America/New_York", "2026-11-01", 25, -4 * hour, &ClockChange{At: "2026-11-01T06:00:00Z", UTCOffset: -5 * hour}},
		{"Asia/Kathmandu", "2026-12-24", 24, 5*hour + 45*60, nil},
	} {
		t.Run(tc.zone+" "+tc.day, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			require.NoError(t, err)
			start, err := time.ParseInLocation(dayLayout, tc.day, loc)
			require.NoError(t, err)
			entry := diary.Entry{Day: tc.day, Start: start, End: start.AddDate(0, 0, 1)}
			require.Equal(t, tc.hours, int(entry.End.Sub(entry.Start)/time.Hour), "the case is the day it says")
			day := diaryOf(entry)
			require.Equal(t, tc.offset, day.UTCOffset)
			require.Equal(t, tc.change, day.ClockChange)
		})
	}
}

// TestDiary_TheTasksOfItsThreadsThatClosed: the closed tasks are the threads'
// own moves, of the spotlight and beside it, in the order they last changed.
func TestDiary_TheTasksOfItsThreadsThatClosed(t *testing.T) {
	at := func(minute int) time.Time { return apiNow.Add(time.Duration(minute) * time.Minute) }
	move := func(id string, minute int, closed bool) diary.Move {
		return diary.Move{Task: diary.Ref{Kind: diary.RefTask, ID: id}, From: "open", To: "done", At: at(minute), Closed: closed}
	}
	day := diaryOf(diary.Entry{Day: "2026-12-24", Start: apiNow, End: apiNow.AddDate(0, 0, 1),
		Spotlight: []diary.Thread{{Key: "a", Moved: []diary.Move{move("T1", 1, false), move("T4", 4, true)}}},
		Also: []diary.Thread{{Key: "b", Moved: []diary.Move{move("T2", 2, true)}},
			{Key: "c", Moved: []diary.Move{move("T3b", 3, true), move("T3a", 3, true)}}}})
	var got []string
	for _, m := range day.TasksClosed {
		require.True(t, m.Closed)
		got = append(got, m.Task.ID)
	}
	require.Equal(t, []string{"T2", "T3a", "T3b", "T4"}, got)
	require.NotNil(t, diaryOf(diary.Entry{}).TasksClosed)
	require.NotNil(t, diaryOf(diary.Entry{}).ShortSessions)
}

// TestDiary_WhereGoingBackEnds: the first recorded day is one more thing a day
// says. Without it (nothing is recorded, or it cannot be read) the day is
// answered all the same, and says nothing of it.
func TestDiary_WhereGoingBackEnds(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	read := func(first string, err error) (Diary, string) {
		t.Helper()
		r.fake.mu.Lock()
		r.fake.first, r.fake.firstErr = first, err
		r.fake.mu.Unlock()
		status, raw := r.do(p, "GET", "diary?day=2026-12-24", "")
		require.Equal(t, 200, status, string(raw))
		var d Diary
		r.get(p, "diary?day=2026-12-24", &d)
		require.Equal(t, Day("2026-12-24"), d.Day)
		require.Equal(t, Day("2026-12-23"), d.Earlier, "the day before is the calendar's, whatever is recorded")
		return d, string(raw)
	}
	d, _ := read("2026-03-02", nil)
	require.Equal(t, Day("2026-03-02"), d.First)
	_, raw := read("", nil)
	require.NotContains(t, raw, `"first"`)
	_, raw = read("2026-03-02", errors.New("the disk is gone"))
	require.NotContains(t, raw, `"first"`)
	require.NotContains(t, raw, "disk")
}
