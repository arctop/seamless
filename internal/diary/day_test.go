package diary

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// A session moving steps in two plans appears in both plan threads, marked
// shared, with its whole usage in each; the day's totals count it once.
func TestDay_ASessionInTwoPlansIsSharedAndCountedOnce(t *testing.T) {
	f := dmOpen(t, time.UTC)
	f.project("example-ops", false)
	start := f.at(2026, 11, 18, 9, 0)
	s := f.session(dmSession{Project: "example-ops", Created: start, Updated: start.Add(3 * time.Hour),
		Findings: "Moved two plans forward"})
	f.work(s, start, 90, 90_000, "claude-x", core.UsageThreadMain)
	a := f.task("example-ops", "alpha", "Alpha step", start.AddDate(0, 0, -2), "-")
	b := f.task("example-ops", "beta", "Beta step", start.AddDate(0, 0, -2), "-")
	f.move(a, start.Add(10*time.Minute), s, "", "in_progress")
	f.move(a, start.Add(40*time.Minute), s, "in_progress", "done")
	f.move(b, start.Add(50*time.Minute), s, "", "in_progress")

	e := f.day(start)
	alpha := dmThread(t, e, "plan:example-ops:alpha")
	beta := dmThread(t, e, "plan:example-ops:beta")
	for _, th := range []Thread{alpha, beta} {
		require.Len(t, th.Sessions, 1, th.Key)
		require.True(t, th.Sessions[0].Shared, th.Key)
		require.Equal(t, 1, th.Shared, th.Key)
		require.Equal(t, 90, th.Minutes, "a shared session counts in full toward %s", th.Key)
	}
	require.Equal(t, 90, e.Usage.Minutes, "the day counts the session once")
	require.Equal(t, e.Usage.Tokens, alpha.Tokens, "and its tokens once")
	require.Equal(t, 1, e.Facts.Sessions)
	require.Equal(t, 1, e.Facts.TasksClosed)
	require.Equal(t, []Move{{
		Task: Ref{Kind: RefTask, ID: a, Title: "Alpha step", Project: "example-ops", Resolved: true, Status: "done"},
		From: "open", To: "done", At: start.Add(40 * time.Minute), Claimed: true, Closed: true, Sessions: []string{s},
	}}, alpha.Moved)
	require.True(t, alpha.Shipped, "alpha's only step closed as done")
	require.Equal(t, &Progress{Start: Count{0, 1}, End: Count{1, 1}}, alpha.Progress)
	require.Equal(t, &Progress{Start: Count{0, 1}, End: Count{0, 1}}, beta.Progress)
	require.NotContains(t, e.Headline, "Mostly", "two threads share the day's whole agent time: neither is mostly the day")
}

// Short sessions fold: no outcome, under ten minutes and under 4k output.
// Each limit alone keeps a session out of the fold, and an outcome does too.
func TestDay_TheMinorFold(t *testing.T) {
	f := dmOpen(t, time.UTC)
	day := f.at(2026, 11, 18, 8, 0)
	at := func(h int) time.Time { return day.Add(time.Duration(h) * time.Hour) }
	quick := f.session(dmSession{Project: "example-ops", Created: at(1), Updated: at(1).Add(5 * time.Minute)})
	f.work(quick, at(1), 4, 4*dmRate, "claude-x", core.UsageThreadMain)
	zero := f.session(dmSession{Project: "example-ops", Created: at(2), Updated: at(2), Findings: core.FindingNoSummary})
	harvested := f.session(dmSession{Project: "example-ops", Created: at(3), Updated: at(3).Add(9 * time.Minute),
		Findings: "(auto-harvested) Answered a question about the build"})
	f.work(harvested, at(3), 9, MinorOutput-3_000, "claude-x", core.UsageThreadMain)
	long := f.session(dmSession{Project: "example-ops", Created: at(4), Updated: at(4).Add(time.Hour)})
	f.work(long, at(4), 10, 1_000, "claude-x", core.UsageThreadMain)
	wordy := f.session(dmSession{Project: "example-ops", Created: at(5), Updated: at(5).Add(time.Hour)})
	f.work(wordy, at(5), 6, MinorOutput, "claude-x", core.UsageThreadMain)
	writer := f.session(dmSession{Project: "example-ops", Created: at(6), Updated: at(6), Explicit: true})
	m := f.memory("a-gotcha", "example-ops", at(6))
	f.event(core.EventMemoryWritten, at(6), writer, "example-ops", m, map[string]any{"name": "a-gotcha"})
	ended := f.session(dmSession{Project: "example-ops", Created: at(7), Updated: at(7).Add(2 * time.Minute),
		Findings: "Wrote up the release checklist"})

	e := f.day(day)
	short := map[string]bool{}
	for _, sd := range e.Short.Sessions {
		short[sd.Session.ID] = true
		require.True(t, sd.Minor)
	}
	require.Equal(t, map[string]bool{quick: true, zero: true, harvested: true}, short,
		"an auto-harvested finding is not an outcome")
	require.Equal(t, 3, e.Short.Count)
	require.Equal(t, 13, e.Short.Minutes)
	th := dmThread(t, e, "project:example-ops")
	var in []string
	for _, sd := range th.Sessions {
		in = append(in, sd.Session.ID)
		require.False(t, sd.Minor)
	}
	require.ElementsMatch(t, []string{long, wordy, writer, ended}, in,
		"ten minutes, MinorOutput tokens, a memory written and session_end's own findings each keep a session out of the fold")
	require.Equal(t, 7, e.Facts.Sessions, "a minor session is still a session of the day")
	require.Equal(t, 3, e.Facts.Short)
	require.Equal(t, 4+9+10+6, e.Usage.Minutes, "and its agent time still counts")
}

// A flagged session pins its thread into the spotlight below the floor, and
// is never minor.
func TestDay_AFlagPinsItsThread(t *testing.T) {
	f := dmOpen(t, time.UTC)
	day := f.at(2026, 11, 18, 10, 0)
	flagged := f.session(dmSession{Project: "example-ops", Created: day, Updated: day.Add(3 * time.Minute), Verdict: "notable"})
	f.work(flagged, day, 2, 500, "claude-x", core.UsageThreadMain)
	f.event(core.EventSessionFlagged, day.Add(time.Hour), flagged, "example-ops", "", map[string]any{"verdict": "notable", "reason": "odd"})
	plain := f.session(dmSession{Project: "example-finance", Created: day, Updated: day.Add(3 * time.Minute)})
	f.work(plain, day, 2, 500, "claude-x", core.UsageThreadMain)
	// A session from last week, flagged today: the flag is today's moment, and
	// no activity of the session's.
	old := day.AddDate(0, 0, -7)
	earlier := f.session(dmSession{Project: "example-legal", Created: old, Updated: old.Add(time.Hour), Verdict: "good"})
	f.work(earlier, old, 30, 30_000, "claude-x", core.UsageThreadMain)
	f.event(core.EventSessionFlagged, day.Add(2*time.Hour), earlier, "example-legal", "", map[string]any{"verdict": "good"})

	e := f.day(day)
	require.Equal(t, []string{"project:example-ops"}, dmSpotKeys(e))
	th := e.Spotlight[0]
	require.True(t, th.Pinned)
	require.Less(t, th.Score, float64(SpotlightFloor), "pinned below the floor")
	require.Equal(t, ReasonFlagged, th.Reasons[len(th.Reasons)-1].Kind)
	require.Equal(t, "notable", th.Sessions[0].Flag)
	require.Equal(t, 1, e.Short.Count, "the unflagged twin folds")
	require.Len(t, e.Moments.Flags, 2)
	require.Equal(t, Flag{Session: th.Sessions[0].Session, Verdict: "notable", Reason: "odd", At: day.Add(time.Hour)},
		e.Moments.Flags[0])
	require.Equal(t, earlier, e.Moments.Flags[1].Session.ID)
	require.Equal(t, 2, e.Facts.Sessions, "flagging a session later credits it with no activity")
}

// Threads rank by significance: outcomes, then effort; the floor keeps a
// small thread in Also; the cap keeps the spotlight to six. Output is at the
// measured rate of a thinking model (dmRate tokens a minute).
func TestDay_SignificanceOrdersTheSpotlight(t *testing.T) {
	f := dmOpen(t, time.UTC)
	day := f.at(2026, 11, 18, 8, 0)
	// A plan with three steps closed by one session in 40 minutes.
	planner := f.session(dmSession{Project: "example-ops", Created: day, Updated: day.Add(time.Hour)})
	f.work(planner, day, 40, 40*dmRate, "claude-x", core.UsageThreadMain)
	for i := range 3 {
		task := f.task("example-ops", "rollout", "Step", day.AddDate(0, 0, -1), "-")
		f.move(task, day.Add(time.Duration(10+i)*time.Minute), planner, "open", "done")
	}
	f.task("example-ops", "rollout", "Last step", day.AddDate(0, 0, -1), "-")
	// Two hours of exploring with no outcome.
	explorer := f.session(dmSession{Project: "example-finance", Created: day, Updated: day.Add(3 * time.Hour)})
	f.work(explorer, day.Add(time.Hour), 120, 120*dmRate, "claude-x", core.UsageThreadMain)
	// Fifteen minutes of a small fix.
	fixer := f.session(dmSession{Project: "example-legal", Created: day, Updated: day.Add(time.Hour)})
	f.work(fixer, day.Add(4*time.Hour), 15, 15*dmRate, "claude-x", core.UsageThreadMain)
	// Six more projects, each with half an hour of work.
	for _, p := range []string{"p1", "p2", "p3", "p4", "p5", "p6"} {
		s := f.session(dmSession{Project: "example-" + p, Created: day, Updated: day.Add(time.Hour)})
		f.work(s, day.Add(5*time.Hour), 30, 30*dmRate, "claude-x", core.UsageThreadMain)
	}

	e := f.day(day)
	rollout := dmThread(t, e, "plan:example-ops:rollout")
	require.Equal(t, []Reason{
		{Kind: ReasonClosed, Count: 3, Points: 9},
		{Kind: ReasonMinutes, Count: 40, Points: 4},
		{Kind: ReasonOutput, Count: 40 * dmRate, Points: 40 * dmRate / float64(OutputPerPoint)},
	}, rollout.Reasons)
	require.InDelta(t, 15.0, rollout.Score, 1e-9)
	explore := dmThread(t, e, "project:example-finance")
	require.InDelta(t, 17.9, explore.Score, 1e-9, "12 for two hours (the cap), 5.9 for their output")
	require.Equal(t, []string{"project:example-finance", "plan:example-ops:rollout",
		"project:example-p1", "project:example-p2", "project:example-p3", "project:example-p4"}, dmSpotKeys(e),
		"most significant first, ties by key, six at most")
	require.InDelta(t, 4.5, dmThread(t, e, "project:example-p5").Score, 1e-9, "at the floor, and past the cap")
	fixed := dmThread(t, e, "project:example-legal")
	require.InDelta(t, 2.2, fixed.Score, 1e-9)
	require.Equal(t, []string{"project:example-p5", "project:example-p6", "project:example-legal"},
		dmKeys(e)[len(e.Spotlight):], "the rest, in the same order, under the floor last")
}

// A note appended five times is one note; a memory written again is one
// updated memory; deleting a note is no write.
func TestDay_KeptCountsDistinctItems(t *testing.T) {
	f := dmOpen(t, time.UTC)
	day := f.at(2026, 11, 18, 9, 0)
	s := f.session(dmSession{Project: "example-ops", Created: day, Updated: day.Add(2 * time.Hour)})
	f.work(s, day, 30, 30_000, "claude-x", core.UsageThreadMain)
	n := f.note("Release notes", "example-ops", nil, day)
	f.event(core.EventNoteWritten, day, s, "example-ops", n, map[string]any{"title": "Release notes"})
	for i := range 4 {
		f.event(core.EventNoteWritten, day.Add(time.Duration(i+1)*time.Minute), s, "example-ops", n,
			map[string]any{"slug": "release-notes", "appended": true})
	}
	old := f.memory("old-gotcha", "example-ops", day.AddDate(0, -1, 0))
	f.event(core.EventMemoryWritten, day.Add(10*time.Minute), s, "example-ops", old, map[string]any{"name": "old-gotcha", "updated": true})
	f.event(core.EventMemoryWritten, day.Add(11*time.Minute), s, "example-ops", old, map[string]any{"name": "old-gotcha", "edited": true})
	gone := f.id("NOTE")
	f.event(core.EventNoteWritten, day.Add(20*time.Minute), s, "example-ops", gone, map[string]any{"slug": "scratch", "deleted": true})

	e := f.day(day)
	require.Equal(t, 2, e.Facts.Kept)
	require.Len(t, e.Kept.Notes, 1)
	note := e.Kept.Notes[0]
	require.Equal(t, 5, note.Writes)
	require.True(t, note.New)
	require.Equal(t, "Release notes", note.Item.Title)
	require.Equal(t, []string{s}, note.Sessions)
	require.Len(t, e.Kept.Memories, 1)
	require.False(t, e.Kept.Memories[0].New)
	require.Equal(t, 2, e.Kept.Memories[0].Writes)
	require.Equal(t, 1, e.Kept.New)
	require.Equal(t, 1, e.Kept.Updated)
	th := dmThread(t, e, "project:example-ops")
	require.Len(t, th.Kept, 2)
	require.Equal(t, Reason{Kind: ReasonKept, Count: 2, Points: 2}, th.Reasons[0])
}

// A session across midnight is a session of both days, each counting only its
// own agent time; it started on the first and ended on the second.
func TestDay_ASessionAcrossMidnight(t *testing.T) {
	f := dmOpen(t, time.UTC)
	start := f.at(2026, 11, 18, 23, 15)
	s := f.session(dmSession{Project: "example-ops", Created: start, Updated: start.Add(2 * time.Hour),
		Findings: "Finished the migration"})
	f.work(s, start, 45, 45_000, "claude-x", core.UsageThreadMain)
	f.work(s, f.at(2026, 11, 19, 0, 0), 30, 30_000, "claude-x", core.UsageThreadMain)

	first, second := f.day(start), f.day(start.Add(2*time.Hour))
	require.Equal(t, 45, first.Usage.Minutes)
	require.Equal(t, 30, second.Usage.Minutes)
	a := dmThread(t, first, "project:example-ops").Sessions[0]
	b := dmThread(t, second, "project:example-ops").Sessions[0]
	require.True(t, a.Started)
	require.False(t, a.Ended)
	require.False(t, b.Started)
	require.True(t, b.Ended)
	require.Equal(t, 45, a.Hours[23])
	require.Equal(t, 30, b.Hours[0])
	require.Equal(t, 1, first.SessionsStarted)
	require.Equal(t, 0, second.SessionsStarted, "sessions?day= lists the sessions created that day")
	require.Equal(t, 1, second.Facts.Sessions)
	require.Contains(t, dmThread(t, first, "project:example-ops").Reasons, Reason{Kind: ReasonMinutes, Count: 45, Points: 4.5},
		"agent minutes score on the day they ran")
	require.NotContains(t, dmReasonKinds(dmThread(t, first, "project:example-ops")), ReasonFindings,
		"findings count on the day the session ended")
	require.Contains(t, dmReasonKinds(dmThread(t, second, "project:example-ops")), ReasonFindings)
	require.Equal(t, "findings", b.AboutFrom)
}

// Today reads "so far", and its live session with no tokens yet is
// unreported and named.
func TestDay_TodaySoFar(t *testing.T) {
	f := dmOpen(t, time.UTC)
	start := f.at(2026, 11, 20, 9, 0)
	live := f.session(dmSession{Project: "example-ops", Created: start, Updated: start.Add(time.Hour), Status: core.SessionActive})
	task := f.task("example-ops", "", "Wire it", start, live)
	f.move(task, start.Add(time.Minute), live, "", "in_progress")

	e, err := dayAt(f.ctx, f.db, start, start.Add(2*time.Hour), time.UTC)
	require.NoError(t, err)
	require.True(t, e.Today)
	require.Contains(t, e.Headline, "so far.")
	require.Equal(t, 1, e.Facts.Unreported)
	require.Len(t, e.Usage.Unreported, 1)
	require.Equal(t, live, e.Usage.Unreported[0].ID)
	require.Equal(t, 0, e.Usage.Reported)
	th := dmThread(t, e, "project:example-ops")
	require.Equal(t, 1, th.Unreported)
	require.True(t, th.Sessions[0].Unreported)
	_, err = dayAt(f.ctx, f.db, start.AddDate(0, 0, 1), start.Add(2*time.Hour), time.UTC)
	require.ErrorIs(t, err, ErrFutureDay)
}

// Agent time adds up across agents running in parallel, past the wall clock;
// the split by agent, thread and hour holds it exactly.
func TestDay_AParallelAfternoonSplitsByAgent(t *testing.T) {
	f := dmOpen(t, time.UTC)
	start := f.at(2026, 11, 18, 14, 0)
	lead := f.session(dmSession{Project: "example-ops", Created: start, Updated: start.Add(2 * time.Hour), Model: "claude-x"})
	f.work(lead, start, 60, 60_000, "claude-x", core.UsageThreadMain)
	f.work(lead, start, 50, 50_000, "claude-x", core.UsageThreadSubagent)
	other := f.session(dmSession{Project: "example-ops", Created: start, Updated: start.Add(2 * time.Hour), Client: "codex"})
	f.work(other, start.Add(30*time.Minute), 60, 30_000, "gpt-y", core.UsageThreadMain)

	e := f.day(start)
	require.Equal(t, 170, e.Usage.Minutes, "170 agent minutes in two wall-clock hours")
	require.Len(t, e.Usage.Agents, 2)
	cc := e.Usage.Agents[0]
	require.Equal(t, "claude-code/claude-x", cc.Key)
	require.Equal(t, Part{Minutes: 60, Tokens: 690_000}, cc.Main)
	require.Equal(t, Part{Minutes: 50, Tokens: 575_000}, cc.Subagent)
	require.Equal(t, 1, cc.Sessions)
	cx := e.Usage.Agents[1]
	require.Equal(t, "codex/gpt-y", cx.Key)
	require.Equal(t, 60, cx.Minutes)
	sum := 0
	for _, h := range e.Usage.Hours {
		agents := 0
		for _, a := range h.Agents {
			agents += a.Minutes
		}
		require.Equal(t, h.Minutes, agents, h.Label)
		sum += h.Minutes
	}
	require.Equal(t, 170, sum)
	require.Equal(t, 60+50+30, e.Usage.Hours[14].Minutes)
	require.Equal(t, []AgentHour{
		{Key: "claude-code/claude-x", Minutes: 110, Busy: 110 * 60, Tokens: 690_000 + 575_000},
		{Key: "codex/gpt-y", Minutes: 30, Busy: 30 * 60, Tokens: 172_500},
	}, e.Usage.Hours[14].Agents, "in Usage.Agents' order; no run record: busy time is agent time")
	require.Equal(t, 30, e.Usage.Hours[15].Minutes)
	require.Equal(t, 170*60, e.Facts.Busy)
	require.Equal(t, 2, e.Facts.BusyFromAgent)
}

// A restricted local account's agent is an agent of its own beside the
// owner's on the same model: its own key, figures and sessions, so the split
// by agent still sums to the day and to each hour, and its sessions name the
// account. A session of it from before the ledger counts its stored total
// under that agent too.
func TestDay_ARestrictedAccountsAgentIsItsOwn(t *testing.T) {
	const account = "_example_agent"
	f := dmOpen(t, time.UTC)
	start := f.at(2026, 11, 18, 14, 0)
	owner := f.session(dmSession{Project: "example-ops", Created: start, Updated: start.Add(2 * time.Hour), Model: "claude-x"})
	f.work(owner, start, 60, 60_000, "claude-x", core.UsageThreadMain)
	agent := f.session(dmSession{Name: account + ":cc/agent-one", Project: "example-ops", Created: start,
		Updated: start.Add(2 * time.Hour), Model: "claude-x", Account: account})
	f.work(agent, start.Add(30*time.Minute), 60, 30_000, "claude-x", core.UsageThreadMain)
	f.work(agent, start.Add(30*time.Minute), 20, 10_000, "claude-x", core.UsageThreadSubagent)
	old := f.session(dmSession{Name: account + ":cc/agent-old", Project: "example-ops", Created: start.Add(-time.Hour),
		Updated: start.Add(3 * time.Hour), Model: "claude-x", Account: account,
		Totals: core.TokenUsage{Input: 1_000, Output: 5_000}})

	e := f.day(start)
	require.Len(t, e.Usage.Agents, 2, "the account's agent is not merged into the owner's")
	mine, theirs := e.Usage.Agents[1], e.Usage.Agents[0]
	require.Equal(t, AgentUsage{Key: "claude-code/claude-x", Harness: "claude-code", Model: "claude-x", Minutes: 60,
		Busy: 60 * 60, Tokens: core.TokenUsage{Input: 30_000, Cached: 600_000, Output: 60_000, Total: 690_000}, Sessions: 1,
		Main: Part{Minutes: 60, Tokens: 690_000}}, mine, "the owner's agent keys as it always has")
	require.Equal(t, AgentUsage{Key: "claude-code/claude-x@" + account, Harness: "claude-code", Model: "claude-x",
		Account: account, Minutes: 80, Busy: 80 * 60,
		Tokens:   core.TokenUsage{Input: 15_000 + 5_000 + 1_000, Cached: 300_000 + 100_000, Output: 30_000 + 10_000 + 5_000, Total: 466_000},
		Sessions: 2, Main: Part{Minutes: 60, Tokens: 345_000}, Subagent: Part{Minutes: 20, Tokens: 115_000},
		Approximate: Part{Tokens: 6_000}}, theirs, "most busy time first")

	minutes, tokens := 0, core.TokenUsage{}
	for _, a := range e.Usage.Agents {
		minutes += a.Minutes
		tokens = addTokens(tokens, a.Tokens)
	}
	require.Equal(t, e.Usage.Minutes, minutes, "the agents' agent time is the day's")
	require.Equal(t, e.Usage.Tokens, tokens, "and their tokens the day's, each session once")
	require.Equal(t, e.Facts.Tokens, tokens.Total)
	for _, h := range e.Usage.Hours {
		sum, busy := 0, 0
		for i, ah := range h.Agents {
			sum += ah.Minutes
			busy += ah.Busy
			if i > 0 {
				require.NotEqual(t, h.Agents[i-1].Key, ah.Key, h.Label)
			}
		}
		require.Equal(t, h.Minutes, sum, h.Label)
		require.Equal(t, h.Busy, busy, h.Label)
	}
	require.Equal(t, []AgentHour{
		{Key: theirs.Key, Minutes: 30 + 20, Busy: (30 + 20) * 60, Tokens: 345_000/2 + 115_000},
		{Key: mine.Key, Minutes: 60, Busy: 60 * 60, Tokens: 690_000},
	}, e.Usage.Hours[14].Agents, "in Usage.Agents' order")

	days := map[string]SessionDay{}
	for _, th := range slices.Concat(e.Spotlight, e.Also) {
		for _, sd := range th.Sessions {
			days[sd.Session.ID] = sd
		}
	}
	for _, sd := range e.Short.Sessions {
		days[sd.Session.ID] = sd
	}
	require.Len(t, days, 3)
	require.Empty(t, days[owner].Account)
	require.Equal(t, account, days[agent].Account)
	require.Equal(t, account, days[old].Account)
	require.True(t, days[old].Approximate)
}

// dmReasonKinds lists a thread's reason kinds.
func dmReasonKinds(t Thread) []string {
	var out []string
	for _, r := range t.Reasons {
		out = append(out, r.Kind)
	}
	return out
}

// Run time counts on the day it ran: each session's apart in the day's
// facts, its own on its session-day, its background part beside it. A
// session with no run record has none, and one that only ran on a day (a
// background command past midnight) is a session-day of it. The month's days
// count the same.
func TestDay_RunTime(t *testing.T) {
	f := dmOpen(t, time.UTC)
	nine := f.at(2026, 11, 18, 9, 0)
	a := f.session(dmSession{Project: "example-ops", Created: nine, Updated: nine.Add(time.Hour)})
	f.work(a, nine, 20, 20_000, "claude-x", core.UsageThreadMain)
	f.run(a, nine, 900, 0)
	f.run(a, nine.Add(15*time.Minute), 600, 480)
	b := f.session(dmSession{Project: "example-ops", Created: nine, Updated: nine.Add(time.Hour)})
	f.work(b, nine, 10, 10_000, "claude-x", core.UsageThreadMain)
	f.run(b, nine, 300, 0)
	c := f.session(dmSession{Project: "example-ops", Created: nine, Updated: nine.Add(time.Hour)})
	f.work(c, nine, 5, 5_000, "claude-x", core.UsageThreadMain) // harvested before run time: none

	late := f.at(2026, 11, 17, 23, 0)
	d := f.session(dmSession{Project: "example-ops", Created: late, Updated: f.at(2026, 11, 18, 0, 30)})
	f.work(d, late, 15, 15_000, "claude-x", core.UsageThreadMain)
	f.run(d, f.at(2026, 11, 18, 0, 15), 420, 420) // its build ran past midnight

	e := f.day(nine)
	require.Equal(t, 900+600+300+420, e.Facts.RunSeconds, "each session's apart")
	require.Equal(t, 480+420, e.Facts.RunBackground)
	days := map[string]SessionDay{}
	for _, th := range slices.Concat(e.Spotlight, e.Also) {
		for _, sd := range th.Sessions {
			days[sd.Session.ID] = sd
		}
	}
	for _, sd := range e.Short.Sessions {
		days[sd.Session.ID] = sd
	}
	require.Equal(t, core.RunTotal{Seconds: 1500, Background: 480}, days[a].Run)
	require.Equal(t, core.RunTotal{Seconds: 300}, days[b].Run)
	require.Zero(t, days[c].Run, "no run record: none, never a zero of one")
	require.Equal(t, core.RunTotal{Seconds: 420, Background: 420}, days[d].Run, "it ran on the day: a session-day of it")
	require.Equal(t, 4, e.Facts.Sessions)

	require.Equal(t, 1500-480, days[a].Busy, "busy time is its turns: its background part is left out")
	require.Zero(t, days[d].Busy, "only its build ran on the day: busy for none of it")
	require.False(t, days[d].BusyFromAgent, "a run record of no turns is no busy time, not agent time standing in")
	require.Equal(t, 900+600+300+420-(480+420)+5*60, e.Facts.Busy, "c's agent time stands in for its missing record")

	m, err := monthAt(f.ctx, f.db, nine, nine.AddDate(1, 0, 0), f.loc)
	require.NoError(t, err)
	found := false
	for _, md := range m.Days {
		if md.Day == e.Day {
			found = true
			require.Equal(t, e.Facts, md.Facts, "the month's day counts the same")
		}
	}
	require.True(t, found, e.Day)
}

// Busy time counts a session's turns, never the time only its background
// commands ran: a background wait -- a poll for a deploy, a `seam task wait`
// on another agent -- that runs all night is no work. The run record keeps
// it, the hours it alone filled are busy for none of it, and a night of
// waiting leaves a session as short as its turns were (2026-12-08: three such
// waits drew a flat 3h in every hour of the night).
func TestDay_BusyLeavesOutBackgroundOnly(t *testing.T) {
	f := dmOpen(t, time.UTC)
	one, eight := f.at(2026, 11, 18, 1, 0), f.at(2026, 11, 18, 8, 0)
	w := f.session(dmSession{Project: "example-ops", Created: one, Updated: eight.Add(time.Hour), Model: "claude-x"})
	f.work(w, one, 4, 4_000, "claude-x", core.UsageThreadMain)
	f.run(w, one, 300, 60) // the turn that launches the wait, then the wait alone
	waits := 0
	for q := one.Add(15 * time.Minute); q.Before(eight); q = q.Add(15 * time.Minute) {
		f.run(w, q, 900, 900) // nothing but the wait
		waits++
	}
	f.work(w, eight, 2, 2_000, "claude-x", core.UsageThreadMain)
	f.run(w, eight, 240, 0) // the turn its end opened

	e := f.day(one)
	require.Equal(t, 300+waits*900+240, e.Facts.RunSeconds, "the run record keeps the wait")
	require.Equal(t, 60+waits*900, e.Facts.RunBackground)
	require.Equal(t, 240+240, e.Facts.Busy)
	require.Equal(t, e.Facts.Busy, e.Usage.Busy)

	var sd SessionDay
	for _, th := range slices.Concat(e.Spotlight, e.Also) {
		for _, s := range th.Sessions {
			if s.Session.ID == w {
				sd = s
			}
		}
	}
	for _, s := range e.Short.Sessions {
		if s.Session.ID == w {
			sd = s
		}
	}
	require.Equal(t, w, sd.Session.ID)
	require.Equal(t, 480, sd.Busy)
	require.False(t, sd.BusyFromAgent)
	require.True(t, sd.Minor, "six minutes of turns: a short session, however long it waited")
	require.Equal(t, 240, sd.BusyHours[1])
	require.Equal(t, 240, sd.BusyHours[8])
	for h := 2; h < 8; h++ {
		require.Zero(t, sd.BusyHours[h], "hour %d held only the wait", h)
		require.Zero(t, e.Usage.Hours[h].Busy, "hour %d held only the wait", h)
	}

	m, err := monthAt(f.ctx, f.db, one, one.AddDate(1, 0, 0), f.loc)
	require.NoError(t, err)
	for _, md := range m.Days {
		if md.Day == e.Day {
			require.Equal(t, e.Facts, md.Facts, "the month's day counts the same")
		}
	}
}

// Busy time leads the Diary's time figures: a session-day's run time, or
// where it recorded none, its agent time, marked. A long turn of commands
// whose model wrote for a few minutes is busy for the whole turn and is no
// short session; the day, its hours, its agents, its projects and its threads
// all count it, and the month's day agrees.
func TestDay_BusyTime(t *testing.T) {
	f := dmOpen(t, time.UTC)
	noon := f.at(2026, 11, 18, 12, 0)
	// The arctop-ops turn: 13m 43s of work, 5 minutes with a model message.
	ops := f.session(dmSession{Project: "example-ops", Created: noon, Updated: noon.Add(time.Hour), Model: "claude-x"})
	f.work(ops, noon, 5, 9_000, "claude-x", core.UsageThreadMain)
	f.work(ops, noon, 3, 3_000, "claude-small", core.UsageThreadSubagent)
	f.run(ops, noon, 743, 0)
	f.run(ops, noon.Add(15*time.Minute), 80, 0)
	// A session harvested before run time: its agent time stands in.
	old := f.session(dmSession{Project: "example-web", Created: noon, Updated: noon.Add(time.Hour), Model: "claude-x"})
	f.work(old, noon.Add(time.Hour), 12, 40_000, "claude-x", core.UsageThreadMain)

	e := f.day(noon)
	require.Equal(t, 743+80+12*60, e.Facts.Busy)
	require.Equal(t, 1, e.Facts.BusyFromAgent)
	require.Equal(t, 5+3+12, e.Facts.Minutes, "agent time is kept beside it")
	require.Equal(t, e.Facts.Busy, e.Usage.Busy)

	days := map[string]SessionDay{}
	for _, th := range slices.Concat(e.Spotlight, e.Also) {
		for _, sd := range th.Sessions {
			days[sd.Session.ID] = sd
		}
	}
	for _, sd := range e.Short.Sessions {
		days[sd.Session.ID] = sd
	}
	require.Equal(t, 823, days[ops].Busy)
	require.False(t, days[ops].BusyFromAgent)
	require.False(t, days[ops].Minor, "busy for over ten minutes: not a short session, however little it wrote")
	require.Equal(t, 823, days[ops].BusyHours[12])
	require.Equal(t, 12*60, days[old].Busy)
	require.True(t, days[old].BusyFromAgent)
	require.Equal(t, 12*60, days[old].BusyHours[13])

	require.Equal(t, 743+80, e.Usage.Hours[12].Busy)
	require.Equal(t, 12*60, e.Usage.Hours[13].Busy)
	busy := 0
	for _, a := range e.Usage.Agents {
		busy += a.Busy
		if a.Model == "claude-small" {
			require.Equal(t, 743*3/8, a.Busy, "the subagents' part of the quarter-hour they worked in")
		}
	}
	require.Equal(t, e.Facts.Busy, busy, "the agents' busy time is the day's")
	require.Equal(t, "claude-code/claude-x", e.Usage.Agents[0].Key)

	require.Equal(t, "example-ops", e.Usage.Projects[0].Project, "projects rank by busy time, not agent time")
	require.Equal(t, 823, e.Usage.Projects[0].Busy)
	require.Equal(t, 12*60, e.Usage.Projects[1].Busy)
	require.Equal(t, 12*100/20, e.Facts.TopShare, "the top share stays agent time's: example-web leads that")

	th := dmThread(t, e, "project:example-ops")
	require.Equal(t, 823, th.Busy)
	require.Equal(t, 823, th.BusyHours[12])

	m, err := monthAt(f.ctx, f.db, noon, noon.AddDate(1, 0, 0), f.loc)
	require.NoError(t, err)
	for _, md := range m.Days {
		if md.Day == e.Day {
			require.Equal(t, e.Facts, md.Facts, "the month's day counts the same")
		}
	}
	monthBusy := 0
	for _, a := range m.Agents {
		monthBusy += a.Busy
	}
	require.Equal(t, e.Facts.Busy, monthBusy)
}

// A session that hands its work to subagents on another model is busy on that
// model as well: each quarter-hour is split by the agent time of the models
// that worked in it, and one that ran without a message is the session's own
// conversation's. The split never adds a second to the day, its hours or the
// session (2026-12-26: a model with 39% of a day's tokens, all of it
// subagents', was in no hour's bar).
func TestDay_BusyTimeGoesToTheModelsThatWorkedIt(t *testing.T) {
	f := dmOpen(t, time.UTC)
	ten := f.at(2026, 11, 18, 10, 0)
	s := f.session(dmSession{Project: "example-ops", Created: ten, Updated: ten.Add(2 * time.Hour), Model: "lead-x"})
	f.work(s, ten, 3, 3_000, "lead-x", core.UsageThreadMain)
	f.work(s, ten, 12, 60_000, "maker-y", core.UsageThreadSubagent)
	f.work(s, ten.Add(time.Hour), 10, 50_000, "maker-y", core.UsageThreadSubagent)
	f.run(s, ten, 900, 0)
	f.run(s, ten.Add(15*time.Minute), 600, 0) // one long command: nobody wrote
	f.run(s, ten.Add(time.Hour), 700, 100)

	e := f.day(ten)
	busy := map[string]int{}
	for _, a := range e.Usage.Agents {
		busy[a.Model] = a.Busy
	}
	require.Equal(t, map[string]int{"maker-y": 900*12/15 + 600, "lead-x": 900*3/15 + 600}, busy)
	byHour := func(h int) map[string]int {
		out := map[string]int{}
		for _, a := range e.Usage.Hours[h].Agents {
			out[a.Key] = a.Busy
		}
		return out
	}
	require.Equal(t, map[string]int{"claude-code/maker-y": 720, "claude-code/lead-x": 180 + 600}, byHour(10))
	require.Equal(t, map[string]int{"claude-code/maker-y": 600}, byHour(11), "its own conversation was silent that hour")
	require.Equal(t, 900+600+600, e.Facts.Busy, "the day is no longer for it")
	require.Equal(t, e.Facts.Busy, e.Usage.Hours[10].Busy+e.Usage.Hours[11].Busy)
	for _, a := range e.Usage.Agents {
		require.Equal(t, 1, a.Sessions, a.Key)
	}

	m, err := monthAt(f.ctx, f.db, ten, ten.AddDate(1, 0, 0), f.loc)
	require.NoError(t, err)
	month := map[string]int{}
	for _, a := range m.Agents {
		month[a.Model] = a.Busy
	}
	require.Equal(t, busy, month, "the month's agents agree with the day's")
}

// The first day is the local one of the first thing recorded, as the handle
// holds it: a project the handle hides never moves it.
func TestFirstDay(t *testing.T) {
	for _, zone := range []string{"UTC", "Europe/Berlin", "America/New_York"} {
		f := dmOpen(t, dmZone(t, zone))
		first := func(db *sql.DB) string {
			t.Helper()
			day, err := firstDayIn(f.ctx, db, f.loc)
			require.NoError(t, err)
			return day
		}
		require.Empty(t, first(f.db), "nothing is recorded")
		f.project("example-ops", false)
		f.project("example-finance", false)
		// Half past midnight and half past eleven: the local days, whatever
		// day it is in UTC.
		f.session(dmSession{Project: "example-ops", Created: f.at(2026, 11, 18, 0, 30)})
		require.Equal(t, "2026-11-18", first(f.db), zone)
		f.event(core.EventMemoryWritten, f.at(2026, 11, 16, 23, 30), "", "example-ops", f.id("MEMO"), nil)
		require.Equal(t, "2026-11-16", first(f.db), zone)
		view, err := store.OpenView(f.path, []string{"example-finance"})
		require.NoError(t, err)
		t.Cleanup(func() { _ = view.Close() })
		f.task("example-finance", "", "close the books", f.at(2026, 3, 2, 12, 0), "")
		require.Equal(t, "2026-03-02", first(f.db), zone)
		require.Equal(t, "2026-11-16", first(view), "%s: the hidden project is older, and is not there", zone)
		// That day has something, and the one before it is quiet.
		for day, kept := range map[int]int{15: 0, 16: 1} {
			e, err := dayAt(f.ctx, view, f.at(2026, 11, day, 12, 0), f.at(2027, 1, 1, 0, 0), f.loc)
			require.NoError(t, err)
			require.Equal(t, kept, e.Facts.Kept, "%s: %d", zone, day)
		}
	}
}
