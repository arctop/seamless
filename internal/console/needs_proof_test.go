package console

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/store"
)

// The proof column of the needs model (needs.DecisionsFor) says what each
// decision's route requires today. These tests hold each row to the route:
// to how console.go registers it, and, where a request can show it, to what
// the route answers. They change no route.

// npRoute is one decision and the route, or the ceremony's routes, that
// settle it.
type npRoute struct {
	kind, decision string
	// sub and tier pick the row of the table.
	sub  string
	tier needs.Tier
	// routes are the POST patterns as console.go registers them.
	routes []string
	// guard is what every one of them is registered behind: npHands,
	// npHandsIf, npNoDevice, npDeviceProof or npOpen.
	guard string
}

const (
	npHands       = "hands"        // ownerHands or warrantRoute: no agent's process, no paired device
	npHandsIf     = "hands-if"     // ownerHandsIf: the owner's hands while a switch says so
	npNoDevice    = "no-device"    // notThroughDevice alone; the handler refuses the socket itself
	npDeviceProof = "device-proof" // deviceNeedsProof: a device only with the owner's proof
	npOpen        = "open"         // no guard at the route
)

var npPeer = needs.Tier{PeerAuth: true}

var npRoutes = []npRoute{
	{needs.Access, needs.Approve, "lock", npPeer, []string{"/console/access/{id}/approve"}, npDeviceProof},
	{needs.Access, needs.Deny, "lock", npPeer, []string{"/console/access/{id}/deny"}, npNoDevice},
	{needs.Held, needs.Release, "", needs.Tier{}, []string{"/console/held/{id}/release"}, npHands},
	{needs.Held, needs.Discard, "", needs.Tier{}, []string{"/console/held/{id}/discard"}, npHands},
	{needs.Locks, needs.Approve, "", needs.Tier{}, []string{"/console/locks/{id}/approve"}, npHands},
	{needs.Locks, needs.Discard, "", needs.Tier{}, []string{"/console/locks/{id}/discard"}, npHands},
	{needs.Gates, needs.Clear, "", needs.Tier{}, []string{"/console/tasks/{id}/gate/clear"}, npHands},
	{needs.Proposed, needs.Approve, "", needs.Tier{}, []string{"/console/tasks/approve"}, npHands},
	{needs.Proposed, needs.Approve, "", npPeer, []string{"/console/tasks/approve/begin", "/console/tasks/approve/finish"}, npHands},
	{needs.Warrants, needs.Sign, "", npPeer, []string{"/console/warrants/{id}/passkey/begin", "/console/warrants/{id}/passkey/finish",
		"/console/warrants/{id}/sshsig"}, npHands},
	{needs.Warrants, needs.Decline, "", npPeer, []string{"/console/warrants/{id}/decline"}, npHands},
	{needs.Plans, needs.Approve, "", npPeer, []string{"/console/plans/{slug}/approve"}, npOpen},
	{needs.Lapsed, needs.Release, "", npPeer, []string{"/console/tasks/{id}/release"}, npOpen},
	{needs.Unclaimed, needs.Release, "", npPeer, []string{"/console/tasks/{id}/release"}, npOpen},
	{needs.Conversation, needs.Open, "", npPeer, []string{"/console/board/conversations/{id}/open/begin",
		"/console/board/conversations/{id}/open/finish"}, npHands},
	{needs.Conversation, needs.Deny, "", npPeer, []string{"/console/board/conversations/{id}/deny"}, npHands},
	{needs.Device, needs.Approve, "", npPeer, []string{"/console/devices/{id}/approve/begin", "/console/devices/{id}/approve/finish"}, npOpen},
	{needs.Device, needs.Deny, "", npPeer, []string{"/console/devices/{id}/revoke"}, npHands},
	{needs.Mishaps, needs.MarkReviewed, "", needs.Tier{}, []string{"/console/mishaps/reviewed"}, npHands},
	{needs.Proposals, needs.Apply, "", needs.Tier{AgentsBarred: true}, []string{"/console/gardener/{id}/apply"}, npHandsIf},
	{needs.Proposals, needs.Dismiss, "", needs.Tier{AgentsBarred: true}, []string{"/console/gardener/{id}/dismiss"}, npHandsIf},
}

// npGuard reads how console.go registers a POST route.
func npGuard(t *testing.T, src, pattern string) string {
	t.Helper()
	needle := `post("POST ` + pattern + `"`
	var line string
	for _, l := range strings.Split(src, "\n") {
		if strings.Contains(l, needle) {
			require.Empty(t, line, "%s is registered twice", pattern)
			line = l
		}
	}
	require.NotEmpty(t, line, "console.go registers no POST %s", pattern)
	switch {
	case strings.Contains(line, "ownerHandsIf("):
		return npHandsIf
	case strings.Contains(line, "ownerHands("), strings.Contains(line, "s.warrantRoute("):
		return npHands
	case strings.Contains(line, "deviceNeedsProof("):
		return npDeviceProof
	case strings.Contains(line, "notThroughDevice("):
		return npNoDevice
	}
	return npOpen
}

// Every decision of every kind has its row here, each route is registered
// behind the guard the row names, and the guard agrees with the proof the
// model states: a decision that takes the owner's hands is behind them, one
// that takes none is behind nothing, and a passkey decision is a ceremony
// (a begin and a finish) whose handler takes the assertion.
func TestNpProofs_EachRowIsItsRoutesRegistration(t *testing.T) {
	raw, err := os.ReadFile("console.go")
	require.NoError(t, err)
	src := string(raw)

	covered := map[string]bool{}
	for _, r := range npRoutes {
		var d *needs.Decision
		for _, got := range needs.DecisionsFor(r.kind, r.sub, r.tier) {
			if got.Name == r.decision {
				d = &got
			}
		}
		require.NotNil(t, d, "%s offers no %s", r.kind, r.decision)
		covered[r.kind+" "+r.decision] = true
		for _, pattern := range r.routes {
			require.Equal(t, r.guard, npGuard(t, src, pattern), "POST %s", pattern)
		}
		name := r.kind + " " + r.decision
		switch d.Proof {
		case needs.ProofNone:
			require.Equal(t, npOpen, r.guard, "%s takes no proof: its route is open to any holder of the key or cookie", name)
		case needs.ProofHands:
			if r.kind == needs.Access {
				// accessDeny answers an agent's socket connection in its own
				// words; the route keeps a paired device out.
				require.Equal(t, npNoDevice, r.guard, name)
				require.Contains(t, src, "notThroughDevice(s.accessDeny)")
				continue
			}
			require.Contains(t, []string{npHands, npHandsIf}, r.guard, "%s takes the owner's hands", name)
		case needs.ProofPasskey:
			require.GreaterOrEqual(t, len(r.routes), 2, "%s is a ceremony: a begin and a finish", name)
			finish := r.routes[1]
			require.True(t, strings.HasSuffix(finish, "/finish"), finish)
			for _, l := range strings.Split(src, "\n") {
				if strings.Contains(l, `post("POST `+finish+`"`) {
					require.True(t, strings.Contains(l, "formBodyPasskey") || strings.Contains(l, "formBodyFamily"),
						"POST %s takes a passkey's assertion", finish)
				}
			}
		case needs.ProofApproverKey:
			require.Equal(t, npDeviceProof, r.guard, name)
		}
	}
	for _, kind := range needs.Kinds {
		for _, tier := range []needs.Tier{{}, {PeerAuth: true, Advisory: true, AgentsBarred: true}} {
			for _, d := range needs.DecisionsFor(kind, "", tier) {
				require.True(t, covered[kind+" "+d.Name], "%s %s has no row in npRoutes", kind, d.Name)
			}
		}
	}
}

// npDecide posts an item's decision as a process an agent started would, on
// the socket with the owner's uid, and as the owner's browser.
func npDecide(t *testing.T, mux http.Handler, post string, form url.Values, agent bool) *httptest.ResponseRecorder {
	t.Helper()
	target, _, _ := strings.Cut(post, "#")
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8081"+target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if agent {
		req.Header.Set("Authorization", "Bearer "+testKey)
		req = niAgent(t, req)
	} else {
		req.AddCookie(consoleCookie())
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}

const npOwnersDecision = "this is the owner's decision"

// The rows a request can show, on a daemon without peer_auth: each item the
// list holds offers its decisions, and the route of each answers a process
// an agent started as the model's proof says. The owner's hands refuse it;
// no proof lets it through.
func TestNpProofs_TheRoutesAnswerAsTheModelSays(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	ndFixture(t, c)
	l := niRead(t, c.mux)
	seen := map[string]bool{}
	for _, it := range l.Items {
		for _, d := range it.Decisions {
			post := it.Posts[d.Name]
			if post == "" {
				continue
			}
			form := url.Values{}
			if it.Mark != "" {
				form.Set("mark", it.Mark)
			}
			rr := npDecide(t, c.mux, post, form, true)
			name := it.Kind + " " + d.Name
			seen[name] = true
			switch d.Proof {
			case needs.ProofHands:
				require.Equal(t, http.StatusForbidden, rr.Code, "%s: %s", name, rr.Body.String())
				require.Contains(t, rr.Body.String(), npOwnersDecision, name)
			case needs.ProofNone:
				require.NotEqual(t, http.StatusForbidden, rr.Code, "%s: %s", name, rr.Body.String())
				require.NotContains(t, rr.Body.String(), npOwnersDecision, name)
			default:
				t.Fatalf("%s: a %s decision has no single POST", name, d.Proof)
			}
		}
	}
	for _, name := range []string{
		needs.Held + " " + needs.Release, needs.Held + " " + needs.Discard,
		needs.Locks + " " + needs.Approve, needs.Locks + " " + needs.Discard,
		needs.Gates + " " + needs.Clear, needs.Plans + " " + needs.Approve,
		needs.Lapsed + " " + needs.Release, needs.Unclaimed + " " + needs.Release,
		needs.Mishaps + " " + needs.MarkReviewed,
	} {
		require.True(t, seen[name], "%s was asked", name)
	}

	// Refused, nothing moved: the same things still wait, but for the two
	// decisions that take no proof, which the agent's requests made.
	after := niKinds(niRead(t, c.mux).Items)
	require.Equal(t, map[string]int{needs.Held: 1, needs.Locks: 1, needs.Gates: 1, needs.Mishaps: 1, needs.Proposals: 1}, after,
		"the plan was approved and the claims released (no proof); everything behind the owner's hands still waits")

	// The owner's own request is taken where the agent's was refused.
	gate := l.Items[0]
	for _, it := range l.Items {
		if it.Kind == needs.Gates {
			gate = it
		}
	}
	rr := npDecide(t, c.mux, gate.Posts[needs.Clear], url.Values{"mark": {gate.Mark}}, false)
	require.Less(t, rr.Code, 400, rr.Body.String())
	require.Zero(t, niKinds(niRead(t, c.mux).Items)[needs.Gates])
}

// A gardener proposal is the owner's hands only while the owner keeps agents
// from applying: the model reads the same switch the route does.
func TestNpProofs_GardenerFollowsTheSwitch(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	ndFixture(t, c)
	proposals := func() niItem {
		for _, it := range niRead(t, c.mux).Items {
			if it.Kind == needs.Proposals {
				return it
			}
		}
		t.Fatal("no proposals item")
		return niItem{}
	}
	for _, d := range proposals().Decisions {
		require.Equal(t, needs.ProofNone, d.Proof, "agents may apply by default: %s", d.Name)
	}
	rr := npDecide(t, c.mux, "/console/gardener/01NOSUCHPROPOSAL0000000000/dismiss", nil, true)
	require.NotContains(t, rr.Body.String(), npOwnersDecision)

	rr = npDecide(t, c.mux, "/console/settings/gardener", url.Values{"agents": {"off"}}, false)
	require.Less(t, rr.Code, 400, rr.Body.String())
	for _, d := range proposals().Decisions {
		require.Equal(t, needs.ProofHands, d.Proof, "the owner barred agents: %s", d.Name)
	}
	rr = npDecide(t, c.mux, "/console/gardener/01NOSUCHPROPOSAL0000000000/dismiss", nil, true)
	require.Equal(t, http.StatusForbidden, rr.Code)
	require.Contains(t, rr.Body.String(), npOwnersDecision)
}

// Under peer_auth: an access request to a locked project takes an approver's
// proof (no approval without one, from the owner's own browser too), its
// denial is refused on the socket, and the model says both.
func TestNpProofs_AccessUnderPeerAuth(t *testing.T) {
	lc := newLockedConsole(t)
	ctx := context.Background()
	a, err := store.CreateAccessApproval(ctx, lc.db, store.AccessRequest{Project: lockedSlug, Kind: store.AccessKinds[0],
		Lease: time.Hour, TTL: time.Hour, ProcessKey: "501:1:1", PeerUID: 501, PeerPID: 41, Reason: "read the ledger"}, time.Now())
	require.NoError(t, err)

	rr := lc.do(lc.browser(http.MethodGet, needsPath+"/"+needs.ItemID(needs.Access, a.ID)+"?format=json", "", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var it niItem
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &it))
	proofs := map[string]string{}
	for _, d := range it.Decisions {
		proofs[d.Name] = d.Proof
	}
	require.Equal(t, map[string]string{needs.Approve: needs.ProofApproverKey, needs.Deny: needs.ProofHands}, proofs)
	require.Equal(t, "read the ledger", it.Value("reason"))
	require.Equal(t, lockedSlug, it.Project, "the owner's own queue names the project that is asked for")

	rr = lc.do(lc.browser(http.MethodPost, it.Posts[needs.Approve], "", url.Values{"duration": {"1h"}}))
	require.GreaterOrEqual(t, rr.Code, 400, "no approval without a proof: %s", rr.Body.String())
	pending, err := store.PendingAccessApprovals(ctx, lc.db, time.Now())
	require.NoError(t, err)
	require.Len(t, pending, 1, "the request still waits")

	deny := lc.browser(http.MethodPost, it.Posts[needs.Deny], "", url.Values{})
	rr = lc.do(niAgent(t, deny))
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	pending, err = store.PendingAccessApprovals(ctx, lc.db, time.Now())
	require.NoError(t, err)
	require.Len(t, pending, 1, "an agent's socket request denies nothing")
}

// Under peer_auth a proposed task takes the owner's passkey: the confirm
// route, which settles it without peer_auth, refuses and says so, and the
// model offers no single POST for it.
func TestNpProofs_ProposedTasksUnderPeerAuth(t *testing.T) {
	lc := signinNewLockedConsole(t, func(cfg *Config) { cfg.Features = config.Features{FamilyFences: true} })
	id := opTask(t, lc.db, openSlug, "a proposed step", func(k *core.Task) {
		k.Approval = core.TaskApproval{State: core.TaskApprovalProposed}
	})
	rr := lc.do(lc.browser(http.MethodGet, needsPath+"/"+needs.ItemID(needs.Proposed, id)+"?format=json", "", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var it niItem
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &it))
	require.Len(t, it.Decisions, 1)
	require.Equal(t, needs.ProofPasskey, it.Decisions[0].Proof)
	require.Empty(t, it.Posts, "a passkey decision is a ceremony on the item's screen")
	hash := it.Value("content_hash")
	require.NotEmpty(t, hash)

	form := url.Values{"confirm": {"1"}, "only": {id}, "hash." + id: {hash}}
	req := lc.browser(http.MethodPost, approveAction, "", form)
	req.Header.Set("Accept", "application/json")
	rr = lc.do(req)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "takes your passkey")
	tasks, err := store.AllProposedTasks(context.Background(), lc.db)
	require.NoError(t, err)
	require.Len(t, tasks, 1, "nothing was approved")
}
