package gardener

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
)

// poID is a fixed memory id, so two stores seeded alike hold the same ids and
// the proposals filed over them compare whole.
func poID(n int) string { return fmt.Sprintf("01JTESTMEM%016d", n) }

// poMem is one seeded memory: n numbers it (its id, and its place in the
// newest-first candidate list an interpreter numbers from 1).
type poMem struct {
	n       int
	name    string
	project string
	kind    core.MemoryKind
}

// poSeed writes mems, the lowest n the most recently updated.
func poSeed(t *testing.T, mgr *files.Manager, mems ...poMem) {
	t.Helper()
	now := time.Now().UTC()
	for _, m := range mems {
		at := now.Add(-time.Duration(m.n) * time.Hour)
		_, err := mgr.WriteMemory(context.Background(), core.Memory{
			ID: poID(m.n), Kind: m.kind, Name: m.name, Description: m.name + " description",
			Project: m.project, Body: "body of " + m.name, Created: at, Updated: at, ValidFrom: at,
		})
		require.NoError(t, err)
	}
}

// poProposals reads every pending proposal back from the store, by dedup key:
// the payloads as the database holds them.
func poProposals(t *testing.T, ctx context.Context, db *sql.DB) map[string]store.Proposal {
	t.Helper()
	ps, err := store.PendingProposals(ctx, db, "")
	require.NoError(t, err)
	out := make(map[string]store.Proposal, len(ps))
	for _, p := range ps {
		key, _ := p.Payload["key"].(string)
		require.NotEmpty(t, key, "every proposal carries its dedup key")
		require.NotContains(t, out, key, "one proposal per key")
		out[key] = p
	}
	return out
}

// poPayloads is poProposals as kind and payload only, for comparing two
// stores' queues.
func poPayloads(t *testing.T, ctx context.Context, db *sql.DB) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for key, p := range poProposals(t, ctx, db) {
		payload := map[string]any{"_kind": p.Kind}
		for k, v := range p.Payload {
			payload[k] = v
		}
		out[key] = payload
	}
	return out
}

// The fixtures of the two interpreters' own tests (request_test.go,
// split_test.go), by scenario: the memories they seed, the model answer they
// feed the interpreter, and the same operations as a caller files them.
var poScenarios = []struct {
	name     string
	mems     []poMem
	projects []string
	// The interpreter's side: the model's answer, and the call that reads it.
	answer string
	old    func(ctx context.Context, g *Service) (RequestResult, error)
	// The structured side.
	in OpsInput
}{
	{
		name:     "TestRequest_ReprojectMovesToExistingProject",
		mems:     []poMem{{1, "ios-dfu", "example-app", core.KindRunbook}},
		projects: []string{"example-ios"},
		answer:   `{"ops":[{"op":"reproject","target":1,"to":"example-ios","reason":"iOS-specific"}]}`,
		old: func(ctx context.Context, g *Service) (RequestResult, error) {
			return g.Request(ctx, "the ios-dfu memory belongs in example-ios", RequestScope{AllProjects: true})
		},
		in: OpsInput{Request: "the ios-dfu memory belongs in example-ios", Ops: []Op{
			{Op: "reproject", Target: poID(1), To: "example-ios", Reason: "iOS-specific"},
		}},
	},
	{
		name:   "TestRequest_RekindReclassifiesKind",
		mems:   []poMem{{1, "wordmark-rule", "seamless", core.KindConstraint}},
		answer: `{"ops":[{"op":"rekind","target":1,"kind":"convention","reason":"project-local branding fact"}]}`,
		old: func(ctx context.Context, g *Service) (RequestResult, error) {
			return g.Request(ctx, "the wordmark memory is a convention, not a constraint", RequestScope{AllProjects: true})
		},
		in: OpsInput{Request: "the wordmark memory is a convention, not a constraint", Ops: []Op{
			{Op: "rekind", Target: poID(1), Kind: "convention", Reason: "project-local branding fact"},
		}},
	},
	{
		name: "TestRequest_CreatesMergeAndArchive",
		mems: []poMem{
			{1, "keep-me", "", core.KindGotcha}, {2, "drop-me", "", core.KindGotcha}, {3, "stale-thing", "", core.KindReference},
		},
		answer: `{"ops":[{"op":"merge","keep":1,"drop":2},{"op":"archive","target":3,"reason":"obsolete"}]}`,
		old: func(ctx context.Context, g *Service) (RequestResult, error) {
			return g.Request(ctx, "keep-me and drop-me are duplicates; retire stale-thing", RequestScope{AllProjects: true})
		},
		in: OpsInput{Request: "keep-me and drop-me are duplicates; retire stale-thing", Ops: []Op{
			{Op: "merge", Keep: poID(1), Drop: poID(2)},
			{Op: "archive", Target: poID(3), Reason: "obsolete"},
		}},
	},
	{
		name: "TestRequest_CreatesConsolidate",
		mems: []poMem{
			{1, "keep-me", "", core.KindGotcha}, {2, "drop-me", "", core.KindGotcha}, {3, "stale-thing", "", core.KindReference},
		},
		answer: `{"ops":[{"op":"consolidate","name":"unified","kind":"runbook","description":"one flow","body":"# Unified\ncombined","sources":[1,2,3]}]}`,
		old: func(ctx context.Context, g *Service) (RequestResult, error) {
			return g.Request(ctx, "the three memories are really one -- consolidate them", RequestScope{AllProjects: true})
		},
		// The interpreter stamps its chat model on the body it wrote; a
		// caller's body carries the caller's.
		in: OpsInput{Request: "the three memories are really one -- consolidate them", Model: "fake-chat", Ops: []Op{
			{Op: "consolidate", Name: "unified", Kind: "runbook", Description: "one flow", Body: "# Unified\ncombined",
				Sources: []string{poID(1), poID(2), poID(3)}},
		}},
	},
	{
		name: "TestSplit_CreatesSetupAndReprojects",
		mems: []poMem{
			{1, "ios-thing", "example-app", core.KindGotcha}, {2, "android-thing", "example-app", core.KindGotcha},
			{3, "shared-thing", "example-app", core.KindReference},
		},
		answer: splitJSON,
		old: func(ctx context.Context, g *Service) (RequestResult, error) {
			return g.Split(ctx, "example-app", "split into ios and android, keep cross-platform shared")
		},
		in: OpsInput{Request: "split into ios and android, keep cross-platform shared", Ops: []Op{{
			Op: "split", Source: "example-app",
			Children: []OpProject{{Slug: "example-ios", Label: "Example iOS"}, {Slug: "example-android", Label: "Example Android"}},
			Shared:   OpProject{Slug: "example-mobile-apps", Label: "Example Mobile"},
			Assignments: []OpMove{
				{Memory: poID(1), To: "example-ios", Reason: "iOS"},
				{Memory: poID(2), To: "example-android", Reason: "Android"},
				{Memory: poID(3), To: "example-mobile-apps", Reason: "shared"},
			},
		}}},
	},
}

// What a model's answer made Request and Split file, ProposeOps files from
// the operations themselves, with no chat client: the same kinds, the same
// dedup keys, the same payloads, field for field.
func TestProposeOps_FilesWhatTheInterpretersFile(t *testing.T) {
	for _, tc := range poScenarios {
		t.Run(tc.name, func(t *testing.T) {
			seed := func(db *sql.DB, mgr *files.Manager) {
				poSeed(t, mgr, tc.mems...)
				for _, slug := range tc.projects {
					_, err := store.EnsureProject(context.Background(), db, slug, slug)
					require.NoError(t, err)
				}
			}

			octx, odb, omgr, interpreter := newReorgGardener(t, tc.answer)
			seed(odb, omgr)
			old, err := tc.old(octx, interpreter)
			require.NoError(t, err)
			require.Empty(t, old.Skipped)
			want := poPayloads(t, octx, odb)
			require.NotEmpty(t, want)

			ctx, db, mgr, g := newReorgGardener(t, "")
			require.False(t, g.CanRequest(), "no chat client is configured")
			seed(db, mgr)
			res, err := g.ProposeOps(ctx, tc.in)
			require.NoError(t, err)
			require.Empty(t, res.Skipped)

			require.Equal(t, want, poPayloads(t, ctx, db), "the same proposals, payload for payload")
			require.Equal(t, old.Total, res.Total)
			require.Equal(t, old.ByKind, res.ByKind)
			require.Len(t, res.Created, old.Total)

			// Each one resolves to a project, so the agent surface shows it.
			for key, p := range poProposals(t, ctx, db) {
				scope, err := ResolveProposalScope(ctx, db, p)
				require.NoError(t, err)
				require.True(t, scope.Resolved, key)
			}
		})
	}
}

// poAll is a store seeded for the operations at once: three global memories,
// three in example-app, and example-ios registered.
func poAll(t *testing.T) (context.Context, *sql.DB, *files.Manager, *Service) {
	t.Helper()
	ctx, db, mgr, g := newReorgGardener(t, "")
	poSeed(t, mgr,
		poMem{1, "keep-me", "", core.KindGotcha}, poMem{2, "drop-me", "", core.KindGotcha},
		poMem{3, "stale-thing", "", core.KindReference},
		poMem{4, "ios-thing", "example-app", core.KindGotcha}, poMem{5, "android-thing", "example-app", core.KindGotcha},
		poMem{6, "shared-thing", "example-app", core.KindConstraint},
	)
	for _, slug := range []string{"example-app", "example-ios"} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	return ctx, db, mgr, g
}

func poSplit() Op {
	return Op{
		Op: "split", Source: "example-app",
		Children: []OpProject{{Slug: "example-ios"}, {Slug: "example-android", Label: "Example Android"}},
		Shared:   OpProject{Slug: "example-mobile-apps"},
		Assignments: []OpMove{
			{Memory: poID(4), To: "example-ios"}, {Memory: poID(5), To: "example-android"},
			{Memory: poID(6), To: "example-mobile-apps"},
		},
	}
}

// What ProposeOps files applies: the proposals are the ones the apply paths
// were written for.
func TestProposeOps_FiledProposalsApply(t *testing.T) {
	ctx, db, _, g := poAll(t)
	res, err := g.ProposeOps(WithActor(ctx, "cc/tidy-agent"), OpsInput{Model: "example-model", Ops: []Op{
		{Op: "merge", Keep: poID(1), Drop: poID(2), Reason: "the same gotcha twice"},
		{Op: "archive", Target: poID(3), Reason: "obsolete"},
		{Op: "reproject", Target: poID(4), To: "example-ios"},
		{Op: "rekind", Target: poID(6), Kind: "convention", Reason: "a layout fact"},
	}})
	require.NoError(t, err)
	require.Equal(t, 4, res.Total)
	require.Equal(t, "filed 4 pending proposal(s): 1 merge, 1 archive, 1 reproject, 1 rekind", res.Summary)
	for i, op := range res.Ops {
		require.Len(t, op.Created, 1, "ops[%d] filed one proposal", i)
		require.Equal(t, res.Created[i], op.Created[0], "in the call's order")
		_, err := g.Apply(WithActor(ctx, ByOwner), op.Created[0])
		require.NoError(t, err, op.Op)
	}
	// Nothing was applied by filing: every memory was still as seeded until
	// the applies above. Now each change has landed.
	drop, _, err := store.MemoryByID(ctx, db, poID(2))
	require.NoError(t, err)
	require.Equal(t, poID(1), drop.SupersededBy)
	stale, _, err := store.MemoryByID(ctx, db, poID(3))
	require.NoError(t, err)
	require.False(t, stale.Active())
	moved, _, err := store.MemoryByID(ctx, db, poID(4))
	require.NoError(t, err)
	require.Equal(t, "example-ios", moved.Project)
	rekinded, _, err := store.MemoryByID(ctx, db, poID(6))
	require.NoError(t, err)
	require.Equal(t, core.KindConvention, rekinded.Kind)
}

// A consolidate's body is the caller's: the apply writes it under the name
// and kind given, stamps the caller's model on it, and supersedes the sources.
func TestProposeOps_ConsolidateAppliesTheCallersBody(t *testing.T) {
	ctx, db, mgr, g := poAll(t)
	res, err := g.ProposeOps(ctx, OpsInput{Model: "example-model", Ops: []Op{{
		Op: "consolidate", Name: "mobile-gotchas", Kind: "gotcha", Description: "what bites on both platforms",
		Body: "# Mobile gotchas\n\nBoth of them.", Sources: []string{poID(1), poID(4), poID(5)}, Reason: "one list reads better",
	}}})
	require.NoError(t, err)
	p, ok, err := store.ProposalByID(ctx, db, res.Created[0])
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "example-app", p.Payload["project"], "the first source that has a project decides where it lives")
	require.Equal(t, "one list reads better", p.Payload["rationale"])
	require.NotContains(t, p.Payload, payloadStampsKey, "no conversation, no stamps")

	_, err = g.Apply(WithActor(ctx, ByOwner), p.ID)
	require.NoError(t, err)
	idx, found, err := store.MemoryByName(ctx, db, "example-app", "mobile-gotchas")
	require.NoError(t, err)
	require.True(t, found)
	mem, err := mgr.Store().ReadMemory(idx.FilePath)
	require.NoError(t, err)
	require.Equal(t, "example-model", mem.Model)
	require.Equal(t, core.KindGotcha, mem.Kind)
	require.Contains(t, mem.Body, "Both of them.")
	for _, n := range []int{1, 4, 5} {
		src, _, err := store.MemoryByID(ctx, db, poID(n))
		require.NoError(t, err)
		require.Equal(t, idx.ID, src.SupersededBy)
	}
}

// The stamps a consolidate's proposal recorded for its body are written onto
// the memory the apply creates (isolation.requests: a caller whose
// conversation holds a fenced project's content).
func TestApplyConsolidate_CarriesTheProposalsStamps(t *testing.T) {
	ctx, db, mgr, g := poAll(t)
	_, key, payload := consolidateDraft("mobile-gotchas", "gotcha", "d", "body", []core.Memory{
		{ID: poID(4), Name: "ios-thing", Project: "example-app"}, {ID: poID(5), Name: "android-thing", Project: "example-app"},
	}, "")
	payload[payloadStampsKey] = []core.Stamp{{Project: "example-vault", Via: "grant", Ref: "01JTESTGRANT0000000000001"}}
	seen, err := loadSeen(ctx, db)
	require.NoError(t, err)
	id, err := g.createProposal(ctx, store.ProposalConsolidate, key, payload, seen)
	require.NoError(t, err)
	_, err = g.Apply(WithActor(ctx, ByOwner), id)
	require.NoError(t, err)
	idx, found, err := store.MemoryByName(ctx, db, "example-app", "mobile-gotchas")
	require.NoError(t, err)
	require.True(t, found)
	mem, err := mgr.Store().ReadMemory(idx.FilePath)
	require.NoError(t, err)
	require.Len(t, mem.MayContain, 1)
	require.Equal(t, "example-vault", mem.MayContain[0].Project)
}

// A split files its setup and one move per assignment under one plan, and the
// setup applies.
func TestProposeOps_SplitFilesOnePlan(t *testing.T) {
	ctx, db, _, g := poAll(t)
	res, err := g.ProposeOps(ctx, OpsInput{Ops: []Op{poSplit()}})
	require.NoError(t, err)
	require.Equal(t, 4, res.Total)
	require.Equal(t, "split-example-app", res.Ops[0].Plan)
	require.Empty(t, res.Notes, "every memory of the source has a move")
	for _, p := range poProposals(t, ctx, db) {
		require.Equal(t, "split-example-app", p.Payload["plan"])
	}
	setup := poProposals(t, ctx, db)["split:example-app"]
	_, err = g.Apply(WithActor(ctx, ByOwner), setup.ID)
	require.NoError(t, err)
	for _, slug := range []string{"example-ios", "example-android", "example-mobile-apps"} {
		_, found, err := store.ProjectBySlug(ctx, db, slug)
		require.NoError(t, err)
		require.True(t, found, slug)
	}
}

// A split that assigns only some of its source's memories says how many it
// left: the setup retires the source. Filing the rest later skips what is
// already there.
func TestProposeOps_SplitNamesWhatItLeftAndResumes(t *testing.T) {
	ctx, _, _, g := poAll(t)
	part := poSplit()
	part.Assignments = part.Assignments[:1]
	res, err := g.ProposeOps(ctx, OpsInput{Ops: []Op{part}})
	require.NoError(t, err)
	require.Equal(t, 2, res.Total, "the setup and one move")
	require.Len(t, res.Notes, 1)
	require.Contains(t, res.Notes[0], "ops[0]: 2 of example-app's 3 active memories have no move proposed")

	res, err = g.ProposeOps(ctx, OpsInput{Ops: []Op{poSplit()}})
	require.NoError(t, err)
	require.Equal(t, 2, res.Total, "the two moves that were missing")
	require.Equal(t, 2, res.ByKind[store.ProposalReproject])
	require.Len(t, res.Skipped, 2, "the setup and the first move already exist")
	require.Equal(t, "ops[0]: the split setup of example-app is already proposed and waits for review", res.Skipped[0])
	require.Empty(t, res.Notes)
}

// Filing never applies, whatever automatic apply is set to, and it records
// who filed: on each proposal, and on its event.
func TestProposeOps_OnlyProposesAndNamesWhoFiled(t *testing.T) {
	ctx, db, mgr, g := poAll(t)
	g.cfg.AutoApply = store.ProposalKinds // every kind, as no real setting could name
	_ = mgr
	res, err := g.ProposeOps(WithActor(ctx, AgentActor("cc/tidy-agent")), OpsInput{
		Request: "tidy the example memories", OutsideText: true,
		Ops: []Op{{Op: "archive", Target: poID(3)}, {Op: "merge", Keep: poID(1), Drop: poID(2)}},
	})
	require.NoError(t, err)
	require.Equal(t, 2, res.Total)
	for _, id := range res.Created {
		p, ok, err := store.ProposalByID(ctx, db, id)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, store.ProposalPending, p.Status, "filed, never applied")
		require.Equal(t, "cc/tidy-agent", p.Payload[PayloadProposedBy])
		require.Equal(t, "request", p.Payload["source"], "asked for, not found by a pass")
		require.Equal(t, "tidy the example memories", p.Payload["request_text"])
		require.Equal(t, true, p.Payload[PayloadOutsideText])
		var by string
		require.NoError(t, db.QueryRowContext(ctx, `SELECT json_extract(payload, '$.by') FROM events
			WHERE kind = 'gardener.action' AND item_id = ? AND json_extract(payload, '$.action') = 'propose'`, id).Scan(&by))
		require.Equal(t, "cc/tidy-agent", by)
	}
	for _, n := range []int{1, 2, 3} {
		m, _, err := store.MemoryByID(ctx, db, poID(n))
		require.NoError(t, err)
		require.True(t, m.Active(), "no memory changed")
	}
	archive := poProposals(t, ctx, db)["archive:"+poID(3)]
	require.Equal(t, "requested", archive.Payload["reason"], "an archive with no reason says it was asked for")

	// The call records nothing beside its proposals' own events: an event
	// with no proposal to hide it by would tell every reader about a call
	// made inside a fenced project.
	require.Equal(t, 2, poEvents(t, ctx, db), "one propose event per proposal, and no other")
}

// A call repeated word for word files nothing twice, and says of each
// operation that its proposal already waits; one the owner decided is not
// raised again.
func TestProposeOps_RepeatsAreSkipped(t *testing.T) {
	ctx, db, _, g := poAll(t)
	in := OpsInput{Ops: []Op{{Op: "archive", Target: poID(3)}, {Op: "rekind", Target: poID(6), Kind: "convention"}}}
	first, err := g.ProposeOps(ctx, in)
	require.NoError(t, err)
	require.Equal(t, 2, first.Total)

	again, err := g.ProposeOps(ctx, in)
	require.NoError(t, err)
	require.Equal(t, 0, again.Total)
	require.Equal(t, []string{
		"ops[0]: the archive of stale-thing is already proposed and waits for review",
		"ops[1]: the rekind of example-app/shared-thing to convention is already proposed and waits for review",
	}, again.Skipped)
	require.Equal(t, "nothing new to file: all 2 proposal(s) already exist or were decided", again.Summary)
	require.Equal(t, again.Skipped[:1], again.Ops[0].Skipped)
	require.Len(t, poProposals(t, ctx, db), 2)

	require.NoError(t, g.Dismiss(WithActor(ctx, ByOwner), first.Created[0]))
	third, err := g.ProposeOps(ctx, OpsInput{Ops: in.Ops[:1]})
	require.NoError(t, err)
	require.Equal(t, 0, third.Total)
	require.Equal(t, []string{"ops[0]: the archive of stale-thing was already decided (applied, dismissed or hidden), so it is not raised again"},
		third.Skipped)
}

// Every operation is validated before anything is filed: one bad operation
// refuses the call, the refusal names it and why, and the valid operation
// beside it files nothing.
func TestProposeOps_OneRefusedOperationFilesNothing(t *testing.T) {
	long := strings.Repeat("x", MaxOpTextRunes+1)
	split := func(change func(*Op)) Op {
		op := poSplit()
		change(&op)
		return op
	}
	for _, tc := range []struct {
		name string
		op   Op
		want string
	}{
		{"no op", Op{}, "ops[1]: op is required: one of merge, archive, reproject, rekind, consolidate, split"},
		{"unknown op", Op{Op: "delete", Target: poID(3)}, `ops[1] (delete): unknown op "delete": valid values are merge, archive,`},
		{"the caller's own refusal", Op{Op: "archive", Refused: fmt.Errorf("target: no memory with id %q", "x")},
			`ops[1] (archive): target: no memory with id "x"`},
		{"long reason", Op{Op: "archive", Target: poID(3), Reason: long}, "ops[1] (archive): reason is 501 characters"},

		{"merge without keep", Op{Op: "merge", Drop: poID(2)}, "ops[1] (merge): keep is required: the memory's id"},
		{"merge of one memory", Op{Op: "merge", Keep: poID(2), Drop: poID(2)}, "keep and drop are the same memory (drop-me)"},
		{"merge of an unknown memory", Op{Op: "merge", Keep: poID(1), Drop: poID(99)}, `drop: no memory with id "` + poID(99) + `"`},

		{"archive without target", Op{Op: "archive"}, "ops[1] (archive): target is required"},

		{"reproject without to", Op{Op: "reproject", Target: poID(4)}, "to is required: a project slug"},
		{"reproject to the same project", Op{Op: "reproject", Target: poID(4), To: "example-app"}, "ios-thing is already in project example-app"},
		{"reproject to a missing project", Op{Op: "reproject", Target: poID(4), To: "brand-new"},
			`to: "brand-new" is not an existing project -- create it first with project_create, or file a split`},
		{"reproject to global", Op{Op: "reproject", Target: poID(4), To: "global"}, "to: the global scope is not a project"},
		{"reproject to an unsafe slug", Op{Op: "reproject", Target: poID(4), To: "../notes"}, `to: invalid project "../notes"`},
		{"reproject to every project", Op{Op: "reproject", Target: poID(4), To: "all"}, `to: project "all" is reserved`},

		{"rekind without kind", Op{Op: "rekind", Target: poID(6)}, "kind is required: one of constraint,"},
		{"rekind to an unknown kind", Op{Op: "rekind", Target: poID(6), Kind: "banana"}, `unknown kind "banana": valid values are constraint,`},
		{"rekind to the same kind", Op{Op: "rekind", Target: poID(6), Kind: "constraint"}, "example-app/shared-thing is already a constraint"},

		{"consolidate of one memory", Op{Op: "consolidate", Name: "n", Kind: "gotcha", Description: "d", Body: "b", Sources: []string{poID(1)}},
			"sources needs two or more memories to consolidate (got 1)"},
		{"consolidate a memory twice", Op{Op: "consolidate", Name: "n", Kind: "gotcha", Description: "d", Body: "b",
			Sources: []string{poID(1), poID(1)}}, "sources[1]: keep-me is listed twice"},
		{"consolidate without a body", Op{Op: "consolidate", Name: "n", Kind: "gotcha", Description: "d", Sources: []string{poID(1), poID(2)}},
			"body is required"},
		{"consolidate without a description", Op{Op: "consolidate", Name: "n", Kind: "gotcha", Body: "b", Sources: []string{poID(1), poID(2)}},
			"description is required"},
		{"consolidate with a guessed kind", Op{Op: "consolidate", Name: "n", Kind: "note", Description: "d", Body: "b",
			Sources: []string{poID(1), poID(2)}}, `unknown kind "note"`},
		{"consolidate under a name that is not one", Op{Op: "consolidate", Name: "Mobile Gotchas", Kind: "gotcha", Description: "d", Body: "b",
			Sources: []string{poID(1), poID(2)}}, `name "Mobile Gotchas" is not a memory name: use a kebab-case identifier such as "mobile-gotchas"`},
		{"consolidate under a name already taken", Op{Op: "consolidate", Name: "stale-thing", Kind: "gotcha", Description: "d", Body: "b",
			Sources: []string{poID(1), poID(2)}}, `name "stale-thing" is already an active memory in global (` + poID(3) + `)`},

		{"split without source", split(func(op *Op) { op.Source = "" }), "source is required: a project slug"},
		{"split of a missing project", split(func(op *Op) { op.Source = "example-ghost"; op.Assignments = nil }),
			`source "example-ghost" is not an existing project`},
		{"split into one child", split(func(op *Op) { op.Children = op.Children[:1] }), "children needs two or more projects to split example-app into (got 1)"},
		{"split into the same child twice", split(func(op *Op) { op.Children[1].Slug = "example-ios" }), "children[1].slug: example-ios is also children[0]"},
		{"split with a blank child", split(func(op *Op) { op.Children[1].Slug = " " }), "children[1].slug is required: a project slug"},
		{"split into its own source", split(func(op *Op) { op.Children[0].Slug = "example-app" }), `child project "example-app" is the source project`},
		{"split with a shared child", split(func(op *Op) { op.Shared.Slug = "example-ios" }), "shared.slug: example-ios is also children[0]"},
		{"split sharing its source", split(func(op *Op) { op.Shared.Slug = "example-app" }), "shared.slug: example-app is the project being split"},
		{"split with a label and no shared slug", split(func(op *Op) { op.Shared = OpProject{Label: "Shared"} }), "shared.slug is required when shared is given"},
		{"split into a slug it would rewrite", split(func(op *Op) { op.Children[0].Slug = "Example_iOS" }),
			`children[0].slug: "Example_iOS" is not a slug a split can create: its projects are named in kebab-case, such as "example-ios"`},
		{"split moves a memory of another project", split(func(op *Op) { op.Assignments[0].Memory = poID(1) }),
			"assignments[0].memory: keep-me is not in example-app, the project being split"},
		{"split moves a memory twice", split(func(op *Op) { op.Assignments[1].Memory = poID(4) }), "assignments[1].memory: example-app/ios-thing is assigned twice"},
		{"split moves a memory outside the split", split(func(op *Op) { op.Assignments[0].To = "example-web" }),
			"assignments[0].to: example-web is not one of this split's projects (example-android, example-ios, example-mobile-apps)"},
		{"split moves a memory nowhere", split(func(op *Op) { op.Assignments[0].To = "" }), "assignments[0].to is required: a project slug"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, db, _, g := poAll(t)
			_, err := g.ProposeOps(ctx, OpsInput{Ops: []Op{{Op: "archive", Target: poID(3)}, tc.op}})
			var refusal *OpsRefusal
			require.ErrorAs(t, err, &refusal)
			require.Len(t, refusal.Refused, 1)
			require.Equal(t, 1, refusal.Refused[0].Index)
			require.True(t, strings.HasPrefix(err.Error(), "nothing was filed: 1 of 2 operation(s) refused -- ops[1]"), err.Error())
			require.Contains(t, err.Error(), tc.want)
			require.Empty(t, poProposals(t, ctx, db), "the valid archive beside it was not filed")
			require.Zero(t, poEvents(t, ctx, db), "and nothing was recorded")
		})
	}
}

// poEvents counts the gardener's events.
func poEvents(t *testing.T, ctx context.Context, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE kind = 'gardener.action'`).Scan(&n))
	return n
}

// Operations of one call that contradict each other are refused: a memory
// one of them retires may be named by no other, and a memory is moved or
// reclassified once.
func TestProposeOps_OperationsOfOneCallMayNotContradict(t *testing.T) {
	for _, tc := range []struct {
		name string
		ops  []Op
		want string
	}{
		{"archived twice", []Op{{Op: "archive", Target: poID(3)}, {Op: "archive", Target: poID(3)}},
			"ops[1] (archive): stale-thing is retired by ops[0], so no other operation of this call may name it"},
		{"archived and merged away", []Op{{Op: "archive", Target: poID(2)}, {Op: "merge", Keep: poID(1), Drop: poID(2)}},
			"ops[1] (merge): drop-me is retired by ops[0]"},
		{"kept by a merge and archived", []Op{{Op: "merge", Keep: poID(1), Drop: poID(2)}, {Op: "archive", Target: poID(1)}},
			"ops[1] (archive): keep-me is named by ops[0], so this call cannot also retire it"},
		{"moved and consolidated away", []Op{{Op: "reproject", Target: poID(4), To: "example-ios"},
			{Op: "consolidate", Name: "n", Kind: "gotcha", Description: "d", Body: "b", Sources: []string{poID(4), poID(5)}}},
			"ops[1] (consolidate): example-app/ios-thing is named by ops[0], so this call cannot also retire it"},
		{"reclassified twice", []Op{{Op: "rekind", Target: poID(6), Kind: "convention"}, {Op: "rekind", Target: poID(6), Kind: "reference"}},
			"ops[1] (rekind): ops[0] already reclassifies example-app/shared-thing"},
		{"moved twice", []Op{{Op: "reproject", Target: poID(4), To: "example-ios"}, poSplit()},
			"ops[1] (split): ops[0] already moves example-app/ios-thing"},
		{"split twice", []Op{poSplit(), func() Op { op := poSplit(); op.Assignments = nil; return op }()},
			"ops[1] (split): the split of example-app is what ops[0] already files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, db, _, g := poAll(t)
			_, err := g.ProposeOps(ctx, OpsInput{Ops: tc.ops})
			require.ErrorContains(t, err, tc.want)
			require.Empty(t, poProposals(t, ctx, db))
		})
	}

	// What does not contradict: one memory kept by two merges, and a memory
	// both moved and reclassified.
	ctx, _, _, g := poAll(t)
	res, err := g.ProposeOps(ctx, OpsInput{Ops: []Op{
		{Op: "merge", Keep: poID(1), Drop: poID(2)}, {Op: "merge", Keep: poID(1), Drop: poID(3)},
		{Op: "reproject", Target: poID(4), To: "example-ios"}, {Op: "rekind", Target: poID(4), Kind: "runbook"},
	}})
	require.NoError(t, err)
	require.Equal(t, 4, res.Total)
}

// Every refused operation is named in one answer, in the call's order.
func TestProposeOps_NamesEveryRefusedOperation(t *testing.T) {
	ctx, db, _, g := poAll(t)
	_, err := g.ProposeOps(ctx, OpsInput{Ops: []Op{
		{Op: "archive", Target: poID(99)}, {Op: "archive", Target: poID(3)}, {Op: "rekind", Target: poID(6), Kind: "banana"},
	}})
	require.ErrorContains(t, err, `nothing was filed: 2 of 3 operation(s) refused -- ops[0] (archive): target: no memory with id "`+poID(99)+
		`"; ops[2] (rekind): unknown kind "banana"`)
	require.Empty(t, poProposals(t, ctx, db))

	_, err = g.ProposeOps(ctx, OpsInput{})
	require.ErrorIs(t, err, ErrNoOps)
	_, err = g.ProposeOps(ctx, OpsInput{Request: strings.Repeat("x", MaxOpTextRunes+1), Ops: []Op{{Op: "archive", Target: poID(3)}}})
	require.ErrorContains(t, err, "request is 501 characters")
	require.Empty(t, poProposals(t, ctx, db))
}

// An inactive memory, a retired destination and an isolated project are
// refused: none of them could be applied.
func TestProposeOps_RefusesWhatCouldNotApply(t *testing.T) {
	ctx, db, _, g := poAll(t)
	res, err := g.ProposeOps(ctx, OpsInput{Ops: []Op{{Op: "archive", Target: poID(3)}}})
	require.NoError(t, err)
	_, err = g.Apply(WithActor(ctx, ByOwner), res.Created[0])
	require.NoError(t, err)
	_, err = g.ProposeOps(ctx, OpsInput{Ops: []Op{{Op: "merge", Keep: poID(1), Drop: poID(3)}}})
	require.ErrorContains(t, err, "drop: stale-thing is no longer active (superseded or archived)")

	// Its name is still held by the archived memory: a consolidate could not
	// write a new memory under it.
	_, err = g.ProposeOps(ctx, OpsInput{Ops: []Op{{Op: "consolidate", Name: "stale-thing", Kind: "gotcha", Description: "d", Body: "b",
		Sources: []string{poID(1), poID(2)}}}})
	require.ErrorContains(t, err, `name "stale-thing" is still held by a superseded or archived memory in global (`+poID(3)+`)`)

	require.NoError(t, store.RetireProject(ctx, db, "example-ios", time.Now().UTC()))
	_, err = g.ProposeOps(ctx, OpsInput{Ops: []Op{{Op: "reproject", Target: poID(4), To: "example-ios"}}})
	require.ErrorContains(t, err, "to: project example-ios is retired (a split emptied it)")

	// A project that only holds memories is one a memory may move into.
	poSeed(t, g.files, poMem{7, "web-thing", "example-web", core.KindGotcha})
	_, err = g.ProposeOps(ctx, OpsInput{Ops: []Op{{Op: "reproject", Target: poID(4), To: "example-web"}}})
	require.NoError(t, err)

	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-app", core.IsolationConfidential))
	_, err = g.ProposeOps(ctx, OpsInput{Ops: []Op{poSplit()}})
	require.ErrorIs(t, err, ErrIsolatedProject)
	require.ErrorContains(t, err, "ops[0] (split): gardener: project is isolated: example-app is confidential -- set it back to open to split it")

	_, err = store.EnsureProject(ctx, db, "example-vault", "Vault")
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-vault", core.IsolationSealed))
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-app", core.IsolationOpen))
	fenced := poSplit()
	fenced.Children[0].Slug = "example-vault"
	fenced.Assignments[0].To = "example-vault"
	_, err = g.ProposeOps(ctx, OpsInput{Ops: []Op{fenced}})
	require.ErrorIs(t, err, ErrIsolatedProject)
	require.ErrorContains(t, err, "split target example-vault is fenced")
}

// A blank slug names no project. An omitted shared parent used to become a
// project called "untitled", because core.Slugify answers that for "".
func TestValidateSplitTargets_ABlankSlugIsNoProject(t *testing.T) {
	children, shared, targets, err := validateSplitTargets(splitPlan{
		Children: []splitTarget{{slug: "example-ios"}, {slug: " "}, {slug: "Example Android"}},
	}, "example-app")
	require.NoError(t, err)
	require.Equal(t, []splitTarget{{"example-ios", "example-ios"}, {"example-android", "example-android"}}, children)
	require.Equal(t, splitTarget{}, shared)
	require.Equal(t, map[string]bool{"example-ios": true, "example-android": true}, targets)

	// Through the interpreter: "shared": {} is how its prompt says to omit one.
	ctx, db, g := newSplitGardener(t, `{"children":[{"slug":"example-ios"},{"slug":"example-android"}],"shared":{},`+
		`"assignments":[{"memory":1,"to":"example-ios"}]}`)
	_, err = g.Split(ctx, "example-app", "")
	require.NoError(t, err)
	setup, err := store.PendingProposals(ctx, db, store.ProposalSplit)
	require.NoError(t, err)
	require.Len(t, setup, 1)
	require.Equal(t, map[string]any{}, setup[0].Payload["shared"])
	require.Equal(t, "", setup[0].Payload["family"])
}
