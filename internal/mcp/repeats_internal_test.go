package mcp

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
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
