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

// A busy time prints in whole minutes, rounded, and its tooltip says what it
// counts and splits it into turns and background commands that add up to the
// whole as printed.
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
	require.Contains(t, plain, "waits on you and idle time are left out")
	split := runSplit(core.RunTotal{Seconds: 179*60 + 20, Background: 144*60 - 10})
	require.True(t, strings.HasPrefix(split, "Busy 2h 59m: 35m in turns, 2h 24m background commands."), split)
	require.True(t, strings.HasPrefix(runSplit(core.RunTotal{Seconds: 600, Background: 10}), "Busy 10m: 10m in turns, <1m background commands."))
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
	require.Equal(t, 2700+30*60, data.Facts.Busy)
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
	require.Contains(t, html.UnescapeString(lines[ran]), `title="Busy 45m: 20m in turns, 25m background commands.`)
	require.Contains(t, lines[ran], `>45m busy</span>`)
	require.Contains(t, lines[ran], `>40m agent time</span>`, "agent time beside it")
	require.Less(t, strings.Index(lines[ran], "45m busy"), strings.Index(lines[ran], "40m agent time"), "busy time first")
	require.Contains(t, lines[none], `>30m busy</span>`)
	require.Contains(t, lines[none], `>by agent time</span>`, "no run record: its agent time stands in, marked")
	require.NotContains(t, lines[none], "dy-sess-agent", "one figure, not the same one twice")

	require.Contains(t, main, `Busy time`)
	require.Contains(t, main, "agent\u00a0time\u00a01h\u00a010m", "agent time on the busy tile, one phrase that never breaks")
	unescaped := html.UnescapeString(main)
	require.Contains(t, unescaped, `The day's sessions were busy 45m: 20m in turns, 25m background commands.`)
	require.Contains(t, unescaped, `1 session recorded no busy time`)
	require.Contains(t, unescaped, `Agent time counts each agent's active minutes apart, its subagents included.`)
	require.Contains(t, main, "busy time by hour, by agent")
	require.Contains(t, main, "by busy time", "the projects rank by busy time")

	other := day.AddDate(0, 0, -1)
	dyWorkedSession(t, db, "01KSESS0000000000000000013", "cc/plain", "", "claude-opus-5-5", other.Add(9*time.Hour), 30, 30_000)
	plain := dyMain(t, dyPage(t, mux, dyDayPath(other)))
	require.Contains(t, plain, `30m busy</span>`, "its line under Also that day")
	require.Contains(t, plain, "agent\u00a0time: no\u00a0busy\u00a0record", "a day with no run record says its busy time is agent time")
}
