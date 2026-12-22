package mcp_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// A session named at the start of a connection is judged as one named by a
// handle: by the project it is in, whatever project or cwd the call gives. A
// refused call binds nothing, writes nothing and uses up nothing that waits
// for the session it named.

// ssPin is what a session_start gives beside the name.
type ssPin struct {
	name string
	args func(r *sjRig) map[string]any
}

// ssPins are the ways a session_start names project, then the ways it names one
// that does not exist yet.
func ssPins(project string) []ssPin {
	return []ssPin{
		{"project=", func(*sjRig) map[string]any { return map[string]any{"project": project} }},
		{"cwd", func(r *sjRig) map[string]any {
			require.NoError(r.t, store.AddHostRepoMapping(r.ctx, r.db, "laptop", "/repos/"+project, project))
			return map[string]any{"cwd": "/repos/" + project + "/internal"}
		}},
		{"a new project=", func(*sjRig) map[string]any { return map[string]any{"project": "example-new"} }},
		{"a new repository's cwd", func(r *sjRig) map[string]any {
			dir := filepath.Join(r.t.TempDir(), "example-clone")
			require.NoError(r.t, os.MkdirAll(filepath.Join(dir, ".git"), 0o700))
			return map[string]any{"cwd": dir}
		}},
	}
}

// ssOutOfReach is what a call is refused with when its connection is bound to a
// session in a project it does not reach.
const ssOutOfReach = ": this connection is bound to a session in a project it does not reach, so it may no longer act as that " +
	"session\nRemedy: call session_start with no arguments to hand this connection back to your own session, or with " +
	"project=<slug> to start one"

// ssRefusal is what a session_start naming cc/recipient, in project, from
// cc/caller, at home in home, is refused with, up to how to ask for project.
func ssRefusal(home, project, why string) string {
	return fmt.Sprintf("session_start: nothing was bound: session cc/recipient works in project %s, and this conversation "+
		"works in project %s: %s, so it may not act as that session\nRemedy: call session_start with no arguments to act as "+
		"your own session cc/caller in project %s", project, home, why, home)
}

// refusedStart has cli start on the recipient's session with pin beside its
// name: refused with a text want begins, alone, with nothing written; what
// waits for the recipient comes with its next own call.
func (r *sjRig) refusedStart(cli *mcpclient.Client, pin ssPin, want string) {
	r.t.Helper()
	args := pin.args(r)
	r.wait()
	before := r.state()
	args["name"] = r.recipient.Name
	res := clNoticeCall(r.t, r.ctx, cli, "session_start", args)
	require.True(r.t, res.IsError, resultText(r.t, res))
	require.True(r.t, strings.HasPrefix(resultText(r.t, res), want), resultText(r.t, res))
	require.Empty(r.t, clNoticeTexts(res), "the refusal alone")
	require.Equal(r.t, before, r.state(), "nothing is written")
	rnStarts(r.t, clNoticeTexts(clNoticeCall(r.t, r.ctx, r.own, "project_list", nil)), rnClaim, rnBoard)
}

// actsAs has cli write findings with no session named, and requires that they
// are the session id's.
func (r *sjRig) actsAs(cli *mcpclient.Client, id, findings string) {
	r.t.Helper()
	callJSON(r.t, r.ctx, cli, "session_update", map[string]any{"findings": findings})
	require.Equal(r.t, findings, r.session(id).Findings)
}

func TestSessionStart_AnotherConversationsSessionIsRefused(t *testing.T) {
	for _, at := range []struct{ home, project, level, pin string }{
		{gOps, gFin, "confidential", gOps},
		{gOps, gFin, "confidential", gHR},
		{gOps, gVault, "sealed", gOps},
		{gOps, gVault, "sealed", gHR},
		{gLegal, gFin, "confidential", gLegal},
		{gLegal, gVault, "sealed", gLegal},
	} {
		for _, pin := range ssPins(at.pin) {
			t.Run(at.home+"/"+at.project+"/"+at.pin+"/"+pin.name, func(t *testing.T) {
				r, _ := newSJOwnerRig(t, at.home, at.project)
				caller := r.callers[soOther]
				r.refusedStart(caller, pin, ssRefusal(at.home, at.project,
					at.project+" is "+at.level+", and only a conversation working in it reads it"))
				r.actsAs(caller, r.otherID, "still its own")
				require.Empty(t, r.session(r.recipient.ID).Findings)
			})
		}
	}
}

// One rule, so one verdict: from every home to every session, a session_start
// pinned to the home is refused exactly where session= is.
func TestSessionStart_SameVerdictAsTheHandleFromEveryHome(t *testing.T) {
	const refusal = "so it may not act as that session"
	projects := []string{gOps, gHR, gFin, gLegal, gVault}
	for _, home := range projects {
		for _, target := range projects {
			r, _ := newSJOwnerRig(t, home, target)
			caller := r.callers[soOther]
			_, handle := callErr(t, r.ctx, caller, "session_update", map[string]any{"findings": "noted", "session": r.recipient.ID})
			_, start := callErr(t, r.ctx, caller, "session_start", map[string]any{"name": "cc/recipient", "project": home})
			require.Equal(t, strings.Contains(handle, refusal), strings.Contains(start, refusal),
				"from %s, naming a session in %s: %s", home, target, start)
		}
	}
}

// A call that names the session's own project, or no project at all, asks for
// that project, and is answered with the request it files.
func TestSessionStart_IntoTheSessionsProjectFilesTheRequest(t *testing.T) {
	for _, tc := range []struct {
		home, project, kind string
	}{
		{gOps, gFin, "move"}, {gOps, gVault, "move"}, {gLegal, gFin, "read-and-write"}, {gLegal, gVault, "move"},
	} {
		for name, args := range map[string]map[string]any{
			"no project": {}, "project=": {"project": tc.project}, "cwd": {"cwd": "/repos/" + tc.project},
		} {
			t.Run(tc.home+"/"+tc.project+"/"+name, func(t *testing.T) {
				r, _ := newSJOwnerRig(t, tc.home, tc.project)
				require.NoError(t, store.AddHostRepoMapping(r.ctx, r.db, "laptop", "/repos/"+tc.project, tc.project))
				args["name"] = "cc/recipient"
				text := r.refused(r.callers[soOther], "session_start", args)
				require.Contains(t, text, "nothing was bound: project "+tc.project+" is ")
				require.Regexp(t, tc.kind+" request R-[0-9A-Z]{4} is waiting", text)
				require.Equal(t, r.recipient.UpdatedAt, r.session(r.recipient.ID).UpdatedAt)
			})
		}
	}
}

// A conversation resumes a session of its own as before: ended or not, into
// the project it is in or into another one its home may write.
func TestSessionStart_AConversationsOwnSession(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		args       map[string]any
	}{
		{"no project", gOps, map[string]any{}},
		{"its project", gOps, map[string]any{"project": gOps}},
		{"another open project", gHR, map[string]any{"project": gHR}},
		{"another open project's cwd", gHR, map[string]any{"cwd": "/repos/" + gHR}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := newSJOwnerRig(t, gHR, gOps)
			require.NoError(t, store.AddHostRepoMapping(r.ctx, r.db, "laptop", "/repos/"+gHR, gHR))
			r.startElsewhere()
			callJSON(t, r.ctx, r.own, "session_end", map[string]any{"findings": "paused"})
			r.handBack()
			tc.args["name"] = r.recipient.Name
			start := callJSON(t, r.ctx, r.own, "session_start", tc.args)
			require.Equal(t, []any{r.recipient.ID, tc.want, true}, []any{start["session_id"], start["project"], start["resumed"]})
			require.Equal(t, core.SessionActive, r.session(r.recipient.ID).Status)
			r.actsAs(r.own, r.recipient.ID, "resumed")
		})
	}
	// The conversation's own ambient session, pinned to another open project.
	r, _ := newSJOwnerRig(t, gHR, gHR)
	caller := r.callers[soOther]
	require.Equal(t, gOps, callJSON(t, r.ctx, caller, "session_start", map[string]any{"name": "cc/caller", "project": gOps})["project"])
	r.actsAs(caller, r.otherID, "at home still")
	// And in a fenced home.
	for _, home := range []string{gFin, gVault} {
		r, _ := newSJOwnerRig(t, home, home)
		caller := r.callers[soOther]
		callJSON(t, r.ctx, caller, "session_start", map[string]any{"name": "cc/caller", "project": home})
		r.actsAs(caller, r.otherID, "at home still")
	}
}

// A session_start binding is judged on every call by the bound session's own
// project too, so it ends when the home may no longer act there, whatever
// project it was pinned to: here, when that project is made confidential.
func TestSessionStart_ABindingIsJudgedByTheSessionsProjectToo(t *testing.T) {
	for _, c := range sjCalls() {
		t.Run(c.name, func(t *testing.T) {
			r, _ := newSJOwnerRig(t, gOps, gHR)
			caller := r.callers[soOther]
			args := c.args(r)
			callJSON(t, r.ctx, caller, "session_start", map[string]any{"name": "cc/recipient", "project": gOps})
			r.actsAs(caller, r.recipient.ID, "while both are open")
			require.NoError(t, store.SetProjectIsolation(r.ctx, r.db, gHR, core.IsolationConfidential))
			r.wait()
			before := r.unspent()

			res := clNoticeCall(t, r.ctx, caller, c.tool, args)
			require.True(t, res.IsError, resultText(t, res))
			require.True(t, strings.HasPrefix(resultText(t, res), c.tool+": this connection is bound to session cc/recipient in "+
				"project "+gHR+", and this conversation works in project "+gOps+": "+gHR+" is confidential, and only a conversation "+
				"working in it reads it, so it may no longer act as that session\nRemedy: call session_start with no arguments to "+
				"hand this connection back to your own session cc/caller in project "+gOps), resultText(t, res))
			require.Empty(t, clNoticeTexts(res), "the refusal alone")
			require.Equal(t, before, r.unspent(), "nothing is written")

			r.own = caller
			r.handBack()
			r.actsAs(caller, r.otherID, "its own again")
		})
	}
}

// A grant of read and write opens a session there to name= as it does to
// session=, for as long as it lasts.
func TestSessionStart_AWriteGrantOpensASessionThereWhileItLasts(t *testing.T) {
	r, g := newSJOwnerRig(t, gLegal, gFin)
	caller := r.callers[soOther]
	pinned := map[string]any{"name": "cc/recipient", "project": gLegal}
	require.Contains(t, r.refused(caller, "session_start", pinned), "so it may not act as that session")
	g.approveWrite(r.refused(caller, "session_start", map[string]any{"project": gFin}))
	callJSON(t, r.ctx, caller, "session_start", pinned)
	r.actsAs(caller, r.recipient.ID, "under the grant")

	g.advance(24 * time.Hour)
	require.Contains(t, r.refused(caller, "session_update", map[string]any{"findings": "after it"}),
		"so it may no longer act as that session")
	require.Equal(t, "under the grant", r.session(r.recipient.ID).Findings)
}

// Under peer_auth the rule is the same, and a session in a locked project is
// still the lock's to refuse.
func TestSessionStart_AnotherConversationsSessionUnderPeerAuth(t *testing.T) {
	for _, origin := range []string{"native open", "native confidential"} {
		r := newFPRig(t, origin, nil)
		for project, name := range r.sessions {
			if project == r.home {
				continue
			}
			before, found, err := store.SessionByName(t.Context(), r.db, name)
			require.NoError(t, err)
			require.True(t, found)
			text := r.refused(r.agent, "session_start", map[string]any{"name": name, "project": r.home})
			require.Equal(t, project != lkFin, strings.Contains(text, "so it may not act as that session"), text)
			after, _, err := store.SessionByName(t.Context(), r.db, name)
			require.NoError(t, err)
			require.Equal(t, before, after)
		}
	}
}

// A binding to a session in a locked project lasts no longer than the lease it
// was made under, whatever project it was pinned to.
func TestSessionStart_ABindingIntoALockedProjectEndsWithItsLease(t *testing.T) {
	r := newFPRig(t, "native open", nil)
	require.NoError(t, store.SetProjectIsolation(t.Context(), r.db, lkFin, core.IsolationOpen)) // the lock alone
	r.refused(r.agent, "tasks_list", map[string]any{"project": lkFin})
	pending := r.pending()
	require.Len(t, pending, 1)
	lease := r.approve(pending[0].ID, time.Hour)
	args := map[string]any{"name": r.sessions[lkFin], "project": r.home}
	r.ok(r.agent, "session_start", args)
	r.ok(r.agent, "session_update", map[string]any{"findings": "under the lease"})

	r.set(lease.ExpiresAt.Add(time.Minute))
	require.Equal(t, "session_update"+ssOutOfReach, r.refused(r.agent, "session_update", map[string]any{"findings": "after it"}))
	require.Equal(t, "locks_list"+ssOutOfReach, r.refused(r.agent, "locks_list", nil))
	after, _, err := store.SessionByName(t.Context(), r.db, r.sessions[lkFin])
	require.NoError(t, err)
	require.Equal(t, "under the lease", after.Findings)
	r.ok(r.agent, "session_start", nil)
	r.ok(r.agent, "session_update", map[string]any{"findings": "its own again"})
}

// A client that names no agent process has no home to be judged from, and with
// access requests off nothing is: both resume a session by name as before.
func TestSessionStart_WithNoHomeOrRequestsOffIsAsBefore(t *testing.T) {
	r, g := newSJOwnerRig(t, gOps, gFin)
	args := map[string]any{"name": "cc/recipient", "project": gOps}
	plain := dialAgent(t, r.ctx, g.url, "")
	callJSON(t, r.ctx, plain, "session_start", args)

	g.cfg.Grants, g.cfg.IsolationRequests = nil, false
	callJSON(t, r.ctx, dialAgent(t, r.ctx, g.restart(t), soCallerProc), "session_start", args)
}

// A family-shaped account's agent resumes only a session its own process tree
// holds the project of, whatever the call is pinned to.
func TestSessionStart_AnotherTreesSessionIsRefused(t *testing.T) {
	for _, project := range []string{frmWeb, frmVault} {
		for _, from := range []string{sjBare, sjOther} {
			for _, pin := range ssPins(frmTracker)[:2] {
				t.Run(project+"/"+from+"/"+pin.name, func(t *testing.T) {
					r := newSJRig(t, project)
					r.refusedStart(r.callers[from], pin, "session_start"+fmt.Sprintf(sjRefusal, project))
				})
			}
		}
	}
	t.Run("pinned to its own project", func(t *testing.T) {
		r := newSJRig(t, frmVault)
		r.refusedStart(r.callers[sjOther], ssPins(frmApp)[0], "session_start"+fmt.Sprintf(sjRefusal, frmVault))
		r.actsAs(r.callers[sjOther], r.otherID, "still its own")
	})
}

// Its own session it resumes as before, from any process of its tree.
func TestSessionStart_ATreesOwnSession(t *testing.T) {
	for _, project := range []string{frmWeb, frmVault} {
		for _, pin := range []string{"", project, frmApp, frmTracker} {
			t.Run(project+"/pinned to "+pin, func(t *testing.T) {
				r := newSJRig(t, project)
				args := map[string]any{"name": r.recipient.Name}
				want := project
				if pin != "" {
					args["project"], want = pin, pin
				}
				start := callJSON(t, r.ctx, r.own, "session_start", args)
				require.Equal(t, []any{r.recipient.ID, want}, []any{start["session_id"], start["project"]})
				r.actsAs(r.own, r.recipient.ID, "resumed")
			})
		}
	}
	// A job with no hook, from a later connection of its own.
	r := newSJRig(t, frmVault)
	job := sjProc(80)
	dial := func(pid int32) *mcpclient.Client {
		return r.dial("_example_agent", []access.ProcessToken{sjProc(pid), job}, job.AgentID())
	}
	name := callJSON(t, r.ctx, dial(81), "session_start", map[string]any{"project": frmVault})["name"]
	callJSON(t, r.ctx, dial(82), "session_start", map[string]any{"name": name, "project": frmTracker})
}

// unspent is state without the recipient's heartbeat: a call refused for the
// binding its connection still has is that session's call until it is handed
// back.
func (r *sjRig) unspent() map[string][]string {
	r.t.Helper()
	out := r.state()
	sess := r.session(r.recipient.ID)
	sess.UpdatedAt = time.Time{}
	out["sessions"] = []string{fmt.Sprintf("%+v", sess)}
	return out
}

// moveTo puts the recipient's session in project, as the owner moving a
// project's work does.
func (r *sjRig) moveTo(project string) {
	r.t.Helper()
	_, err := r.db.ExecContext(r.ctx, `UPDATE sessions SET project_slug = ? WHERE id = ?`, project, r.recipient.ID)
	require.NoError(r.t, err)
}

// The binding of a family-shaped account's agent is judged by the bound
// session's own project too: one that comes to be where its tree has no
// session, or where the account does not reach, binds it no more.
func TestSessionStart_ATreesBindingIsJudgedByTheSessionsProjectToo(t *testing.T) {
	for _, c := range sjCalls() {
		for project, want := range map[string]string{frmVault: fmt.Sprintf(sjRefusal, frmVault), frmLedger: ssOutOfReach} {
			t.Run(c.name+"/"+project, func(t *testing.T) {
				r := newSJRig(t, frmVault)
				args := c.args(r)
				caller := r.callers[sjOther]
				r.moveTo(frmTracker)
				callJSON(t, r.ctx, caller, "session_start", map[string]any{"name": r.recipient.Name, "project": frmApp})
				r.moveTo(frmVault)
				r.wait()
				r.moveTo(project)
				before := r.unspent()

				res := clNoticeCall(t, r.ctx, caller, c.tool, args)
				require.True(t, res.IsError, resultText(t, res))
				require.Equal(t, c.tool+want, resultText(t, res))
				require.Empty(t, clNoticeTexts(res), "the refusal alone")
				require.Equal(t, before, r.unspent(), "nothing is written")

				require.Equal(t, r.otherID, callJSON(t, r.ctx, caller, "session_start", nil)["session_id"])
				r.actsAs(caller, r.otherID, "its own again")
			})
		}
	}
}

// Another tree's session is not one to adopt either: a call that names no
// session and no agent process, from the directory that session runs in, starts
// one of its own instead.
func TestSessionStart_AnotherTreesSessionIsNotAdopted(t *testing.T) {
	r := newSJRig(t, frmVault)
	_, err := r.db.ExecContext(r.ctx, `UPDATE sessions SET cwd = '/elsewhere' WHERE id <> ?`, r.recipient.ID)
	require.NoError(t, err)
	r.wait()
	before := r.state()
	caller := r.callers[sjBare]
	require.Contains(t, r.refused(caller, "session_start", map[string]any{"cwd": r.recipient.CWD}),
		"this cwd is not in a repository the owner has mapped")
	require.Equal(t, before, r.state(), "nothing is written")

	res := clNoticeCall(t, r.ctx, caller, "session_start", map[string]any{"cwd": r.recipient.CWD, "project": frmTracker})
	require.False(t, res.IsError, resultText(t, res))
	require.NotContains(t, resultText(t, res), r.recipient.ID)
	require.Empty(t, clNoticeTexts(res))
	require.Equal(t, before, r.state(), "nor to that session")
	rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, r.own, "project_list", nil)), rnClaim, rnBoard)
}

// aloneIn leaves the recipient's session the only one in its directory.
func (r *sjRig) aloneIn() {
	r.t.Helper()
	_, err := r.db.ExecContext(r.ctx, `UPDATE sessions SET cwd = '/elsewhere' WHERE id <> ?`, r.recipient.ID)
	require.NoError(r.t, err)
}

// A call that names no session and no agent process, pinned to another project
// than the one the session in its directory works in, starts a session of its
// own there. That session stays where it is, with what waits for it, and is
// held to its own project as before.
func TestSessionStart_PinnedElsewhereAdoptsNothing(t *testing.T) {
	for _, tc := range []struct{ project, pin string }{
		{gFin, "project="}, {gFin, "cwd"}, {gVault, "project="}, {gVault, "cwd"}, {gHR, "project="}, {gHR, "cwd"}, {gFin, "global"},
	} {
		t.Run(tc.project+"/"+tc.pin, func(t *testing.T) {
			r, g := newSJOwnerRig(t, gOps, tc.project)
			r.aloneIn()
			args, want := map[string]any{"cwd": r.recipient.CWD}, gOps
			switch tc.pin {
			case "project=":
				args["project"] = gOps
			case "global":
				args["project"], want = "global", ""
			default:
				require.NoError(t, store.AddHostRepoMapping(r.ctx, r.db, "laptop", r.recipient.CWD, gOps))
			}
			r.wait()
			before := r.state()

			plain := dialAgent(t, r.ctx, g.url, "")
			res := clNoticeCall(t, r.ctx, plain, "session_start", args)
			require.False(t, res.IsError, resultText(t, res))
			require.Empty(t, clNoticeTexts(res), "what waits is not this session's")
			require.Equal(t, before, r.state(), "nothing is written to the other session")
			id := lastStarted(t, r)
			require.NotEqual(t, r.recipient.ID, id)
			require.Equal(t, want, r.session(id).ProjectSlug)
			// It is linked to the conversation in its directory, so it writes only
			// what that conversation may.
			if tc.project == gHR {
				r.actsAs(plain, id, "its own")
			} else {
				require.Contains(t, r.refused(plain, "session_update", map[string]any{"findings": "elsewhere"}),
					"this session holds content from "+tc.project)
			}
			require.Equal(t, before, r.state())

			rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, r.own, "project_list", nil)), rnClaim, rnBoard)
			if tc.project != gHR {
				require.NotEmpty(t, r.refused(r.own, "tasks_add", map[string]any{"title": "step", "project": gOps}))
			}
		})
	}
}

// lastStarted is the session started last.
func lastStarted(t *testing.T, r *sjRig) string {
	t.Helper()
	var id string
	require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT id FROM sessions WHERE NOT ambient ORDER BY created_at DESC, id DESC LIMIT 1`).Scan(&id))
	return id
}

// With nothing pinned, or its own project, the session in the directory is
// adopted as before, and stays in its project.
func TestSessionStart_AdoptsWhereTheSessionIs(t *testing.T) {
	for _, project := range []string{gHR, gFin} {
		for _, pin := range []string{"nothing", "project=", "cwd"} {
			t.Run(project+"/"+pin, func(t *testing.T) {
				r, g := newSJOwnerRig(t, gOps, project)
				r.aloneIn()
				args := map[string]any{"cwd": r.recipient.CWD}
				switch pin {
				case "project=":
					args["project"] = project
				case "cwd":
					require.NoError(t, store.AddHostRepoMapping(r.ctx, r.db, "laptop", r.recipient.CWD, project))
				}
				plain := dialAgent(t, r.ctx, g.url, "")
				start := callJSON(t, r.ctx, plain, "session_start", args)
				require.Equal(t, []any{r.recipient.ID, project, true}, []any{start["session_id"], start["project"], start["resumed"]})
				require.Equal(t, project, r.session(r.recipient.ID).ProjectSlug)
			})
		}
	}
}
