package mcp

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

func TestLabNamesAlike(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"flaky-race", "flaky_race", true},
		{"Flaky Race", "flaky-race", true},
		{"mw75-companion-mcu-flash", "plan:mw75-companion-mcu-flash", true},
		{"boot-race", "boot-race-2", true},
		{"dfu-timeout", "dfu-timeuot", true}, // two letters swapped
		{"dfutimeout", "dfutimeot", true},
		{"cache-flush-window", "window-flush-cache", true},
		{"boot-race", "cache-flush", false},
		{"wifi-roaming-drop", "wifi-antenna-gain-sweep", false},
		{"seambench", "no-speech-pilot", false},
		{"a", "ab", true},
		{"", "x", false},
		{"--", "x", false},
	} {
		require.Equal(t, tc.want, labNamesAlike(tc.a, tc.b), "%q and %q", tc.a, tc.b)
		require.Equal(t, tc.want, labNamesAlike(tc.b, tc.a), "%q and %q", tc.b, tc.a)
	}
}

// A connection that opened several labs is not read as its latest, session_start
// closes none of them, and what it remembers is bounded.
func TestInheritedLab(t *testing.T) {
	s, db := newBindingsServer(t)
	ctx := connCtx(s, "conn-labs")
	lab, err := s.inheritedLab(ctx)
	require.NoError(t, err)
	require.Empty(t, lab)

	s.openLab(ctx, "one")
	id := seedStatusSession(t, db, "sess/labs", core.SessionActive, time.Now().UTC())
	s.setBinding(ctx, id, "demo")
	lab, err = s.inheritedLab(ctx)
	require.NoError(t, err)
	require.Equal(t, "one", lab, "session_start keeps the lab open")

	s.openLab(ctx, "one")
	s.labChecked(ctx, "named-only")
	lab, err = s.inheritedLab(ctx)
	require.NoError(t, err)
	require.Equal(t, "one", lab, "a lab a call only named is not open")

	s.openLab(ctx, "two")
	_, err = s.inheritedLab(ctx)
	require.ErrorContains(t, err, "ambiguous lab: 2 labs")
	require.ErrorContains(t, err, "one, two")

	for i := range 2 * labsPerConnection {
		s.labChecked(ctx, string(rune('a'+i%26))+time.Duration(i).String())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Len(t, s.bindings["conn-labs"].labs, labsPerConnection)
}

// What a connection remembers of its labs answers the principal that opened
// them: another account's request presenting the same MCP session id is told no
// lab and no goal, and changes nothing.
func TestLabMemory_IsItsPrincipals(t *testing.T) {
	s, _ := newBindingsServer(t)
	owner := connCtx(s, "conn-shared")
	agent, _ := kaViews(t)
	view, ok := access.FromContext(agent)
	require.True(t, ok)
	other := access.WithView(owner, view)
	require.Equal(t, "_example_agent", access.AccountOf(other))

	s.openLab(owner, "private-lab")
	s.keepLabGoal(owner, "private-lab", "a private goal")
	require.Equal(t, "a private goal", s.knownLabs(owner)["private-lab"].goal)

	require.Empty(t, s.knownLabs(other))
	lab, err := s.inheritedLab(other)
	require.NoError(t, err)
	require.Empty(t, lab)

	s.openLab(other, "their-lab")
	lab, err = s.inheritedLab(owner)
	require.NoError(t, err)
	require.Equal(t, "private-lab", lab)
}

// A read grant opens a confidential project to recall, not a lab's goal to be
// written onto another project's trial unasked. A scope that cannot be judged
// is not told either.
func TestLabMemory_AGrantCarriesNoGoal(t *testing.T) {
	s, db := newBindingsServer(t)
	bg := context.Background()
	for _, slug := range []string{"example-legal", "example-finance"} {
		_, err := store.EnsureProject(bg, db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.SetProjectIsolation(bg, db, slug, core.IsolationConfidential))
	}
	ctx := connCtx(s, "conn-granted")
	id := seedStatusSession(t, db, "sess/granted", core.SessionActive, time.Now().UTC())
	s.setBinding(ctx, id, "example-legal")
	s.openLab(ctx, "clause")
	s.keepLabGoal(ctx, "clause", "a legal goal")

	s.setBinding(ctx, id, "example-finance")
	granted := access.WithGrants(ctx, access.JudgeGrants(ctx, id, time.Now(), []access.Grant{{
		ID: "grant", Project: "example-legal", From: "example-finance", Session: id, Expires: time.Now().Add(time.Hour)}}))
	may, err := store.CanRead(granted, db, "example-finance", "example-legal")
	require.NoError(t, err)
	require.True(t, may, "the grant is live")
	require.Empty(t, s.knownLabs(granted))

	s.setBinding(ctx, id, "example-legal")
	require.Equal(t, labState{opened: true, goal: "a legal goal"}, s.knownLabs(ctx)["clause"])
	require.NoError(t, db.Close())
	s.setBinding(ctx, id, "demo")
	require.Empty(t, s.knownLabs(ctx))
}
