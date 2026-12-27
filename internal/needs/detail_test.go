package needs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// ndWarrant is a warrant's canonical bytes (the warrant package's vector
// ok-passkey-es256).
const ndWarrant = `{"action":"create_change","audience":"code-host","catalog":"code-host","catalog_hash":"a2ca4764bdf5ef7a0cac6f1a6adc2b035882af3fc6ffc360f515dda387f2ad1c","expires_at":"2026-12-08T23:15:00Z","id":"01M9AWR4V00000000000000001","issued_at":"2026-12-07T23:15:00Z","justification":"The retry test fails one run in ten.\nThis change fixes its clock; it touches tests only.","kind":"action","nonce":"CMprvPAOg3mNun28i4fFhUXSRxK-3bsvEj283dVCIsU","objects":{"base":"sha1:6f72be4767c2918ebd3607fc2d6139feefd4cbd8","head":"sha1:aa915758fa81eb5c4b164721ae880e4b87002475"},"params":{"draft":false,"title":"Fix the flaky retry test"},"preconditions":["head_unchanged"],"requester":{"mission":"example-mission","principal":"_example_dispatcher","session":"cc/example-session"},"target":{"repo":"example-org/example-repo"},"tier":"signed","type":"seamless.warrant/1"}`

const ndPlanBody = "# Rate limits\n\nLimit each key to 60 requests a minute.\n"

// ndSeed is one of every kind that has detail, each with what its detail
// reads: a chain behind the gate, steps in the plan, a holder with a
// session and an event.
func ndSeed(t *testing.T, db *sql.DB, now time.Time) {
	t.Helper()
	ctx := context.Background()
	_, err := store.EnsureProject(ctx, db, nrApp, nrApp)
	require.NoError(t, err)
	owner := core.TaskGate{Who: ownerneeds.Owner, What: "sign", Decision: "now or later?"}
	gate := nrTask(t, db, core.Task{ProjectSlug: nrApp, Title: "gate", Kind: core.TaskKindGate, Gate: owner})
	behind := nrTask(t, db, core.Task{ProjectSlug: nrApp, Title: "behind the gate", DependsOn: []string{gate}})
	nrTask(t, db, core.Task{ProjectSlug: nrApp, Title: "further\ndown", DependsOn: []string{behind}})
	nrTask(t, db, core.Task{ProjectSlug: nrApp, Title: "beside the gate"})

	holder := core.Session{ID: nrID(t), Name: "cc/holder", ProjectSlug: nrApp, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, store.CreateSession(ctx, db, holder))
	rec := events.NewRecorder(db)
	_, err = rec.Record(ctx, core.Event{Kind: core.EventSessionStarted, SessionID: holder.ID, ProjectSlug: nrApp, TS: now})
	require.NoError(t, err)
	lapsed := now.Add(-time.Minute)
	stalled := nrTask(t, db, core.Task{ProjectSlug: nrApp, Title: "lapsed", Status: core.TaskInProgress, ClaimedBy: holder.ID, LeaseExpiresAt: &lapsed})
	loose := nrTask(t, db, core.Task{ProjectSlug: nrApp, Title: "claimless", Status: core.TaskInProgress})
	for _, id := range []string{stalled, loose} {
		_, err = rec.Record(ctx, core.Event{Kind: core.EventTaskTransition, ProjectSlug: nrApp, ItemID: id, TS: now, Payload: map[string]any{"to": "in_progress"}})
		require.NoError(t, err)
	}
	nrTask(t, db, core.Task{ProjectSlug: nrApp, Title: "proposed", Body: "Keep 30 days.\nDrop the rest.", Account: "_example_dispatch",
		Approval: core.TaskApproval{State: core.TaskApprovalProposed}})

	for _, status := range []core.TaskStatus{core.TaskOpen, core.TaskOpen, core.TaskDone} {
		nrTask(t, db, core.Task{ProjectSlug: nrApp, Title: "a step", PlanSlug: "rate-limits", Status: status})
	}
	stamp := core.FormatTime(now.UTC())
	_, err = db.ExecContext(ctx, `INSERT INTO notes_index (id, title, slug, project, file_path, tags, content_hash, created_at, updated_at)
		VALUES (?, 'a plan', 'cc-plan-rate-limits', ?, 'notes/example-ops/cc-plan-rate-limits.md', ?, ?, ?, ?)`, nrID(t), nrApp,
		`["`+plans.TagPlan+`","plan:rate-limits","plan-status:`+plans.StatusPresented+`"]`, nrSum(ndPlanBody), stamp, stamp)
	require.NoError(t, err)

	require.NoError(t, store.InsertHeldWrite(ctx, db, store.HeldWrite{
		ID: nrID(t), Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: nrID(t), BaseHash: "b0",
		Project: nrApp, Name: "held-rule", MemoryKind: core.KindConstraint, Reasons: []string{string(screening.ReasonRestrictedAccount)},
		Content: "first line\nsecond line\n", Detail: map[string]string{"path": "memory/example-ops/held-rule.md", "from_path": "memory/example-web/held-rule.md",
			"supersedes_name": "old-rule", "supersedes_project": nrApp},
	}))
	require.NoError(t, store.InsertWarrant(ctx, db, store.Warrant{ID: "01M9AWR4V00000000000000001", Hash: nrSum(ndWarrant), Canonical: []byte(ndWarrant),
		Kind: "action", Catalog: "code-host", Action: "create_change", Executor: "code-host", CatalogHash: "c0",
		Tier: store.WarrantTierSigned, State: store.WarrantRequested, Project: nrApp, RequesterAccount: "_example_dispatcher",
		RequesterSession: holder.ID, CreatedAt: now.UTC(), ExpiresAt: now.Add(time.Hour)},
		store.WarrantActor{Kind: store.WarrantByRequester, ID: "_example_dispatcher"}))
	nrQueues(t, db, now, nrApp, nrLocked)
}

// ndOutside stands for the services a surface hands the reader.
func ndOutside(planHash string) Outside {
	return Outside{
		Access: func(context.Context, string) ([]Fact, error) {
			return []Fact{text("digest", "d1"), list("warnings", []string{"the project holds isolated content"}), text("empty", "")}, nil
		},
		HeldDiff: func(context.Context, store.HeldWrite) ([]string, bool, error) {
			return []string{" first line", "-old line", "+second line"}, false, nil
		},
		Note: func(_ context.Context, n core.Note) (core.Note, error) {
			n.Body, n.ContentHash = ndPlanBody, planHash
			return n, nil
		},
	}
}

// ndDetail is the detail every kind has, and for each fact whether it is
// live (read now, bound by nothing) or bound (a function of what the hash
// covers through a digest). This table is the rule, kind by kind.
var ndDetail = map[string]map[string]bool{
	Access:   {"digest": true, "warnings": true},
	Held:     {"text": false, "item": false, "replaces": false, "moves_to": false, "supersedes": false, "diff": true},
	Locks:    {"aliases": false, "projects": false},
	Gates:    {"holds": false, "chain": true},
	Proposed: {"text": false},
	Warrants: {"target": false, "params": false, "objects": false, "preconditions": false, "issued": false, "nonce": false,
		"principal": false, "justification": false},
	Plans:        {"body": false, "steps": true},
	Lapsed:       {"lease_expires": true, "holder_status": true, "holder_seen": true, "holder_last_event": true, "last_transition": true},
	Unclaimed:    {"last_transition": true},
	Conversation: {},
	Device:       {},
}

// The one-item read is the list's item, with the list's hash, and the
// detail of its kind: each fact bound or live as the table says.
func TestOne_TheSameItemAndItsDetail(t *testing.T) {
	ctx := context.Background()
	db, now := nrDB(t), time.Now()
	ndSeed(t, db, now)
	reader := nrReader(t, db, now)
	reader.Outside = ndOutside(nrSum(ndPlanBody))
	listed := reader.List(ctx, nrEvery)

	seen := map[string]bool{}
	for _, want := range listed.Items {
		require.Empty(t, want.Detail, "%s: a list carries no detail", want.ID)
		got, ok := reader.One(ctx, nrEvery, want.ID)
		require.True(t, ok, want.ID)
		detail := got.Detail
		got.Detail = nil
		require.Equal(t, want, got, "%s: the same item, the same hash", want.ID)
		require.NotEmpty(t, got.Hash)

		rule, has := ndDetail[want.Kind]
		require.True(t, has, "%s has no rule", want.Kind)
		names := map[string]bool{}
		for _, f := range detail {
			live, known := rule[f.Name]
			require.True(t, known, "%s: detail %s has no rule", want.ID, f.Name)
			require.Equal(t, live, f.Live, "%s: %s", want.ID, f.Name)
			names[f.Name] = true
		}
		require.Len(t, names, len(rule), "%s: every detail of its kind, got %v", want.ID, names)
		seen[want.Kind] = true

		// Detail is no part of the hash.
		sealed := got
		sealed.Detail = detail
		require.NoError(t, sealed.Seal())
		require.Equal(t, want.Hash, sealed.Hash)
	}
	for kind := range ndDetail {
		require.True(t, seen[kind], "%s is seeded here", kind)
	}
	_, ok := reader.One(ctx, nrEvery, ItemID(Gates, "01NOSUCH"))
	require.False(t, ok)

	detail := func(kind, name string) Fact {
		it, ok := reader.One(ctx, nrEvery, listed.Of(kind)[0].ID)
		require.True(t, ok)
		for _, f := range it.Detail {
			if f.Name == name {
				return f
			}
		}
		t.Fatalf("%s has no detail %s", kind, name)
		return Fact{}
	}
	require.Equal(t, "first line\nsecond line\n", detail(Held, "text").Value, "the whole text, lines kept")
	require.Equal(t, []string{"behind the gate"}, detail(Gates, "holds").Values)
	require.Equal(t, []string{"open behind the gate", "open further down"}, detail(Gates, "chain").Values)
	require.Equal(t, []string{"open 2", "done 1"}, detail(Plans, "steps").Values)
	require.Equal(t, ndPlanBody, detail(Plans, "body").Value)
	require.Equal(t, []string{nrApp}, detail(Locks, "projects").Values)
	require.Equal(t, []string{"repo=example-org/example-repo"}, detail(Warrants, "target").Values)
	require.Equal(t, []string{"draft=false", `title="Fix the flaky retry test"`}, detail(Warrants, "params").Values)
	require.Contains(t, detail(Warrants, "justification").Value, "one run in ten.\nThis change")
	require.Equal(t, string(core.EventSessionStarted), detail(Lapsed, "holder_last_event").Value)
}

// ListOne is the list and the one item over one read: the list is List's,
// item for item, and the item is One's, detail and all. An id that names
// nothing waiting, and no id, give the list alone.
func TestListOne_TheListAndTheItemAreTheSameRead(t *testing.T) {
	ctx := context.Background()
	db, now := nrDB(t), time.Now()
	ndSeed(t, db, now)
	reader := nrReader(t, db, now)
	reader.Outside = ndOutside(nrSum(ndPlanBody))
	listed := reader.List(ctx, nrEvery)
	require.NotEmpty(t, listed.Items)

	for _, want := range listed.Items {
		all, got, ok := reader.ListOne(ctx, nrEvery, want.ID)
		require.True(t, ok, want.ID)
		require.Equal(t, listed.Items, all.Items, "%s: the list is List's", want.ID)
		one, ok := reader.One(ctx, nrEvery, want.ID)
		require.True(t, ok)
		require.Equal(t, one, got, "%s: the item is One's", want.ID)
		row, ok := all.Item(want.ID)
		require.True(t, ok)
		require.Equal(t, row.Hash, got.Hash, "%s: the row and the open item carry one hash", want.ID)
		require.Empty(t, row.Detail, "%s: the list's rows carry no detail", want.ID)
	}
	// A surface may choose from the list it is handed.
	last := listed.Items[len(listed.Items)-1]
	_, got, ok := reader.ListWith(ctx, nrEvery, func(r Result) string {
		require.Equal(t, listed.Items, r.Items, "pick is handed the sealed list")
		return r.Items[len(r.Items)-1].ID
	})
	require.True(t, ok)
	require.Equal(t, last.ID, got.ID)
	require.Equal(t, last.Hash, got.Hash)
	for _, id := range []string{"", ItemID(Gates, "01NOSUCH")} {
		all, got, ok := reader.ListOne(ctx, nrEvery, id)
		require.False(t, ok, "%q", id)
		require.Equal(t, Item{}, got)
		require.Equal(t, listed.Items, all.Items)
	}
}

// A bound fact is bound by a check, where the thing is read again: a plan's
// body that is no longer what the note's content hash names is given live,
// and a warrant's bytes that are not what its hash names give no detail.
func TestOne_WhatFailsItsDigestIsNotBound(t *testing.T) {
	ctx := context.Background()
	db, now := nrDB(t), time.Now()
	ndSeed(t, db, now)
	var failed []string
	reader := Reader{DB: db, Now: now, Outside: ndOutside("the file moved on"), Failed: func(what string, _ error) { failed = append(failed, what) }}
	listed := reader.List(ctx, nrEvery)

	plan, ok := reader.One(ctx, nrEvery, listed.Of(Plans)[0].ID)
	require.True(t, ok)
	require.Equal(t, "body", plan.Detail[0].Name)
	require.True(t, plan.Detail[0].Live)

	// The store never changes a warrant's bytes; were they not what the hash
	// names, the item would not pass them off as bound.
	changed := store.Warrant{ID: "01W", Hash: nrSum(ndWarrant), Canonical: []byte(strings.Replace(ndWarrant, "example-repo", "another-repo", 1))}
	require.Empty(t, reader.warrantDetail(changed))
	require.Equal(t, []string{"warrant detail"}, failed)
	changed.Canonical = []byte(ndWarrant)
	require.NotEmpty(t, reader.warrantDetail(changed))

	// A source that fails costs its facts alone.
	reader.Outside.Access = func(context.Context, string) ([]Fact, error) { return nil, errors.New("down") }
	a, ok := reader.One(ctx, nrEvery, listed.Of(Access)[0].ID)
	require.True(t, ok)
	require.Empty(t, a.Detail)
	require.NotEmpty(t, a.Hash)
}

// A whole text is bounded, and says when it was cut or repaired.
func TestText_Bounded(t *testing.T) {
	whole := Text("text", "two\nlines")
	require.Equal(t, Fact{Name: "text", Value: "two\nlines", Words: true}, whole)
	long := Text("text", strings.Repeat("é", DetailMax))
	require.True(t, long.Cut)
	require.LessOrEqual(t, len(long.Value), DetailMax)
	require.True(t, strings.HasSuffix(long.Value, "é"))
	bad := Text("text", "bad \xff byte")
	require.True(t, bad.Altered)
	require.Equal(t, "bad \uFFFD byte", bad.Value)
}
