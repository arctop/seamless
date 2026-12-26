package retrieve

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/store"
)

// The owner briefing's NEEDS YOU line (plan:console-next I4, the owner's
// decision D14): one line, in the owner's sessions only, only when something
// waits on the owner. Its fixture stands on the WARRANTS line's (wbFixture,
// wbPeer): app is open, locked-fin is locked.

func nyTask(t *testing.T, db *sql.DB, task core.Task) {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	task.ID, task.CreatedBy, task.CreatedAt, task.UpdatedAt = id, "test", time.Now().UTC(), time.Now().UTC()
	if task.Status == "" {
		task.Status = core.TaskOpen
	}
	require.NoError(t, store.CreateTask(context.Background(), db, task))
}

// nyWaits puts in project two gates on the owner and a lapsed claim, beside
// a gate on someone else and a ready task, which wait on nobody here.
func nyWaits(t *testing.T, db *sql.DB, project string) {
	t.Helper()
	lapsed := time.Now().Add(-time.Minute)
	nyTask(t, db, core.Task{ProjectSlug: project, Title: "gate", Kind: core.TaskKindGate, Gate: core.TaskGate{Who: "owner", What: "sign the zephyr renewal"}})
	nyTask(t, db, core.Task{ProjectSlug: project, Title: "asks", Gate: core.TaskGate{Who: "owner", What: "pick the zephyr night"}})
	nyTask(t, db, core.Task{ProjectSlug: project, Title: "review", Kind: core.TaskKindGate, Gate: core.TaskGate{Who: "reviewer:dana", What: "read it"}})
	nyTask(t, db, core.Task{ProjectSlug: project, Title: "left", Status: core.TaskInProgress, ClaimedBy: "01HOLDER", LeaseExpiresAt: &lapsed})
	nyTask(t, db, core.Task{ProjectSlug: project, Title: "ready"})
}

// nyLock declares a lock that waits for the owner.
func nyLock(t *testing.T, db *sql.DB) {
	t.Helper()
	aliases, err := store.RepoLockAliasesFor(store.CWDIdentity{Host: "example-laptop", RepoRoot: "/work/app",
		Origin: "git@github.com:example/app.git"}, "")
	require.NoError(t, err)
	_, err = store.DeclareRepoLock(context.Background(), db, store.RepoLockDeclaration{Name: "main", Aliases: aliases,
		Projects: []string{wbApp}, State: core.RepoLockRequested, CreatedBy: "test", Account: wbAgent}, time.Now())
	require.NoError(t, err)
}

func nyBriefing(t *testing.T, svc *Service, ctx context.Context) string {
	t.Helper()
	b, _, err := svc.ProjectBriefing(ctx, wbApp, BriefingInput{Source: "startup"})
	require.NoError(t, err)
	return b
}

func TestBriefing_NeedsYouLine(t *testing.T) {
	const app = "\nNEEDS YOU: 2 answers, 1 lapsed claim -- the owner answers at /console/#needs\n"
	owner := func(t *testing.T, db *sql.DB) context.Context { return wbPeer(t, db, wbPolicy(t, true), 501) }
	cases := []struct {
		name    string
		waiting bool
		ctx     func(t *testing.T, db *sql.DB) context.Context
		want    string // the line, or "" for none
	}{
		{name: "owner_counts_what_waits_outside_the_locked_project", waiting: true, ctx: owner, want: app},
		{name: "owner_by_the_bearer_key_counts_the_same", waiting: true,
			ctx: func(t *testing.T, _ *sql.DB) context.Context {
				return access.WithView(context.Background(), wbPolicy(t, true).OwnerView())
			}, want: app},
		{name: "the_same_project_unlocked_counts", waiting: true,
			ctx:  func(t *testing.T, db *sql.DB) context.Context { return wbPeer(t, db, wbPolicy(t, false), 501) },
			want: "\nNEEDS YOU: 4 answers, 2 lapsed claims -- the owner answers at /console/#needs\n"},
		{name: "without_peer_auth_every_session_is_the_owners", waiting: true,
			ctx:  func(*testing.T, *sql.DB) context.Context { return context.Background() },
			want: "\nNEEDS YOU: 4 answers, 2 lapsed claims -- the owner answers at /console/#needs\n"},
		{name: "nothing_waits", ctx: owner},
		{name: "restricted_account_never", waiting: true,
			ctx: func(t *testing.T, db *sql.DB) context.Context { return wbPeer(t, db, wbPolicy(t, true), 502) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := wbFixture(t, true) // warrants wait in every case, and are none of this line's
			if tc.waiting {
				nyWaits(t, db, wbApp)
				nyWaits(t, db, wbLocked)
			}
			b := nyBriefing(t, wbService(db, true, false), tc.ctx(t, db))
			require.Contains(t, b, "- app-rule: zephyr rule binds every session", "the briefing renders")
			if tc.want == "" {
				require.NotContains(t, b, "NEEDS YOU")
				return
			}
			require.Contains(t, b, tc.want)
			require.Equal(t, 1, strings.Count(b, "NEEDS YOU"))
			require.NotContains(t, b, "zephyr renewal", "kinds and numbers, never what is asked")
			require.NotContains(t, b, wbLocked)
		})
	}
}

// An executor reaches no project, so the line is never composed for it.
func TestBriefing_NeedsYouLineNeverAnExecutors(t *testing.T) {
	db := wbFixture(t, true)
	nyWaits(t, db, wbApp)
	svc := wbService(db, true, true)
	ctx := wbPeer(t, db, wbPolicy(t, true), 503)
	require.Empty(t, svc.needsYouLine(ctx, svc.featuresOnce(ctx)))
}

// Warrants have their own line, so this one leaves them out: the two add up
// to the console's count (ownerneeds.Reader.Count over every kind), and with
// nothing but warrants waiting this one is not there.
func TestBriefing_NeedsYouLeavesTheWarrantsToTheirLine(t *testing.T) {
	db := wbFixture(t, true)
	svc := wbService(db, true, true)
	owner := wbPeer(t, db, wbPolicy(t, true), 501)
	b := nyBriefing(t, svc, owner)
	require.Contains(t, b, "\nWARRANTS: 2 awaiting your signature -- /console/warrants\n")
	require.NotContains(t, b, "NEEDS YOU")

	nyWaits(t, db, wbApp)
	b = nyBriefing(t, svc, owner)
	require.Contains(t, b, "\nWARRANTS: 2 awaiting your signature -- /console/warrants\n"+
		"\nNEEDS YOU: 2 answers, 1 lapsed claim -- the owner answers at /console/#needs\n")
	counts, _ := ownerneeds.Reader{DB: db, Now: time.Now(), Visible: func(p string) bool { return p != wbLocked }}.Count(
		context.Background(), ownerneeds.Sources{Warrants: true})
	require.Equal(t, 2+2+1, counts.Total(ownerneeds.Kinds...), "one count, in two lines")
}

// Every kind has its words, except the one with a line of its own: a kind
// added to the count cannot be missing from the line.
func TestNeedsYouWords_CoverEveryKind(t *testing.T) {
	var named []string
	for _, w := range needsYouWords {
		named = append(named, w.kind)
		require.NotEmpty(t, w.one)
		require.NotEmpty(t, w.many)
	}
	require.ElementsMatch(t, ownerneeds.Kinds, append(named, ownerneeds.Warrants))
}

// Which queues are read follows the features and the wiring: a lock
// declaration waits only while repo locks are on, and access requests only
// where the daemon has them (SetOwnerQueues).
func TestBriefing_NeedsYouReadsTheQueuesThatExist(t *testing.T) {
	db := wbFixture(t, false)
	nyLock(t, db)
	_, err := store.CreateAccessApproval(context.Background(), db, store.AccessRequest{Project: wbLocked, Kind: store.AccessKinds[0],
		Lease: time.Hour, TTL: time.Hour, ProcessKey: "501:1:1", PeerUID: 501, PeerPID: 41}, time.Now())
	require.NoError(t, err)
	owner := wbPeer(t, db, wbPolicy(t, true), 501)
	svc := wbService(db, true, false)
	require.NotContains(t, nyBriefing(t, svc, owner), "NEEDS YOU")
	svc.SetFeaturesConfig(config.Features{RepoLocks: true})
	require.Contains(t, nyBriefing(t, svc, owner), "\nNEEDS YOU: 1 lock declaration -- ")
	svc.SetOwnerQueues(ownerneeds.Daemon{Locked: true})
	b := nyBriefing(t, svc, owner)
	require.Contains(t, b, "\nNEEDS YOU: 1 access request, 1 lock declaration -- ")
	require.NotContains(t, b, wbLocked, "the request is counted, never named")
}

// The packing order: after the plans awaiting approval and the WARRANTS line,
// before the conventions and everything below. It competes for the budget: a
// budget the pinned content takes whole leaves it out and keeps the rule.
func TestBriefing_NeedsYouPacksBeforeTheLibrary(t *testing.T) {
	db := wbFixture(t, true)
	nyWaits(t, db, wbApp)
	insMem(t, db, "01NY1", "convention", "app-names", "names are lower case", wbApp)
	insMem(t, db, "01NY2", "gotcha", "app-race", "a race at boot", wbApp)
	acctNote(t, db, "01NY3", "cc-plan-limits", "Limits", "rate limits", wbApp,
		`["cc-plan","plan:limits","plan-status:presented"]`, "", time.Now())
	svc := wbService(db, true, true)
	owner := wbPeer(t, db, wbPolicy(t, true), 501)
	b := nyBriefing(t, svc, owner)
	at := -1
	for _, part := range []string{"\nConstraints (binding", "- limits -- awaiting approval", "\nWARRANTS: 2", "\nNEEDS YOU: 2 answers, 1 plan to approve, 1 lapsed claim -- ",
		"\nConventions (", "app-race", "</seam-briefing>"} {
		next := strings.Index(b, part)
		require.Greater(t, next, at, "%q comes next in\n%s", part, b)
		at = next
	}

	svc.budgets.MaxBriefingTokens = 1
	short := nyBriefing(t, svc, owner)
	require.Contains(t, short, "app-rule")
	require.NotContains(t, short, "NEEDS YOU")
	require.NotContains(t, short, "WARRANTS")
}

// The line is news in itself, as the WARRANTS line is: a project with nothing
// else to say still tells the owner's agent. Nothing waiting, no briefing.
func TestBriefing_NeedsYouAloneIsABriefing(t *testing.T) {
	db := setupDB(t)
	_, err := store.EnsureProject(context.Background(), db, wbApp, wbApp)
	require.NoError(t, err)
	_, err = store.EnsureProject(context.Background(), db, "elsewhere", "elsewhere")
	require.NoError(t, err)
	svc := wbService(db, false, false)
	require.Empty(t, nyBriefing(t, svc, context.Background()))
	nyTask(t, db, core.Task{ProjectSlug: "elsewhere", Title: "gate", Kind: core.TaskKindGate, Gate: core.TaskGate{Who: "owner", What: "sign"}})
	require.Contains(t, nyBriefing(t, svc, context.Background()), "\nNEEDS YOU: 1 answer -- the owner answers at /console/#needs\n")
}

// A failed read costs the line and never the briefing, and says so in the
// log: a count short of one queue would be a wrong number.
func TestBriefing_NeedsYouFailedReadCostsTheLine(t *testing.T) {
	db := wbFixture(t, false)
	nyWaits(t, db, wbApp)
	var log bytes.Buffer
	svc := wbService(db, false, false)
	svc.logger = slog.New(slog.NewTextHandler(&log, nil))
	svc.SetFeaturesConfig(config.Features{Screening: true})
	require.Contains(t, nyBriefing(t, svc, context.Background()), "NEEDS YOU")
	require.Empty(t, log.String())
	_, err := db.ExecContext(context.Background(), `DROP TABLE held_writes`)
	require.NoError(t, err)
	b := nyBriefing(t, svc, context.Background())
	require.Contains(t, b, "- app-rule: zephyr rule binds every session")
	require.NotContains(t, b, "NEEDS YOU")
	require.Contains(t, log.String(), "held writes unavailable, briefing omits the needs-you line")
}
