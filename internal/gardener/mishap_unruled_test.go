package gardener

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/lifecycle"
	"github.com/arctop/seamless/internal/store"
)

// The computed signal (mishap_unruled.go): the memories mishap reports keep
// naming that carry no tool-time rule.

func (e *mtEnv) unruled(t *testing.T) []UnruledMemory {
	t.Helper()
	got, err := UnruledMemories(e.ctx, e.db, e.now)
	require.NoError(t, err)
	return got
}

// Three reports within thirty days list the memory, with how many named it
// and when last; a report that names it twice counts once.
func TestUnruledMemories_NamesTheMemoryAndItsReports(t *testing.T) {
	e := newMtEnv(t)
	m := e.memory(t, mtOps, "no-make-install")
	e.mishap(t, mtOps, e.days(29), "shell-trap: ran `make install`", m.ID, m.ID)
	e.mishap(t, mtOps, e.days(2), "shell-trap: ran `make install` again", m.ID)
	require.Empty(t, e.unruled(t), "two reports are short of three")

	e.mishap(t, mtOps, e.days(1), "live-state: `make install` replaced the live binary", m.ID)
	require.Equal(t, []UnruledMemory{{ID: m.ID, Project: mtOps, Name: "no-make-install", Reports: 3, Newest: e.days(1)}}, e.unruled(t))

	// It is a signal alone: nothing is proposed for it, by a pass or by itself.
	res, err := e.g.Propose(e.ctx)
	require.NoError(t, err)
	require.Zero(t, res.Total())
	ps, err := store.PendingProposals(e.ctx, e.db, "")
	require.NoError(t, err)
	require.Empty(t, ps)
}

// A memory short of three counted reports, named only outside the window or by
// project-less reports, gone inactive, or carrying any trigger at all (a valid
// one, an invalid one, or a value that is not a list) is not listed.
func TestUnruledMemories_LeavesOutTheRest(t *testing.T) {
	for _, tc := range []struct {
		name    string
		project string
		mods    []func(*core.Memory)
		seed    func(t *testing.T, e *mtEnv, m core.Memory)
	}{
		{name: "two reports", project: mtOps, seed: func(t *testing.T, e *mtEnv, m core.Memory) {
			e.reports(t, mtOps, 2, m)
		}},
		{name: "reports outside the window", project: mtOps, seed: func(t *testing.T, e *mtEnv, m core.Memory) {
			e.reports(t, mtOps, 2, m)
			e.mishap(t, mtOps, e.days(31), "shell-trap: `make install` again", m.ID)
		}},
		{name: "project-less reports", project: "", seed: func(t *testing.T, e *mtEnv, m core.Memory) {
			e.reports(t, "", 4, m)
		}},
		{name: "an inactive memory", project: mtOps, seed: func(t *testing.T, e *mtEnv, m core.Memory) {
			e.reports(t, mtOps, 3, m)
			_, err := lifecycle.Archive(e.ctx, e.mgr, e.read(t, m.ID), "by hand", e.now)
			require.NoError(t, err)
		}},
		{name: "a valid trigger", project: mtOps, mods: []func(*core.Memory){func(m *core.Memory) {
			m.Triggers = []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: `make\s+deploy`}}
		}}},
		{name: "an invalid trigger", project: mtOps, mods: []func(*core.Memory){func(m *core.Memory) {
			m.Triggers = []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: `make(`}}
		}}},
		{name: "a triggers value that is not a list", project: mtOps, mods: []func(*core.Memory){func(m *core.Memory) {
			m.Extra = map[string]any{"triggers": "make install"}
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newMtEnv(t)
			m := e.memory(t, tc.project, "no-make-install", tc.mods...)
			if tc.seed != nil {
				tc.seed(t, e, m)
			} else {
				e.reports(t, mtOps, 4, m)
			}
			require.Empty(t, e.unruled(t))
		})
	}
}

// A confidential project's reports count for its own memory, and never for
// one outside it.
func TestUnruledMemories_ReportsStayInsideTheirFence(t *testing.T) {
	e := newMtEnv(t)
	g := e.memory(t, "", "no-make-install")
	e.reports(t, mtFin, 3, g)
	e.reports(t, mtOps, 2, g)
	require.Empty(t, e.unruled(t), "two counted reports are short of three")
	e.mishap(t, mtOps, e.days(10), "shell-trap: `make install` on the shared host", g.ID)
	got := e.unruled(t)
	require.Len(t, got, 1)
	require.Equal(t, 3, got[0].Reports, "the confidential project's three are not in the count")

	e2 := newMtEnv(t)
	own := e2.memory(t, mtFin, "ledger-rule")
	e2.reports(t, mtFin, 3, own)
	got = e2.unruled(t)
	require.Len(t, got, 1)
	require.Equal(t, mtFin, got[0].Project)
}

// Most named first, then the one named last.
func TestUnruledMemories_Order(t *testing.T) {
	e := newMtEnv(t)
	for i, name := range []string{"m-three", "m-four"} {
		e.reports(t, mtOps, 3+i, e.memory(t, mtOps, name))
	}
	late := e.memory(t, mtOps, "m-three-later")
	for i := range 3 {
		e.mishap(t, mtOps, e.now.Add(-time.Duration(1+i)*time.Hour), "shell-trap: `make install`", late.ID)
	}
	var names []string
	for _, u := range e.unruled(t) {
		names = append(names, u.Name)
	}
	require.Equal(t, []string{"m-four", "m-three-later", "m-three"}, names)
}
