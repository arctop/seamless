package mcp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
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

	s.setBindingLab(ctx, "one")
	id := seedStatusSession(t, db, "sess/labs", core.SessionActive, time.Now().UTC())
	s.setBinding(ctx, id, "demo")
	lab, err = s.inheritedLab(ctx)
	require.NoError(t, err)
	require.Equal(t, "one", lab, "session_start keeps the lab open")

	s.setBindingLab(ctx, "one")
	s.updateLab(ctx, "named-only", func(_ *binding, st *labState) { st.checked = true })
	lab, err = s.inheritedLab(ctx)
	require.NoError(t, err)
	require.Equal(t, "one", lab, "a lab a call only named is not open")

	s.setBindingLab(ctx, "two")
	_, err = s.inheritedLab(ctx)
	require.ErrorContains(t, err, "ambiguous lab: 2 labs")
	require.ErrorContains(t, err, "one, two")

	for i := range 2 * labsPerConnection {
		s.updateLab(ctx, string(rune('a'+i%26))+time.Duration(i).String(), func(*binding, *labState) {})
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

	s.setBindingLab(owner, "private-lab")
	s.updateLab(owner, "private-lab", func(_ *binding, st *labState) { st.goal = "a private goal" })
	require.Equal(t, "a private goal", s.labStateOf(owner, "private-lab").goal)

	require.Empty(t, s.boundLab(other))
	require.Zero(t, s.labStateOf(other, "private-lab"))
	lab, err := s.inheritedLab(other)
	require.NoError(t, err)
	require.Empty(t, lab)

	s.setBindingLab(other, "their-lab")
	lab, err = s.inheritedLab(owner)
	require.NoError(t, err)
	require.Equal(t, "private-lab", lab)
}
