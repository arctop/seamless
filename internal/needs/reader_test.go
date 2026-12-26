package needs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

const (
	nrApp    = "example-ops"
	nrLocked = "example-finance"
)

func nrDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func nrID(t *testing.T) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	return id
}

func nrSum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func nrTask(t *testing.T, db *sql.DB, task core.Task) string {
	t.Helper()
	task.ID, task.CreatedBy, task.CreatedAt, task.UpdatedAt = nrID(t), "test", time.Now().UTC(), time.Now().UTC()
	if task.Status == "" {
		task.Status = core.TaskOpen
	}
	require.NoError(t, store.CreateTask(context.Background(), db, task))
	return task.ID
}

// nrSeed puts in project one or more of every kind that names a project,
// each beside a row like it that waits on nobody.
func nrSeed(t *testing.T, db *sql.DB, project string, now time.Time) {
	t.Helper()
	ctx := context.Background()
	_, err := store.EnsureProject(ctx, db, project, project)
	require.NoError(t, err)
	lapsed, live := now.Add(-time.Minute), now.Add(20*time.Minute).UTC().Truncate(time.Second)
	owner, dana := core.TaskGate{Who: ownerneeds.Owner, What: "sign", Decision: "now or later?"}, core.TaskGate{Who: "reviewer:dana", What: "read"}

	gate := nrTask(t, db, core.Task{ProjectSlug: project, Title: "gate", Kind: core.TaskKindGate, Gate: owner})
	nrTask(t, db, core.Task{ProjectSlug: project, Title: "behind the gate", DependsOn: []string{gate}})
	nrTask(t, db, core.Task{ProjectSlug: project, Title: "someone else's gate", Kind: core.TaskKindGate, Gate: dana})
	nrTask(t, db, core.Task{ProjectSlug: project, Title: "closed gate", Kind: core.TaskKindGate, Gate: owner, Status: core.TaskDone})
	// A gate someone marked in progress is read twice (with the gates, and
	// with the tasks in progress) and is one item.
	nrTask(t, db, core.Task{ProjectSlug: project, Title: "gate in progress", Kind: core.TaskKindGate, Gate: owner, Status: core.TaskInProgress})
	nrTask(t, db, core.Task{ProjectSlug: project, Title: "held, gated", Status: core.TaskInProgress, ClaimedBy: "01A", LeaseExpiresAt: &lapsed, Gate: owner})
	nrTask(t, db, core.Task{ProjectSlug: project, Title: "lapsed", Status: core.TaskInProgress, ClaimedBy: "01A", LeaseExpiresAt: &lapsed})
	nrTask(t, db, core.Task{ProjectSlug: project, Title: "live", Status: core.TaskInProgress, ClaimedBy: "01B", LeaseExpiresAt: &live})
	nrTask(t, db, core.Task{ProjectSlug: project, Title: "claimless", Status: core.TaskInProgress})
	nrTask(t, db, core.Task{ProjectSlug: project, Title: "ready"})
	nrTask(t, db, core.Task{ProjectSlug: project, Title: "proposed", Account: "_example_dispatch",
		Approval: core.TaskApproval{State: core.TaskApprovalProposed}})

	stamp := core.FormatTime(now.UTC())
	for _, status := range []string{plans.StatusPresented, plans.StatusDraft} {
		_, err := db.ExecContext(ctx, `INSERT INTO notes_index (id, title, slug, project, file_path, tags, content_hash, created_at, updated_at)
			VALUES (?, 'a plan', ?, ?, ?, ?, 'h', ?, ?)`, nrID(t), "cc-plan-"+status, project, "notes/"+project+"/"+status+".md",
			`["`+plans.TagPlan+`","plan:rate-limits","plan-status:`+status+`"]`, stamp, stamp)
		require.NoError(t, err)
	}
	for _, reason := range []string{"outside-text", string(screening.ReasonRestrictedAccount)} {
		require.NoError(t, store.InsertHeldWrite(ctx, db, store.HeldWrite{
			ID: nrID(t), Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: nrID(t),
			Project: project, Name: "held-rule", MemoryKind: core.KindConstraint, Reasons: []string{reason}, Content: "a held body",
		}))
	}
	id := nrID(t)
	require.NoError(t, store.InsertWarrant(ctx, db, store.Warrant{ID: id, Hash: nrSum(id), Canonical: []byte(`{"id":"` + id + `"}`),
		Kind: "action", Catalog: "example-deploy", Action: "deploy", Executor: "example-deploy", CatalogHash: "c0",
		Tier: store.WarrantTierSigned, State: store.WarrantRequested, Project: project, RequesterAccount: "_example_agent",
		RequesterSession: "01SESSION", CreatedAt: now.UTC(), ExpiresAt: now.Add(time.Hour)},
		store.WarrantActor{Kind: store.WarrantByRequester, ID: "_example_agent"}))
}

// nrQueues adds the queues that are the owner's own, whatever the view: an
// access request, a lock declaration, a pairing that waits and an active
// relay, and a board conversation requested from home into project.
func nrQueues(t *testing.T, db *sql.DB, now time.Time, home, project string) (conversation string) {
	t.Helper()
	ctx := context.Background()
	_, err := store.CreateAccessApproval(ctx, db, store.AccessRequest{Project: nrLocked, Kind: store.AccessKinds[0], Lease: time.Hour, TTL: time.Hour,
		ProcessKey: "501:1:1", PeerUID: 501, PeerPID: 41}, now)
	require.NoError(t, err)
	aliases, err := store.RepoLockAliasesFor(store.CWDIdentity{Host: "example-laptop", RepoRoot: "/work/app",
		Origin: "git@github.com:example/app.git"}, "")
	require.NoError(t, err)
	_, err = store.DeclareRepoLock(ctx, db, store.RepoLockDeclaration{Name: "main", Aliases: aliases, Projects: []string{nrApp},
		State: core.RepoLockRequested, CreatedBy: "test", Account: "_example_agent"}, now)
	require.NoError(t, err)

	for _, d := range []struct {
		name    string
		pending bool
	}{{"example-laptop", true}, {"example-desk", false}} {
		code, _, err := store.MintPairingCode(ctx, db, store.DeviceByConsole, now)
		require.NoError(t, err)
		_, err = store.PairDevice(ctx, db, code, store.NewDevice{Kind: store.DeviceRelayKind, Name: d.name,
			Fingerprint: store.ApproverKeyFingerprint([]byte(d.name)), PublicKey: []byte(d.name), KeyHash: nrSum("pub:" + d.name),
			SecretHash: nrSum("secret:" + d.name), OwnerUID: 501, Pending: d.pending}, now)
		require.NoError(t, err)
	}

	sess := core.Session{ID: nrID(t), Name: "cc/hub-a", ProjectSlug: home, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, store.CreateSession(ctx, db, sess))
	c, _, err := store.RequestBoardConversation(ctx, db, store.BoardConversationRequest{Project: project,
		Reason: "compare notes", Duration: "1h", Requester: store.BoardConversationParty{Session: sess.ID, Home: home},
		TTL: 10 * time.Minute}, now)
	require.NoError(t, err)
	return c.ID
}

// nrEvery is a daemon with every queue.
var nrEvery = Sources{
	Sources: ownerneeds.Sources{Access: true, Held: true, Locks: true, Proposed: true, Warrants: true,
		Conversations: true, Devices: true},
	Mishaps: true, Gardener: true,
}

func nrReader(t *testing.T, db *sql.DB, now time.Time) Reader {
	return Reader{DB: db, Now: now, Failed: func(what string, err error) { t.Errorf("%s: %v", what, err) }}
}

// One model: the count (ownerneeds.Reader.Count, which every page reads and
// which builds no evidence) is the number of blocking items, kind by kind,
// over every kind, on every daemon shape and through a view's rule.
func TestList_TheCountIsTheBlockingItems(t *testing.T) {
	ctx := context.Background()
	db, now := nrDB(t), time.Now()
	nrSeed(t, db, nrApp, now)
	nrSeed(t, db, nrLocked, now)
	nrQueues(t, db, now, nrApp, nrLocked)

	onlyApp := func(project string) bool { return project != nrLocked }
	for name, c := range map[string]struct {
		src     ownerneeds.Sources
		visible func(string) bool
	}{
		"every queue":             {src: nrEvery.Sources},
		"through a view's rule":   {src: nrEvery.Sources, visible: onlyApp},
		"no optional queue":       {},
		"proposals alone":         {src: ownerneeds.Sources{Proposals: true}},
		"proposals, under a view": {src: ownerneeds.Sources{Proposals: true}, visible: onlyApp},
	} {
		counter := ownerneeds.Reader{DB: db, Now: now, Visible: c.visible, Failed: func(what string, err error) { t.Errorf("%s: %v", what, err) }}
		want, _ := counter.Count(ctx, c.src)
		reader := nrReader(t, db, now)
		reader.Visible = c.visible
		res := reader.List(ctx, Sources{Sources: c.src})
		require.Equal(t, want, res.Blocking(), name)
		for _, it := range res.Items {
			require.True(t, it.Blocks, "%s: %s", name, it.ID)
		}
	}

	// Every kind is seeded, so the equality is over every kind.
	inPlace := nrEvery.Sources
	inPlace.InPlace = func(d store.Device) bool { return d.Name == "example-desk" }
	want, _ := ownerneeds.Reader{DB: db, Now: now}.Count(ctx, inPlace)
	require.Equal(t, want, nrReader(t, db, now).List(ctx, Sources{Sources: inPlace}).Blocking(), "a relay approved in place too")
	for _, kind := range ownerneeds.Kinds {
		require.NotZero(t, want[kind], "%s is seeded here", kind)
	}
	require.Equal(t, ownerneeds.Counts{Gates: 6, Access: 1, Held: 4, Locks: 1, Proposed: 2, Warrants: 2, Plans: 2, Lapsed: 2, Unclaimed: 2,
		Conversation: 1, Device: 2}, want)
}

// A board conversation and a device pairing are requests with a decision:
// items that block, and are counted. The two reviews are items that do not.
func TestList_RequestsAreCountedAndReviewsAreNot(t *testing.T) {
	ctx := context.Background()
	db, now := nrDB(t), time.Now()
	nrSeed(t, db, nrApp, now)
	conv := nrQueues(t, db, now, nrApp, nrLocked)
	rec := events.NewRecorder(db)
	for range 3 {
		_, err := rec.Record(ctx, core.Event{Kind: core.EventAgentMishap, ProjectSlug: nrApp, TS: now, Payload: map[string]any{"description": "other: a report"}})
		require.NoError(t, err)
	}
	_, err := store.CreateProposal(ctx, db, "archive", map[string]any{"project": nrApp})
	require.NoError(t, err)

	reader := nrReader(t, db, now)
	src := nrEvery
	src.InPlace = func(d store.Device) bool { return d.Name == "example-desk" }
	res := reader.List(ctx, src)

	convs := res.Of(Conversation)
	require.Len(t, convs, 1)
	require.Equal(t, ItemID(Conversation, conv), convs[0].ID)
	require.Equal(t, "cc/hub-a", convs[0].Asker.Name)
	require.Equal(t, nrLocked, convs[0].Project)
	require.Equal(t, "compare notes", convs[0].Value("reason"))
	require.True(t, mustFact(t, convs[0], "reason").Words)

	devs := res.Of(Device)
	require.Len(t, devs, 2, "the pairing that waits, and the relay approved in place")
	require.Equal(t, "example-laptop", devs[0].Title)
	require.NotNil(t, mustFact(t, devs[0], "expires").At)
	require.Equal(t, "yes", devs[1].Value("in_place"))

	require.Equal(t, "3", res.Of(Mishaps)[0].Value("count"))
	require.Equal(t, "1", res.Of(Proposals)[0].Value("count"))

	want, _ := ownerneeds.Reader{DB: db, Now: now}.Count(ctx, src.Sources)
	require.Equal(t, want, res.Blocking())
	require.Equal(t, []int{1, 2, 0, 0}, []int{want[Conversation], want[Device], want[Mishaps], want[Proposals]},
		"the requests are counted, the reviews are not")
	require.Len(t, res.Others, 1, "the gate on someone else is named beside the items, and is none")

	// A request past its deadline and a pairing past its window wait no more.
	later := nrReader(t, db, now.Add(time.Hour)).List(ctx, src)
	require.Empty(t, later.Of(Conversation))
	require.Len(t, later.Of(Device), 1, "only the relay in place")
	after, _ := ownerneeds.Reader{DB: db, Now: now.Add(time.Hour)}.Count(ctx, src.Sources)
	require.Equal(t, after, later.Blocking(), "and the count agrees")

	// A daemon without a queue never reads it.
	bare := src.Sources
	bare.Conversations, bare.Devices = false, false
	off := reader.List(ctx, Sources{Sources: bare})
	for _, kind := range []string{Conversation, Device, Mishaps, Proposals} {
		require.Empty(t, off.Of(kind), kind)
	}
}

// What the reader may not see stays unseen: under a view's rule a hidden
// project's items are absent from the list, a conversation that touches it
// on either side too, and nothing of it is in any other item.
func TestList_AHiddenProjectIsAbsent(t *testing.T) {
	ctx := context.Background()
	db, now := nrDB(t), time.Now()
	nrSeed(t, db, nrApp, now)
	nrSeed(t, db, nrLocked, now)
	nrQueues(t, db, now, nrLocked, nrApp)

	reader := nrReader(t, db, now)
	reader.Visible = func(project string) bool { return project != nrLocked }
	res := reader.List(ctx, nrEvery)
	require.NotEmpty(t, res.Items)
	for _, it := range res.Items {
		if it.Kind == Access {
			continue // the owner's own queue, as the count has it
		}
		require.NotEqual(t, nrLocked, it.Project, it.ID)
	}
	require.Empty(t, res.Of(Conversation), "its requester works in the hidden project")
	for _, o := range res.Others {
		require.NotEqual(t, nrLocked, o.ProjectSlug)
	}
	whole := nrReader(t, db, now).List(ctx, nrEvery)
	require.Len(t, whole.Of(Conversation), 1)
	require.Greater(t, len(whole.Items), len(res.Items))
}

// A failed read costs its kinds, never the list.
func TestList_AFailedReadCostsItsKind(t *testing.T) {
	ctx := context.Background()
	db, now := nrDB(t), time.Now()
	nrSeed(t, db, nrApp, now)
	_, err := db.ExecContext(ctx, `ALTER TABLE held_writes RENAME TO held_writes_gone`)
	require.NoError(t, err)
	var failed []string
	reader := Reader{DB: db, Now: now, Failed: func(what string, err error) {
		require.Error(t, err)
		failed = append(failed, what)
	}}
	res := reader.List(ctx, nrEvery)
	require.Equal(t, []string{"held writes"}, failed)
	require.Empty(t, res.Of(Held))
	require.NotEmpty(t, res.Of(Gates))
	require.False(t, errors.Is(err, sql.ErrNoRows))
}

// An item is found by its id, and the same thing keeps its id and its hash
// from one read to the next.
func TestList_IDsAndHashesAreStable(t *testing.T) {
	ctx := context.Background()
	db, now := nrDB(t), time.Now()
	nrSeed(t, db, nrApp, now)
	nrQueues(t, db, now, nrApp, nrLocked)
	first := nrReader(t, db, now).List(ctx, nrEvery)
	second := nrReader(t, db, now.Add(30*time.Second)).List(ctx, nrEvery)
	require.Len(t, second.Items, len(first.Items))
	seen := map[string]bool{}
	for _, it := range first.Items {
		require.False(t, seen[it.ID], "%s twice", it.ID)
		seen[it.ID] = true
		again, ok := second.Item(it.ID)
		require.True(t, ok, it.ID)
		require.Equal(t, it.Hash, again.Hash, it.ID)
		require.NotEmpty(t, it.Hash)
	}
	_, ok := first.Item("gates:no-such-task")
	require.False(t, ok)
}
