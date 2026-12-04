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

// A run time prints in whole minutes, rounded, and its tooltip splits it
// into turns and background commands that add up to the whole as printed.
func TestDiary_RunFigureAndSplit(t *testing.T) {
	require.Empty(t, runFigure(0))
	require.Equal(t, "<1m", runFigure(29))
	require.Equal(t, "1m", runFigure(30))
	require.Equal(t, "2h 59m", runFigure(179*60))

	require.Empty(t, runSplit(core.RunTotal{}))
	plain := runSplit(core.RunTotal{Seconds: 51 * 60})
	require.True(t, strings.HasPrefix(plain, "Ran 51m. "), plain)
	require.Contains(t, plain, "waits on you and idle time are left out")
	split := runSplit(core.RunTotal{Seconds: 179*60 + 20, Background: 144*60 - 10})
	require.True(t, strings.HasPrefix(split, "Ran 2h 59m: 35m in turns, 2h 24m background commands."), split)
	require.True(t, strings.HasPrefix(runSplit(core.RunTotal{Seconds: 600, Background: 10}), "Ran 10m: 10m in turns, <1m background commands."))
}

// A day whose sessions recorded run time: each session's line says how long
// it ran, its split in the tooltip, and the agent time tile adds the day's;
// a session with no run record says nothing of it, and neither does a day
// with none.
func TestDiary_ADayWithRunTime(t *testing.T) {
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
	require.Contains(t, html.UnescapeString(lines[ran]), `title="Ran 45m: 20m in turns, 25m background commands.`)
	require.Contains(t, lines[ran], `>ran 45m</span>`)
	require.NotContains(t, lines[none], "dy-sess-run", "no run record: nothing said")
	require.Contains(t, main, "<span class=\"ov2-vital-sub\">sessions\u00a0ran\u00a045m</span>", "one phrase that never breaks")
	require.Contains(t, html.UnescapeString(main), `title="Agent time counts each agent's active minutes apart, its subagents included. The day's sessions ran 45m: 20m in turns, 25m background commands.`)

	other := day.AddDate(0, 0, -1)
	dyWorkedSession(t, db, "01KSESS0000000000000000013", "cc/plain", "", "claude-opus-5-5", other.Add(9*time.Hour), 30, 30_000)
	plain := dyMain(t, dyPage(t, mux, dyDayPath(other)))
	require.NotContains(t, plain, "dy-sess-run")
	require.NotContains(t, plain, "sessions ran")
}
