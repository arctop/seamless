package mcp

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store/storetest"
)

func rpAnswer(s string) [sha256.Size]byte { return sha256.Sum256([]byte(s)) }

// A wait of an hour that asks every 30 seconds is one call and a line every
// repeatWindow, whose counts add up to every other time it asked; a new answer
// is a call again, after the line of what came before it.
func TestRepeatLog_CountsAWaitAndLogsWhatIsNew(t *testing.T) {
	var l repeatLog
	k := repeatKey{tool: "tasks_list", session: "S1", project: "demo"}
	args := map[string]any{"id": "T1"}
	start := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	logged, counted, lines := 0, 0, 0
	ask := func(at time.Time, answer string) []repeatLine {
		repeat, due := l.seen(context.Background(), k, args, rpAnswer(answer), at, 3)
		if !repeat {
			logged++
		}
		for _, d := range due {
			lines++
			counted += d.payload["repeats"].(int)
		}
		return due
	}
	at := start
	for ; at.Before(start.Add(time.Hour)); at = at.Add(30 * time.Second) {
		ask(at, "open")
	}
	require.Equal(t, 1, logged)
	require.Equal(t, 5, lines, "one line a window")
	due := ask(at, "done")
	require.Len(t, due, 1, "what was counted comes before the new answer")
	require.Equal(t, 2, logged)
	require.Equal(t, 119, counted, "every repeat is in a line, once")
	p := due[0].payload
	require.Equal(t, "tasks_list", p["tool"])
	require.Equal(t, args, p["args"])
	require.Equal(t, core.FormatTime(at.Add(-30*time.Second)), p["until"])
	require.Equal(t, "S1", due[0].session)
	require.Equal(t, "demo", due[0].project)
	require.Empty(t, l.drain(at), "nothing is left to write")
}

// What sets a call apart -- who asked, for what, from which account -- keeps
// it from being anyone else's repeat.
func TestRepeatLog_OnlyTheSameCallersSameQuestionRepeats(t *testing.T) {
	var l repeatLog
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	base := repeatKey{tool: "tasks_list", session: "S1", project: "demo", account: "a", args: rpAnswer("x")}
	seen := func(k repeatKey) bool {
		repeat, _ := l.seen(context.Background(), k, nil, rpAnswer("same"), now, 1)
		return repeat
	}
	require.False(t, seen(base))
	require.True(t, seen(base))
	for name, change := range map[string]func(*repeatKey){
		"tool":     func(k *repeatKey) { k.tool = "tasks_ready" },
		"session":  func(k *repeatKey) { k.session = "S2" },
		"project":  func(k *repeatKey) { k.project = "other" },
		"account":  func(k *repeatKey) { k.account = "b" },
		"executor": func(k *repeatKey) { k.executor = "e" },
		"args":     func(k *repeatKey) { k.args = rpAnswer("y") },
	} {
		k := base
		change(&k)
		require.False(t, seen(k), name)
	}
}

// A run nobody carries on is written by whatever call comes next, and the same
// question after that is a call of its own; a full log counts nothing new.
func TestRepeatLog_EndsARunThatStopped(t *testing.T) {
	var l repeatLog
	k := repeatKey{tool: "board_read", session: "S1"}
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	for i := range 4 {
		l.seen(context.Background(), k, nil, rpAnswer("none"), now.Add(time.Duration(i)*time.Second), int64(i))
	}
	later := now.Add(repeatWindow + time.Minute)
	repeat, due := l.seen(context.Background(), repeatKey{tool: "recall"}, nil, rpAnswer("other"), later, 1)
	require.False(t, repeat)
	require.Len(t, due, 1)
	require.Equal(t, 3, due[0].payload["repeats"])
	require.Equal(t, int64(3), due[0].payload["duration_ms"], "the slowest")
	require.Equal(t, core.FormatTime(now.Add(time.Second)), due[0].payload["since"])
	repeat, _ = l.seen(context.Background(), k, nil, rpAnswer("none"), later, 1)
	require.False(t, repeat, "asked again after a pause: a call of its own")

	for i := range repeatRunsMax {
		l.seen(context.Background(), repeatKey{tool: "recall", args: rpAnswer(time.Duration(i).String())}, nil, rpAnswer("x"), later, 1)
	}
	require.Len(t, l.runs, repeatRunsMax)
	over := repeatKey{tool: "notes_read"}
	for range 2 {
		repeat, _ = l.seen(context.Background(), over, nil, rpAnswer("x"), later, 1)
		require.False(t, repeat, "past the bound every call is logged")
	}
}

// Two warrant executors, and two runs of `seam lock run` in one session, ask
// the same and are told the same: each keeps a count of its own.
func TestRepeated_ExecutorsAndLockRunsCountApart(t *testing.T) {
	uids := map[string]uint32{"owner": 501, "_example_one": 502, "_example_two": 503}
	resolve := func(name string) (access.Account, error) {
		uid, ok := uids[name]
		if !ok {
			return access.Account{}, fmt.Errorf("unknown account %q", name)
		}
		return access.Account{UID: uid, Name: name, Home: "/home/" + name}, nil
	}
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner"}, resolve)
	require.NoError(t, err)
	policy, err = policy.WithExecutors([]config.WarrantExecutor{
		{Account: "_example_one", Name: "example-one", Catalogs: []string{"example-one"}},
		{Account: "_example_two", Name: "example-two", Catalogs: []string{"example-two"}}}, resolve)
	require.NoError(t, err)

	s := &Server{readTools: map[string]bool{"tasks_list": true}}
	ask := func(uid uint32, run string) bool {
		ctx := context.Background()
		if uid != 0 {
			view, ok := policy.PeerView(uid)
			require.True(t, ok)
			ctx = access.WithView(ctx, view)
		}
		req := mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "tasks_list"}}
		if run != "" {
			req.Params.Meta = mcp.NewMetaFromMap(map[string]any{LockRunMetaKey: run})
		}
		return s.repeated(ctx, req, mcp.NewToolResultText("the same"), "", "", nil, 1)
	}
	for name, callers := range map[string][2]func() bool{
		"executors": {func() bool { return ask(502, "") }, func() bool { return ask(503, "") }},
		"lock runs": {func() bool { return ask(0, "01KRVNRVNRVNRVNRVNRVNRVNR1") }, func() bool { return ask(0, "01KRVNRVNRVNRVNRVNRVNRVNR2") }},
	} {
		for i, call := range callers {
			require.False(t, call(), "%s: caller %d's first is on record", name, i+1)
		}
		for i, call := range callers {
			require.True(t, call(), "%s: caller %d's second is a repeat", name, i+1)
		}
	}
}

// A run that stopped is written though nobody calls after it, once.
func TestKeepRepeats_WritesARunThatStoppedWithoutACall(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	rec := events.NewRecorder(db)
	s := New(Config{DB: db, Events: rec})
	written := func() []core.Event {
		got, err := rec.ByKinds(ctx, []core.EventKind{core.EventToolRepeated}, "", "", 10)
		require.NoError(t, err)
		return got
	}
	ticks := make(chan time.Time)
	stop := s.keepRepeats(ticks)
	last := time.Date(2026, 12, 27, 21, 0, 0, 0, time.UTC)
	for range 3 {
		s.repeats.seen(ctx, repeatKey{tool: "board_read"}, nil, rpAnswer("none"), last, 1)
	}
	// Each send is taken only once the tick before it was dealt with.
	ticks <- last.Add(repeatWindow - repeatSweepEvery)
	ticks <- last.Add(repeatWindow - repeatSweepEvery/2)
	require.Empty(t, written(), "it may still go on")
	ticks <- last.Add(repeatWindow + repeatSweepEvery)
	ticks <- last.Add(repeatWindow + 2*repeatSweepEvery)
	require.Len(t, written(), 1)
	require.EqualValues(t, 2, written()[0].Payload["repeats"])
	stop()
	require.Len(t, written(), 1)
}
