package mcp_test

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
)

// A call refused for its binding is answered with the refusal alone, and uses
// up nothing of what a result can carry besides its answer (result_notices.go):
// each layer's message or notice is still there for its real recipient's next
// own call. A call refused for any other reason carries what it always did.

const (
	rnClaim = "Claim lost: "
	rnBoard = "<seam-message "
	rnDrop  = "Seamless: 1 post in channel "
)

// rnClaimLost records a lost claim for sess, as another session's takeover does.
func rnClaimLost(t *testing.T, r interface {
	record(store.ClaimNotice) error
}, sess core.Session) {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, r.record(store.ClaimNotice{SessionID: sess.ID, Kind: store.ClaimResourceTask, ResourceID: id,
		Project: sess.ProjectSlug, Reason: store.ClaimLostReclaimed, LostAt: time.Now().UTC()}))
}

func (r *frmRig) record(n store.ClaimNotice) error { return store.RecordClaimNotice(r.ctx, r.db, n) }
func (r *grantRig) record(n store.ClaimNotice) error {
	return store.RecordClaimNotice(context.Background(), r.db, n)
}

// rnStarts requires that extras, a result's items after its answer, start with
// want, in order, and are no more.
func rnStarts(t *testing.T, extras []string, want ...string) {
	t.Helper()
	require.Len(t, extras, len(want), "%q", extras)
	for i, w := range want {
		require.True(t, strings.HasPrefix(extras[i], w), "item %d: %q, want %q", i, extras[i], w)
	}
}

// rnFamily is the family rig with the message board on: the recipient's
// session in the compartment, a sender beside it there, another agent's tree
// in a plain member, and a tree that has no session.
type rnFamily struct {
	*frmRig
	recipient   core.Session
	own, sender *mcpclient.Client
	other, bare *mcpclient.Client
	forged      *mcpclient.Client // the tree with no session, naming the recipient's agent process
}

func newRNFamily(t *testing.T) *rnFamily {
	t.Helper()
	r := &rnFamily{frmRig: newFRMRig(t, true)}
	require.NoError(t, store.SetFeaturesConfig(r.ctx, r.db, config.Features{FamilyFences: true, MessageBoard: true}))
	proc := func(pid int32) access.ProcessToken {
		return access.ProcessToken{PID: pid, Version: uint64(pid) * 10, Boot: frmBoot}
	}
	agent := func(ext, project string, p access.ProcessToken) (core.Session, *mcpclient.Client) {
		sess := r.ambient("_example_agent", ext, project, p)
		return sess, r.dial("_example_agent", []access.ProcessToken{proc(p.PID + 1), p}, p.AgentID())
	}
	r.recipient, r.own = agent("recipient", frmVault, proc(20))
	_, r.sender = agent("sender", frmVault, proc(30))
	_, r.other = agent("other", frmApp, proc(40))
	r.bare = r.dial("_example_agent", []access.ProcessToken{proc(50)}, "")
	r.forged = r.dial("_example_agent", []access.ProcessToken{proc(60)}, proc(20).AgentID())
	return r
}

// layers are what waits for the recipient, one per layer that hands a family
// account's session something: how to leave it waiting, and how it starts.
func (r *rnFamily) layers() []struct {
	name, starts string
	plant        func()
} {
	return []struct {
		name, starts string
		plant        func()
	}{
		{"claim notice", rnClaim, func() { rnClaimLost(r.t, r, r.recipient) }},
		{"board message", rnBoard, func() { bddPost(r.t, r.ctx, r.sender, "cc/recipient", "for the recipient alone") }},
		{"board drop line", rnDrop, func() {
			ch := callJSON(r.t, r.ctx, r.sender, "board_channel", map[string]any{"action": "open", "name": "mission-42"})
			callJSON(r.t, r.ctx, r.own, "board_channel", map[string]any{"action": "join", "name": "mission-42"})
			msg := bddPost(r.t, r.ctx, r.sender, "channel:mission-42", "one too many")
			// As a full queue leaves it out (store.PostBoardMessage).
			id, _ := ch["id"].(string)
			require.NotEmpty(r.t, id, "%v", ch)
			_, err := r.db.ExecContext(r.ctx, `INSERT INTO board_drops (message_id, session_id, channel_id, dropped_at) VALUES (?, ?, ?, ?)`,
				msg, r.recipient.ID, id, core.FormatTime(time.Now()))
			require.NoError(r.t, err)
		}},
	}
}

func TestResultNotices_FamilyBindingRefusalCarriesAndTakesNothing(t *testing.T) {
	for _, from := range []string{"a tree with no session", "another session's tree"} {
		for _, how := range []struct {
			name, tool string
			args       map[string]any
		}{
			{"session=", "project_list", map[string]any{"session": "cc/recipient"}},
			{"session_start name=", "session_start", map[string]any{"name": "cc/recipient"}},
		} {
			for i := range (&rnFamily{}).layers() {
				t.Run(from+"/"+how.name+"/"+(&rnFamily{}).layers()[i].name, func(t *testing.T) {
					r := newRNFamily(t)
					layer := r.layers()[i]
					layer.plant()
					cli := r.bare
					if from != "a tree with no session" {
						cli = r.other
					}
					res := clNoticeCall(t, r.ctx, cli, how.tool, how.args)
					require.True(t, res.IsError)
					require.Contains(t, resultText(t, res), "process tree did not start there")
					require.Empty(t, clNoticeTexts(res), "the refusal alone")

					rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, r.own, "project_list", nil)), layer.starts)
					require.Empty(t, clNoticeTexts(clNoticeCall(t, r.ctx, r.own, "project_list", nil)), "handed out once")
				})
			}
		}
	}
}

// A connection that names another agent's process is bound to that agent's
// session, and each of these calls is refused before the binding check
// reaches it: what waits for the session still goes to its own agent alone.
// The same refusals of the session's own calls carry it, as they always did.
func TestResultNotices_FamilyRefusedBeforeItsBindingIsJudged(t *testing.T) {
	for _, tc := range []struct {
		name, tool, refusal string
		args                map[string]any
	}{
		{"the binding itself", "project_list", "process tree did not start there", nil},
		{"session_start handing back", "session_start", "process tree did not start there", nil},
		{"arguments the schema refuses", "recall", "unknown parameter", map[string]any{"nonsense": true}},
		{"a session= that names nothing", "project_list", "not found", map[string]any{"session": "cc/none"}},
		{"session_start refused before it binds", "session_start", "not reachable", map[string]any{"project": frmLedger}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRNFamily(t)
			plant := func() {
				rnClaimLost(t, r, r.recipient)
				bddPost(t, r.ctx, r.sender, "cc/recipient", "for the recipient alone")
			}
			plant()
			res := clNoticeCall(t, r.ctx, r.forged, tc.tool, tc.args)
			require.True(t, res.IsError)
			require.Contains(t, resultText(t, res), tc.refusal)
			require.Empty(t, clNoticeTexts(res), "the refusal alone")
			rnStarts(t, clNoticeTexts(clNoticeCall(t, r.ctx, r.own, "project_list", nil)), rnClaim, rnBoard)

			if strings.Contains(tc.refusal, "process tree") {
				return // the session's own calls are never refused so
			}
			plant()
			res = clNoticeCall(t, r.ctx, r.own, tc.tool, tc.args)
			require.True(t, res.IsError)
			rnStarts(t, clNoticeTexts(res), rnClaim, rnBoard)
		})
	}
}

// An error of the call itself, its binding judged and good, still carries what
// waits for its session.
func TestResultNotices_AnyOtherErrorStillDelivers(t *testing.T) {
	r := newRNFamily(t)
	rnClaimLost(t, r, r.recipient)
	bddPost(t, r.ctx, r.sender, "cc/recipient", "for the recipient alone")
	res := clNoticeCall(t, r.ctx, r.own, "notes_read", map[string]any{"slug": "no-such-note"})
	require.True(t, res.IsError)
	rnStarts(t, clNoticeTexts(res), rnClaim, rnBoard)
}

// Access requests on: a call that would act as a session its conversation's
// home may not act as (speakAs), by a session= handle. Only an identified
// conversation is judged so, so the caller is always another session's agent.
func TestResultNotices_SpeakAsRefusalCarriesAndTakesNothing(t *testing.T) {
	ctx := context.Background()
	r := newFSRig(t, fsOrigins[0])
	id := seedAgentAmbient(t, ctx, r.db, "cc/recipient", gLegal, "/work/"+gLegal, "6161.1")
	seedAgentAmbient(t, ctx, r.db, "cc/sender", gLegal, "/work/"+gLegal, "6161.2")
	own, sender := dialAgent(t, ctx, r.url, "6161.1"), dialAgent(t, ctx, r.url, "6161.2")
	rnClaimLost(t, r, core.Session{ID: id, ProjectSlug: gLegal})
	bddPost(t, ctx, sender, "cc/recipient", "for the recipient alone")

	items, isErr := r.call(r.cli, "project_list", map[string]any{"session": "cc/recipient"})
	require.True(t, isErr)
	require.Contains(t, items[0], "so it may not act as that session")
	require.Len(t, items, 1, "the refusal alone")

	items, isErr = r.call(own, "project_list", nil)
	require.False(t, isErr, "%v", items)
	rnStarts(t, items[1:], rnClaim, rnBoard)
}

// The same by a binding an earlier session_start made, which an approved move
// outdated: neither what waits for that session nor the move notice is spent
// on the refusal. The call that hands the connection back carries the notice.
func TestResultNotices_OutdatedBindingTakesNothing(t *testing.T) {
	ctx := context.Background()
	r := newFSRig(t, fsOrigins[0])
	seedAgentAmbient(t, ctx, r.db, "cc/sender", gHR, "/work/"+gHR, "6161.2")
	sender := dialAgent(t, ctx, r.url, "6161.2")
	open := r.ok(r.cli, "session_start", map[string]any{"project": gHR})
	left, _ := open["session_id"].(string)
	done := r.approveMove(gShort.FindString(r.refused(r.cli, "notes_read", map[string]any{"id": r.finNote})))
	rnClaimLost(t, r, core.Session{ID: left, ProjectSlug: gHR})
	bddPost(t, ctx, sender, left, "for that session alone")
	waits := func() {
		t.Helper()
		claims, err := store.PendingClaimNoticeCount(ctx, r.db, left)
		require.NoError(t, err)
		messages, err := store.PendingBoardCount(ctx, r.db, left)
		require.NoError(t, err)
		require.Equal(t, [2]int{1, 1}, [2]int{claims, messages})
		move, found, err := store.MoveIntoSession(ctx, r.db, done.Child.ID)
		require.NoError(t, err)
		require.True(t, found)
		require.False(t, move.Briefed, "the move notice still waits")
	}

	items, isErr := r.call(r.cli, "project_list", nil)
	require.True(t, isErr)
	require.Contains(t, items[0], "no longer act as that session")
	require.Len(t, items, 1, "the refusal alone")
	waits()

	// Refused for its arguments, before the binding was judged.
	items, isErr = r.call(r.cli, "recall", map[string]any{"nonsense": true})
	require.True(t, isErr)
	require.Len(t, items, 1, "%q", items)
	waits()

	// A session_start refused for the project it names is no binding refusal:
	// it carries the conversation's own notice, and nothing of the session's.
	items, isErr = r.call(r.cli, "session_start", map[string]any{"project": gVault})
	require.True(t, isErr)
	rnStarts(t, items[1:], "This conversation moved into "+gFin+": ")

	// That session's own next call, from the client that works as it.
	plain := dialClient(t, ctx, r.url, testKey)
	items, isErr = r.call(plain, "project_list", map[string]any{"session": left})
	require.False(t, isErr, "%v", items)
	rnStarts(t, items[1:], rnClaim, rnBoard)
}

// The grant notices: a new grant is not announced on a refusal for the
// binding, and is on the next call. They held before the others did, since
// they need the grants a call ran with (noteGrantsRan).
func TestResultNotices_GrantNoticeWaitsPastABindingRefusal(t *testing.T) {
	r := newFSRig(t, fsOrigins[1])
	r.approveKey(gShort.FindString(r.refused(r.cli, "notes_read", map[string]any{"id": r.finNote})), approval.For1h)

	items, isErr := r.call(r.cli, "project_list", map[string]any{"session": r.sessions[gVault]})
	require.True(t, isErr)
	require.Contains(t, items[0], "so it may not act as that session")
	require.Len(t, items, 1, "the refusal alone")

	items, isErr = r.call(r.cli, "project_list", nil)
	require.False(t, isErr, "%v", items)
	rnStarts(t, items[1:], "Read access to "+gFin+" was approved until ")
}

// The lease notices, under peer_auth: neither a new lease's briefing nor the
// expiry warning comes with a refusal for the binding.
func TestResultNotices_LeaseNoticesWaitPastABindingRefusal(t *testing.T) {
	r := newFPRig(t, "native open", nil)
	r.refused(r.agent, "tasks_list", map[string]any{"project": lkFin})
	pending := r.pending()
	require.Len(t, pending, 1)
	lease := r.approve(pending[0].ID, time.Hour)

	refusedAlone := func() {
		t.Helper()
		items, isErr := r.call(r.agent, "project_list", map[string]any{"session": r.sessions[dlgLegal]})
		require.True(t, isErr)
		require.Contains(t, items[0], "so it may not act as that session")
		require.Len(t, items, 1, "the refusal alone")
	}
	refusedAlone()
	_, items := r.ok(r.agent, "project_list", nil)
	rnStarts(t, items[1:], "Access to "+lkFin+" was approved until ")
	require.Contains(t, items[1], "This is its briefing, sent once:")

	r.set(lease.ExpiresAt.Add(-29 * time.Minute))
	refusedAlone()
	_, items = r.ok(r.agent, "project_list", nil)
	rnStarts(t, items[1:], "Access to "+lkFin+" ends at ")
}

// The seam CLI shows a result's first text and nothing after it, so a call of
// its own, from the agent's own tree, leaves each once-only notice for the
// agent's next.
func TestResultNotices_ASeamCLICallTakesNoNotice(t *testing.T) {
	ctx := context.Background()
	// call answers one project_list, as the CLI or the agent.
	type caller func(cli *mcpclient.Client) []string
	leaves := func(t *testing.T, call caller, agent, seam *mcpclient.Client, notice string) {
		t.Helper()
		for range 2 {
			require.Len(t, call(seam), 1, "the CLI's answer alone")
		}
		items := call(agent)
		rnStarts(t, items[1:], notice)
		require.Len(t, call(agent), 1, "handed out once")
	}
	fenced := func(t *testing.T, o fsOrigin) (*fsRig, caller, *mcpclient.Client) {
		r := newFSRig(t, o)
		seam := cnDial(t, ctx, r.url, mcpserver.SeamCLIClient, map[string]string{
			mcpserver.ClientHeader: mcpserver.SeamCLIClient, mcpserver.AgentProcessHeader: fsAgent})
		return r, func(cli *mcpclient.Client) []string {
			items, isErr := r.call(cli, "project_list", nil)
			require.False(t, isErr, "%v", items)
			return items
		}, seam
	}
	t.Run("a grant", func(t *testing.T) {
		r, call, seam := fenced(t, fsOrigins[1])
		r.approveKey(gShort.FindString(r.refused(r.cli, "notes_read", map[string]any{"id": r.finNote})), approval.For1h)
		leaves(t, call, r.cli, seam, "Read access to "+gFin+" was approved until ")
	})
	t.Run("a move", func(t *testing.T) {
		r, call, seam := fenced(t, fsOrigins[0])
		r.approveMove(gShort.FindString(r.refused(r.cli, "notes_read", map[string]any{"id": r.finNote})))
		leaves(t, call, r.cli, seam, "This conversation moved into "+gFin+": ")
	})
	t.Run("a lease", func(t *testing.T) {
		r := newFPRig(t, "native open", nil)
		r.refused(r.agent, "tasks_list", map[string]any{"project": lkFin})
		pending := r.pending()
		require.Len(t, pending, 1)
		r.approve(pending[0].ID, time.Hour)
		seam := cnDial(t, ctx, r.agentSocket(), mcpserver.SeamCLIClient, map[string]string{mcpserver.HostHeader: lkHost,
			mcpserver.ClientHeader: mcpserver.SeamCLIClient, mcpserver.AgentProcessHeader: lkAgent.AgentID()})
		leaves(t, func(cli *mcpclient.Client) []string {
			_, items := r.ok(cli, "project_list", nil)
			return items
		}, r.agent, seam, "Access to "+lkFin+" was approved until ")
	})
}

// addNotices is the one place a finished result is added to, so a layer added
// later cannot hand anything out past a refusal for the binding.
func TestResultNotices_OneWayToAdd(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	var where []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		require.NoError(t, err)
		ast.Inspect(f, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
				return true
			}
			to, ok := as.Lhs[0].(*ast.SelectorExpr)
			call, isCall := as.Rhs[0].(*ast.CallExpr)
			if !ok || !isCall || to.Sel.Name != "Content" {
				return true
			}
			if fn, ok := call.Fun.(*ast.Ident); ok && fn.Name == "append" {
				where = append(where, name)
			}
			return true
		})
	}
	require.Equal(t, []string{"result_notices.go"}, where, "add to a finished result through addNotices")
}
