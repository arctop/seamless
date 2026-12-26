package ownerneeds

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

const (
	onApp    = "example-ops"
	onLocked = "example-finance"
)

func onID(t *testing.T) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	return id
}

func onTask(t *testing.T, db *sql.DB, task core.Task) {
	t.Helper()
	task.ID, task.CreatedBy, task.CreatedAt, task.UpdatedAt = onID(t), "test", time.Now().UTC(), time.Now().UTC()
	if task.Status == "" {
		task.Status = core.TaskOpen
	}
	require.NoError(t, store.CreateTask(context.Background(), db, task))
}

func onHold(t *testing.T, db *sql.DB, project string, reason string) {
	t.Helper()
	require.NoError(t, store.InsertHeldWrite(context.Background(), db, store.HeldWrite{
		ID: onID(t), Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: onID(t),
		Project: project, Name: "held-rule", MemoryKind: core.KindConstraint, Reasons: []string{reason}, Content: "a held body",
	}))
}

// onSeed puts in project one of every kind that names a project, each beside
// a row like it that waits on nobody, and returns when its live claim's lease
// runs out.
func onSeed(t *testing.T, db *sql.DB, project string, now time.Time) time.Time {
	t.Helper()
	ctx := context.Background()
	_, err := store.EnsureProject(ctx, db, project, project)
	require.NoError(t, err)
	lapsed, live := now.Add(-time.Minute), now.Add(20*time.Minute).UTC().Truncate(time.Second)
	owner, dana := core.TaskGate{Who: Owner, What: "sign"}, core.TaskGate{Who: "reviewer:dana", What: "read"}

	onTask(t, db, core.Task{ProjectSlug: project, Title: "gate", Kind: core.TaskKindGate, Gate: owner})
	onTask(t, db, core.Task{ProjectSlug: project, Title: "someone else's gate", Kind: core.TaskKindGate, Gate: dana})
	onTask(t, db, core.Task{ProjectSlug: project, Title: "closed gate", Kind: core.TaskKindGate, Gate: owner, Status: core.TaskDone})
	// A held step whose own gate waits on the owner is that gate and no
	// claim, also once its lease ran out.
	onTask(t, db, core.Task{ProjectSlug: project, Title: "held, gated", Status: core.TaskInProgress, ClaimedBy: "01A", LeaseExpiresAt: &lapsed, Gate: owner})
	onTask(t, db, core.Task{ProjectSlug: project, Title: "lapsed", Status: core.TaskInProgress, ClaimedBy: "01A", LeaseExpiresAt: &lapsed})
	onTask(t, db, core.Task{ProjectSlug: project, Title: "live", Status: core.TaskInProgress, ClaimedBy: "01B", LeaseExpiresAt: &live})
	onTask(t, db, core.Task{ProjectSlug: project, Title: "claimless", Status: core.TaskInProgress})
	onTask(t, db, core.Task{ProjectSlug: project, Title: "ready"})
	onTask(t, db, core.Task{ProjectSlug: project, Title: "proposed", Account: "_example_dispatch",
		Approval: core.TaskApproval{State: core.TaskApprovalProposed}})

	stamp := core.FormatTime(now.UTC())
	for _, status := range []string{plans.StatusPresented, plans.StatusDraft} {
		_, err := db.ExecContext(ctx, `INSERT INTO notes_index (id, title, slug, project, file_path, tags, content_hash, created_at, updated_at)
			VALUES (?, 'a plan', ?, ?, ?, ?, 'h', ?, ?)`, onID(t), "cc-plan-"+status, project, "notes/"+project+"/"+status+".md",
			`["`+plans.TagPlan+`","plan:rate-limits","plan-status:`+status+`"]`, stamp, stamp)
		require.NoError(t, err)
	}

	onHold(t, db, project, "outside-text")
	onHold(t, db, project, string(screening.ReasonRestrictedAccount))

	id := onID(t)
	sum := sha256.Sum256([]byte(id))
	require.NoError(t, store.InsertWarrant(ctx, db, store.Warrant{ID: id, Hash: hex.EncodeToString(sum[:]), Canonical: []byte(`{"id":"` + id + `"}`),
		Kind: "action", Catalog: "example-deploy", Action: "deploy", Executor: "example-deploy", CatalogHash: "c0",
		Tier: store.WarrantTierSigned, State: store.WarrantRequested, Project: project, RequesterAccount: "_example_agent",
		RequesterSession: "01SESSION", CreatedAt: now.UTC(), ExpiresAt: now.Add(time.Hour)},
		store.WarrantActor{Kind: store.WarrantByRequester, ID: "_example_agent"}))
	onConversation(t, db, project, now)
	return live
}

// onQueues adds the queues that are the owner's own, whatever the view: an
// access request, a lock declaration, a device pairing that waits beside a
// paired one, and a relay approved in place (onDesk).
func onQueues(t *testing.T, db *sql.DB, now time.Time) {
	t.Helper()
	ctx := context.Background()
	_, err := store.CreateAccessApproval(ctx, db, store.AccessRequest{Project: onLocked, Kind: store.AccessKinds[0], Lease: time.Hour, TTL: time.Hour,
		ProcessKey: "501:1:1", PeerUID: 501, PeerPID: 41}, now)
	require.NoError(t, err)
	aliases, err := store.RepoLockAliasesFor(store.CWDIdentity{Host: "example-laptop", RepoRoot: "/work/app",
		Origin: "git@github.com:example/app.git"}, "")
	require.NoError(t, err)
	_, err = store.DeclareRepoLock(ctx, db, store.RepoLockDeclaration{Name: "main", Aliases: aliases, Projects: []string{onApp},
		State: core.RepoLockRequested, CreatedBy: "test", Account: "_example_agent"}, now)
	require.NoError(t, err)
	for _, name := range []string{"example-laptop", "example-server", onDesk} {
		code, _, err := store.MintPairingCode(ctx, db, store.DeviceByConsole, now)
		require.NoError(t, err)
		sum := sha256.Sum256([]byte(name))
		_, err = store.PairDevice(ctx, db, code, store.NewDevice{Kind: store.DeviceRelayKind, Name: name,
			Fingerprint: store.ApproverKeyFingerprint([]byte(name)), PublicKey: []byte(name), KeyHash: hex.EncodeToString(sum[:]),
			SecretHash: hex.EncodeToString(sum[:16]) + hex.EncodeToString(sum[:16]), OwnerUID: 501, Pending: name == "example-laptop"}, now)
		require.NoError(t, err)
	}
}

// onDesk is the relay every names as approved in place.
const onDesk = "example-desk"

// onConversation has an agent of another project ask for a conversation into
// project.
func onConversation(t *testing.T, db *sql.DB, project string, now time.Time) {
	t.Helper()
	ctx := context.Background()
	const home = "example-tools"
	sess := core.Session{ID: onID(t), Name: "cc/" + project, ProjectSlug: home, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, store.CreateSession(ctx, db, sess))
	_, _, err := store.RequestBoardConversation(ctx, db, store.BoardConversationRequest{Project: project, Reason: "compare notes",
		Duration: "1h", Requester: store.BoardConversationParty{Session: sess.ID, Home: home}, TTL: 40 * time.Minute}, now)
	require.NoError(t, err)
}

func onDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// every is a daemon with every queue.
var every = Sources{Access: true, Held: true, Locks: true, Proposed: true, Warrants: true, Conversations: true, Devices: true,
	InPlace: func(d store.Device) bool { return d.Name == onDesk }}

// Every kind is counted once, by its own predicate, and nothing beside it is:
// a gate on someone else, a closed one, a live claim, a draft and a ready task
// wait on nobody here. The count says when the next live claim's lease ends.
func TestReader_CountsEveryKindOnce(t *testing.T) {
	db, now := onDB(t), time.Now()
	live := onSeed(t, db, onApp, now)
	onQueues(t, db, now)
	reader := Reader{DB: db, Now: now, Failed: func(what string, err error) { t.Errorf("%s: %v", what, err) }}

	got, lapse := reader.Count(context.Background(), every)
	want := Counts{Gates: 2, Access: 1, Held: 2, Locks: 1, Proposed: 1, Warrants: 1, Plans: 1, Lapsed: 1, Unclaimed: 1,
		Conversation: 1, Device: 2}
	require.Equal(t, want, got)
	require.True(t, live.Equal(lapse), "the live claim's lease end: %s, got %s", live, lapse)
	for _, kind := range Kinds {
		require.NotZero(t, got[kind], "%s is a kind, and seeded here", kind)
	}
	require.Len(t, got, len(Kinds))
	require.Equal(t, 14, got.Total(Kinds...))
	require.Equal(t, 4, got.Total(Gates, Lapsed, Unclaimed))

	// At the lease's own end the claim is lapsed (core.Task.ClaimLive).
	reader.Now = live
	got, lapse = reader.Count(context.Background(), every)
	require.Equal(t, 2, got[Lapsed])
	require.True(t, lapse.IsZero())

	// A queue this daemon does not have is never read, whatever is in it;
	// with write screening off, the restricted accounts' proposals still are.
	reader.Now = now
	got, _ = reader.Count(context.Background(), Sources{Proposals: true})
	require.Equal(t, Counts{Gates: 2, Held: 1, Plans: 1, Lapsed: 1, Unclaimed: 1}, got)
}

// A caller on the daemon's own handle passes its view's rule, and counts what
// that view may see and no more: a locked project's rows of every kind are
// absent. The owner's own queues are counted either way. It is the count
// the console's filtered handle gives.
func TestReader_CountsThroughTheView(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now()
	onSeed(t, db, onApp, now)
	alone, _ := Reader{DB: db, Now: now}.Count(context.Background(), every)
	onSeed(t, db, onLocked, now)
	both, _ := Reader{DB: db, Now: now}.Count(context.Background(), every)
	require.Equal(t, 2*alone.Total(Kinds...), both.Total(Kinds...))
	onQueues(t, db, now)
	alone[Access], alone[Locks], alone[Device] = 1, 1, 2

	judged, _ := Reader{DB: db, Now: now, Visible: func(p string) bool { return p != onLocked }}.Count(context.Background(), every)
	require.Equal(t, alone, judged)

	view, err := store.OpenView(path, []string{onLocked})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	filtered, _ := Reader{DB: view, Now: now}.Count(context.Background(), every)
	require.Equal(t, judged, filtered, "the rule and the filtered handle count the same")

	// No view reaches everything (peer_auth off).
	ctx := context.Background()
	open, _ := Reader{DB: db, Now: now, Visible: func(p string) bool { return access.Visible(ctx, p) }}.Count(ctx, every)
	require.Equal(t, both.Total(Gates, Held, Proposed, Warrants, Plans, Lapsed, Unclaimed, Conversation),
		open.Total(Gates, Held, Proposed, Warrants, Plans, Lapsed, Unclaimed, Conversation))
}

// A failed read costs its own count: it is told, and the rest stands.
func TestReader_AFailedReadCostsItsCount(t *testing.T) {
	db, now := onDB(t), time.Now()
	onSeed(t, db, onApp, now)
	_, err := db.ExecContext(context.Background(), `DROP TABLE held_writes`)
	require.NoError(t, err)
	var failed []string
	got, _ := Reader{DB: db, Now: now, Failed: func(what string, err error) {
		require.Error(t, err)
		failed = append(failed, what)
	}}.Count(context.Background(), every)
	require.Equal(t, []string{"held writes"}, failed)
	require.NotContains(t, got, Held)
	require.Equal(t, 2, got[Gates])
	require.NoError(t, db.Close())
	got, _ = Reader{DB: db, Now: now}.Count(context.Background(), every)
	require.Empty(t, got, "and nobody has to listen")
}

// Which queues exist follows the features and the wiring, as the console's
// screens do.
func TestSourcesFor(t *testing.T) {
	all := config.Features{Screening: true, RepoLocks: true, FamilyFences: true, Warrants: true, MessageBoard: true}
	cases := []struct {
		name  string
		feats config.Features
		d     Daemon
		want  Sources
	}{
		{name: "the_defaults_have_none"},
		{name: "every_feature_without_peer_auth", feats: all, want: Sources{Held: true, Locks: true, Proposed: true}},
		{name: "warrants_need_their_service", feats: config.Features{Warrants: true}, d: Daemon{Warrants: true}, want: Sources{Warrants: true}},
		{name: "warrants_need_their_switch", d: Daemon{Warrants: true}},
		{name: "locked_projects_bring_access_requests", d: Daemon{Locked: true}, want: Sources{Access: true}},
		{name: "read_grants_bring_them_when_requests_are_on", d: Daemon{Grants: true, Requests: true}, want: Sources{Access: true}},
		{name: "grants_with_requests_off_bring_none", d: Daemon{Grants: true}},
		{name: "restricted_accounts_bring_their_proposals", d: Daemon{Restricted: true}, want: Sources{Proposals: true}},
		{name: "board_conversations_need_their_approver", d: Daemon{Conversations: true}, feats: config.Features{MessageBoard: true}, want: Sources{Conversations: true}},
		{name: "board_conversations_need_the_board", d: Daemon{Conversations: true}},
		{name: "device_pairings_wait_where_a_passkey_approves_them", d: Daemon{Devices: true}, want: Sources{Devices: true}},
		{name: "write_screening_holds_them_with_the_rest", feats: config.Features{Screening: true}, d: Daemon{Restricted: true}, want: Sources{Held: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, SourcesFor(tc.feats, tc.d)) })
	}
}

// The package is a leaf: the console and the briefings both read it, so it
// can import neither.
func TestImportsNoReader(t *testing.T) {
	for _, path := range onImports(t) {
		for _, reader := range []string{"internal/console", "internal/retrieve", "internal/hooks", "internal/mcp"} {
			require.False(t, strings.HasSuffix(path, reader), "ownerneeds imports %s", path)
		}
	}
}

func onImports(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "ownerneeds.go", nil, parser.ImportsOnly)
	require.NoError(t, err)
	var paths []string
	for _, spec := range file.Imports {
		paths = append(paths, strings.Trim(spec.Path.Value, `"`))
	}
	return paths
}
