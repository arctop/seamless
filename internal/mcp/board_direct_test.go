package mcp_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// board_direct (plan dispatcher-hub, DA-T5): a family-shaped restricted
// entry's sessions address, by name, a live session of any account while both
// work in plain members of the entry's family, and any account's sessions
// address theirs the same way. Every other name of another account's session
// -- in a compartment, outside the family, ended, or with no board_direct on
// either side -- answers exactly as a missing session does, and what a message
// may be stays the board's edge. Generic names only.

const (
	bdxFamily  = "example-co"
	bdxApp     = "example-co-app"   // plain member
	bdxWeb     = "example-co-web"   // plain member
	bdxVault   = "example-co-vault" // confidential compartment
	bdxTracker = "example-tracker"  // open, outside the family
	bdxBoot    = "bdxboot"

	bdxHub    = "_example_hub"    // family, compartments [vault], board_direct (when the rig sets it)
	bdxMember = "_example_member" // family, never board_direct

	bdxNobody = "cc/nobody-here"
)

var bdxUIDs = map[string]uint32{"owner": 501, bdxHub: 550, bdxMember: 551}

type bdxRig struct {
	t    *testing.T
	ctx  context.Context
	db   *sql.DB
	srv  *mcpserver.Server
	pol  *access.Policy
	on   bool
	next int
}

// newBDXRig builds the family (two plain members and a compartment) beside an
// open project, a policy whose hub entry sets board_direct when direct says
// so, and a server with the message board on and family_fences as fences
// says.
func newBDXRig(t *testing.T, direct, fences bool) *bdxRig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	for slug, iso := range map[string]core.Isolation{bdxApp: core.IsolationOpen, bdxWeb: core.IsolationOpen,
		bdxVault: core.IsolationConfidential, bdxTracker: core.IsolationOpen} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		if iso != core.IsolationOpen {
			require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
		}
	}
	familyApply(t, ctx, db, store.FamilyChange{Kind: store.FamilyChangeFence, Family: bdxFamily,
		Level: core.IsolationConfidential, Members: []string{bdxApp, bdxWeb, bdxVault}})
	pol, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: bdxHub, Family: bdxFamily, Compartments: []string{bdxVault}, BoardDirect: direct},
		{Account: bdxMember, Family: bdxFamily},
	}}, func(name string) (access.Account, error) {
		if uid, ok := bdxUIDs[name]; ok {
			return access.Account{UID: uid, Name: name}, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	})
	require.NoError(t, err)
	ret := retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil)
	srv := mcpserver.New(mcpserver.Config{DB: db, Files: mgr, Retrieve: ret, Events: events.NewRecorder(db), APIKey: testKey,
		LocalHost: "laptop", Features: config.Features{FamilyFences: fences, MessageBoard: true}})
	return &bdxRig{t: t, ctx: ctx, db: db, srv: srv, pol: pol, on: fences}
}

// bdxAgent is one agent of the rig: its connection and its session.
type bdxAgent struct {
	cli  *mcpclient.Client
	sess core.Session
}

// agent starts account's agent ("owner" for the owner's) in project, its
// session named cc/<ext> inside the account's namespace as the SessionStart
// hook leaves it, with status, and dials it as the peer_auth socket serves it:
// the kernel's uid and chain, then the reach from the store's states.
func (r *bdxRig) agent(account, ext, project string, status core.SessionStatus) bdxAgent {
	r.t.Helper()
	r.next++
	n := r.next
	bridge := access.ProcessToken{PID: int32(10 + n), Version: uint64(100 + n), Boot: bdxBoot}
	proc := access.ProcessToken{PID: int32(1000 + n), Version: uint64(2000 + n), Boot: bdxBoot}
	label := account
	if account == "owner" {
		label = ""
	}
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC()
	s := core.Session{ID: id, Name: access.QualifiedSessionName(label, "cc/"+ext), ProjectSlug: project, Status: status,
		Ambient: true, Host: "laptop", ExternalSessionID: access.QualifiedSessionName(label, ext),
		ExternalClient: "claude-code", Account: label, CWD: "/work/" + ext, CreatedAt: now, UpdatedAt: now}
	require.NoError(r.t, store.CreateSession(r.ctx, r.db, s))
	require.NoError(r.t, store.SetSessionAgentProcess(r.ctx, r.db, id, proc.AgentID()))
	s, _, err = store.SessionByID(r.ctx, r.db, id)
	require.NoError(r.t, err)

	h := r.srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		v := r.pol.OwnerView()
		if account != "owner" {
			var ok bool
			v, ok = r.pol.PeerChainView(bdxUIDs[account], []access.ProcessToken{bridge, proc})
			require.True(r.t, ok)
			states, err := store.ReachProjects(req.Context(), r.db)
			require.NoError(r.t, err)
			v = v.WithReachStates(states.States(r.on))
		}
		h.ServeHTTP(w, req.WithContext(access.WithView(req.Context(), v)))
	}))
	r.t.Cleanup(ts.Close)
	return bdxAgent{cli: dialAgent(r.t, r.ctx, ts.URL, proc.AgentID()), sess: s}
}

func (r *bdxRig) ok(a bdxAgent, tool string, args map[string]any) map[string]any {
	r.t.Helper()
	return callJSON(r.t, r.ctx, a.cli, tool, args)
}

func (r *bdxRig) refused(a bdxAgent, args map[string]any) string {
	r.t.Helper()
	return bdRefused(r.t, a.cli, "board_post", args)
}

// asMissing is the refusal the sender gets for a name that matches nothing,
// with that name replaced by ref: the answer for a session it may not
// address.
func (r *bdxRig) asMissing(a bdxAgent, args map[string]any, ref string) string {
	r.t.Helper()
	probe := map[string]any{}
	for k, v := range args {
		probe[k] = v
	}
	probe["to"] = bdxNobody
	return strings.ReplaceAll(r.refused(a, probe), bdxNobody, ref)
}

func bdxText(to, text string) map[string]any { return map[string]any{"to": to, "text": text} }

func bdxControl(to string) map[string]any {
	return map[string]any{"to": to, "type": "control", "fields": map[string]any{"verb": "pause", "reason": "budget"}}
}

// The hub's session in one plain member names, by name, the owner's session
// in another: the text is delivered, and so is the reply. The owner's session
// names the hub's directly too, by its name and by its ULID (the reverse
// direction), and so does a session of a third account in the family. Each
// <seam-message> block names its sender's account, and its session stays
// hidden.
func TestBoardDirect_HubAndOwnerSessionsInPlainMembers(t *testing.T) {
	r := newBDXRig(t, true, true)
	hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
	owner := r.agent("owner", "owner-b", bdxWeb, core.SessionActive)
	member := r.agent(bdxMember, "member-b", bdxWeb, core.SessionActive)
	require.Equal(t, bdxHub+":cc/hub-a", hub.sess.Name, "the hub's session lives in its account's namespace")

	out := r.ok(hub, "board_post", bdxText(owner.sess.Name, "the deploy window opens at 18:00"))
	require.Equal(t, "posted", out["status"])
	require.EqualValues(t, 1, out["recipients"])
	require.Equal(t, "a session in the owner's account", out["to"])
	got := bdMessages(t, r.ok(owner, "board_read", map[string]any{}))
	require.Len(t, got, 1)
	require.Equal(t, "the deploy window opens at 18:00", got[0]["text"])
	require.Equal(t, "a session in account "+bdxHub, got[0]["from"])

	reply := r.ok(owner, "board_post", map[string]any{"reply_to": got[0]["id"], "text": "noted"})
	got = bdMessages(t, r.ok(hub, "board_read", map[string]any{}))
	require.Len(t, got, 1)
	require.Equal(t, reply["id"], got[0]["id"])
	require.Equal(t, "noted", got[0]["text"])
	require.Equal(t, out["id"], got[0]["reply_to"])

	// The reverse direction: the owner's session and the third account's
	// name the hub's session.
	r.ok(owner, "board_post", bdxText(hub.sess.Name, "by name"))
	r.ok(owner, "board_post", map[string]any{"to": hub.sess.ID, "type": "status",
		"fields": map[string]any{"state": "working", "reason": "none"}})
	r.ok(member, "board_post", bdxText(hub.sess.Name, "from the member"))
	res := bddCall(t, r.ctx, hub.cli, "project_list", map[string]any{})
	blocks := bddBlocks(res)
	require.Len(t, blocks, 3)
	require.Contains(t, blocks[0], `account="an agent in the owner's account" session="hidden" type="text"`)
	require.Contains(t, blocks[0], "\n| by name\n")
	require.Contains(t, blocks[1], `account="an agent in the owner's account" session="hidden" type="status/1"`)
	require.Contains(t, blocks[2], `account="`+bdxMember+`" session="hidden" type="text"`)

	// And the hub's block, as the owner's session is shown it, names the
	// hub's account.
	r.ok(hub, "board_post", bdxText(owner.sess.ID, "by ULID"))
	blocks = bddBlocks(bddCall(t, r.ctx, owner.cli, "project_list", map[string]any{}))
	require.Len(t, blocks, 1)
	require.Contains(t, blocks[0], `account="`+bdxHub+`" session="hidden" type="text"`)
	require.Empty(t, eventsOf(t, r.db, core.EventBoardRefused))
}

// A session in a compartment of the family is outside the unit: the owner's
// session there answers as a missing session, text and control alike. The
// hub's own session there is addressed as it always was, its own account's,
// and the edge decides: text is refused, a control message goes. A hub
// session working in the compartment names no one of another account.
func TestBoardDirect_CompartmentSessions(t *testing.T) {
	r := newBDXRig(t, true, true)
	hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
	ownerVault := r.agent("owner", "owner-vault", bdxVault, core.SessionActive)
	hubVault := r.agent(bdxHub, "hub-vault", bdxVault, core.SessionActive)
	ownerWeb := r.agent("owner", "owner-web", bdxWeb, core.SessionActive)

	for _, args := range []map[string]any{bdxText(ownerVault.sess.Name, "x"), bdxControl(ownerVault.sess.Name),
		bdxText(ownerVault.sess.ID, "x"), bdxControl(ownerVault.sess.ID)} {
		ref, _ := args["to"].(string)
		require.Equal(t, r.asMissing(hub, args, ref), r.refused(hub, args), "%v", args)
	}

	text := r.refused(hub, bdxText(hubVault.sess.Name, "the plan"))
	require.Contains(t, text, "takes only typed control messages from this session")
	require.Equal(t, "posted", r.ok(hub, "board_post", bdxControl(hubVault.sess.Name))["status"])

	for _, args := range []map[string]any{bdxText(ownerWeb.sess.Name, "x"), bdxControl(ownerWeb.sess.Name)} {
		ref, _ := args["to"].(string)
		require.Equal(t, r.asMissing(hubVault, args, ref), r.refused(hubVault, args), "%v", args)
	}
	// Nor does the owner's session reach the hub's compartment session by name.
	require.Equal(t, r.asMissing(ownerWeb, bdxControl(hubVault.sess.Name), hubVault.sess.Name),
		r.refused(ownerWeb, bdxControl(hubVault.sess.Name)))
}

// A session outside the family, in the global scope, or ended answers exactly
// as a missing session does, by name and by ULID, in both directions, and is
// recorded as nothing, as a missing one is.
func TestBoardDirect_OutsideTheUnitAnswersAsMissing(t *testing.T) {
	r := newBDXRig(t, true, true)
	hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
	owner := r.agent("owner", "owner-b", bdxWeb, core.SessionActive)
	tracker := r.agent("owner", "owner-tracker", bdxTracker, core.SessionActive)
	global := r.agent("owner", "owner-global", "", core.SessionActive)
	ended := r.agent("owner", "owner-ended", bdxWeb, core.SessionCompleted)
	hubEnded := r.agent(bdxHub, "hub-ended", bdxApp, core.SessionCompleted)

	for _, s := range []core.Session{tracker.sess, global.sess, ended.sess} {
		for _, ref := range []string{s.Name, s.ID} {
			args := bdxText(ref, "x")
			require.Equal(t, r.asMissing(hub, args, ref), r.refused(hub, args), "%s", ref)
		}
	}
	for _, ref := range []string{hubEnded.sess.Name, hubEnded.sess.ID} {
		args := bdxText(ref, "x")
		require.Equal(t, r.asMissing(owner, args, ref), r.refused(owner, args), "%s", ref)
	}
	// From outside the family, the hub's live session is no more reachable.
	args := bdxText(hub.sess.Name, "x")
	require.Equal(t, r.asMissing(tracker, args, hub.sess.Name), r.refused(tracker, args))
	require.Empty(t, eventsOf(t, r.db, core.EventBoardRefused), "a missing session is recorded as nothing")
	require.Equal(t, 0, bdxCount(t, r.db))
}

// Without board_direct the hub addresses as before: the owner's session is
// not found, and the owner's session does not find the hub's. With it, an
// entry that does not set it gives its account nothing: the member's session
// and the owner's do not name each other. And with family_fences off,
// board_direct addresses nothing.
func TestBoardDirect_OffIsTodaysAddressing(t *testing.T) {
	for _, tc := range []struct {
		name           string
		direct, fences bool
	}{{"no board_direct", false, true}, {"family_fences off", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBDXRig(t, tc.direct, tc.fences)
			owner := r.agent("owner", "owner-b", bdxWeb, core.SessionActive)
			hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
			if tc.fences {
				args := bdxText(owner.sess.Name, "x")
				require.Equal(t, r.asMissing(hub, args, owner.sess.Name), r.refused(hub, args))
			}
			for _, ref := range []string{hub.sess.Name, hub.sess.ID} {
				args := bdxText(ref, "x")
				require.Equal(t, r.asMissing(owner, args, ref), r.refused(owner, args), "%s", ref)
			}
			require.Equal(t, 0, bdxCount(t, r.db))
		})
	}

	r := newBDXRig(t, true, true)
	owner := r.agent("owner", "owner-a", bdxApp, core.SessionActive)
	member := r.agent(bdxMember, "member-b", bdxWeb, core.SessionActive)
	args := bdxText(owner.sess.Name, "x")
	require.Equal(t, r.asMissing(member, args, owner.sess.Name), r.refused(member, args))
	args = bdxText(member.sess.Name, "x")
	require.Equal(t, r.asMissing(owner, args, member.sess.Name), r.refused(owner, args))
	require.Equal(t, 0, bdxCount(t, r.db))
}

func bdxCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM board_messages`).Scan(&n))
	return n
}
