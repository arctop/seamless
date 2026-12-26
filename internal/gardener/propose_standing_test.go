package gardener

import (
	"context"
	"database/sql"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// psEnv is a gardener over a store seeded for the question a test asks: what
// already stands in the way of an operation.
type psEnv struct {
	t   *testing.T
	ctx context.Context
	db  *sql.DB
	mgr *files.Manager
	g   *Service
}

func newPSEnv(t *testing.T, projects []string, mems ...poMem) *psEnv {
	t.Helper()
	ctx, db, mgr, g := newReorgGardener(t)
	poSeed(t, mgr, mems...)
	for _, slug := range projects {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	return &psEnv{t: t, ctx: WithActor(ctx, ByOwner), db: db, mgr: mgr, g: g}
}

func (e *psEnv) files(ops ...Op) OpsResult {
	e.t.Helper()
	res, err := e.g.ProposeOps(e.ctx, OpsInput{Ops: ops})
	require.NoError(e.t, err)
	return res
}

// refused files ops, which must be refused in words holding want, and checks
// that nothing was filed.
func (e *psEnv) refused(want string, ops ...Op) {
	e.t.Helper()
	before := len(e.pending())
	_, err := e.g.ProposeOps(e.ctx, OpsInput{Ops: ops})
	require.ErrorContains(e.t, err, want)
	require.Len(e.t, e.pending(), before, "nothing was filed")
}

func (e *psEnv) pending() []store.Proposal {
	e.t.Helper()
	ps, err := store.PendingProposals(e.ctx, e.db, "")
	require.NoError(e.t, err)
	return ps
}

func (e *psEnv) apply(ids ...string) {
	e.t.Helper()
	for _, id := range ids {
		_, err := e.g.Apply(e.ctx, id)
		require.NoError(e.t, err)
	}
}

func (e *psEnv) projectOf(n int) string {
	e.t.Helper()
	m, ok, err := store.MemoryByID(e.ctx, e.db, poID(n))
	require.NoError(e.t, err)
	require.True(e.t, ok)
	return m.Project
}

func (e *psEnv) project(slug string) (core.Project, bool) {
	e.t.Helper()
	p, ok, err := store.ProjectBySlug(e.ctx, e.db, slug)
	require.NoError(e.t, err)
	return p, ok
}

func psMove(n int, to string) Op { return Op{Op: "reproject", Target: poID(n), To: to} }

func psConsolidate(name string, sources ...int) Op {
	op := Op{Op: "consolidate", Name: name, Kind: "runbook", Description: "one", Body: "the body of " + name}
	for _, n := range sources {
		op.Sources = append(op.Sources, poID(n))
	}
	return op
}

// psSplit splits source into two children (and a shared project, unless it is
// ""), with the assignments memory n -> project.
func psSplit(source, one, two, shared string, assign ...OpMove) Op {
	return Op{Op: "split", Source: source, Children: []OpProject{{Slug: one}, {Slug: two}},
		Shared: OpProject{Slug: shared}, Assignments: assign}
}

func psTo(n int, to string) OpMove { return OpMove{Memory: poID(n), To: to} }

const (
	psWaits   = "is already proposed and waits for review"
	psOther   = "is not filed: another move of that memory waits for review, and a memory has one open move at a time"
	psDecided = "was already decided (dismissed or hidden), so it is not raised again"
)

// A memory has one open move at a time, and a move that was dismissed or
// hidden holds for its own destination alone.
func TestProposeOps_AMoveIsDecidedPerDestination(t *testing.T) {
	for _, reject := range []struct {
		name string
		do   func(*Service, context.Context, string) error
	}{{"dismissed", (*Service).Dismiss}, {"hidden", (*Service).Hide}} {
		t.Run(reject.name, func(t *testing.T) {
			e := newPSEnv(t, []string{"p", "q", "r"}, poMem{1, "a", "p", core.KindGotcha})
			first := e.files(psMove(1, "q"))
			require.Equal(t, 1, first.Total)
			require.Equal(t, "reproject:"+poID(1)+":q", e.pending()[0].Payload["key"])

			require.Equal(t, []string{"ops[0]: the move of p/a to q " + psWaits}, e.files(psMove(1, "q")).Skipped)
			require.Equal(t, []string{"ops[0]: the move of p/a to r " + psOther}, e.files(psMove(1, "r")).Skipped)

			require.NoError(t, reject.do(e.g, e.ctx, first.Created[0]))
			require.Equal(t, []string{"ops[0]: the move of p/a to q " + psDecided}, e.files(psMove(1, "q")).Skipped)
			require.Equal(t, 1, e.files(psMove(1, "r")).Total, "another destination is another question")
		})
	}
}

// An applied move says where the memory went, not that it may never go there
// again: moved on, or moved back, it can be asked about again.
func TestProposeOps_AnAppliedMoveHoldsNothing(t *testing.T) {
	e := newPSEnv(t, []string{"p", "q", "r"}, poMem{1, "a", "p", core.KindGotcha})
	e.apply(e.files(psMove(1, "q")).Created...)
	e.refused("a is already in project q", psMove(1, "q"))

	e.apply(e.files(psMove(1, "p")).Created...)
	require.Equal(t, "p", e.projectOf(1), "back where it came from")
	e.apply(e.files(psMove(1, "q")).Created...)
	require.Equal(t, "q", e.projectOf(1), "the first move, asked and applied again")
	e.apply(e.files(psMove(1, "r")).Created...)
	require.Equal(t, "r", e.projectOf(1))
}

// Rows an earlier release filed carry the key that names the memory alone,
// and a row retargeted on the console keeps the key of its first destination.
// Each blocks what its payload says it asked, and nothing else.
func TestProposeOps_AStoredMoveIsReadByItsPayload(t *testing.T) {
	stored := func(e *psEnv, to string) string {
		p, err := store.CreateProposal(e.ctx, e.db, store.ProposalReproject, map[string]any{
			"key": "reproject:" + poID(1), "id": poID(1), "name": "a", "from": "p", "to": to, "source": "request"})
		require.NoError(e.t, err)
		return p.ID
	}
	newEnv := func(t *testing.T) *psEnv {
		return newPSEnv(t, []string{"p", "q", "r"}, poMem{1, "a", "p", core.KindGotcha})
	}
	t.Run("pending", func(t *testing.T) {
		e := newEnv(t)
		stored(e, "q")
		require.Equal(t, []string{"ops[0]: the move of p/a to q " + psWaits}, e.files(psMove(1, "q")).Skipped)
		require.Equal(t, []string{"ops[0]: the move of p/a to r " + psOther}, e.files(psMove(1, "r")).Skipped)
	})
	t.Run("dismissed", func(t *testing.T) {
		e := newEnv(t)
		require.NoError(t, e.g.Dismiss(e.ctx, stored(e, "q")))
		require.Equal(t, []string{"ops[0]: the move of p/a to q " + psDecided}, e.files(psMove(1, "q")).Skipped)
		require.Equal(t, 1, e.files(psMove(1, "r")).Total)
	})
	t.Run("applied", func(t *testing.T) {
		e := newEnv(t)
		e.apply(stored(e, "q"))
		require.Equal(t, 1, e.files(psMove(1, "r")).Total)
	})
	t.Run("retargeted, then dismissed", func(t *testing.T) {
		e := newEnv(t)
		id := e.files(psMove(1, "q")).Created[0]
		p, _, err := store.ProposalByID(e.ctx, e.db, id)
		require.NoError(t, err)
		p.Payload["to"] = "r"
		require.NoError(t, store.UpdateProposalPayload(e.ctx, e.db, id, p.Payload))
		require.NoError(t, e.g.Dismiss(e.ctx, id))
		require.Equal(t, 1, len(e.files(psMove(1, "r")).Skipped))
		require.Equal(t, 1, e.files(psMove(1, "q")).Total)
	})
}

// What a split leaves behind is every memory with no move waiting: one that an
// applied move brought into the source is as forgotten as any other, and one
// whose move was dismissed stays there too.
func TestProposeOps_SplitCountsOnlyMovesThatWait(t *testing.T) {
	e := newPSEnv(t, []string{"p", "elsewhere"}, poMem{1, "a", "elsewhere", core.KindGotcha},
		poMem{2, "b", "p", core.KindGotcha}, poMem{3, "c", "p", core.KindGotcha})
	e.apply(e.files(psMove(1, "p")).Created...)

	res := e.files(psSplit("p", "p-one", "p-two", "", psTo(2, "p-one"), psTo(3, "p-two")))
	require.Equal(t, 3, res.Total)
	require.Len(t, res.Notes, 1)
	require.Contains(t, res.Notes[0], "ops[0]: 1 of p's 3 active memories have no move waiting, and the setup retires p")

	// The memory brought in is assigned as any other, and the split is whole.
	res = e.files(psSplit("p", "p-one", "p-two", "", psTo(1, "p-one"), psTo(2, "p-one"), psTo(3, "p-two")))
	require.Equal(t, 1, res.Total)
	require.Empty(t, res.Notes)
	require.NoError(t, e.g.Dismiss(e.ctx, res.Created[0]))
	res = e.files(psSplit("p", "p-one", "p-two", ""))
	require.Contains(t, res.Notes[0], "1 of p's 3 active memories have no move waiting")
	require.Contains(t, res.Notes[0], "a dismissed move is not raised again")
}

// A project is split once. A second call only adds moves, so it has to be the
// split that stands: a move into any other project would leave its memory in
// one that nothing creates.
func TestProposeOps_ASecondSplitJoinsTheFirstOrIsRefused(t *testing.T) {
	newEnv := func(t *testing.T) (*psEnv, OpsResult) {
		e := newPSEnv(t, []string{"p"}, poMem{1, "a", "p", core.KindGotcha}, poMem{2, "b", "p", core.KindGotcha})
		return e, e.files(psSplit("p", "p-one", "p-two", "p-shared", psTo(1, "p-one")))
	}
	same := psSplit("p", "p-two", "p-one", "p-shared", psTo(2, "p-two"))
	others := map[string]Op{
		"other children":   psSplit("p", "p-red", "p-blue", "p-shared", psTo(2, "p-red")),
		"no shared parent": psSplit("p", "p-one", "p-two", "", psTo(2, "p-two")),
		"swapped roles":    psSplit("p", "p-one", "p-shared", "p-two", psTo(2, "p-one")),
	}

	t.Run("one that waits", func(t *testing.T) {
		e, _ := newEnv(t)
		for name, op := range others {
			t.Run(name, func(t *testing.T) {
				e.refused("ops[0] (split): a split of p into p-one, p-two (shared: p-shared) already waits for review: file this one "+
					"with the same children and shared project, or have that one decided first", op)
			})
		}
		res := e.files(same)
		require.Equal(t, []string{"ops[0]: the split setup of p " + psWaits}, res.Skipped)
		require.Equal(t, 1, res.Total)
		require.Empty(t, res.Notes)
	})

	t.Run("one the caller may not read whole", func(t *testing.T) {
		e, _ := newEnv(t)
		_, err := e.g.ProposeOps(e.ctx, OpsInput{Ops: []Op{others["other children"]},
			MayRead: func(_ context.Context, project string) (bool, error) { return project != "p-two", nil }})
		require.ErrorContains(t, err, "a split of p into other projects already waits for review")
		require.NotContains(t, err.Error(), "p-one")
	})

	t.Run("one that was applied", func(t *testing.T) {
		e, first := newEnv(t)
		e.apply(first.Created...)
		e.refused("ops[0] (split): p was already split into p-one, p-two (shared: p-shared), and a project is split once: move the "+
			"memories still in it with reproject, into any project that exists", others["other children"])
		res := e.files(same)
		require.Equal(t, 1, res.Total, "the rest of its memories may still follow")
		e.apply(res.Created...)
		require.Equal(t, "p-two", e.projectOf(2))
	})

	t.Run("one that was decided against", func(t *testing.T) {
		for name, reject := range map[string]func(*Service, context.Context, string) error{"dismissed": (*Service).Dismiss, "hidden": (*Service).Hide} {
			e, first := newEnv(t)
			require.NoError(t, reject(e.g, e.ctx, first.Created[0]), name)
			for _, op := range []Op{same, others["other children"]} {
				e.refused("ops[0] (split): a split of p was already decided against (dismissed or hidden), so it is not raised again: "+
					"make the projects with project_create and move the memories with reproject, or ask the owner to put that split back", op)
			}
			// Put back, it is the split that stands again.
			require.NoError(t, e.g.Undo(e.ctx, first.Created[0]))
			require.Equal(t, 1, e.files(same).Total)
		}
	})
}

// One project holds one memory of a name, so two operations of one call may
// not write the same one: whichever were applied second could only fail, or
// (a consolidate) fold its sources into the other's memory.
func TestProposeOps_TwoOperationsMayNotWriteOneName(t *testing.T) {
	e := newPSEnv(t, []string{"p", "q", "r"},
		poMem{1, "a", "p", core.KindGotcha}, poMem{2, "b", "p", core.KindGotcha}, poMem{3, "c", "p", core.KindGotcha},
		poMem{4, "d", "p", core.KindGotcha}, poMem{5, "same", "p", core.KindGotcha}, poMem{6, "same", "q", core.KindGotcha},
		poMem{7, "e", "r", core.KindGotcha}, poMem{8, "f", "r", core.KindGotcha})
	e.refused(`ops[1] (consolidate): ops[0] already writes a memory named "unified" in p, and a project holds one memory of a name`,
		psConsolidate("unified", 1, 2), psConsolidate("unified", 3, 4))
	e.refused(`ops[1] (reproject): ops[0] already writes a memory named "same" in r`, psMove(5, "r"), psMove(6, "r"))
	e.refused(`ops[1] (reproject): ops[0] already writes a memory named "same" in r`, psConsolidate("same", 7, 8), psMove(5, "r"))
	e.refused(`ops[1] (split): ops[0] already writes a memory named "same" in r`,
		psMove(6, "r"), psSplit("p", "r", "p-two", "", psTo(5, "r")))

	// The same name in two projects is two memories.
	require.Equal(t, 2, e.files(psConsolidate("unified", 1, 2), psConsolidate("unified", 7, 8)).Total)
}

// A consolidation that waits already has the name it writes: a second one is
// told so, and the first one filed again is still only skipped.
func TestProposeOps_AWaitingConsolidationHoldsItsName(t *testing.T) {
	e := newPSEnv(t, []string{"p", "q"},
		poMem{1, "a", "p", core.KindGotcha}, poMem{2, "b", "p", core.KindGotcha}, poMem{3, "c", "p", core.KindGotcha},
		poMem{4, "d", "p", core.KindGotcha}, poMem{5, "e", "q", core.KindGotcha}, poMem{6, "f", "q", core.KindGotcha})
	first := e.files(psConsolidate("unified", 1, 2))
	e.refused(`ops[0] (consolidate): name "unified" is what another consolidation that waits for review would write in p: `+
		"choose a new name, or have that one decided first", psConsolidate("unified", 3, 4))
	require.Len(t, e.files(psConsolidate("unified", 1, 2)).Skipped, 1)
	require.Equal(t, 1, e.files(psConsolidate("unified", 5, 6)).Total, "another project")

	require.NoError(t, e.g.Dismiss(e.ctx, first.Created[0]))
	require.Equal(t, 1, e.files(psConsolidate("unified", 3, 4)).Total, "a decided one holds no name")
}

// A split retires its source, so the rest of the call writes nothing into it,
// whichever of the two is named first.
func TestProposeOps_NothingIsWrittenIntoAProjectTheCallSplits(t *testing.T) {
	e := newPSEnv(t, []string{"p", "q"}, poMem{1, "a", "p", core.KindGotcha}, poMem{2, "b", "p", core.KindGotcha},
		poMem{3, "z", "q", core.KindGotcha}, poMem{4, "g", "", core.KindGotcha})
	split := psSplit("p", "p-one", "p-two", "")
	const into = "ops[0] splits p, which retires it: write into one of the split's projects instead"
	const first = "ops[0] writes into p, which this split retires: have that decided first, or leave it out of this call"
	for _, op := range []Op{psMove(3, "p"), psConsolidate("unified", 1, 4), psSplit("q", "p", "q-two", "")} {
		e.refused("ops[1] ("+op.Op+"): "+into, split, op)
		e.refused("ops[1] (split): "+first, op, split)
	}
	// A project the split fills is written into by both.
	require.Equal(t, 3, e.files(psSplit("p", "q", "p-two", "", psTo(1, "p-two")), psMove(4, "q")).Total)
}

// A move into a project where another memory holds the name could never be
// applied. A caller that may read the destination is told; for any other the
// refusal would answer a probe for names, so its move is filed like one that
// clashes with nothing, and the apply tells the owner.
func TestProposeOps_AMoveOntoATakenName(t *testing.T) {
	ops := map[string]Op{
		"a move":             psMove(1, "q"),
		"a split assignment": psSplit("p", "q", "p-two", "", psTo(1, "q")),
	}
	blind := func(ops ...Op) OpsInput {
		return OpsInput{Ops: ops, MayRead: func(_ context.Context, project string) (bool, error) { return project != "q", nil }}
	}
	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			e := newPSEnv(t, []string{"p", "q"}, poMem{1, "same", "p", core.KindGotcha}, poMem{2, "same", "q", core.KindGotcha})
			e.refused(`q already has an active memory named "same" (`+poID(2)+`), so p/same could not be moved there: merge the two instead`, op)

			res, err := e.g.ProposeOps(e.ctx, blind(op))
			require.NoError(t, err)
			require.Empty(t, res.Skipped)
			require.Empty(t, res.Notes)
			_, err = e.g.Apply(e.ctx, res.Created[len(res.Created)-1])
			require.ErrorContains(t, err, `target project "q" already has an active memory named "same"`)
			require.Equal(t, "p", e.projectOf(1))
		})
		t.Run(name+", held by an archived memory", func(t *testing.T) {
			e := newPSEnv(t, []string{"p", "q"}, poMem{1, "same", "p", core.KindGotcha}, poMem{2, "same", "q", core.KindGotcha})
			e.apply(e.files(Op{Op: "archive", Target: poID(2)}).Created...)
			e.refused(`the name "same" is still held by a superseded or archived memory in q (`+poID(2)+`), so p/same could not be moved there`, op)
			res, err := e.g.ProposeOps(e.ctx, blind(op))
			require.NoError(t, err)
			_, err = e.g.Apply(e.ctx, res.Created[len(res.Created)-1])
			require.ErrorIs(t, err, files.ErrPathOccupied)
		})
	}

	// A question the caller's fence could not answer fails the call.
	e := newPSEnv(t, []string{"p", "q"}, poMem{1, "same", "p", core.KindGotcha}, poMem{2, "same", "q", core.KindGotcha})
	_, err := e.g.ProposeOps(e.ctx, OpsInput{Ops: []Op{psMove(1, "q")},
		MayRead: func(context.Context, string) (bool, error) { return false, context.DeadlineExceeded }})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	var refusal *OpsRefusal
	require.NotErrorAs(t, err, &refusal)
}

// A split whose projects could not be linked as it says is refused when it is
// filed, and again when it is applied if the world moved in between: then
// before its first write, because a setup cannot be undone. The second half
// files first and makes the world afterwards.
func TestSplit_RefusesProjectsItCouldNotLink(t *testing.T) {
	parent := func(child, of string) func(*psEnv) {
		return func(e *psEnv) {
			for _, slug := range []string{child, of} {
				_, err := store.EnsureProject(e.ctx, e.db, slug, slug)
				require.NoError(e.t, err)
			}
			require.NoError(e.t, store.SetProjectParent(e.ctx, e.db, child, of, time.Now().UTC()))
		}
	}
	for _, tc := range []struct {
		name  string
		world func(*psEnv)
		split Op
		want  string
		made  []string // of the split's projects, what the world already holds
	}{
		{"a retired target", func(e *psEnv) {
			_, err := store.EnsureProject(e.ctx, e.db, "p-one", "p-one")
			require.NoError(e.t, err)
			require.NoError(e.t, store.RetireProject(e.ctx, e.db, "p-one", time.Now().UTC()))
		}, psSplit("p", "p-one", "p-two", ""), "split target p-one is retired (an earlier split emptied it): choose another slug", []string{"p-one"}},
		{"a shared project under one of the children", parent("par", "p-one"), psSplit("p", "p-one", "p-two", "par"),
			"shared project par already sits under p-one, so it cannot become its parent", []string{"p-one", "par"}},
		{"a shared project two levels under one", func(e *psEnv) { parent("par", "mid")(e); parent("mid", "p-one")(e) },
			psSplit("p", "p-one", "p-two", "par"), "shared project par already sits under p-one", []string{"p-one", "par"}},
		{"a child with a parent of its own", parent("p-one", "other"), psSplit("p", "p-one", "p-two", "par"),
			"split target p-one already has a parent project, and the split would put it under par instead", []string{"p-one"}},
		{"a shared project named as a fenced family", func(e *psEnv) {
			storetest.FenceFamily(e.t, e.db, "mobile", core.IsolationConfidential, map[string]core.Isolation{"m-app": core.IsolationOpen})
		}, psSplit("p", "p-one", "p-two", "mobile"), "a fenced family is named mobile, the name the split's projects would be linked under: " +
			"choose another slug for the shared project", nil},
		{"a source whose family name is a fenced one's", func(e *psEnv) {
			storetest.FenceFamily(e.t, e.db, "p-split", core.IsolationConfidential, map[string]core.Isolation{"m-app": core.IsolationOpen})
		}, psSplit("p", "p-one", "p-two", ""), "a fenced family is named p-split, the name the split's projects would be linked under: " +
			"give the split a shared project", nil},
		{"a target fenced", func(e *psEnv) {
			_, err := store.EnsureProject(e.ctx, e.db, "p-two", "p-two")
			require.NoError(e.t, err)
			require.NoError(e.t, store.SetProjectIsolation(e.ctx, e.db, "p-two", core.IsolationConfidential))
		}, psSplit("p", "p-one", "p-two", ""), "split target p-two is fenced", []string{"p-two"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPSEnv(t, []string{"p"}, poMem{1, "a", "p", core.KindGotcha})
			tc.world(e)
			e.refused("ops[0] (split): ", tc.split)
			e.refused(tc.want, tc.split)

			e = newPSEnv(t, []string{"p"}, poMem{1, "a", "p", core.KindGotcha})
			id := e.files(tc.split).Created[0]
			tc.world(e)
			_, err := e.g.Apply(e.ctx, id)
			require.ErrorContains(t, err, tc.want)
			for _, slug := range []string{"p-one", "p-two", "par", "mobile"} {
				_, found := e.project(slug)
				require.Equal(t, slices.Contains(tc.made, slug), found, "%s: nothing was made", slug)
			}
			p, _ := e.project("p")
			require.False(t, p.Retired(), "and the source was not retired")
			require.Len(t, e.pending(), 1, "the proposal still waits")
		})
	}
}

// A setup whose apply was cut short finds its own projects and links there,
// and finishes: none of what the checks refuse is what it made itself.
func TestApplySplit_FinishesAPartialApply(t *testing.T) {
	e := newPSEnv(t, []string{"p"}, poMem{1, "a", "p", core.KindGotcha})
	id := e.files(psSplit("p", "p-one", "p-two", "par", psTo(1, "p-one"))).Created[0]
	for _, slug := range []string{"p-one", "p-two", "par"} {
		_, err := store.EnsureProject(e.ctx, e.db, slug, slug)
		require.NoError(t, err)
	}
	_, err := store.AddFamilyMembers(e.ctx, e.db, "par", []string{"p-one", "p-two", "par"})
	require.NoError(t, err)
	require.NoError(t, store.SetProjectParent(e.ctx, e.db, "p-one", "par", time.Now().UTC()))
	e.apply(id)
	two, _ := e.project("p-two")
	require.Equal(t, "par", two.ParentSlug)
	p, _ := e.project("p")
	require.True(t, p.Retired())
}

// The same call from several connections at once (a client's retry beside its
// first try) files each proposal once.
func TestProposeOps_ConcurrentCallsFileEachProposalOnce(t *testing.T) {
	e := newPSEnv(t, []string{"p", "q"}, poMem{1, "a", "p", core.KindGotcha}, poMem{2, "b", "p", core.KindGotcha},
		poMem{3, "c", "p", core.KindGotcha})
	const calls = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	totals, errs := make([]int, calls), make([]error, calls)
	for i := range calls {
		wg.Go(func() {
			<-start
			res, err := e.g.ProposeOps(e.ctx, OpsInput{Ops: []Op{{Op: "archive", Target: poID(1)}, psMove(2, "q"),
				{Op: "rekind", Target: poID(3), Kind: "convention"}}})
			totals[i], errs[i] = res.Total, err
		})
	}
	close(start)
	wg.Wait()
	filed := 0
	for i := range calls {
		require.NoError(t, errs[i])
		filed += totals[i]
	}
	require.Equal(t, 3, filed)
	require.Len(t, poProposals(t, e.ctx, e.db), 3, "one proposal per key")
}

// A pass reads what exists when it begins. What a caller files while it runs
// is not filed a second time by the pass.
func TestCreateProposal_SkipsWhatWasFiledSinceThePassBegan(t *testing.T) {
	e := newPSEnv(t, []string{"p"}, poMem{1, "a", "p", core.KindGotcha})
	seen, err := loadSeen(e.ctx, e.db)
	require.NoError(t, err)
	filed := e.files(Op{Op: "archive", Target: poID(1)})
	key := e.pending()[0].Payload["key"].(string)
	require.False(t, seen.blocked(key), "the pass has not seen it")

	id, err := e.g.createProposal(e.ctx, store.ProposalArchive, key, map[string]any{"id": poID(1), "name": "a", "project": "p"}, seen)
	require.NoError(t, err)
	require.Empty(t, id)
	require.Len(t, e.pending(), 1)
	require.True(t, seen.blocked(key), "and asks no more")

	// A dismissed one is not in the way: whether its evidence recurred is the
	// pass's own judgment, made before it gets here.
	require.NoError(t, e.g.Dismiss(e.ctx, filed.Created[0]))
	id, err = e.g.createProposal(e.ctx, store.ProposalArchive, key, map[string]any{"id": poID(1), "name": "a", "project": "p"}, seen)
	require.NoError(t, err)
	require.NotEmpty(t, id)
}
