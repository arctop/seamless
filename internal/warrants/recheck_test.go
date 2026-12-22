package warrants

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
)

// precheck is the executor posting flags on warrant id.
func (r *rig) precheck(id string, flags ...string) {
	r.t.Helper()
	_, err := r.svc.Receipt(r.as(rigExecAcct), Receipt{ID: id, Precheck: true, Flags: flags})
	require.NoError(r.t, err)
}

// marked is the re-check mark account's list shows on warrant id, nil for
// none.
func (r *rig) marked(account, id string) *time.Time {
	r.t.Helper()
	views, err := r.svc.List(r.as(account), ListRequest{})
	require.NoError(r.t, err)
	for _, v := range views {
		if v.Warrant.ID == id {
			return v.RecheckAskedAt
		}
	}
	require.Fail(r.t, "the list has no such warrant", id)
	return nil
}

// ask is a page asking for a re-check of ids; every one must be asked.
func (r *rig) ask(ids ...string) time.Time {
	r.t.Helper()
	ws := make([]store.Warrant, len(ids))
	for i, id := range ids {
		ws[i] = r.warrant(id)
	}
	at, asked, err := r.svc.AskRecheck(r.ctx, ws)
	require.NoError(r.t, err)
	require.Equal(r.t, len(ids), asked)
	return at
}

// A page's ask marks the warrant for its executor alone, and only prechecks
// posted after a list handed it the mark answer it: ones posted before may
// describe a look taken before the page opened. The answer takes the mark
// down, whether or not the flags changed.
func TestRecheck_AnsweredByPrechecksAfterTheMark(t *testing.T) {
	r := newRig(t)
	res := r.request(r.mergeChange())
	r.precheck(res.ID, "ci_status:green")
	require.Nil(t, r.marked(rigExecAcct, res.ID), "nothing asked")

	r.clock.advance(time.Minute)
	at := r.ask(res.ID)
	_, ok := r.svc.Rechecked(res.ID, at)
	require.False(t, ok)
	require.Nil(t, r.marked(rigDispatcher, res.ID), "its requester is not told that the page is open")

	r.clock.advance(time.Second)
	r.precheck(res.ID, "ci_status:green")
	_, ok = r.svc.Rechecked(res.ID, at)
	require.False(t, ok, "the executor had not been handed the ask")

	mark := r.marked(rigExecAcct, res.ID)
	require.NotNil(t, mark)
	require.True(t, mark.Equal(at))
	require.NotNil(t, r.marked(rigExecAcct, res.ID), "it stays until it is answered")

	r.clock.advance(2 * time.Second)
	r.precheck(res.ID, "ci_status:green")
	answered, ok := r.svc.Rechecked(res.ID, at)
	require.True(t, ok)
	require.True(t, answered.Equal(r.clock.Now()))
	require.Nil(t, r.marked(rigExecAcct, res.ID))
	_, ok = r.svc.Rechecked(res.ID, time.Time{})
	require.False(t, ok, "no instant names no ask")
}

// A second page's ask, made once the first was handed over, waits for an
// answer of its own; and an answer a moment old answers a new ask at once.
func TestRecheck_EachAskWaitsForALookOfItsOwn(t *testing.T) {
	r := newRig(t)
	res := r.request(r.mergeChange())
	r.precheck(res.ID, "ci_status:green")

	first := r.ask(res.ID)
	require.NotNil(t, r.marked(rigExecAcct, res.ID))
	second := r.ask(res.ID)
	require.True(t, second.After(first), "each ask has an instant of its own, the clock standing still")
	r.precheck(res.ID, "head_moved")
	_, ok := r.svc.Rechecked(res.ID, first)
	require.True(t, ok)
	_, ok = r.svc.Rechecked(res.ID, second)
	require.False(t, ok, "the look may have been taken before the second page opened")
	require.NotNil(t, r.marked(rigExecAcct, res.ID))
	r.precheck(res.ID, "head_moved")
	answered, ok := r.svc.Rechecked(res.ID, second)
	require.True(t, ok)

	r.clock.advance(RecheckFresh)
	third := r.ask(res.ID)
	require.Nil(t, r.marked(rigExecAcct, res.ID), "a page loaded again at once asks nothing")
	got, ok := r.svc.Rechecked(res.ID, third)
	require.True(t, ok)
	require.True(t, got.Equal(answered), "and is told how old the answer is")

	r.clock.advance(time.Second)
	fourth := r.ask(res.ID)
	_, ok = r.svc.Rechecked(res.ID, fourth)
	require.False(t, ok)
	require.NotNil(t, r.marked(rigExecAcct, res.ID))
}

// An ask nobody answers lapses: no page waits for it any longer, so its
// executor stops being asked, and nothing of it is kept.
func TestRecheck_Lapses(t *testing.T) {
	r := newRig(t)
	res := r.request(r.mergeChange())
	r.precheck(res.ID)
	at := r.ask(res.ID)
	r.clock.advance(RecheckLapse)
	require.NotNil(t, r.marked(rigExecAcct, res.ID))
	r.clock.advance(time.Second)
	require.Nil(t, r.marked(rigExecAcct, res.ID))
	_, ok := r.svc.Rechecked(res.ID, at)
	require.False(t, ok)

	other := r.request(r.mergeChange())
	r.ask(other.ID)
	require.Len(t, r.svc.rechecks.by, 1, "the lapsed ask is dropped")
}

// A check the config calls slow is asked for longer, so an answer that takes
// it a few minutes still reaches the page that waits; every other ask lapses as
// before.
func TestRecheck_ASlowCheckIsAskedForLonger(t *testing.T) {
	r := newRig(t, func(w *config.Warrants) {
		w.SlowPrechecks = map[string]config.Duration{rigCatalog + "/merge_change": config.Duration(time.Minute)}
	})
	res := r.request(r.mergeChange())
	r.precheck(res.ID)
	slow, lapse := r.svc.RecheckPace(r.warrant(res.ID))
	require.Equal(t, time.Minute, slow)
	require.Equal(t, 3*time.Minute, lapse)
	at := r.ask(res.ID)
	r.clock.advance(3 * time.Minute)
	require.NotNil(t, r.marked(rigExecAcct, res.ID))
	r.precheck(res.ID)
	_, ok := r.svc.Rechecked(res.ID, at)
	require.True(t, ok)

	r.clock.advance(RecheckFresh + time.Second)
	r.ask(res.ID)
	r.clock.advance(3*time.Minute + time.Second)
	require.Nil(t, r.marked(rigExecAcct, res.ID))

	slow, lapse = r.svc.RecheckPace(store.Warrant{Catalog: rigCatalog, Action: "create_change"})
	require.Zero(t, slow)
	require.Equal(t, RecheckLapse, lapse)
}

// Who is asked: an executor that posts prechecks, about an action warrant it
// sees before a signature, which waits for one. Nobody else is waited for.
func TestRecheck_OnlyWhereAnExecutorPrechecks(t *testing.T) {
	r := newRig(t, func(w *config.Warrants) { w.Executors[0].ClearedFor = []string{} })
	seen := r.request(r.mergeChange())
	none := func(id, why string) {
		t.Helper()
		at, asked, err := r.svc.AskRecheck(r.ctx, []store.Warrant{r.warrant(id)})
		require.NoError(t, err)
		require.Zero(t, asked, why)
		require.True(t, at.IsZero(), why)
	}
	none(seen.ID, "its executor has never posted a precheck")
	r.precheck(seen.ID)
	r.ask(seen.ID)

	automatic := r.request(r.createChange("x"))
	none(automatic.ID, "it waits for no signature")
	fenced := r.mergeChange()
	fenced.SessionID = r.fenced
	none(r.request(fenced).ID, "its executor does not see it before a signature")
	_, err := r.svc.Decline(r.ctx, seen.ID, "console")
	require.NoError(t, err)
	none(seen.ID, "it was declined")
	late := r.request(r.mergeChange())
	r.clock.advance(48 * time.Hour)
	none(late.ID, "it expired")
}
