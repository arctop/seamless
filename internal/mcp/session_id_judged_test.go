package mcp_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
)

// session_id= names the session a call acts as, like session=, and outranks it.
// A family-shaped account's call is held to its own process tree by either: one
// that names a session its tree did not start is refused before its handler
// runs, writes nothing and uses up nothing that waits for that session.

const sjRefusal = ": account _example_agent: this call is bound to a session in project %s that this agent's own " +
	"process tree did not start there, so what it reads would not count against where it writes -- start this " +
	"agent's own session there with session_start (no name), or work in the projects its sessions are in"

// sjRig is the family rig with the board and the repo locks on: the
// recipient, whose session the calls name, a sender beside it in its project,
// another agent's tree whose label does not hold that project, and a tree with
// no session. newSJOwnerRig builds it for the owner's side.
type sjRig struct {
	*frmRig
	project string
	// The projects of what the calls name: listed is one a lock and a
	// declaration list, tasks holds the task a call acts on, submits the one a
	// change is submitted for, and entries the ones the recipient's own
	// submissions are for.
	listed, tasks, submits, entries string
	recipient                       core.Session
	own, sender                     *mcpclient.Client
	callers                         map[string]*mcpclient.Client
	otherID                         string // the other tree's own session
	lock                            string // a repository's lock all of them may reach
}

const (
	sjBare  = "a tree with no session"
	sjOther = "another session's tree"
)

func sjProc(pid int32) access.ProcessToken {
	return access.ProcessToken{PID: pid, Version: uint64(pid) * 10, Boot: frmBoot}
}

// agent is a session of the account in project and its agent's connection.
func (r *sjRig) agent(ext, project string, p access.ProcessToken) (core.Session, *mcpclient.Client) {
	r.t.Helper()
	return r.ambient("_example_agent", ext, project, p),
		r.dial("_example_agent", []access.ProcessToken{sjProc(p.PID + 1), p}, p.AgentID())
}

func newSJRig(t *testing.T, project string) *sjRig {
	t.Helper()
	r := &sjRig{frmRig: newFRMRig(t, true), project: project,
		listed: frmApp, tasks: project, submits: frmTracker, entries: frmTracker}
	require.NoError(t, store.SetFeaturesConfig(r.ctx, r.db,
		config.Features{FamilyFences: true, MessageBoard: true, RepoLocks: true}))
	// A plain member's label is the family's, so the tree that lacks it works
	// outside the family; the one that lacks a compartment's works beside it.
	elsewhere := frmTracker
	if project == frmVault {
		elsewhere = frmApp
	}
	var other core.Session
	r.callers = map[string]*mcpclient.Client{}
	r.recipient, r.own = r.agent("recipient", project, sjProc(20))
	_, r.sender = r.agent("sender", project, sjProc(30))
	other, r.callers[sjOther] = r.agent("other", elsewhere, sjProc(40))
	r.otherID = other.ID
	r.callers[sjBare] = r.dial("_example_agent", []access.ProcessToken{sjProc(50)}, "")
	r.declare(frmApp, frmWeb)
	r.heartbeatsDue()
	r.recipient = r.session(r.recipient.ID)
	return r
}

// heartbeatsDue makes every session's heartbeat a minute old, so that one more
// is written when it comes: a heartbeat that did not move then says none came.
func (r *sjRig) heartbeatsDue() {
	r.t.Helper()
	_, err := r.db.ExecContext(r.ctx, `UPDATE sessions SET updated_at = ?`, core.FormatTime(time.Now().UTC().Add(-time.Minute)))
	require.NoError(r.t, err)
}

// declare declares the rig's lock, listing projects.
func (r *sjRig) declare(projects ...string) {
	r.t.Helper()
	origin := core.RepoLockAlias{Kind: core.RepoLockAliasOrigin, Alias: "example.com/co/app"}
	l, err := store.DeclareRepoLock(r.ctx, r.db, store.RepoLockDeclaration{Name: "main", Aliases: []core.RepoLockAlias{origin},
		Projects: projects, State: core.RepoLockActive, RecordAliases: true}, time.Now().UTC())
	require.NoError(r.t, err)
	r.lock = l.Lock.ID
}

// task is an open task in project, held by the recipient when claimed is set.
func (r *sjRig) task(project string, claimed bool) string {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC()
	require.NoError(r.t, store.CreateTask(r.ctx, r.db, core.Task{ID: id, Title: "step", Status: core.TaskOpen,
		ProjectSlug: project, CreatedAt: now, UpdatedAt: now}))
	if claimed {
		_, err = store.ClaimTask(r.ctx, r.db, id, r.recipient.ID, time.Hour, now)
		require.NoError(r.t, err)
	}
	return id
}

// land is the recipient's own locks_land call on the rig's lock.
func (r *sjRig) land(args map[string]any) map[string]any {
	r.t.Helper()
	args["id"] = r.lock
	return callJSON(r.t, r.ctx, r.own, "locks_land", args)
}

// submission is what submits a change, for a new task in project.
func (r *sjRig) submission(project string) map[string]any {
	task := r.task(project, false)
	return map[string]any{"action": "submit", "ref": "refs/heads/land/" + task, "task": task,
		"tip": strings.Repeat("a", 40), "base": strings.Repeat("b", 40)}
}

// hold has the recipient take the rig's lock.
func (r *sjRig) hold() {
	r.t.Helper()
	require.Equal(r.t, true, callJSON(r.t, r.ctx, r.own, "locks_acquire", map[string]any{"id": r.lock})["acquired"])
}

// sjCall is one way a tool acts as the session its session_id= names: args
// sets up the state it needs and answers the rest of its arguments.
type sjCall struct {
	name, tool string
	args       func(r *sjRig) map[string]any
}

// sjCalls is every tool that takes session_id=, each way it acts.
func sjCalls() []sjCall {
	entry := func(r *sjRig) string {
		e, _ := r.land(r.submission(r.entries))["entry"].(map[string]any)
		id, _ := e["id"].(string)
		require.NotEmpty(r.t, id)
		return id
	}
	onLock := func(args map[string]any, setup ...func(r *sjRig)) func(r *sjRig) map[string]any {
		return func(r *sjRig) map[string]any {
			for _, f := range setup {
				f(r)
			}
			out := map[string]any{"id": r.lock}
			for k, v := range args {
				out[k] = v
			}
			return out
		}
	}
	return []sjCall{
		{"session_update", "session_update", func(*sjRig) map[string]any { return map[string]any{"findings": "not its own"} }},
		{"session_update verdict", "session_update", func(*sjRig) map[string]any { return map[string]any{"verdict": "bad"} }},
		{"session_end", "session_end", func(*sjRig) map[string]any { return map[string]any{"findings": "not its own"} }},
		{"tasks_claim", "tasks_claim", func(r *sjRig) map[string]any { return map[string]any{"id": r.task(r.tasks, false)} }},
		{"tasks_update", "tasks_update", func(r *sjRig) map[string]any {
			return map[string]any{"id": r.task(r.tasks, true), "body": "rewritten"}
		}},
		{"tasks_release", "tasks_release", func(r *sjRig) map[string]any { return map[string]any{"id": r.task(r.tasks, true)} }},
		{"locks_declare", "locks_declare", func(r *sjRig) map[string]any {
			return map[string]any{"kind": "host", "name": "build", "projects": []any{r.listed}}
		}},
		{"locks_acquire", "locks_acquire", onLock(nil)},
		{"locks_release", "locks_release", onLock(nil, (*sjRig).hold)},
		{"locks_land submit", "locks_land", func(r *sjRig) map[string]any {
			args := r.submission(r.submits)
			args["id"] = r.lock
			return args
		}},
		{"locks_land withdraw", "locks_land", func(r *sjRig) map[string]any {
			return map[string]any{"action": "withdraw", "entry": entry(r)}
		}},
		{"locks_land take", "locks_land", onLock(map[string]any{"action": "take"}, func(r *sjRig) { entry(r); r.hold() })},
		{"locks_land settle", "locks_land", func(r *sjRig) map[string]any {
			id := entry(r)
			r.hold()
			r.land(map[string]any{"action": "take"})
			return map[string]any{"action": "settle", "entries": []any{id}, "outcome": "requeue"}
		}},
	}
}

// wait leaves a claim notice and a board message waiting for the recipient.
func (r *sjRig) wait() {
	r.t.Helper()
	rnClaimLost(r.t, r, r.recipient)
	bddPost(r.t, r.ctx, r.sender, r.recipient.ID, "for the recipient alone")
}

// rows is what query answers, a line per row.
func (r *sjRig) rows(query string) []string {
	r.t.Helper()
	rows, err := r.db.QueryContext(r.ctx, query)
	require.NoError(r.t, err)
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	require.NoError(r.t, err)
	var out []string
	for rows.Next() {
		vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(r.t, rows.Scan(ptrs...))
		out = append(out, strings.TrimSpace(fmt.Sprintln(vals...)))
	}
	require.NoError(r.t, rows.Err())
	slices.Sort(out)
	return out
}

// state is every row of the database but the event log, the search index's own
// tables and the sessions other than the recipient's: a call's event and its
// caller's own heartbeat are the caller's, whatever the call was refused for.
func (r *sjRig) state() map[string][]string {
	r.t.Helper()
	out := map[string][]string{}
	for _, table := range r.rows(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`) {
		if table == "events" || strings.Contains(table, "fts") {
			continue
		}
		where := ""
		if table == "sessions" {
			where = " WHERE id = '" + r.recipient.ID + "'"
		}
		out[table] = r.rows(`SELECT * FROM "` + table + `"` + where)
	}
	require.Len(r.t, out["sessions"], 1)
	require.NotEmpty(r.t, out["board_messages"])
	return out
}

// Each tool, from a tree with no session and from another session's: refused
// in the words session= is refused in, with nothing written, nothing handed
// out and nothing used up.
func TestSessionID_AnotherTreesSessionIsRefused(t *testing.T) {
	for _, project := range []string{frmWeb, frmVault} {
		for _, from := range []string{sjBare, sjOther} {
			for _, c := range sjCalls() {
				t.Run(project+"/"+from+"/"+c.name, func(t *testing.T) {
					r := newSJRig(t, project)
					args := c.args(r)
					r.wait()
					before := r.state()

					args["session_id"] = r.recipient.ID
					res := clNoticeCall(t, r.ctx, r.callers[from], c.tool, args)
					require.True(t, res.IsError, "%s acted as another tree's session: %s", c.tool, resultText(t, res))
					require.Equal(t, c.tool+fmt.Sprintf(sjRefusal, project), resultText(t, res))
					require.Empty(t, clNoticeTexts(res), "the refusal alone")
					require.Equal(t, before, r.state(), "nothing is written")

					delete(args, "session_id")
					args["session"] = r.recipient.ID
					handle := clNoticeCall(t, r.ctx, r.callers[from], c.tool, args)
					require.Equal(t, resultText(t, handle), resultText(t, res), "the handle's own words")

					rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, r.own, "project_list", nil)), rnClaim, rnBoard)
				})
			}
		}
	}
}

// session_id= is judged beside whatever else binds the call: a good handle or
// a good session_start does not carry a call that acts as another session, and
// a good session_id= does not carry a bad handle.
func TestSessionID_IsJudgedBesideTheBinding(t *testing.T) {
	for _, tc := range []struct {
		name string
		args func(r *sjRig) map[string]any
	}{
		{"its own session=", func(r *sjRig) map[string]any {
			return map[string]any{"session": r.otherID, "session_id": r.recipient.ID}
		}},
		{"its own session_start", func(r *sjRig) map[string]any {
			callJSON(r.t, r.ctx, r.callers[sjOther], "session_start", map[string]any{"project": frmApp})
			return map[string]any{"session_id": r.recipient.ID}
		}},
		{"a session= that is not its own", func(r *sjRig) map[string]any {
			return map[string]any{"session": r.recipient.ID, "session_id": r.otherID}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSJRig(t, frmVault)
			args := tc.args(r)
			r.wait()
			args["findings"] = "not its own"
			res := clNoticeCall(t, r.ctx, r.callers[sjOther], "session_update", args)
			require.True(t, res.IsError)
			require.Equal(t, "session_update"+fmt.Sprintf(sjRefusal, frmVault), resultText(t, res))
			require.Empty(t, clNoticeTexts(res))
			rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, r.own, "project_list", nil)), rnClaim, rnBoard)
		})
	}
}

// One check, so one verdict: whichever project the caller's own session is in,
// session_id= is answered as session= is, in the same words. The check is the
// label's: a tree with a session in one plain member passes for one in another,
// by either argument.
func TestSessionID_SameVerdictAsTheHandle(t *testing.T) {
	projects := []string{frmApp, frmWeb, frmVault, frmTracker}
	refused := 0
	for _, home := range projects {
		for _, target := range projects {
			r := newSJRig(t, target)
			_, cli := r.agent("caller", home, sjProc(70))
			call := func(arg string) string {
				_, text := callErr(t, r.ctx, cli, "session_update", map[string]any{"findings": "noted", arg: r.recipient.ID})
				return text
			}
			byID := call("session_id")
			require.Equal(t, call("session"), byID, "from %s, naming a session in %s", home, target)
			if strings.Contains(byID, "process tree did not start there") {
				refused++
			}
		}
	}
	// The compartment from each project outside it, and the two plain members
	// from outside the family.
	require.Equal(t, 5, refused)
}

// A session's own calls that name it are what they were: accepted, credited to
// it, and carrying what waits for it.
func TestSessionID_TheSessionsOwnCalls(t *testing.T) {
	for _, project := range []string{frmWeb, frmVault} {
		for _, c := range sjCalls() {
			t.Run(project+"/"+c.name, func(t *testing.T) {
				r := newSJRig(t, project)
				args := c.args(r)
				r.wait()
				args["session_id"] = r.recipient.ID
				res := clNoticeCall(t, r.ctx, r.own, c.tool, args)
				require.False(t, res.IsError, resultText(t, res))
				want := []string{rnClaim, rnBoard}
				if c.tool == "session_end" {
					want = want[:1] // what the board held for it expired with it
				}
				rnStarts(t, clNoticeTexts(res), want...)
			})
		}
	}
}

// A job with no hook starts its session itself and names it from connections
// that are bound to nothing: `seam lock run` with no agent above it, and the
// `seam lock take` and `settle` inside it, name the run's own session so. The
// session is the job's tree's, so they act as it still; another job's tree does
// not.
func TestSessionID_AHooklessJobNamesItsOwnSession(t *testing.T) {
	r := newSJRig(t, frmVault)
	job, run := sjProc(80), sjProc(81)
	first := r.dial("_example_agent", []access.ProcessToken{run, job}, job.AgentID())
	id, _ := callJSON(t, r.ctx, first, "session_start", map[string]any{"project": frmVault})["session_id"].(string)
	require.NotEmpty(t, id)

	again := r.dial("_example_agent", []access.ProcessToken{run, job}, job.AgentID())
	inside := r.dial("_example_agent", []access.ProcessToken{sjProc(82), run, job}, run.AgentID())
	other := r.dial("_example_agent", []access.ProcessToken{sjProc(91), sjProc(90)}, sjProc(90).AgentID())
	entry := func(out map[string]any) any { return out["entry"].(map[string]any)["id"] }
	queued := entry(r.land(r.submission(r.entries)))
	as := func(args map[string]any) map[string]any {
		args["id"], args["session_id"] = r.lock, id
		return args
	}
	for _, step := range []struct {
		cli  *mcpclient.Client
		tool string
		args func() map[string]any
	}{
		{again, "locks_acquire", func() map[string]any { return map[string]any{} }},
		{again, "locks_acquire", func() map[string]any { return map[string]any{"lease_seconds": 600} }},
		{inside, "locks_land", func() map[string]any { return map[string]any{"action": "take"} }},
		{inside, "locks_land", func() map[string]any {
			return map[string]any{"action": "settle", "entries": []any{queued}, "outcome": "requeue"}
		}},
		{again, "locks_release", func() map[string]any { return map[string]any{} }},
	} {
		require.Equal(t, step.tool+fmt.Sprintf(sjRefusal, frmVault), r.refused(other, step.tool, as(step.args())))
		callJSON(t, r.ctx, step.cli, step.tool, as(step.args()))
	}
}

// Every tool that takes session_id= is in sjCalls, so one added later is held
// to these tests too.
func TestSessionID_EveryToolThatTakesIt(t *testing.T) {
	var takes, tried []string
	for _, tool := range mcpserver.Catalog() {
		if _, ok := tool.InputSchema.Properties["session_id"]; ok {
			takes = append(takes, tool.Name)
		}
	}
	for _, c := range sjCalls() {
		tried = append(tried, c.tool)
	}
	slices.Sort(takes)
	slices.Sort(tried)
	require.Equal(t, takes, slices.Compact(tried))
}

// An account with no family shape carries no label, so nothing judges its
// calls so: two of its agents name each other's session as they always could.
func TestSessionID_AnAccountWithNoFamilyShapeIsAsBefore(t *testing.T) {
	r := newFRMRigEntries(t, true, false, []config.RestrictedAccount{{Account: "_example_agent", Only: []string{frmTracker}}})
	named := r.ambient("_example_agent", "named", frmTracker, sjProc(20))
	cli := r.dial("_example_agent", []access.ProcessToken{sjProc(50)}, "")
	callJSON(t, r.ctx, cli, "session_update", map[string]any{"session_id": named.ID, "findings": "from beside it"})
	got, _, err := store.SessionByID(r.ctx, r.db, named.ID)
	require.NoError(t, err)
	require.Equal(t, "from beside it", got.Findings)
}

// A session that cannot be read is not judged, so the call is refused as the
// daemon's own fault, and may be asked again.
func TestSessionID_AFaultRefuses(t *testing.T) {
	r := newSJRig(t, frmVault)
	_, err := r.db.ExecContext(r.ctx, `ALTER TABLE sessions RENAME TO sessions_away`)
	require.NoError(t, err)
	res := clNoticeCall(t, r.ctx, r.callers[sjBare], "locks_acquire", map[string]any{"id": r.lock, "session_id": r.recipient.ID})
	require.True(t, res.IsError)
	require.NotNil(t, res.Meta, resultText(t, res))
	require.Equal(t, true, res.Meta.AdditionalFields[mcpserver.RetryableMetaKey], resultText(t, res))
}
