package mcp_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// With access requests on, an agent whose conversation is identified acts as a
// session outside its home only where the home may read and write, whether it
// names that session with session= or with session_id=. A call refused for it
// writes nothing and uses up nothing that waits for the session it named.

const (
	soCallerProc    = "7171.1"
	soRecipientProc = "7171.2"
	soSenderProc    = "7171.3"
	soOther         = "another conversation"
)

// newSJOwnerRig is sjRig on the owner's side, access requests on and no
// peer_auth: the caller is a conversation at home in home, and the recipient's
// session works in project. The tasks the calls name are the caller's own to
// write, so the session is all that can refuse them.
func newSJOwnerRig(t *testing.T, home, project string) (*sjRig, *grantRig) {
	t.Helper()
	g := newGrantRig(t, true)
	g.cfg.LocalHost = "laptop"
	g.url = g.restart(t)
	r := &sjRig{frmRig: &frmRig{t: t, ctx: context.Background(), db: g.db}, project: project,
		listed: gOps, tasks: home, submits: home, entries: project}
	id := seedAgentAmbient(t, r.ctx, r.db, "cc/recipient", project, "/work/"+project, soRecipientProc)
	seedAgentAmbient(t, r.ctx, r.db, "cc/sender", project, "/work/"+project, soSenderProc)
	r.otherID = seedAgentAmbient(t, r.ctx, r.db, "cc/caller", home, "/work/"+home, soCallerProc)
	_, err := r.db.ExecContext(r.ctx, `UPDATE sessions SET host = 'laptop' WHERE ambient`)
	require.NoError(t, err)
	r.heartbeatsDue()
	r.recipient = r.session(id)
	r.own, r.sender = dialAgent(t, r.ctx, g.url, soRecipientProc), dialAgent(t, r.ctx, g.url, soSenderProc)
	r.callers = map[string]*mcpclient.Client{soOther: dialAgent(t, r.ctx, g.url, soCallerProc)}
	r.declare(gOps, gHR)
	return r, g
}

// soGlobalTask is an open task in the global scope.
func soGlobalTask(t *testing.T, db *sql.DB) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.CreateTask(context.Background(), db, core.Task{ID: id, Title: "step", Status: core.TaskOpen,
		CreatedAt: now, UpdatedAt: now}))
	return id
}

func (r *sjRig) session(id string) core.Session {
	r.t.Helper()
	sess, found, err := store.SessionByID(r.ctx, r.db, id)
	require.NoError(r.t, err)
	require.True(r.t, found)
	return sess
}

// soRefusal is what a call that would act as cc/recipient, in project, from
// cc/caller, at home in home, is refused with when it used session_id=, up to
// how to ask for project.
func soRefusal(tool, home, project, why string) string {
	return fmt.Sprintf("%s: session cc/recipient works in project %s, and this conversation works in project %s: %s, so it "+
		"may not act as that session\nRemedy: leave session= and session_id= off to act as your own session cc/caller in "+
		"project %s", tool, project, home, why, home)
}

// soHandleWords is refusal, of a call that used session_id=, as a call that
// used session= alone is refused: the remedy names what the call used.
func soHandleWords(refusal string) string {
	return strings.Replace(refusal, "leave session= and session_id= off", "leave session= off", 1)
}

// Each tool, naming a session in a confidential project and in a sealed one
// from an open home, and one from a confidential home: refused in the words
// session= is refused in, but for the arguments the remedy says to leave off
// (either alone would still name a session), with nothing written, nothing
// handed out and nothing used up.
func TestSessionID_AnotherConversationsSessionIsRefused(t *testing.T) {
	for _, at := range []struct{ home, project, level string }{
		{gOps, gFin, "confidential"},
		{gOps, gVault, "sealed"},
		{gLegal, gFin, "confidential"},
	} {
		for _, c := range sjCalls() {
			t.Run(at.home+"/"+at.project+"/"+c.name, func(t *testing.T) {
				r, _ := newSJOwnerRig(t, at.home, at.project)
				args := c.args(r)
				r.wait()
				before := r.state()

				args["session_id"] = r.recipient.ID
				res := clNoticeCall(t, r.ctx, r.callers[soOther], c.tool, args)
				require.True(t, res.IsError, "%s acted as another conversation's session: %s", c.tool, resultText(t, res))
				require.True(t, strings.HasPrefix(resultText(t, res), soRefusal(c.tool, at.home, at.project,
					at.project+" is "+at.level+", and only a conversation working in it reads it")), resultText(t, res))
				require.Empty(t, clNoticeTexts(res), "the refusal alone")
				require.Equal(t, before, r.state(), "nothing is written")

				delete(args, "session_id")
				args["session"] = r.recipient.ID
				handle := clNoticeCall(t, r.ctx, r.callers[soOther], c.tool, args)
				require.Equal(t, resultText(t, handle), soHandleWords(resultText(t, res)), "the handle's own words")
				require.NotEqual(t, resultText(t, handle), resultText(t, res), "but for the argument to leave off")

				rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, r.own, "project_list", nil)), rnClaim, rnBoard)
			})
		}
	}
}

// One rule, so one verdict: from every home to every session, session_id= is
// answered as session= is, in the same words.
func TestSessionID_SameVerdictAsTheHandleFromEveryHome(t *testing.T) {
	projects := []string{gOps, gHR, gFin, gLegal, gVault}
	refused := map[string][]string{}
	for _, home := range projects {
		for _, target := range projects {
			r, _ := newSJOwnerRig(t, home, target)
			call := func(arg string) string {
				_, text := callErr(t, r.ctx, r.callers[soOther], "session_update", map[string]any{"findings": "noted", arg: r.recipient.ID})
				return text
			}
			byID := call("session_id")
			require.Equal(t, call("session"), soHandleWords(byID), "from %s, naming a session in %s", home, target)
			if strings.Contains(byID, "so it may not act as that session") {
				refused[home] = append(refused[home], target)
			}
		}
	}
	// An open home writes into every open project; a fenced one keeps what it
	// holds to itself.
	require.Equal(t, map[string][]string{
		gOps:   {gFin, gLegal, gVault},
		gHR:    {gFin, gLegal, gVault},
		gFin:   {gOps, gHR, gLegal, gVault},
		gLegal: {gOps, gHR, gFin, gVault},
		gVault: {gOps, gHR, gFin, gLegal},
	}, refused)
}

// session_id= is judged beside whatever else binds the call: a good handle or
// a good session_start does not carry a call that acts as a session elsewhere,
// and a good session_id= does not carry a bad handle.
func TestSessionID_IsJudgedBesideTheConversationsBinding(t *testing.T) {
	for _, tc := range []struct {
		name string
		args func(r *sjRig) map[string]any
	}{
		{"its own session=", func(r *sjRig) map[string]any {
			return map[string]any{"session": r.otherID, "session_id": r.recipient.ID}
		}},
		{"its own session_start", func(r *sjRig) map[string]any {
			callJSON(r.t, r.ctx, r.callers[soOther], "session_start", map[string]any{"project": gHR})
			return map[string]any{"session_id": r.recipient.ID}
		}},
		{"a session= that is not its own", func(r *sjRig) map[string]any {
			return map[string]any{"session": r.recipient.ID, "session_id": r.otherID}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := newSJOwnerRig(t, gOps, gFin)
			args := tc.args(r)
			r.wait()
			args["findings"] = "not its own"
			res := clNoticeCall(t, r.ctx, r.callers[soOther], "session_update", args)
			require.True(t, res.IsError)
			require.True(t, strings.HasPrefix(resultText(t, res), soRefusal("session_update", gOps, gFin,
				gFin+" is confidential, and only a conversation working in it reads it")), resultText(t, res))
			require.Empty(t, clNoticeTexts(res))
			rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, r.own, "project_list", nil)), rnClaim, rnBoard)
		})
	}
}

// A conversation's own calls that name its own session are what they were, at
// home in an open project, a confidential one or a sealed one.
func TestSessionID_AConversationsOwnCalls(t *testing.T) {
	for _, home := range []string{gOps, gFin, gVault} {
		for _, c := range sjCalls() {
			t.Run(home+"/"+c.name, func(t *testing.T) {
				r, _ := newSJOwnerRig(t, home, home)
				args := c.args(r)
				r.wait()
				if home != gOps && c.tool == "locks_declare" {
					// A fenced home declares no lock, whichever session it acts
					// as: the registry is the global scope's.
					want := r.refused(r.own, c.tool, args)
					require.NotContains(t, want, "may not act as that session")
					args["session_id"] = r.recipient.ID
					require.Equal(t, want, r.refused(r.own, c.tool, args))
					return
				}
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

// startElsewhere has the caller start a session of its own in the rig's
// project with session_start, and makes that one the recipient. The connection
// stays bound to it until handBack.
func (r *sjRig) startElsewhere() {
	r.t.Helper()
	r.own = r.callers[soOther]
	id, _ := callJSON(r.t, r.ctx, r.own, "session_start", map[string]any{"project": r.project})["session_id"].(string)
	require.NotContains(r.t, []string{"", r.otherID, r.recipient.ID}, id)
	r.recipient, r.tasks, r.submits = r.session(id), r.project, r.project
}

// handBack hands the caller's connection back to its own session.
func (r *sjRig) handBack() {
	r.t.Helper()
	require.Equal(r.t, r.otherID, callJSON(r.t, r.ctx, r.own, "session_start", nil)["session_id"])
}

// So are those that name a session it started elsewhere with session_start,
// where its home may read and write, from the connection it has since handed
// back. What waits for that session comes with a call credited to it.
func TestSessionID_ASessionTheConversationStartedElsewhere(t *testing.T) {
	for _, c := range sjCalls() {
		t.Run(c.name, func(t *testing.T) {
			r, _ := newSJOwnerRig(t, gHR, gOps)
			r.startElsewhere()
			args := c.args(r)
			r.handBack()
			r.wait()
			args["session_id"] = r.recipient.ID
			res := clNoticeCall(t, r.ctx, r.own, c.tool, args)
			require.False(t, res.IsError, resultText(t, res))
			var want []string
			switch c.tool {
			case "session_update":
				want = []string{rnClaim, rnBoard}
			case "session_end":
				want = []string{rnClaim} // what the board held for it expired with it
			}
			rnStarts(t, clNoticeTexts(res), want...)
		})
	}
}

// Once the home may no longer write there -- the conversation has read a
// confidential project since -- it acts as that session by neither argument,
// though it started it.
func TestSessionID_ASessionStartedWhereTheHomeMayNoLongerWrite(t *testing.T) {
	r, g := newSJOwnerRig(t, gOps, gHR)
	r.startElsewhere()
	r.handBack()
	now := g.clock()
	a, err := store.CreateGrantRequest(r.ctx, r.db, store.GrantRequest{Project: gFin, From: gOps, Lease: time.Hour, TTL: time.Minute,
		SessionID: r.otherID, ConversationClient: "claude-code", ConversationID: "cc/caller-full"}, now)
	require.NoError(t, err)
	_, err = store.ApproveAccessGrant(r.ctx, r.db, a.ID, a.Challenge, "bearer-key", time.Hour, now)
	require.NoError(t, err)
	callJSON(t, r.ctx, r.own, "project_list", nil) // announces the grant

	for _, c := range []sjCall{
		{tool: "session_update", args: func(*sjRig) map[string]any { return map[string]any{"findings": "read the ledger"} }},
		{tool: "session_end", args: func(*sjRig) map[string]any { return map[string]any{"findings": "read the ledger"} }},
		{tool: "locks_acquire", args: func(r *sjRig) map[string]any { return map[string]any{"id": r.lock} }},
	} {
		args := c.args(r)
		args["session"] = r.recipient.ID
		handle := r.refused(r.own, c.tool, args)
		require.Contains(t, handle, "it holds content from example-finance, which may not be written into project example-hr, "+
			"so it may not act as that session")
		delete(args, "session")
		args["session_id"] = r.recipient.ID
		require.Equal(t, handle, soHandleWords(r.refused(r.own, c.tool, args)))
	}
	require.Equal(t, core.SessionActive, r.session(r.recipient.ID).Status)
}

// A grant of read and write lets the home write there, so it opens a session
// there to both arguments.
func TestSessionID_AWriteGrantOpensASessionThere(t *testing.T) {
	r, g := newSJOwnerRig(t, gLegal, gFin)
	caller := r.callers[soOther]
	for _, arg := range []string{"session", "session_id"} {
		text := r.refused(caller, "session_update", map[string]any{"findings": "noted", arg: r.recipient.ID})
		require.Contains(t, text, "so it may not act as that session")
	}
	g.approveWrite(r.refused(caller, "session_start", map[string]any{"project": gFin}))
	for _, arg := range []string{"session", "session_id"} {
		callJSON(t, r.ctx, caller, "session_update", map[string]any{"findings": "noted by " + arg, arg: r.recipient.ID})
		require.Equal(t, "noted by "+arg, r.session(r.recipient.ID).Findings)
	}
}

// Under peer_auth the conversation is the owner's agent's process tree, and the
// rule is the same. A session in a locked project is still the lock's to
// refuse, by either argument alike.
func TestSessionID_SameVerdictAsTheHandleUnderPeerAuth(t *testing.T) {
	for _, origin := range []string{"native open", "native confidential"} {
		r := newFPRig(t, origin, nil)
		for project, name := range r.sessions {
			if project == r.home {
				continue
			}
			sess, found, err := store.SessionByName(context.Background(), r.db, name)
			require.NoError(t, err)
			require.True(t, found)
			for tool, args := range map[string]map[string]any{
				"session_update": {"findings": "not its own"},
				"session_end":    {"findings": "not its own"},
				"tasks_claim":    {"id": soGlobalTask(t, r.db)},
			} {
				args["session"] = sess.ID
				handle := r.refused(r.agent, tool, args)
				require.Equal(t, project != lkFin, strings.Contains(handle, "so it may not act as that session"), handle)
				delete(args, "session")
				args["session_id"] = sess.ID
				require.Equal(t, handle, soHandleWords(r.refused(r.agent, tool, args)), "from %s, naming a session in %s", r.home, project)
			}
			after, _, err := store.SessionByID(context.Background(), r.db, sess.ID)
			require.NoError(t, err)
			require.Equal(t, core.SessionActive, after.Status)
			require.Empty(t, after.Findings)
		}
	}
}

// A client that names no agent process has no home to be judged from: it is
// held by the session it names, by either argument, as before. `seam lock run`
// with no agent above it is one, and so are the `seam lock take` and `settle`
// inside it: they name the session the run started for itself.
func TestSessionID_AClientWithNoHomeIsAsBefore(t *testing.T) {
	for _, project := range []string{gHR, gFin, gVault} {
		t.Run(project, func(t *testing.T) {
			r, g := newSJOwnerRig(t, gOps, project)
			dial := func(proc string) *mcpclient.Client { return dialAgent(t, r.ctx, g.url, proc) }
			id, _ := callJSON(t, r.ctx, dial("8181.1"), "session_start", map[string]any{"project": project})["session_id"].(string)
			require.NotEmpty(t, id)
			queued := r.land(r.submission(r.entries))["entry"].(map[string]any)["id"]
			for _, step := range []struct {
				proc, tool string
				args       map[string]any
			}{
				{"8181.1", "locks_acquire", map[string]any{}},
				{"8181.1", "locks_acquire", map[string]any{"lease_seconds": 600}},
				{"8181.2", "locks_land", map[string]any{"action": "take"}},
				{"8181.2", "locks_land", map[string]any{"action": "settle", "entries": []any{queued}, "outcome": "requeue"}},
				{"", "locks_release", map[string]any{}},
			} {
				step.args["id"], step.args["session_id"] = r.lock, id
				callJSON(t, r.ctx, dial(step.proc), step.tool, step.args)
			}
		})
	}
}

// With access requests off nothing judges a call from its conversation's home.
func TestSessionID_RequestsOffIsAsBefore(t *testing.T) {
	r, g := newSJOwnerRig(t, gOps, gFin)
	g.cfg.Grants, g.cfg.IsolationRequests = nil, false
	cli := dialAgent(t, r.ctx, g.restart(t), soCallerProc)
	task := r.task(gOps, false)
	callJSON(t, r.ctx, cli, "tasks_claim", map[string]any{"id": task, "session_id": r.recipient.ID})
	got, err := store.TaskByID(r.ctx, r.db, task)
	require.NoError(t, err)
	require.Equal(t, r.recipient.ID, got.ClaimedBy)
}

// One that names no session is still the handler's to refuse, in its words.
func TestSessionID_ThatNamesNothingIsTheHandlersToRefuse(t *testing.T) {
	r, _ := newSJOwnerRig(t, gOps, gFin)
	const none = "01JZZZZZZZZZZZZZZZZZZZZZZZ"
	require.Equal(t, `session_update: session_id "`+none+`" not found`,
		r.refused(r.callers[soOther], "session_update", map[string]any{"findings": "x", "session_id": none}))
}
