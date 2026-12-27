package mcp_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
)

// What waits for a session is handed only to a call of that session's own
// (own_session.go), in every project: a call that names no session, and one
// that names a peer's, is answered with its own result, takes nothing and
// uses nothing up, and the session's own next call still carries it all.

// osOwnStillGets requires that the recipient's own next call carries its
// claim notice and its board message.
func osOwnStillGets(t *testing.T, r *sjRig) {
	t.Helper()
	rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, r.own, "project_list", nil)), rnClaim, rnBoard)
}

// osSame requires that got is want, table by table, naming the one that is not.
func osSame(t *testing.T, want, got map[string][]string, what string) {
	t.Helper()
	for table, rows := range want {
		require.Truef(t, slices.Equal(rows, got[table]), "%s: table %s changed", what, table)
	}
}

// osNewest makes the recipient's session the most recently updated one, the
// one a guess by recency lands on.
func osNewest(t *testing.T, r *sjRig) {
	t.Helper()
	require.NoError(t, store.TouchSession(r.ctx, r.db, r.recipient.ID, time.Now().UTC().Add(time.Minute)))
}

// osCLI is the seam CLI's connection from a process of the account whose
// kernel chain is chain.
func osCLI(t *testing.T, r *sjRig, chain []access.ProcessToken) *mcpclient.Client {
	t.Helper()
	h := r.srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		v, ok := r.policy.PeerChainView(frmUIDs["_example_agent"], chain)
		require.True(t, ok)
		states, err := store.ReachProjects(req.Context(), r.db)
		require.NoError(t, err)
		h.ServeHTTP(w, req.WithContext(access.WithView(req.Context(), v.WithReachStates(states.States(r.on)))))
	}))
	t.Cleanup(ts.Close)
	return cnDial(t, r.ctx, ts.URL, mcpserver.SeamCLIClient, map[string]string{mcpserver.ClientHeader: mcpserver.SeamCLIClient})
}

// A family-shaped account, an open project several of its agents work in: a
// tree with no session, on a connection that names no agent process, is
// credited to none of them.
func TestOwnSession_NoSessionNamedTakesNothing_RestrictedOpenProject(t *testing.T) {
	r := newSJRig(t, frmTracker)
	r.wait()
	osNewest(t, r)
	before := r.state()
	res := clNoticeCall(t, r.ctx, r.callers[sjBare], "project_list", nil)
	require.False(t, res.IsError, resultText(t, res))
	require.Empty(t, clNoticeTexts(res), "nothing that waits for another tree's session")
	osSame(t, before, r.state(), "nothing used up, and no heartbeat moved")
	osOwnStillGets(t, r)
}

// The owner's side, access requests on: a client that names no agent process
// and no session, beside three conversations in one open project.
func TestOwnSession_NoSessionNamedTakesNothing_OwnerOpenProject(t *testing.T) {
	r, g := newSJOwnerRig(t, gOps, gOps)
	r.wait()
	osNewest(t, r)
	before := r.unspent()
	res := clNoticeCall(t, r.ctx, dialAgent(t, r.ctx, g.url, ""), "project_list", nil)
	require.False(t, res.IsError, resultText(t, res))
	require.Empty(t, clNoticeTexts(res), "nothing that waits for a session the call did not name")
	osSame(t, before, r.unspent(), "nothing used up")
	osOwnStillGets(t, r)
}

// A peer that names the session, where it may act as it: the call goes
// through as that session, and carries nothing that waited for it.
func TestOwnSession_NamedByAPeerTakesNothing(t *testing.T) {
	for _, arg := range []string{"session", "session_id"} {
		t.Run("restricted, open project, "+arg, func(t *testing.T) {
			r := newSJRig(t, frmTracker)
			r.wait()
			before := r.unspent()
			named := r.recipient.Name
			if arg == "session_id" {
				named = r.recipient.ID
			}
			res := clNoticeCall(t, r.ctx, r.callers[sjOther], "session_update", map[string]any{"findings": "a peer's note", arg: named})
			require.False(t, res.IsError, resultText(t, res))
			require.Empty(t, clNoticeTexts(res), "nothing that waits for the session it named")
			after := r.session(r.recipient.ID)
			require.Equal(t, "a peer's note", after.Findings, "it acted as the session, as before")
			r.recipient.Findings = ""
			_, err := r.db.ExecContext(r.ctx, `UPDATE sessions SET findings = '' WHERE id = ?`, r.recipient.ID)
			require.NoError(t, err)
			require.Equal(t, before["claim_notices"], r.unspent()["claim_notices"], "no notice used up")
			require.Equal(t, before["board_messages"], r.unspent()["board_messages"], "no message used up")
			osOwnStillGets(t, r)
		})
	}
	t.Run("owner's side, another conversation", func(t *testing.T) {
		r, _ := newSJOwnerRig(t, gOps, gOps)
		r.wait()
		before := r.unspent()
		res := clNoticeCall(t, r.ctx, r.callers[soOther], "project_list", map[string]any{"session": r.recipient.Name})
		require.False(t, res.IsError, resultText(t, res))
		require.Empty(t, clNoticeTexts(res))
		osSame(t, before, r.unspent(), "nothing used up")
		osOwnStillGets(t, r)
	})
}

// A tree that names another tree's agent process is that process's session
// in name only: in an open project its call goes through, and carries
// nothing that waits for the session.
func TestOwnSession_AnotherTreesProcessNamedTakesNothing(t *testing.T) {
	r := newSJRig(t, frmTracker)
	r.wait()
	before := r.unspent()
	forged := r.dial("_example_agent", []access.ProcessToken{sjProc(50)}, sjProc(20).AgentID())
	res := clNoticeCall(t, r.ctx, forged, "project_list", nil)
	require.False(t, res.IsError, resultText(t, res))
	require.Empty(t, clNoticeTexts(res))
	osSame(t, before, r.unspent(), "nothing used up")
	osOwnStillGets(t, r)
}

// The seam CLI is told how many notices wait for its own session, and
// nothing of another's; it spends none either way.
func TestOwnSession_SeamCLICountsOnlyItsOwn(t *testing.T) {
	r := newSJRig(t, frmTracker)
	r.wait()
	before := r.unspent()
	cli := func(chain []access.ProcessToken) *mcp.CallToolResult {
		c := osCLI(t, r, chain)
		res := clNoticeCall(t, r.ctx, c, "project_list", map[string]any{"session": r.recipient.Name})
		require.False(t, res.IsError, resultText(t, res))
		require.Empty(t, clNoticeTexts(res), "the CLI is handed no notice")
		require.Equal(t, true, res.Meta.AdditionalFields[mcpserver.SeamCLIMetaKey])
		return res
	}
	peer := cli([]access.ProcessToken{sjProc(51), sjProc(40)})
	require.NotContains(t, peer.Meta.AdditionalFields, mcpserver.PendingNoticesMetaKey, "another tree's shell is told no count")
	require.Equal(t, true, peer.Meta.AdditionalFields[mcpserver.NoticesWithheldMetaKey], "and is told that it is not")
	shell := cli([]access.ProcessToken{sjProc(52), sjProc(20)})
	require.EqualValues(t, 2, shell.Meta.AdditionalFields[mcpserver.PendingNoticesMetaKey], "the session's own shell is")
	require.NotContains(t, shell.Meta.AdditionalFields, mcpserver.NoticesWithheldMetaKey)
	osSame(t, before, r.unspent(), "nothing used up")
	osOwnStillGets(t, r)
}

// An agent that moved to another conversation's session with session_start
// works in it, and each seam command its shell runs is a connection of its
// own: naming that session, it is told how many wait there, as the connection
// that moved is. Before the move, and once the agent went back, it is told
// that it is not told; so is every other agent, and nobody uses anything up.
func TestOwnSession_TheShellOfAnAgentThatMovedThere(t *testing.T) {
	r, g := newSJOwnerRig(t, gOps, gOps)
	r.wait()
	moved := r.callers[soOther]
	seam := func(proc string, args map[string]any) map[string]any {
		cli := cnDial(t, r.ctx, g.url, mcpserver.SeamCLIClient, map[string]string{mcpserver.ClientHeader: mcpserver.SeamCLIClient,
			mcpserver.AgentProcessHeader: proc})
		res := clNoticeCall(t, r.ctx, cli, "board_read", args)
		require.False(t, res.IsError, resultText(t, res))
		require.Empty(t, clNoticeTexts(res), "the CLI is handed no notice")
		return res.Meta.AdditionalFields
	}
	ask := map[string]any{"sent": true, "limit": 1, "session": r.recipient.Name}
	notTold := func(proc, why string) {
		t.Helper()
		require.Equal(t, map[string]any{mcpserver.SeamCLIMetaKey: true, mcpserver.NoticesWithheldMetaKey: true}, seam(proc, ask), why)
	}
	notTold(soCallerProc, "an agent at home elsewhere")

	bound := clNoticeCall(t, r.ctx, moved, "session_start", map[string]any{"name": r.recipient.Name})
	require.False(t, bound.IsError, resultText(t, bound))
	rnClaimLost(t, r, r.recipient) // the call that moved there was handed what waited
	bddPost(t, r.ctx, r.sender, r.recipient.ID, "after the move")
	before := r.unspent()
	meta := seam(soCallerProc, ask)
	require.EqualValues(t, 2, meta[mcpserver.PendingNoticesMetaKey])
	require.EqualValues(t, 1, meta[mcpserver.PendingMessagesMetaKey])
	require.NotContains(t, meta, mcpserver.NoticesWithheldMetaKey)
	notTold(soSenderProc, "another agent")
	require.Equal(t, map[string]any{mcpserver.SeamCLIMetaKey: true, mcpserver.NoticesWithheldMetaKey: true},
		seam(soCallerProc, map[string]any{"sent": true, "limit": 1, "session": "cc/sender"}),
		"it moved to one session, and is told of no other agent's")
	require.EqualValues(t, 2, seam(soRecipientProc, ask)[mcpserver.PendingNoticesMetaKey], "the session's first agent, as ever")
	require.NotContains(t, seam(soCallerProc, map[string]any{"sent": true, "limit": 1}), mcpserver.NoticesWithheldMetaKey,
		"its own session is its own")

	require.Equal(t, r.otherID, callJSON(t, r.ctx, moved, "session_start", nil)["session_id"])
	notTold(soCallerProc, "once it went back")
	osSame(t, before, r.unspent(), "nothing used up")
	osOwnStillGets(t, r)
}

// What does not change: a session's own call, by its process, by a handle
// from its own tree, and its last one.
func TestOwnSession_ItsOwnCallsCarryWhatWaits(t *testing.T) {
	t.Run("restricted: named from its own tree, no agent process named", func(t *testing.T) {
		r := newSJRig(t, frmTracker)
		r.wait()
		shell := r.dial("_example_agent", []access.ProcessToken{sjProc(52), sjProc(20)}, "")
		rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, shell, "project_list", map[string]any{"session": r.recipient.Name})),
			rnClaim, rnBoard)
	})
	t.Run("restricted: its session_end", func(t *testing.T) {
		r := newSJRig(t, frmTracker)
		r.wait()
		res := clNoticeCall(t, r.ctx, r.own, "session_end", map[string]any{"findings": "done"})
		require.False(t, res.IsError, resultText(t, res))
		require.NotEmpty(t, clNoticeTexts(res))
		require.True(t, len(clNoticeTexts(res)) > 0 && clNoticeTexts(res)[0][:len(rnClaim)] == rnClaim)
		require.Equal(t, core.SessionCompleted, r.session(r.recipient.ID).Status)
	})
	t.Run("owner: a client that names no agent process names its session", func(t *testing.T) {
		r, g := newSJOwnerRig(t, gOps, gOps)
		r.wait()
		res := clNoticeCall(t, r.ctx, dialAgent(t, r.ctx, g.url, ""), "project_list", map[string]any{"session": r.recipient.Name})
		rnStarts(t, clNoticeTexts(res), rnClaim, rnBoard)
	})
	t.Run("owner: a client with no hooks names the session it started, from another connection", func(t *testing.T) {
		r, g := newSJOwnerRig(t, gOps, gOps)
		name := callJSON(t, r.ctx, dialAgent(t, r.ctx, g.url, "6161.90"), "session_start", map[string]any{"project": gOps})["name"].(string)
		sess, found, err := store.SessionByName(r.ctx, r.db, name)
		require.NoError(t, err)
		require.True(t, found)
		require.Empty(t, sess.ExternalSessionID)
		rnClaimLost(t, r, sess)
		res := clNoticeCall(t, r.ctx, dialAgent(t, r.ctx, g.url, "6161.90"), "project_list", map[string]any{"session": name})
		rnStarts(t, clNoticeTexts(res), rnClaim)
	})
	t.Run("owner: a session it started elsewhere with session_start", func(t *testing.T) {
		r, _ := newSJOwnerRig(t, gHR, gOps)
		r.startElsewhere()
		r.wait()
		rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, r.own, "project_list", nil)), rnClaim, rnBoard)
	})
	t.Run("owner: that session named after the connection was handed back", func(t *testing.T) {
		r, _ := newSJOwnerRig(t, gHR, gOps)
		r.startElsewhere()
		r.handBack()
		r.wait()
		res := clNoticeCall(t, r.ctx, r.own, "project_list", map[string]any{"session": r.recipient.Name})
		rnStarts(t, clNoticeTexts(res), rnClaim, rnBoard)
	})
}

// A call that names no session is inferred into no other tree's session
// (inferable): a tree of a family-shaped account that has no session of its
// own acts as nobody, in an open project as in a fenced one, whether or not
// only one session is there to guess.
func TestOwnSession_NoSessionNamedActsAsNoOtherTree(t *testing.T) {
	for _, project := range []string{frmTracker, frmWeb, frmVault} {
		for _, sole := range []bool{true, false} {
			name := project + ", several sessions"
			if sole {
				name = project + ", one session"
			}
			t.Run(name, func(t *testing.T) {
				r := newSJRig(t, project)
				r.wait()
				if sole {
					_, err := r.db.ExecContext(r.ctx, `UPDATE sessions SET status = 'completed' WHERE id <> ?`, r.recipient.ID)
					require.NoError(t, err)
				}
				task := r.task(project, false)
				before := r.state()
				bare := r.callers[sjBare]
				for tool, args := range map[string]map[string]any{
					"session_update": {"findings": "written by a tree with no session"},
					"session_end":    {"findings": "ended by a tree with no session"},
					"tasks_claim":    {"id": task},
					"locks_acquire":  {"id": r.lock},
				} {
					res := clNoticeCall(t, r.ctx, bare, tool, args)
					require.True(t, res.IsError, "%s acted as a session: %s", tool, resultText(t, res))
					require.Empty(t, clNoticeTexts(res), tool)
				}
				osSame(t, before, r.state(), "nothing written, nothing used up, no heartbeat moved")
				osOwnStillGets(t, r)
			})
		}
	}
}

// The tree a session belongs to is still inferred into it, by the kernel's
// chain: a client that names no agent process loses nothing, and other
// trees' sessions beside its own no longer make it ambiguous.
func TestOwnSession_ATreesOwnSessionIsStillInferred(t *testing.T) {
	r := newSJRig(t, frmTracker)
	r.wait()
	headerless := r.dial("_example_agent", []access.ProcessToken{sjProc(52), sjProc(20)}, "")
	res := clNoticeCall(t, r.ctx, headerless, "session_update", map[string]any{"findings": "its own note"})
	require.False(t, res.IsError, resultText(t, res))
	require.Equal(t, "its own note", r.session(r.recipient.ID).Findings)
	rnStarts(t, clNoticeTexts(res), rnClaim, rnBoard)
}

// session_start adopts no other tree's session by its directory, in an open
// project either: the caller gets a session of its own, and that one keeps
// what waits for it and is not ended by the caller's session_end.
func TestOwnSession_SessionStartAdoptsNoOtherTreesSession(t *testing.T) {
	r := newSJRig(t, frmTracker)
	r.aloneIn()
	r.wait()
	before := r.state()
	bare := r.callers[sjBare]
	res := clNoticeCall(t, r.ctx, bare, "session_start", map[string]any{"cwd": r.recipient.CWD})
	if !res.IsError {
		var out map[string]any
		require.NoError(t, json.Unmarshal([]byte(resultText(t, res)), &out))
		require.NotEqual(t, r.recipient.ID, out["session_id"], "it adopted another tree's session")
	}
	require.Empty(t, clNoticeTexts(res))
	_ = clNoticeCall(t, r.ctx, bare, "session_end", map[string]any{"findings": "ended by another tree"})
	require.Equal(t, core.SessionActive, r.session(r.recipient.ID).Status)
	osSame(t, before, r.state(), "the session and what waits for it are as they were")
	osOwnStillGets(t, r)

	// Its own tree's connection that names no process still adopts it.
	own := r.dial("_example_agent", []access.ProcessToken{sjProc(52), sjProc(20)}, "")
	require.Equal(t, r.recipient.ID, callJSON(t, r.ctx, own, "session_start", map[string]any{"cwd": r.recipient.CWD})["session_id"])
}

// A job with no hook starts its session with session_start and names it on
// each later call, from other connections of its own tree: it is still told
// what waits for that session, and another tree that names it is not.
func TestOwnSession_AJobWithNoHookKeepsItsNotices(t *testing.T) {
	r := newSJRig(t, frmTracker)
	job := sjProc(60)
	started := callJSON(t, r.ctx, r.dial("_example_agent", []access.ProcessToken{sjProc(61), job}, job.AgentID()),
		"session_start", map[string]any{"project": frmTracker})
	id, _ := started["session_id"].(string)
	name, _ := started["name"].(string)
	require.NotEmpty(t, id)
	rnClaimLost(t, r, r.session(id))

	peer := osCLI(t, r, []access.ProcessToken{sjProc(51), sjProc(40)})
	res := clNoticeCall(t, r.ctx, peer, "project_list", map[string]any{"session": name})
	require.False(t, res.IsError, resultText(t, res))
	require.NotContains(t, res.Meta.AdditionalFields, mcpserver.PendingNoticesMetaKey)
	other := clNoticeCall(t, r.ctx, r.callers[sjOther], "project_list", map[string]any{"session": name})
	require.Empty(t, clNoticeTexts(other))

	cli := osCLI(t, r, []access.ProcessToken{sjProc(62), job})
	res = clNoticeCall(t, r.ctx, cli, "project_list", map[string]any{"session": name})
	require.EqualValues(t, 1, res.Meta.AdditionalFields[mcpserver.PendingNoticesMetaKey], "its own seam call is told one waits")
	next := r.dial("_example_agent", []access.ProcessToken{sjProc(63), job}, job.AgentID())
	rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, next, "project_list", map[string]any{"session": name})), rnClaim)
}
