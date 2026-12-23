package mcp_test

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// The process trees of a family-shaped restricted account at the MCP edge
// (approval.Marks, store migration 080): the daemon picks the process a call
// comes from out of the kernel's chain, marks every process of its tree
// before a fenced project's text is answered, and a call's client names
// nothing that changes either. The hooks' half is internal/hooks
// process_tree_test.go.

const pmAcct = "_example_agent"

// pmRig is a family-shaped account's rig whose processes have program names.
type pmRig struct {
	*frmRig
	programs map[int32]string
}

func newPMRig(t *testing.T) *pmRig {
	t.Helper()
	r := &pmRig{programs: map[int32]string{}}
	r.frmRig = newFRMRigEntries(t, true, false, []config.RestrictedAccount{
		{Account: pmAcct, Family: frmFamily, Compartments: []string{frmVault}, Open: []string{frmTracker}},
		{Account: "_example_member", Exclude: []string{frmLedger}},
	}, func(c *mcpserver.Config) {
		c.Programs = func(p access.ProcessToken) string { return r.programs[p.PID] }
		c.Screening = screening.New(screening.Config{DB: c.DB, Files: c.Files, Events: c.Events,
			Enabled: func(context.Context) bool { return true }})
	})
	return r
}

// proc is a process that runs program ("" for one the kernel names nothing).
func (r *pmRig) proc(pid int32, program string) access.ProcessToken {
	r.programs[pid] = program
	return access.ProcessToken{PID: pid, Version: uint64(pid) * 10, Boot: frmBoot}
}

func (r *pmRig) from(claim string, chain ...access.ProcessToken) *mcpclient.Client {
	r.t.Helper()
	return r.dial(pmAcct, chain, claim)
}

// writes reports whether cli may write a note into project.
func (r *pmRig) writes(cli *mcpclient.Client, project string) bool {
	r.t.Helper()
	isErr, text := callErr(r.t, r.ctx, cli, "notes_create", map[string]any{"title": "a note", "body": "Words.", "project": project})
	if isErr {
		require.Contains(r.t, text, "this agent read content that")
	}
	return !isErr
}

// events are the payloads of kind's events, with their project as _project.
func (r *pmRig) events(kind core.EventKind) []map[string]any {
	r.t.Helper()
	rows, err := r.db.QueryContext(r.ctx, `SELECT payload, project_slug FROM events WHERE kind = ? ORDER BY id`, string(kind))
	require.NoError(r.t, err)
	defer func() { _ = rows.Close() }()
	var out []map[string]any
	for rows.Next() {
		var payload, project string
		require.NoError(r.t, rows.Scan(&payload, &project))
		var m map[string]any
		require.NoError(r.t, json.Unmarshal([]byte(payload), &m))
		m["_project"] = project
		out = append(out, m)
	}
	require.NoError(r.t, rows.Err())
	return out
}

// claims are the refusals of a claimed agent process.
func (r *pmRig) claims() []map[string]any {
	r.t.Helper()
	return slices.DeleteFunc(r.events(core.EventAccessRefused), func(e map[string]any) bool {
		return e["reason"] != screening.RefusedPeerClaim
	})
}

func (r *pmRig) count(query string, args ...any) int {
	r.t.Helper()
	var n int
	require.NoError(r.t, r.db.QueryRowContext(r.ctx, query, args...).Scan(&n))
	return n
}

// A session a shell of the agent starts, whatever process its client names,
// counts for the agent: it is the agent's process the daemon records, and the
// agent and every process between are marked.
func TestProcessTree_AShellsSessionIsItsAgents(t *testing.T) {
	r := newPMRig(t)
	agent := r.proc(20, "/opt/example/claude")
	shell, call := r.proc(70, "/bin/zsh"), r.proc(71, "/usr/local/bin/seam")
	r.ambient(pmAcct, "conv-a", frmApp, agent)
	main := r.from(agent.AgentID(), r.proc(10, "/usr/local/bin/seam"), agent)
	require.True(t, r.writes(main, frmWeb))

	hop := r.from(shell.AgentID(), call, shell, agent)
	start := callJSON(t, r.ctx, hop, "session_start", map[string]any{"project": frmVault})
	require.Equal(t, frmVault, start["project"])
	require.True(t, r.writes(hop, frmVault))
	require.Empty(t, r.events(core.EventAccessUnanchored), "an agent program is above the call")
	for _, cli := range []*mcpclient.Client{hop, main, r.from("", r.proc(11, "/usr/local/bin/seam"), agent),
		r.from("", r.proc(12, "/usr/local/bin/seam"), shell)} {
		require.False(t, r.writes(cli, frmApp))
		require.False(t, r.writes(cli, frmTracker))
	}
	for _, p := range []access.ProcessToken{call, shell, agent} {
		require.Equal(t, 1, r.count(`SELECT count(*) FROM tree_marks WHERE process = ? AND project = ?`, p.Key(), frmVault), p.PID)
	}
	require.Equal(t, []map[string]any{{"reason": screening.RefusedPeerClaim, "surface": "mcp", "tool": "session_start",
		"process": agent.AgentID(), "claimed": shell.AgentID(), "account": pmAcct, "_project": ""}}, r.claims())

	// Another agent of the account holds none of it.
	other := r.proc(30, "/opt/example/claude")
	r.ambient(pmAcct, "conv-b", frmWeb, other)
	require.True(t, r.writes(r.from(other.AgentID(), r.proc(31, "/usr/local/bin/seam"), other), frmApp))
}

// A call reads by what any process above it holds, so its whole tree is
// marked with that: a helper that goes on once its agent has ended keeps what
// it was answered, and one that made no call holds nothing.
func TestProcessTree_AHelperKeepsWhatItWasAnswered(t *testing.T) {
	r := newPMRig(t)
	agent := r.proc(20, "/opt/example/claude")
	r.ambient(pmAcct, "conv-a", frmVault, agent)
	callJSON(t, r.ctx, r.from(agent.AgentID(), r.proc(10, "/usr/local/bin/seam"), agent), "memory_write",
		map[string]any{"name": "vault-rule", "kind": "gotcha", "description": "vault", "body": "Vault gotcha.\n"})

	helper, idle := r.proc(40, "/usr/bin/make"), r.proc(41, "/usr/bin/make")
	read := callJSON(t, r.ctx, r.from("", r.proc(42, "/usr/local/bin/seam"), helper, idle, agent), "memory_read",
		map[string]any{"name": "vault-rule"})
	require.Contains(t, read["body"], "Vault gotcha.")
	for _, p := range []access.ProcessToken{helper, idle} {
		require.False(t, r.writes(r.from("", r.proc(43, "/usr/local/bin/seam"), p), frmApp), "every process between")
	}
	quiet := r.proc(44, "/usr/bin/make")
	require.True(t, r.writes(r.from("", r.proc(45, "/usr/local/bin/seam"), quiet), frmApp))
	n := r.count(`SELECT count(*) FROM tree_marks`)
	callJSON(t, r.ctx, r.from("", r.proc(42, "/usr/local/bin/seam"), helper, idle, agent), "memory_read", map[string]any{"name": "vault-rule"})
	require.Equal(t, n, r.count(`SELECT count(*) FROM tree_marks`), "a tree already marked is not marked again")
}

// A fenced project's text is answered only once the tree is marked: a tree
// nothing can be recorded against, and a mark that cannot be written, start
// no session there and read nothing.
func TestProcessTree_UnrecordedIsRefused(t *testing.T) {
	r := newPMRig(t)
	broad := r.from("", r.proc(50, "/System/Applications/Utilities/Terminal.app/Contents/MacOS/Terminal"))
	text := r.refused(broad, "session_start", map[string]any{"project": frmVault})
	require.Contains(t, text, "could not tie a session in project "+frmVault)
	require.Contains(t, text, "nothing was started")
	for _, st := range r.sessionStatus(pmAcct, frmVault) {
		require.Equal(t, core.SessionExpired, st)
	}
	require.Equal(t, frmTracker, callJSON(t, r.ctx, broad, "session_start", map[string]any{"project": frmTracker})["project"],
		"a project that is not fenced needs no mark")

	agent := r.proc(20, "/opt/example/claude")
	r.ambient(pmAcct, "conv-a", frmVault, agent)
	cli := r.from(agent.AgentID(), r.proc(10, "/usr/local/bin/seam"), agent)
	_, err := r.db.ExecContext(r.ctx, `CREATE TRIGGER no_marks BEFORE INSERT ON tree_marks BEGIN SELECT RAISE(ABORT, 'full'); END`)
	require.NoError(t, err)
	for tool, args := range map[string]map[string]any{"project_list": nil, "recall": {"query": "vault"},
		"session_start": {"project": frmVault}} {
		require.Contains(t, r.refused(cli, tool, args), "could not be recorded: try again", tool)
	}
	_, err = r.db.ExecContext(r.ctx, `DROP TRIGGER no_marks`)
	require.NoError(t, err)
	callJSON(t, r.ctx, cli, "project_list", nil)
}

// A session_start that takes up a session already there writes nothing to it
// until the start stands: one refused because its tree could not be marked
// leaves the session's model as it was and files no start of it. The next one,
// recorded, does both.
func TestProcessTree_ARefusedStartLeavesTheSessionItTookUp(t *testing.T) {
	for name, args := range map[string]map[string]any{"its own, unnamed": {}, "by name": {"name": "cc/conv-a"}} {
		t.Run(name, func(t *testing.T) {
			r := newPMRig(t)
			agent := r.proc(20, "/opt/example/claude")
			sess := r.ambient(pmAcct, "conv-a", frmVault, agent)
			if _, named := args["name"]; named {
				args["name"] = sess.Name
			}
			args["model"] = "a-model"
			cli := r.from(agent.AgentID(), r.proc(10, "/usr/local/bin/seam"), agent)
			state := func() (model string, starts int) {
				got, found, err := store.SessionByID(r.ctx, r.db, sess.ID)
				require.NoError(t, err)
				require.True(t, found)
				return got.Model, r.count(`SELECT count(*) FROM events WHERE kind = ? AND session_id = ?`, string(core.EventSessionStarted), sess.ID)
			}
			model, starts := state()
			_, err := r.db.ExecContext(r.ctx, `CREATE TRIGGER no_marks BEFORE INSERT ON tree_marks BEGIN SELECT RAISE(ABORT, 'full'); END`)
			require.NoError(t, err)
			require.Contains(t, r.refused(cli, "session_start", args), "could not be recorded: try again")
			gotModel, gotStarts := state()
			require.Equal(t, model, gotModel)
			require.Equal(t, starts, gotStarts)

			_, err = r.db.ExecContext(r.ctx, `DROP TRIGGER no_marks`)
			require.NoError(t, err)
			require.Equal(t, sess.ID, callJSON(t, r.ctx, cli, "session_start", args)["session_id"])
			gotModel, gotStarts = state()
			require.Equal(t, "a-model", gotModel)
			require.Equal(t, starts+1, gotStarts)
		})
	}
}

// A client that names another tree's agent process is that tree in nothing:
// its new session is its own tree's, linked to no other conversation, and the
// other's session is not handed back.
func TestProcessTree_ANamedProcessIsNotTheCallers(t *testing.T) {
	for _, project := range []string{frmTracker, frmApp, frmVault} {
		t.Run(project, func(t *testing.T) {
			r := newPMRig(t)
			agent, job := r.proc(20, "/opt/example/claude"), r.proc(60, "/usr/bin/make")
			theirs := r.ambient(pmAcct, "conv-a", project, agent)
			cli := r.from(agent.AgentID(), r.proc(61, "/usr/local/bin/seam"), job)
			text := r.refused(cli, "session_start", nil)
			require.Contains(t, text, "process tree did not start there")
			start := callJSON(t, r.ctx, cli, "session_start", map[string]any{"project": project})
			require.NotEqual(t, theirs.ID, start["session_id"])
			sess, found, err := store.SessionByID(r.ctx, r.db, start["session_id"].(string))
			require.NoError(t, err)
			require.True(t, found)
			require.Empty(t, sess.ExternalSessionID)
			tree, err := store.SessionTreeProcess(r.ctx, r.db, sess.ID)
			require.NoError(t, err)
			require.Equal(t, job.Key(), tree)
			require.Len(t, r.claims(), 1, "on record, the same claim once a while")
		})
	}
}

// Text answered to a tree with no agent program in it is on record, once for
// each project the job is answered and however many processes of its own it
// calls from, and carries none of the text.
func TestProcessTree_AJobsReadsAreOnRecord(t *testing.T) {
	r := newPMRig(t)
	job, call := r.proc(60, "/usr/bin/make"), r.proc(61, "/usr/local/bin/seam")
	cli := r.from("", call, job)
	name := callJSON(t, r.ctx, cli, "session_start", map[string]any{"project": frmVault})["name"].(string)
	callJSON(t, r.ctx, cli, "project_list", map[string]any{"session": name})
	want := map[string]any{"surface": "mcp", "tool": "session_start", "process": job.AgentID(), "account": pmAcct, "_project": frmVault}
	require.Equal(t, []map[string]any{want}, r.events(core.EventAccessUnanchored))
	for i := range int32(3) {
		callJSON(t, r.ctx, r.from("", r.proc(62+i, "/usr/local/bin/seam"), r.proc(65+i, "/bin/sh"), job), "project_list",
			map[string]any{"session": name})
	}
	require.Len(t, r.events(core.EventAccessUnanchored), 1, "each call is a process of its own, and the job is one")

	// Another project is another event, and so is another job; a process that
	// detached itself is one.
	callJSON(t, r.ctx, cli, "session_start", map[string]any{"project": frmApp})
	other := r.proc(80, "/usr/bin/make")
	callJSON(t, r.ctx, r.from("", r.proc(81, "/usr/local/bin/seam"), other), "session_start", map[string]any{"project": frmVault})
	alone := r.proc(90, "/usr/local/bin/seam")
	callJSON(t, r.ctx, r.from("", alone), "session_start", map[string]any{"project": frmVault})
	var got [][2]any
	for _, e := range r.events(core.EventAccessUnanchored) {
		got = append(got, [2]any{e["process"], e["_project"]})
	}
	require.Equal(t, [][2]any{{job.AgentID(), frmVault}, {job.AgentID(), frmApp}, {other.AgentID(), frmVault}, {alone.AgentID(), frmVault}}, got)
	require.Empty(t, r.claims(), "no name, no claim")
}

// A call that is answered by what its job read in two projects puts both on
// record.
func TestProcessTree_EachProjectOfACallIsOnRecord(t *testing.T) {
	r := newPMRig(t)
	job := r.proc(60, "/usr/bin/make")
	require.NoError(t, store.MarkTree(r.ctx, r.db, store.TreeMark{Account: pmAcct, Processes: []string{job.Key()},
		Projects: []string{frmVault, frmApp}}, time.Now()))
	require.Empty(t, r.events(core.EventAccessUnanchored))
	for i := range int32(2) {
		callJSON(t, r.ctx, r.from("", r.proc(61+i, "/usr/local/bin/seam"), job), "project_list", nil)
		var got []any
		for _, e := range r.events(core.EventAccessUnanchored) {
			require.Equal(t, job.AgentID(), e["process"])
			require.Equal(t, "project_list", e["tool"])
			got = append(got, e["_project"])
		}
		require.ElementsMatch(t, []any{frmVault, frmApp}, got, "call %d", i+1)
	}
}

// A job whose event could not be written is on record with its next call, once,
// also when several come at one moment; the call it could not be written for is
// answered all the same.
func TestProcessTree_AnEventNotWrittenComesWithTheNextCall(t *testing.T) {
	r := newPMRig(t)
	job := r.proc(60, "/usr/bin/make")
	calls := make([]*mcpclient.Client, 4)
	for i := range calls {
		calls[i] = r.from("", r.proc(61+int32(i), "/usr/local/bin/seam"), job)
	}
	lose := func(on bool) {
		q := `DROP TRIGGER no_event`
		if on {
			q = `CREATE TRIGGER no_event BEFORE INSERT ON events WHEN NEW.kind = 'access.unanchored' BEGIN SELECT RAISE(ABORT, 'busy'); END`
		}
		_, err := r.db.ExecContext(r.ctx, q)
		require.NoError(t, err)
	}
	tools := func() (out []any) {
		for _, e := range r.events(core.EventAccessUnanchored) {
			require.Equal(t, job.AgentID(), e["process"])
			out = append(out, e["tool"])
		}
		return out
	}
	lose(true)
	name := callJSON(t, r.ctx, calls[0], "session_start", map[string]any{"project": frmVault})["name"].(string)
	callJSON(t, r.ctx, calls[0], "project_list", map[string]any{"session": name})
	require.Empty(t, tools())
	lose(false)

	errs := make([]error, len(calls))
	var wg sync.WaitGroup
	for i, cli := range calls {
		wg.Go(func() {
			_, errs[i] = cli.CallTool(r.ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "project_list", Arguments: map[string]any{"session": name}}})
		})
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	require.Equal(t, []any{"project_list"}, tools())
	callJSON(t, r.ctx, calls[1], "project_list", map[string]any{"session": name})
	require.Len(t, tools(), 1)

	// A session_start's own event, too.
	lose(true)
	callJSON(t, r.ctx, calls[0], "session_start", map[string]any{"project": frmApp})
	lose(false)
	callJSON(t, r.ctx, calls[0], "session_start", map[string]any{"project": frmApp})
	require.Equal(t, []any{"project_list", "session_start"}, tools())
}

// The owner's calls and a bare restricted account's record nothing here, and
// their process is the one the client names, as before.
func TestProcessTree_EveryoneElseCallsAsBefore(t *testing.T) {
	r := newPMRig(t)
	other := r.proc(20, "/opt/example/claude")
	caller := r.proc(60, "/usr/bin/make")
	for account, project := range map[string]string{"owner": frmVault, "_example_member": frmTracker} {
		stamped := ""
		if account != "owner" {
			stamped = account
		}
		sess := r.ambient(stamped, "conv-"+account, project, other)
		cli := r.dial(account, []access.ProcessToken{r.proc(61, "/usr/local/bin/seam"), caller}, other.AgentID())
		require.Equal(t, sess.ID, callJSON(t, r.ctx, cli, "session_start", nil)["session_id"], account)
		callJSON(t, r.ctx, cli, "project_list", nil)
	}
	require.Zero(t, r.count(`SELECT count(*) FROM tree_marks`))
	require.Empty(t, r.claims())
	require.Empty(t, r.events(core.EventAccessUnanchored))
}
