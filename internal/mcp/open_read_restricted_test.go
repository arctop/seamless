package mcp_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// open_read at the MCP edge (plan dispatcher-hub, DA-T1): a family-shaped
// account reads the open projects its open_read list names and never writes
// them -- not by a tool, not through a standing flow, not with a session or a
// board message -- while an open list's projects stay as they were (read,
// and written where the clearance allows). The rig is the family rig
// (family_restricted_test.go) with _example_dispatch's entry reading
// example-tracker only, and _example_agent's reaching it through open.
// Generic names only.

func newORRig(t *testing.T) *frmRig {
	t.Helper()
	return newFRMRigEntries(t, true, false, []config.RestrictedAccount{
		{Account: "_example_dispatch", Family: frmFamily, Control: []string{frmLedger}, OpenRead: []string{frmTracker}},
		{Account: "_example_agent", Family: frmFamily, Open: []string{frmTracker}},
		{Account: "_example_member", Family: frmFamily},
	})
}

// flow opens a standing flow of the family into to, carrying kinds.
func (r *frmRig) flow(to string, kinds ...string) {
	r.t.Helper()
	change := store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: frmFamily, Project: to, Kinds: kinds}
	now := time.Now().UTC()
	p, err := store.PreviewFamilyChange(r.ctx, r.db, change, now)
	require.NoError(r.t, err)
	_, err = store.ApplyFamilyChange(r.ctx, r.db, change, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, now)
	require.NoError(r.t, err)
}

// orSeed is what the owner wrote into example-tracker: a memory, a note and
// a task.
type orSeed struct{ note, task string }

func (r *frmRig) seedTracker() orSeed {
	r.t.Helper()
	owner := r.dial("owner", nil, "")
	callJSON(r.t, r.ctx, owner, "memory_write", map[string]any{"name": "tracker-rule", "kind": "gotcha",
		"description": "tracker rule", "body": "TRACKERWORD gotcha.\n", "project": frmTracker})
	note := callJSON(r.t, r.ctx, owner, "notes_create", map[string]any{"title": "Tracker note", "body": "TRACKERWORD note.",
		"project": frmTracker})
	task := callJSON(r.t, r.ctx, owner, "tasks_add", map[string]any{"title": "Tracker task", "body": "TRACKERWORD task.",
		"project": frmTracker})
	noteID, _ := note["id"].(string)
	taskID, _ := task["id"].(string)
	require.NotEmpty(r.t, noteID)
	require.NotEmpty(r.t, taskID)
	return orSeed{note: noteID, task: taskID}
}

func (r *frmRig) count(query string, args ...any) int {
	r.t.Helper()
	var n int
	require.NoError(r.t, r.db.QueryRowContext(r.ctx, query, args...).Scan(&n))
	return n
}

const orRefusal = "account _example_dispatch reads project " + frmTracker + " and does not write it"

// A tree that read the family (a session in a plain member: label
// family:example-co) is refused every write into its open_read project, with
// an open standing flow of that kind from the family into it; the same tree
// of an entry whose open list names the project is refused without the flow
// and writes with it (today's behavior, pinned).
func TestOpenRead_FamilyTreeRefusedEvenWithAFlow(t *testing.T) {
	r := newORRig(t)
	seed := r.seedTracker()
	bridge := access.ProcessToken{PID: 10, Version: 100, Boot: frmBoot}
	agentProc := access.ProcessToken{PID: 20, Version: 200, Boot: frmBoot}
	dispatchProc := access.ProcessToken{PID: 30, Version: 300, Boot: frmBoot}
	r.ambient("_example_agent", "conv-agent", frmApp, agentProc)
	r.ambient("_example_dispatch", "conv-dispatch", frmApp, dispatchProc)
	agent := r.dial("_example_agent", []access.ProcessToken{bridge, agentProc}, agentProc.AgentID())
	dispatch := r.dial("_example_dispatch", []access.ProcessToken{bridge, dispatchProc}, dispatchProc.AgentID())

	// Both read the family first.
	callJSON(t, r.ctx, agent, "notes_create", map[string]any{"title": "app note a", "body": "Family content."})
	callJSON(t, r.ctx, dispatch, "notes_create", map[string]any{"title": "app note d", "body": "Family content."})

	// open, no flow: the clearance refuses family content into an open
	// project.
	r.refused(agent, "notes_create", map[string]any{"title": "out", "body": "Family content.", "project": frmTracker})
	r.refused(agent, "tasks_add", map[string]any{"title": "out", "project": frmTracker})

	r.flow(frmTracker, access.FlowKindTask, access.FlowKindNote)

	// open, with the flow: written, as today.
	callJSON(t, r.ctx, agent, "notes_create", map[string]any{"title": "flowed note", "body": "Family content.",
		"project": frmTracker})
	callJSON(t, r.ctx, agent, "tasks_add", map[string]any{"title": "flowed task", "project": frmTracker})

	// open_read, with the same flow: every write is refused, in words that
	// name the read-only reach.
	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"tasks_add", map[string]any{"title": "out", "project": frmTracker}},
		{"notes_create", map[string]any{"title": "out", "body": "Family content.", "project": frmTracker}},
		{"memory_write", map[string]any{"name": "out-rule", "kind": "gotcha", "description": "out", "body": "Family content.\n",
			"project": frmTracker}},
		{"notes_append", map[string]any{"id": seed.note, "body": "Family content."}},
		{"tasks_update", map[string]any{"id": seed.task, "body_append": "Family content."}},
		{"tasks_claim", map[string]any{"id": seed.task}},
	} {
		text := r.refused(dispatch, call.tool, call.args)
		require.Contains(t, text, orRefusal, call.tool)
		require.Contains(t, text, "project_list", call.tool)
	}
	require.Equal(t, 0, r.count(`SELECT count(*) FROM tasks WHERE project_slug = ? AND title = 'out'`, frmTracker))
	require.Equal(t, 0, r.count(`SELECT count(*) FROM notes_index WHERE project = ? AND title = 'out'`, frmTracker))
	require.Equal(t, 0, r.count(`SELECT count(*) FROM memories_index WHERE project = ? AND name = 'out-rule'`, frmTracker))
	task, err := store.TaskByID(r.ctx, r.db, seed.task)
	require.NoError(t, err)
	require.Equal(t, core.TaskOpen, task.Status, "never claimed")
	require.NotContains(t, task.Body, "Family content.")

	// It reads the project it may not write, from its family session, with
	// project=.
	got := callJSON(t, r.ctx, dispatch, "memory_read", map[string]any{"name": "tracker-rule", "project": frmTracker})
	require.Contains(t, got["body"], "TRACKERWORD")
	list := callJSON(t, r.ctx, dispatch, "tasks_list", map[string]any{"project": frmTracker})
	require.Contains(t, mustJSON(t, list), seed.task)
	note := callJSON(t, r.ctx, dispatch, "notes_read", map[string]any{"id": seed.note})
	require.Contains(t, note["body"], "TRACKERWORD")

	// And still writes the family's plain members.
	callJSON(t, r.ctx, dispatch, "notes_create", map[string]any{"title": "web note", "body": "From app.", "project": frmWeb})
}

// A tree that has read only open projects -- a hookless job that never held
// a session in the family -- reads its open_read project, is refused every
// write and session_start there, and writes the family's plain members still.
func TestOpenRead_OpenOnlyTreeReadsAndNeverWrites(t *testing.T) {
	r := newORRig(t)
	seed := r.seedTracker()
	job := access.ProcessToken{PID: 50, Version: 500, Boot: frmBoot}
	call := access.ProcessToken{PID: 51, Version: 510, Boot: frmBoot}
	cli := r.dial("_example_dispatch", []access.ProcessToken{call, job}, job.AgentID())

	got := callJSON(t, r.ctx, cli, "memory_read", map[string]any{"name": "tracker-rule", "project": frmTracker})
	require.Contains(t, got["body"], "TRACKERWORD")
	note := callJSON(t, r.ctx, cli, "notes_read", map[string]any{"id": seed.note})
	require.Contains(t, note["body"], "TRACKERWORD")
	list := callJSON(t, r.ctx, cli, "tasks_list", map[string]any{"project": frmTracker})
	require.Contains(t, mustJSON(t, list), seed.task)
	byID := callJSON(t, r.ctx, cli, "tasks_list", map[string]any{"id": seed.task})
	require.Contains(t, mustJSON(t, byID), "Tracker task", "seam task wait's one call: tasks_list id=")
	hits := callJSON(t, r.ctx, cli, "recall", map[string]any{"query": "TRACKERWORD", "project": frmTracker})
	require.Contains(t, mustJSON(t, hits), "tracker-rule", "recall reads it")

	pl := callJSON(t, r.ctx, cli, "project_list", nil)
	require.Contains(t, projectSlugs(pl), frmTracker)
	for _, p := range pl["projects"].([]any) {
		row := p.(map[string]any)
		if row["slug"] == frmTracker {
			require.Equal(t, true, row["read_only"], "project_list marks it")
		} else {
			require.NotContains(t, row, "read_only", "%v", row["slug"])
		}
	}

	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"tasks_add", map[string]any{"title": "out", "project": frmTracker}},
		{"notes_create", map[string]any{"title": "out", "body": "x", "project": frmTracker}},
		{"memory_write", map[string]any{"name": "out-rule", "kind": "gotcha", "description": "out", "body": "x\n",
			"project": frmTracker}},
	} {
		require.Contains(t, r.refused(cli, c.tool, c.args), orRefusal, c.tool)
	}
	text := r.refused(cli, "session_start", map[string]any{"project": frmTracker})
	require.Contains(t, text, orRefusal)
	require.Empty(t, r.sessionStatus("_example_dispatch", frmTracker), "no session row homed there")

	callJSON(t, r.ctx, cli, "notes_create", map[string]any{"title": "app note", "body": "From the job.", "project": frmApp})

	// Another account's project_list is as before: no read_only anywhere.
	owner := r.dial("owner", nil, "")
	require.NotContains(t, mustJSON(t, callJSON(t, r.ctx, owner, "project_list", nil)), "read_only")
	agentProc := access.ProcessToken{PID: 60, Version: 600, Boot: frmBoot}
	agent := r.dial("_example_agent", []access.ProcessToken{agentProc}, "")
	require.NotContains(t, mustJSON(t, callJSON(t, r.ctx, agent, "project_list", nil)), "read_only")
}

// The reach is judged per request: once the project is confidential, or
// locked, the account no longer reads it; open and unlocked again, it does.
func TestOpenRead_FencedOrLockedIsNoLongerRead(t *testing.T) {
	r := newORRig(t)
	r.seedTracker()
	proc := access.ProcessToken{PID: 70, Version: 700, Boot: frmBoot}
	r.ambient("_example_dispatch", "conv-d", frmApp, proc)
	cli := r.dial("_example_dispatch", []access.ProcessToken{proc}, proc.AgentID())
	read := map[string]any{"name": "tracker-rule", "project": frmTracker}
	callJSON(t, r.ctx, cli, "memory_read", read)

	require.NoError(t, store.SetProjectIsolation(r.ctx, r.db, frmTracker, core.IsolationConfidential))
	text := r.refused(cli, "memory_read", read)
	require.NotContains(t, text, "reads project", "a refusal outside the reach names no reach")
	require.NotContains(t, mustJSON(t, callJSON(t, r.ctx, cli, "project_list", nil)), frmTracker)

	require.NoError(t, store.SetProjectIsolation(r.ctx, r.db, frmTracker, core.IsolationOpen))
	callJSON(t, r.ctx, cli, "memory_read", read)

	unlocked := r.policy
	r.policy = r.policy.WithConsoleLocks([]string{frmTracker})
	r.refused(cli, "memory_read", read)
	r.policy = unlocked
	callJSON(t, r.ctx, cli, "memory_read", read)
}

// A standing flow of kind board from the family into the project opens no
// board edge for the account that reads it only: its session may not join a
// channel homed there, while an open list's account may.
func TestOpenRead_BoardFlowOpensNothing(t *testing.T) {
	r := newORRig(t)
	require.NoError(t, store.SetFeaturesConfig(r.ctx, r.db, config.Features{FamilyFences: true, MessageBoard: true}))
	r.flow(frmTracker, access.FlowKindBoard)
	owner := r.dial("owner", nil, "")
	callJSON(t, r.ctx, owner, "session_start", map[string]any{"project": frmTracker})
	callJSON(t, r.ctx, owner, "board_channel", map[string]any{"action": "open", "name": "example-desk"})

	dispatchProc := access.ProcessToken{PID: 80, Version: 800, Boot: frmBoot}
	r.ambient("_example_dispatch", "conv-d", frmApp, dispatchProc)
	dispatch := r.dial("_example_dispatch", []access.ProcessToken{dispatchProc}, dispatchProc.AgentID())
	listed := callJSON(t, r.ctx, dispatch, "board_channel", map[string]any{"action": "list"})
	require.Contains(t, mustJSON(t, listed), "example-desk", "it reads the project, so it sees the channel")
	text := r.refused(dispatch, "board_channel", map[string]any{"action": "join", "name": "example-desk"})
	require.Contains(t, text, "may not join channel example-desk")

	agentProc := access.ProcessToken{PID: 81, Version: 810, Boot: frmBoot}
	r.ambient("_example_agent", "conv-a", frmApp, agentProc)
	agent := r.dial("_example_agent", []access.ProcessToken{agentProc}, agentProc.AgentID())
	joined := callJSON(t, r.ctx, agent, "board_channel", map[string]any{"action": "join", "name": "example-desk"})
	require.Equal(t, "joined", joined["status"], "the flow opens the edge for an open list's account")
}

// orRecallEvents reads the recall events (recall.miss, retrieval.injected)
// whose payload holds word: where each is filed, and its payload.
func (r *frmRig) orRecallEvents(word string) []map[string]any {
	r.t.Helper()
	rows, err := r.db.QueryContext(r.ctx, `SELECT kind, project_slug, payload FROM events WHERE kind IN (?, ?)
		AND payload LIKE ? ORDER BY ts, id`, string(core.EventRecallMiss), string(core.EventInjected), "%"+word+"%")
	require.NoError(r.t, err)
	defer func() { _ = rows.Close() }()
	var out []map[string]any
	for rows.Next() {
		var kind, project, payload string
		require.NoError(r.t, rows.Scan(&kind, &project, &payload))
		var p map[string]any
		require.NoError(r.t, json.Unmarshal([]byte(payload), &p))
		p["_kind"], p["_project"] = kind, project
		out = append(out, p)
	}
	require.NoError(r.t, rows.Err())
	return out
}

// A recall a family tree makes into its open_read project carries the tree's
// words -- its query -- and the project is never written (DA-T7a review R2):
// its recall.miss and retrieval.injected are filed under the tree's home in
// the family instead, query and all, marked filed away (and naming no
// project), so the gardener's memory-wanted pass never turns them into a task
// anywhere.
func TestOpenRead_RecallEventsStayInTheTreesHome(t *testing.T) {
	r := newORRig(t)
	r.seedTracker()
	bridge := access.ProcessToken{PID: 10, Version: 100, Boot: frmBoot}
	dispatchProc := access.ProcessToken{PID: 30, Version: 300, Boot: frmBoot}
	r.ambient("_example_dispatch", "conv-dispatch", frmApp, dispatchProc)
	dispatch := r.dial("_example_dispatch", []access.ProcessToken{bridge, dispatchProc}, dispatchProc.AgentID())

	// The tree holds the family's content...
	callJSON(t, r.ctx, dispatch, "notes_create", map[string]any{"title": "app note", "body": "FAMILYSECRET plan."})
	// ...and searches its open_read project with words of it: a miss, then a
	// hit.
	got := callJSON(t, r.ctx, dispatch, "recall", map[string]any{"query": "FAMILYSECRET quarterly zebra",
		"project": frmTracker})
	require.Empty(t, got["hits"])
	got = callJSON(t, r.ctx, dispatch, "recall", map[string]any{"query": "TRACKERWORD FAMILYSECRET", "project": frmTracker})
	require.NotEmpty(t, got["hits"])

	require.Zero(t, r.count(`SELECT COUNT(*) FROM events WHERE project_slug = ? AND payload LIKE ?`, frmTracker,
		"%FAMILYSECRET%"), "the family tree's words were filed under its read-only project")
	evs := r.orRecallEvents("FAMILYSECRET")
	require.Len(t, evs, 2)
	for i, kind := range []core.EventKind{core.EventRecallMiss, core.EventInjected} {
		require.Equal(t, string(kind), evs[i]["_kind"])
		require.Equal(t, frmApp, evs[i]["_project"], "%s is filed under the tree's home", kind)
		require.Equal(t, true, evs[i][core.RecallFiledAway], kind)
		require.NotContains(t, mustJSON(t, evs[i]), frmTracker, "%s names no project it searched", kind)
	}
	require.Equal(t, "FAMILYSECRET quarterly zebra", evs[0]["query"], "the home keeps its own words")
}

// An open list's project is read and written where the clearance allows: a
// recall into it is filed there only while it is cleared for what the caller
// holds. A tree that read the family (label family:example-co) files its
// recall events under its home, marked away; a job that holds nothing fenced
// files them under the project it searched, as before.
func TestOpenRead_OpenListRecallFiledWhereCleared(t *testing.T) {
	r := newORRig(t)
	r.seedTracker()
	bridge := access.ProcessToken{PID: 10, Version: 100, Boot: frmBoot}
	agentProc := access.ProcessToken{PID: 20, Version: 200, Boot: frmBoot}
	r.ambient("_example_agent", "conv-agent", frmApp, agentProc)
	agent := r.dial("_example_agent", []access.ProcessToken{bridge, agentProc}, agentProc.AgentID())
	callJSON(t, r.ctx, agent, "notes_create", map[string]any{"title": "app note", "body": "Family content."})
	got := callJSON(t, r.ctx, agent, "recall", map[string]any{"query": "AGENTWORD quarterly zebra", "project": frmTracker})
	require.Empty(t, got["hits"])
	evs := r.orRecallEvents("AGENTWORD")
	require.Len(t, evs, 1)
	require.Equal(t, frmApp, evs[0]["_project"], "an open project is not cleared for the family's content")
	require.Equal(t, true, evs[0][core.RecallFiledAway])

	job := access.ProcessToken{PID: 70, Version: 700, Boot: frmBoot}
	call := access.ProcessToken{PID: 71, Version: 710, Boot: frmBoot}
	cli := r.dial("_example_agent", []access.ProcessToken{call, job}, job.AgentID())
	got = callJSON(t, r.ctx, cli, "recall", map[string]any{"query": "JOBWORD quarterly zebra", "project": frmTracker})
	require.Empty(t, got["hits"])
	evs = r.orRecallEvents("JOBWORD")
	require.Len(t, evs, 1)
	require.Equal(t, frmTracker, evs[0]["_project"], "a caller that may write the project files there")
	require.NotContains(t, evs[0], core.RecallFiledAway)
	require.Equal(t, "JOBWORD quarterly zebra", evs[0]["query"])
}
