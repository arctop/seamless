package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/hooks"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The peer_auth edge's store reads for one request -- whether access requests
// are on, the chain's leases, a restricted account's reach and family_fences
// -- share one bound (peerLeases.bound, peerReadBound in serve), apart from the
// route's, which starts after them. A read that runs out answers closed: no
// lease, so a locked project stays locked; a 503 for a restricted account.
// The route is served with the request's own context.

// ebBound is the bound the tests of it give the edge: short, since a read that
// waits for its context ends only there.
const ebBound = 100 * time.Millisecond

const ebBoot = "6c2f1a3e-0b7d-4c55-9a51-3d8f00a1b2c3"

var (
	ebBridge = access.ProcessToken{PID: 300, Version: 3000, Boot: ebBoot}
	ebAgent  = access.ProcessToken{PID: 200, Version: 2000, Boot: ebBoot}
	ebChain  = []access.ChainHop{{Token: ebBridge, Name: "seam"}, {Token: ebAgent, Name: "claude"}}
)

func ebResolve(name string) (access.Account, error) {
	switch name {
	case "owner":
		return access.Account{UID: 501, Name: "owner"}, nil
	case "_example_agent":
		return access.Account{UID: 502, Name: "_example_agent"}, nil
	}
	return access.Account{}, fmt.Errorf("no such account %q", name)
}

// ebServed is what a route saw: the View, and whether its context had ended.
type ebServed struct {
	reached bool
	view    access.View
	ctxErr  error
}

// ebRequestBound is the request's own deadline in ebServe: a read the edge
// failed to bound ends here and fails its test, rather than hang it.
const ebRequestBound = 30 * time.Second

// ebServe runs one socket request from uid with chain through peerHandler and
// returns the status and what the route saw.
func ebServe(t *testing.T, policy *access.Policy, uid uint32, leases peerLeases) (int, ebServed) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), ebRequestBound)
	defer cancel()
	var got ebServed
	h := peerHandler(policy, leases, slog.New(slog.NewTextHandler(io.Discard, nil)),
		http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			got.reached = true
			got.view, _ = access.FromContext(r.Context())
			got.ctxErr = r.Context().Err()
		}))
	cred := peerCred{uid: uid, chain: func() ([]access.ChainHop, error) { return ebChain, nil }}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/hooks/pre-tool-use", nil)
	req = req.WithContext(context.WithValue(req.Context(), peerCredKey{}, cred))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, got
}

// ebWaitOut is a read that waits for its context, as one queued behind a
// held writer does, and records whether it was given a deadline. A read with
// no deadline, or a later one than the edge's, fails at once rather than hang
// the test.
func ebWaitOut(bounded *bool) func(context.Context) error {
	return func(ctx context.Context) error {
		dl, ok := ctx.Deadline()
		*bounded = ok
		switch {
		case !ok:
			return errors.New("the read has no bound")
		case dl.After(time.Now().Add(ebBound)):
			return fmt.Errorf("deadline %s is past the edge's bound", time.Until(dl))
		}
		<-ctx.Done()
		return ctx.Err()
	}
}

// The edge takes half of pre-tool-use's budget, so the two fit inside the
// seam client's deadline (twice the budget, pinned by cmd/seam's hook test),
// and serve's leases carry it.
func TestPeerReadBound_LeavesTheHookItsBudget(t *testing.T) {
	require.Positive(t, peerReadBound)
	require.Less(t, peerReadBound+hooks.ToolRulesHookTimeout, 2*hooks.ToolRulesHookTimeout)
	require.Equal(t, edgeReadBound, storeLeasesWith(nil, config.Features{}).bound)
	require.Equal(t, edgeReadBound, storeLeases(nil).bound)
}

// The device edge (devices.Config.ReadBound) takes half the peer_auth edge's
// bound, so a relayed pre-tool-use's two edges and the hook's budget fit
// inside the seam client's deadline too.
func TestDeviceEdgeBound_LeavesTheHookItsBudget(t *testing.T) {
	require.Equal(t, edgeReadBound/2, deviceEdgeBound(), "it follows the edge's bound, the rigs' raise included")
	require.Positive(t, peerReadBound/2)
	require.Less(t, peerReadBound/2+peerReadBound+hooks.ToolRulesHookTimeout, 2*hooks.ToolRulesHookTimeout)
}

// A lease read that runs out of the edge's bound fails closed: the owner's
// view keeps its chain and holds no lease, so the locked project stays
// locked, and the route still runs, with the request's own context.
func TestPeerHandler_ALeaseReadThatRunsOutFailsClosed(t *testing.T) {
	policy, err := access.New(config.PeerAuth{Owner: "owner", ForceLocked: []string{"example-finance"}}, ebResolve)
	require.NoError(t, err)
	var (
		bounded bool
		waitErr error
	)
	wait := ebWaitOut(&bounded)
	leases := peerLeases{
		load: func(ctx context.Context, _ []string, _ time.Time) ([]access.Lease, error) {
			waitErr = wait(ctx)
			return nil, waitErr
		},
		bound: ebBound,
	}
	code, got := ebServe(t, policy, 501, leases)
	require.Equal(t, http.StatusOK, code)
	require.True(t, bounded, "the lease read runs under the edge's bound")
	require.ErrorIs(t, waitErr, context.DeadlineExceeded)
	require.True(t, got.reached)
	require.True(t, got.view.Locked("example-finance"), "fails closed")
	require.Empty(t, got.view.Leases())
	require.Equal(t, access.Tokens(ebChain), got.view.Principal().Chain, "the chain stays: only the lease is missing")
	require.NoError(t, got.ctxErr, "the route is served with the request's context, never the edge's")

	t.Run("whether access requests are on shares the bound", func(t *testing.T) {
		open, err := access.New(config.PeerAuth{Owner: "owner"}, ebResolve)
		require.NoError(t, err)
		var chainsBounded bool
		leases := peerLeases{chains: func(ctx context.Context) bool {
			_, chainsBounded = ctx.Deadline()
			return true
		}, bound: ebBound}
		code, got := ebServe(t, open, 501, leases)
		require.Equal(t, http.StatusOK, code)
		require.True(t, chainsBounded)
		require.True(t, got.view.Principal().HasProcess)
	})
	t.Run("no bound leaves the request's context", func(t *testing.T) {
		var deadline time.Time
		leases := peerLeases{load: func(ctx context.Context, _ []string, _ time.Time) ([]access.Lease, error) {
			deadline, _ = ctx.Deadline()
			return nil, nil
		}}
		_, _ = ebServe(t, policy, 501, leases)
		require.Greater(t, time.Until(deadline), ebRequestBound/2, "the request's deadline, not an edge's")
	})
}

// A restricted account's reach that runs out of the bound refuses the
// request (503) before any route.
func TestPeerHandler_ARestrictedReadThatRunsOutFailsClosed(t *testing.T) {
	policy, err := access.New(config.PeerAuth{Owner: "owner", Restricted: config.BareRestricted("_example_agent")}, ebResolve)
	require.NoError(t, err)
	var (
		bounded bool
		waitErr error
	)
	wait := ebWaitOut(&bounded)
	leases := peerLeases{
		reach: func(ctx context.Context) (store.RestrictedReachStates, error) {
			waitErr = wait(ctx)
			return store.RestrictedReachStates{Open: []string{"example-ops"}}, waitErr
		},
		bound: ebBound,
	}
	code, got := ebServe(t, policy, 502, leases)
	require.Equal(t, http.StatusServiceUnavailable, code)
	require.True(t, bounded)
	require.ErrorIs(t, waitErr, context.DeadlineExceeded)
	require.False(t, got.reached, "nothing reached a route")
}

// ebFamilyLeases are the reads of a family-shaped restricted account's request
// that all succeed: its family's plain member, family_fences on, and no tab
// grant.
func ebFamilyLeases() peerLeases {
	return peerLeases{
		reach: func(context.Context) (store.RestrictedReachStates, error) {
			return store.RestrictedReachStates{Open: []string{"example-tracker", "example-billing"}}, nil
		},
		familyFences: func(context.Context) (bool, error) { return true, nil },
		tabGrants:    func(context.Context, []string) ([]store.AccessGrant, error) { return nil, nil },
	}
}

// Each of the reads a family-shaped account's reach is drawn from refuses the
// request when it fails, naming itself, and nothing reaches a route. Read as
// "off" or "none" instead, a failed read would serve the account a smaller
// reach than it has, and a lock declared for its projects would answer as one
// that does not exist.
func TestPeerHandler_AFamilyShapedReadThatFailsRefusesTheRequest(t *testing.T) {
	policy, err := access.New(config.PeerAuth{Owner: "owner", Restricted: []config.RestrictedAccount{{Account: "_example_agent",
		Family: "example-co", Open: []string{"example-tracker"}, Grantable: []string{"example-billing"}}}}, ebResolve)
	require.NoError(t, err)
	fault := errors.New("the read failed")

	code, got := ebServe(t, policy, 502, ebFamilyLeases())
	require.Equal(t, http.StatusOK, code)
	require.True(t, got.view.Writable("example-tracker"), "every read answered: the account's own reach")
	require.True(t, got.view.TabAsks(), "and its grants are read")

	for name, tc := range map[string]struct {
		fail func(*peerLeases)
		want string
	}{
		"the projects": {func(l *peerLeases) {
			l.reach = func(context.Context) (store.RestrictedReachStates, error) {
				return store.RestrictedReachStates{}, fault
			}
		}, "the project list could not be read"},
		"family_fences": {func(l *peerLeases) {
			l.familyFences = func(context.Context) (bool, error) { return false, fault }
		}, "whether family fences are on could not be read"},
		"the tab grants": {func(l *peerLeases) {
			l.tabGrants = func(context.Context, []string) ([]store.AccessGrant, error) { return nil, fault }
		}, "the account's tab grants could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			leases := ebFamilyLeases()
			tc.fail(&leases)
			code, got := ebServe(t, policy, 502, leases)
			require.Equal(t, http.StatusServiceUnavailable, code)
			require.False(t, got.reached, "nothing reached a route")
			_, err := restrictedReachView(context.Background(), context.Background(), leases, ebFamilyView(t, policy))
			require.ErrorIs(t, err, fault)
			rec := httptest.NewRecorder()
			refuseUnreadReach(rec, slog.New(slog.NewTextHandler(io.Discard, nil)), err)
			require.Equal(t, "service unavailable: "+tc.want+"; ask again\n", rec.Body.String(), "which read, never its error")
		})
	}
}

// ebFamilyView is the family-shaped account's view as peerHandler gives it to
// restrictedReachView: with its chain.
func ebFamilyView(t *testing.T, policy *access.Policy) access.View {
	t.Helper()
	view, ok := policy.PeerChainView(502, access.Tokens(ebChain))
	require.True(t, ok)
	return view
}

// On the daemon's store, with the writer held: the lease read goes through
// the read pool and opens the locked project to the leased agent. On a handle
// with no read pool (OpenExisting's) whose one connection is held -- a pool
// that cannot serve -- it runs out of the bound and the project stays locked,
// at the bound rather than whenever the writer lets go.
func TestPeerHandler_LeaseReadBesideAHeldWriter(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = store.EnsureProject(ctx, db, "example-finance", "example-finance")
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-finance", core.IsolationConfidential))
	now := time.Now().UTC()
	a, err := store.CreateAccessApproval(ctx, db, store.AccessRequest{
		Project: "example-finance", Kind: store.AccessKindRequest, Lease: time.Hour, TTL: 10 * time.Minute,
		PeerUID: 501, PeerPID: ebAgent.PID, ProcessKey: ebAgent.Key(), SessionID: "01EBSESSION",
	}, now)
	require.NoError(t, err)
	lease, err := store.ApproveAccessFor(ctx, db, a.ID, a.Challenge, "test-owner", time.Hour, now)
	require.NoError(t, err)
	policy, err := access.New(config.PeerAuth{Owner: "owner", ForceLocked: []string{"example-finance"}}, ebResolve)
	require.NoError(t, err)

	storetest.HoldWriter(t, db)
	leases := storeLeases(db)
	leases.bound = peerReadBound
	code, got := ebServe(t, policy, 501, leases)
	require.Equal(t, http.StatusOK, code)
	require.True(t, got.view.Visible("example-finance"), "the lease read must not wait for the held writer")
	require.Len(t, got.view.Leases(), 1)
	require.Equal(t, lease.ID, got.view.Leases()[0].ID)

	existing, err := store.OpenExisting(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = existing.Close() })
	conn, err := existing.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	leases = storeLeases(existing)
	leases.bound = peerReadBound
	start := time.Now()
	code, got = ebServe(t, policy, 501, leases)
	took := time.Since(start)
	require.Equal(t, http.StatusOK, code)
	require.True(t, got.view.Locked("example-finance"), "a lease read that runs out fails closed")
	require.Empty(t, got.view.Leases())
	require.GreaterOrEqual(t, took, peerReadBound, "it waited for the held connection")
	require.Less(t, took, ebRequestBound, "until the bound, not until the writer let go")
	require.NoError(t, got.ctxErr)
}
