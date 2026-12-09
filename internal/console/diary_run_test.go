package console

import (
	"context"
	"html"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

// A busy time prints in whole minutes, rounded. Its tooltip leads with the
// busy time, which is the turns, names the time background commands ran on
// their own beside it as not counted, and says what busy time counts.
func TestDiary_RunFigureAndSplit(t *testing.T) {
	require.Empty(t, runFigure(0))
	require.Equal(t, "<1m", runFigure(29))
	require.Equal(t, "1m", runFigure(30))
	require.Equal(t, "2h 59m", runFigure(179*60))
	require.Equal(t, int64(14), busyMinutes(823))
	require.Equal(t, "0m", busyFigure(0))

	require.Empty(t, runSplit(core.RunTotal{}))
	plain := runSplit(core.RunTotal{Seconds: 51 * 60})
	require.True(t, strings.HasPrefix(plain, "Busy 51m. "), plain)
	require.Contains(t, plain, "its tool calls")
	require.Contains(t, plain, "background commands running on their own, waits on you and idle time are left out")
	require.NotContains(t, plain, "not counted", "no background part: nothing to set apart")
	split := runSplit(core.RunTotal{Seconds: 179 * 60, Background: 144 * 60})
	require.True(t, strings.HasPrefix(split, "Busy 35m. Background commands ran on their own for 2h 24m more: not counted. "), split)
	require.True(t, strings.HasPrefix(runSplit(core.RunTotal{Seconds: 600, Background: 10}),
		"Busy 10m. Background commands ran on their own for <1m more: not counted."))
	require.True(t, strings.HasPrefix(runSplit(core.RunTotal{Seconds: 420, Background: 420}),
		"Busy 0m. Background commands ran on their own for 7m more: not counted."), "all background: busy for none of it")
}

// Busy time leads the day: the first tile is the sessions' busy time, its
// sub-line carries the agent time, and its tooltip the run time's split and
// the sessions whose agent time stands in. Each session's line leads with its
// busy time, its agent time beside it; a session with no run record shows its
// agent time as its busy time, marked, and so does a day with none.
func TestDiary_BusyTimeLeads(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{Diary: true})
	day := dyMidnight(time.Now()).AddDate(0, 0, -1)
	const (
		ran  = "01KSESS0000000000000000011"
		none = "01KSESS0000000000000000012"
	)
	nine := day.Add(9 * time.Hour)
	dyWorkedSession(t, db, ran, "cc/ran-session", "", "claude-opus-5-5", nine, 40, 40_000)
	dyWorkedSession(t, db, none, "cc/old-session", "", "claude-opus-5-5", nine, 30, 30_000)
	for i, r := range []core.RunBucket{{Seconds: 900}, {Seconds: 900, Background: 600}, {Seconds: 900, Background: 900}} {
		_, err := db.ExecContext(context.Background(), `INSERT INTO session_run (session_id, bucket, seconds, background) VALUES (?, ?, ?, ?)`,
			ran, core.FormatTime(core.UsageBucketStart(nine).Add(time.Duration(i)*core.UsageBucketWidth)), r.Seconds, r.Background)
		require.NoError(t, err)
	}

	_, data := dyAnswer(t, mux, dyDayPath(day))
	require.Equal(t, 2700, data.Facts.RunSeconds)
	require.Equal(t, 1500, data.Facts.RunBackground)
	require.Equal(t, 2700-1500+30*60, data.Facts.Busy, "the turns, never the background part")
	require.Equal(t, 1, data.Facts.BusyFromAgent)

	main := dyMain(t, dyPage(t, mux, dyDayPath(day)))
	lines := map[string]string{}
	for _, li := range strings.Split(main, `<li class="dy-sess">`)[1:] {
		li = li[:strings.Index(li, `</li>`)]
		for _, id := range []string{ran, none} {
			if strings.Contains(li, "/console/sessions/"+id) {
				lines[id] = li
			}
		}
	}
	require.Len(t, lines, 2)
	require.Contains(t, html.UnescapeString(lines[ran]),
		`title="Busy 20m. Background commands ran on their own for 25m more: not counted.`)
	require.Contains(t, lines[ran], `>20m busy</span>`)
	require.Contains(t, lines[ran], `>40m agent time</span>`, "agent time beside it")
	require.Less(t, strings.Index(lines[ran], "20m busy"), strings.Index(lines[ran], "40m agent time"), "busy time first")
	require.Contains(t, lines[none], `>30m busy</span>`)
	require.Contains(t, lines[none], `>by agent time</span>`, "no run record: its agent time stands in, marked")
	require.NotContains(t, lines[none], "dy-sess-agent", "one figure, not the same one twice")

	require.Contains(t, main, `Busy time`)
	require.Contains(t, main, "agent\u00a0time\u00a01h\u00a010m", "agent time on the busy tile, one phrase that never breaks")
	unescaped := html.UnescapeString(main)
	require.Contains(t, unescaped, `The day's sessions were busy 20m. Background commands ran on their own for 25m more: not counted.`)
	require.Contains(t, unescaped, `1 session recorded no busy time`)
	require.Contains(t, unescaped, `Agent time counts each agent's active minutes apart, its subagents included.`)
	require.Contains(t, main, "busy time by hour, by agent")
	require.Contains(t, main, "by busy time", "the projects rank by busy time")

	other := day.AddDate(0, 0, -1)
	dyWorkedSession(t, db, "01KSESS0000000000000000013", "cc/plain", "", "claude-opus-5-5", other.Add(9*time.Hour), 30, 30_000)
	plain := dyMain(t, dyPage(t, mux, dyDayPath(other)))
	require.Contains(t, plain, `30m busy</span>`, "its line under Also that day")
	require.Contains(t, plain, "agent\u00a0time: no\u00a0busy\u00a0record", "a day with no run record says its busy time is agent time")

	// A session whose day held only its background commands (a wait left
	// running overnight) was busy for none of it: a record of 0m, never "no
	// busy time recorded", and never its agent time standing in.
	quiet := day.AddDate(0, 0, -2)
	const waited = "01KSESS0000000000000000014"
	dyWorkedSession(t, db, waited, "cc/waited", "", "claude-opus-5-5", quiet.Add(9*time.Hour), 2, 2_000)
	_, err := db.ExecContext(context.Background(), `INSERT INTO session_run (session_id, bucket, seconds, background) VALUES (?, ?, ?, ?)`,
		waited, core.FormatTime(core.UsageBucketStart(quiet.Add(10*time.Hour))), 900, 900)
	require.NoError(t, err)
	_, qd := dyAnswer(t, mux, dyDayPath(quiet))
	require.Zero(t, qd.Facts.Busy)
	require.Zero(t, qd.Facts.BusyFromAgent)
	waitedMain := dyMain(t, dyPage(t, mux, dyDayPath(quiet)))
	require.Contains(t, waitedMain, `>0m busy</span>`)
	require.NotContains(t, waitedMain, "no busy time recorded")
	require.Contains(t, html.UnescapeString(waitedMain),
		`The day's sessions were busy 0m. Background commands ran on their own for 15m more: not counted.`)
}
