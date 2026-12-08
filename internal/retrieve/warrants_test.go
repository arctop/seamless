package retrieve

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The owner briefing's WARRANTS line (features.Warrants, under peer_auth): one
// line saying how many warrants wait for the owner's signature, counted as
// the console's Warrants badge counts them (store.WarrantsAwaitingSignature)
// through the caller's view, and never shown to anyone but the owner.

const (
	wbApp      = "app"
	wbLocked   = "locked-fin"
	wbAgent    = "_example_agent"
	wbExecutor = "_example_executor"
)

// wbResolve stands in for the OS user database.
func wbResolve(name string) (access.Account, error) {
	switch name {
	case "owner", "501":
		return access.Account{UID: 501, Name: "owner", Home: "/Users/owner"}, nil
	case wbAgent, "502":
		return access.Account{UID: 502, Name: wbAgent, Home: "/Users/" + wbAgent}, nil
	case wbExecutor, "503":
		return access.Account{UID: 503, Name: wbExecutor, Home: "/var/empty"}, nil
	}
	return access.Account{}, fmt.Errorf("unknown account %q", name)
}

// wbPolicy is a peer_auth block with one restricted account, one executor and,
// when locked is set, the locked project.
func wbPolicy(t *testing.T, locked bool) *access.Policy {
	t.Helper()
	pa := config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted(wbAgent)}
	if locked {
		pa.ForceLocked = []string{wbLocked}
	}
	p, err := access.New(pa, wbResolve)
	require.NoError(t, err)
	p, err = p.WithExecutors([]config.WarrantExecutor{{Account: wbExecutor, Name: "example-deploy",
		Catalogs: []string{"example-deploy"}}}, wbResolve)
	require.NoError(t, err)
	return p
}

// wbPeer is a request on the socket from uid under p, a restricted account's
// reach loaded from the projects table as the transport loads it.
func wbPeer(t *testing.T, db *sql.DB, p *access.Policy, uid uint32) context.Context {
	t.Helper()
	ctx := context.Background()
	v, ok := p.PeerView(uid)
	require.True(t, ok)
	open, err := store.OpenProjectSlugs(ctx, db)
	require.NoError(t, err)
	return access.WithView(ctx, v.WithOpenProjects(open))
}

// wbWarrant records a requested warrant in project at tier, expiring at
// expires, with stand-in canonical bytes (the store never parses them).
func wbWarrant(t *testing.T, db *sql.DB, project, tier string, expires time.Time) store.Warrant {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	canonical := []byte(`{"id":"` + id + `"}`)
	sum := sha256.Sum256(canonical)
	w := store.Warrant{ID: id, Hash: hex.EncodeToString(sum[:]), Canonical: canonical, Kind: "action",
		Catalog: "example-deploy", Action: "deploy", Executor: "example-deploy", CatalogHash: "c0", Tier: tier,
		State: store.WarrantRequested, Project: project, RequesterAccount: wbAgent, RequesterSession: "01SESSION",
		CreatedAt: time.Now().UTC().Add(-2 * time.Hour), ExpiresAt: expires}
	require.NoError(t, store.InsertWarrant(context.Background(), db, w,
		store.WarrantActor{Kind: store.WarrantByRequester, ID: wbAgent}))
	return w
}

// wbFixture is a store with app (open) and locked-fin, one constraint in app
// so every briefing renders, and, when waiting is set, two warrants waiting
// for a signature in app and one in locked-fin. Beside them, always: one at
// the automatic tier, one expired while still requested, one signed and one
// declined, none of which waits for the owner.
func wbFixture(t *testing.T, waiting bool) *sql.DB {
	t.Helper()
	db := setupDB(t)
	ctx := context.Background()
	for _, slug := range []string{wbApp, wbLocked} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	insMem(t, db, "01WB1", "constraint", "app-rule", "zephyr rule binds every session", wbApp)
	day := time.Now().Add(24 * time.Hour)
	if waiting {
		wbWarrant(t, db, wbApp, store.WarrantTierSigned, day)
		wbWarrant(t, db, wbApp, store.WarrantTierSigned, day)
		wbWarrant(t, db, wbLocked, store.WarrantTierSigned, day)
	}
	wbWarrant(t, db, wbApp, store.WarrantTierAutomatic, day)
	wbWarrant(t, db, wbApp, store.WarrantTierSigned, time.Now().Add(-time.Minute))
	signed := wbWarrant(t, db, wbApp, store.WarrantTierSigned, day)
	_, err := store.SignWarrants(ctx, db, store.WarrantProof{Warrant: signed.ID, Kind: store.WarrantProofSSHSIG,
		Credential: "SHA256:k", Proof: []byte(`{}`), Checked: store.WarrantProofFormat, AddedAt: time.Now()},
		nil, store.WarrantActor{Kind: store.WarrantByOwner})
	require.NoError(t, err)
	declined := wbWarrant(t, db, wbApp, store.WarrantTierSigned, day)
	_, err = store.TransitionWarrant(ctx, db, declined.ID, []string{store.WarrantRequested}, store.WarrantDeclined,
		store.WarrantActor{Kind: store.WarrantByOwner}, "", time.Now())
	require.NoError(t, err)
	return db
}

func wbService(db *sql.DB, wired, on bool) *Service {
	svc := New(db, nil, budgets(), nil)
	svc.SetBriefingConfig(acctBriefing())
	svc.SetFeaturesConfig(config.Features{Warrants: on})
	svc.SetWarrants(wired)
	return svc
}

func TestBriefing_WarrantsLine(t *testing.T) {
	const two = "\nWARRANTS: 2 awaiting your signature -- /console/warrants\n"
	owner := func(t *testing.T, db *sql.DB) context.Context { return wbPeer(t, db, wbPolicy(t, true), 501) }
	cases := []struct {
		name    string
		wired   bool // the warrants service exists (peer_auth)
		on      bool // features.Warrants
		waiting bool
		ctx     func(t *testing.T, db *sql.DB) context.Context
		want    string // the line, or "" for none
	}{
		{name: "owner_counts_what_waits_for_a_signature_outside_the_locked_project", wired: true, on: true, waiting: true,
			ctx: owner, want: two},
		{name: "owner_by_the_bearer_key_counts_the_same", wired: true, on: true, waiting: true,
			ctx: func(t *testing.T, _ *sql.DB) context.Context {
				return access.WithView(context.Background(), wbPolicy(t, true).OwnerView())
			}, want: two},
		{name: "the_same_project_unlocked_counts", wired: true, on: true, waiting: true,
			ctx:  func(t *testing.T, db *sql.DB) context.Context { return wbPeer(t, db, wbPolicy(t, false), 501) },
			want: "\nWARRANTS: 3 awaiting your signature -- /console/warrants\n"},
		{name: "feature_off", wired: true, on: false, waiting: true, ctx: owner},
		{name: "no_warrants_service_without_peer_auth", wired: false, on: true, waiting: true, ctx: owner},
		{name: "none_waiting", wired: true, on: true, waiting: false, ctx: owner},
		{name: "restricted_account_never", wired: true, on: true, waiting: true,
			ctx: func(t *testing.T, db *sql.DB) context.Context { return wbPeer(t, db, wbPolicy(t, true), 502) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := wbFixture(t, tc.waiting)
			svc := wbService(db, tc.wired, tc.on)
			b, _, err := svc.ProjectBriefing(tc.ctx(t, db), wbApp, BriefingInput{Source: "startup"})
			require.NoError(t, err)
			require.Contains(t, b, "- app-rule: zephyr rule binds every session", "the briefing renders")
			if tc.want == "" {
				require.NotContains(t, b, "WARRANTS")
				return
			}
			require.Contains(t, b, tc.want)
			require.Equal(t, 1, strings.Count(b, "WARRANTS:"))
			// Beside the awaiting-approval lines: after the pinned sections,
			// before the library.
			require.Less(t, strings.Index(b, "Constraints (binding"), strings.Index(b, "WARRANTS:"))
		})
	}
}

// An executor reaches no project, so its briefing is refused at the door, and
// the line itself is never composed for it either.
func TestBriefing_WarrantsLineNeverAnExecutors(t *testing.T) {
	db := wbFixture(t, true)
	svc := wbService(db, true, true)
	ctx := wbPeer(t, db, wbPolicy(t, true), 503)
	_, _, err := svc.ProjectBriefing(ctx, wbApp, BriefingInput{Source: "startup"})
	require.ErrorIs(t, err, access.ErrNotReachable)
	require.Empty(t, svc.warrantsLine(ctx, svc.featuresOnce(ctx)))
}

// The line is news in itself: an owner session whose project has nothing else
// to say still hears of the warrants waiting, as a pending plan would make it
// hear. Nothing waiting, the briefing stays empty.
func TestBriefing_WarrantsLineAloneIsABriefing(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	_, err := store.EnsureProject(ctx, db, wbApp, wbApp)
	require.NoError(t, err)
	svc := wbService(db, true, true)
	owner := wbPeer(t, db, wbPolicy(t, true), 501)
	b, _, err := svc.ProjectBriefing(owner, wbApp, BriefingInput{Source: "startup"})
	require.NoError(t, err)
	require.Empty(t, b)

	wbWarrant(t, db, wbApp, store.WarrantTierSigned, time.Now().Add(time.Hour))
	b, _, err = svc.ProjectBriefing(owner, wbApp, BriefingInput{Source: "startup"})
	require.NoError(t, err)
	require.Contains(t, b, "\nWARRANTS: 1 awaiting your signature -- /console/warrants\n")
}
