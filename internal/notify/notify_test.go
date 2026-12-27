package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// wkKind is one kind's life: begin makes a thing that waits and returns its
// id, settle ends the wait, and again makes it wait again under the same id.
// A kind whose settled thing never waits again has no again: the next one is
// another thing.
type wkKind struct {
	begin  func(r *wkRig) string
	settle func(r *wkRig, id string)
	again  func(r *wkRig, id string)
}

func wkKinds() map[string]wkKind {
	const lease = 10 * time.Second
	present := func(r *wkRig, id string) { r.planStatus(id, plans.StatusPresented, core.EventPlanPresented) }
	return map[string]wkKind{
		needs.Gates: {
			begin:  func(r *wkRig) string { return r.ownerGate(wkOps) },
			settle: (*wkRig).clear,
			again:  func(r *wkRig, id string) { r.gate(id, ownerneeds.Owner, "decide again") },
		},
		needs.Lapsed: {
			begin: func(r *wkRig) string {
				id := r.task(core.Task{})
				r.claim(id, lease)
				r.pass(lease)
				return id
			},
			settle: func(r *wkRig, id string) { r.claim(id, lease) },
			again:  func(r *wkRig, _ string) { r.pass(lease) },
		},
		needs.Unclaimed: {
			begin: func(r *wkRig) string {
				id := r.task(core.Task{})
				r.status(id, core.TaskInProgress)
				return id
			},
			settle: func(r *wkRig, id string) { r.status(id, core.TaskOpen) },
			again:  func(r *wkRig, id string) { r.status(id, core.TaskInProgress) },
		},
		needs.Proposed: {
			begin: func(r *wkRig) string {
				return r.task(core.Task{Account: "_example_agent", Approval: core.TaskApproval{State: core.TaskApprovalProposed}})
			},
			settle: func(r *wkRig, id string) {
				task, err := store.TaskByID(r.t.Context(), r.db, id)
				require.NoError(r.t, err)
				hash, err := store.TaskContentHash(task)
				require.NoError(r.t, err)
				_, err = store.ApproveTasks(store.AsOwnerConsole(r.t.Context()), r.db, []string{id},
					store.TaskApprovalDecision{Hashes: map[string]string{id: hash}}, time.Now().UTC())
				require.NoError(r.t, err)
				r.event(core.EventTaskApproved, wkOps, id, nil)
			},
			again: func(r *wkRig, id string) {
				title := "a step, changed after it was approved"
				r.update(id, store.TaskPatch{Title: &title}, "")
			},
		},
		needs.Plans: {
			begin: func(r *wkRig) string {
				id := r.plan(wkOps, plans.StatusDraft)
				present(r, id)
				return id
			},
			settle: func(r *wkRig, id string) { r.planStatus(id, plans.StatusDraft, core.EventPlanCaptured) },
			again:  present,
		},
		needs.Access: {
			begin: func(r *wkRig) string { return wkAccess(r, wkLocked) },
			settle: func(r *wkRig, id string) {
				require.NoError(r.t, store.DenyAccess(r.t.Context(), r.db, id, "", time.Now().UTC()))
				r.event(core.EventAccessDenied, wkLocked, id, nil)
			},
		},
		needs.Held: {
			begin: func(r *wkRig) string {
				id := r.id()
				require.NoError(r.t, store.InsertHeldWrite(r.t.Context(), r.db, store.HeldWrite{ID: id, Op: store.HeldOpWrite,
					Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: r.id(), Project: wkOps, Name: "held-rule",
					MemoryKind: core.KindConstraint, Reasons: []string{string(screening.ReasonRestrictedAccount)}, Content: "a held body"}))
				r.event(core.EventMemoryHeld, wkOps, r.id(), map[string]any{"hold": id})
				return id
			},
			settle: func(r *wkRig, id string) {
				require.NoError(r.t, store.ResolveHeldWrite(r.t.Context(), r.db, id, store.HeldStatusDiscarded, time.Now().UTC()))
				r.event(core.EventMemoryDiscarded, wkOps, r.id(), map[string]any{"hold": id})
			},
		},
		needs.Locks: {
			begin: func(r *wkRig) string {
				r.n++
				aliases, err := store.RepoLockAliasesFor(store.CWDIdentity{Host: "example-laptop", RepoRoot: fmt.Sprintf("/work/%d", r.n),
					Origin: fmt.Sprintf("git@github.com:example/app%d.git", r.n)}, "")
				require.NoError(r.t, err)
				d, err := store.DeclareRepoLock(r.t.Context(), r.db, store.RepoLockDeclaration{Name: "main", Aliases: aliases,
					Projects: []string{wkOps}, State: core.RepoLockRequested, CreatedBy: "test", Account: "_example_agent"}, time.Now().UTC())
				require.NoError(r.t, err)
				r.event(core.EventRepoLockChanged, "", d.Lock.ID, nil)
				return d.Lock.ID
			},
			settle: func(r *wkRig, id string) {
				_, err := store.ApproveRepoLock(r.t.Context(), r.db, id, time.Now().UTC())
				require.NoError(r.t, err)
				r.event(core.EventRepoLockChanged, "", id, nil)
			},
		},
		needs.Warrants: {
			begin: func(r *wkRig) string {
				id, now := r.id(), time.Now().UTC()
				require.NoError(r.t, store.InsertWarrant(r.t.Context(), r.db, store.Warrant{ID: id, Hash: wkSum(id), Canonical: []byte(`{"id":"` + id + `"}`),
					Kind: "action", Catalog: "example-deploy", Action: "deploy", Executor: "example-deploy", CatalogHash: "c0",
					Tier: store.WarrantTierSigned, State: store.WarrantRequested, Project: wkOps, RequesterAccount: "_example_agent",
					RequesterSession: "01SESSION", CreatedAt: now, ExpiresAt: now.Add(time.Hour)},
					store.WarrantActor{Kind: store.WarrantByRequester, ID: "_example_agent"}))
				r.event(core.EventWarrantRequested, wkOps, id, nil)
				return id
			},
			settle: func(r *wkRig, id string) {
				_, err := store.TransitionWarrant(r.t.Context(), r.db, id, []string{store.WarrantRequested}, store.WarrantDeclined,
					store.WarrantActor{Kind: store.WarrantByOwner, ID: "console"}, "", time.Now().UTC())
				require.NoError(r.t, err)
				r.event(core.EventWarrantDeclined, wkOps, id, nil)
			},
		},
		needs.Conversation: {
			begin: func(r *wkRig) string {
				now := time.Now().UTC()
				r.n++
				sess := core.Session{ID: r.id(), Name: fmt.Sprintf("cc/hub-%d", r.n), ProjectSlug: wkOps, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
				require.NoError(r.t, store.CreateSession(r.t.Context(), r.db, sess))
				c, _, err := store.RequestBoardConversation(r.t.Context(), r.db, store.BoardConversationRequest{Project: wkLocked,
					Reason: "compare notes", Duration: "1h", Requester: store.BoardConversationParty{Session: sess.ID, Home: wkOps},
					TTL: 10 * time.Minute}, now)
				require.NoError(r.t, err)
				r.event(core.EventBoardConversationRequested, wkOps, c.ID, nil)
				return c.ID
			},
			settle: func(r *wkRig, id string) {
				_, err := store.DenyBoardConversation(r.t.Context(), r.db, id, "owner", time.Now().UTC())
				require.NoError(r.t, err)
				r.event(core.EventBoardConversationClosed, wkOps, id, nil)
			},
		},
		needs.Device: {
			begin: func(r *wkRig) string {
				now := time.Now().UTC()
				r.n++
				name := fmt.Sprintf("example-laptop-%d", r.n)
				code, _, err := store.MintPairingCode(r.t.Context(), r.db, store.DeviceByConsole, now)
				require.NoError(r.t, err)
				d, err := store.PairDevice(r.t.Context(), r.db, code, store.NewDevice{Kind: store.DeviceRelayKind, Name: name,
					Fingerprint: store.ApproverKeyFingerprint([]byte(name)), PublicKey: []byte(name), KeyHash: wkSum("pub:" + name),
					SecretHash: wkSum("secret:" + name), OwnerUID: 501, Pending: true}, now)
				require.NoError(r.t, err)
				r.event(core.EventDevicePending, "", d.ID, nil)
				return d.ID
			},
			settle: func(r *wkRig, id string) {
				_, err := store.RevokeDevice(r.t.Context(), r.db, id, store.DeviceByConsole, time.Now().UTC())
				require.NoError(r.t, err)
				r.event(core.EventDeviceRevoked, "", id, nil)
			},
		},
	}
}

func wkAccess(r *wkRig, project string) string {
	r.t.Helper()
	r.n++
	a, err := store.CreateAccessApproval(r.t.Context(), r.db, store.AccessRequest{Project: project, Kind: store.AccessKinds[0],
		Lease: time.Hour, TTL: 15 * time.Minute, ProcessKey: fmt.Sprintf("501:1:%d", r.n), PeerUID: 501, PeerPID: 41}, time.Now().UTC())
	require.NoError(r.t, err)
	r.event(core.EventAccessRequested, project, a.ID, nil)
	return a.ID
}

// What signals is what the count counts, every kind once: the desktop's title,
// icon and toasts are held to the same list (internal/console's
// TestAttention_EveryKindHasItsWordsAndItsScreen).
//
// Each kind signals as it begins to wait and never again while it waits,
// whatever else happens; settled, it says nothing; and it signals once more
// when it waits again. burst runs the settling and the new wait into one look,
// which then never sees the item gone.
func TestSignals_EveryBlockingKindOncePerWait(t *testing.T) {
	kinds := wkKinds()
	var named []string
	for kind := range kinds {
		named = append(named, kind)
	}
	require.ElementsMatch(t, ownerneeds.Kinds, named, "a kind that waits on the owner has its row here")

	for kind, k := range kinds {
		for _, burst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/burst=%v", kind, burst), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := wkNew(t)
					f, cursor := r.follow()
					require.Equal(t, Beginning, cursor, "nothing waits yet")

					thing := k.begin(r)
					before := time.Now()
					r.settle()
					first := r.after(f, cursor)
					require.Len(t, first, 1)
					require.Equal(t, kind, first[0].Kind)
					require.WithinDuration(t, before, first[0].Time, 2*lookDelay)
					want := needs.ItemID(kind, thing)
					if kind == needs.Conversation {
						want = "" // it stands between two projects
					}
					require.Equal(t, want, first[0].Item)

					// It only waits on: any event makes a look, none a signal.
					for range 3 {
						r.event(core.EventNoteWritten, wkOps, r.id(), nil)
						r.settle()
					}
					require.Empty(t, r.after(f, first[0].ID))

					k.settle(r, thing)
					if !burst {
						r.settle()
						require.Empty(t, r.after(f, first[0].ID), "settled is no signal")
					}
					if k.again != nil {
						k.again(r, thing)
					} else {
						want = strings.Replace(want, thing, k.begin(r), 1)
					}
					r.settle()
					second := r.after(f, first[0].ID)
					require.Equal(t, []string{want}, wkItems(second), "it waits again")
					require.NotEqual(t, first[0].ID, second[0].ID)
					require.Equal(t, append(first, second...), r.after(f, Beginning))
				})
			})
		}
	}
}

// Mishaps and gardener proposals are reviews: nobody waits, nothing signals.
func TestSignals_ReviewsDoNotSignal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		f, cursor := r.follow()
		r.event(core.EventAgentMishap, wkOps, "", map[string]any{"description": "other: a test mishap"})
		_, err := r.db.ExecContext(t.Context(), `INSERT INTO gardener_proposals (id, kind, payload, status, created_at)
			VALUES (?, 'archive', '{}', 'pending', ?)`, r.id(), core.FormatTime(time.Now()))
		require.NoError(t, err)
		r.event(core.EventGardenerAction, wkOps, "", nil)
		r.settle()
		require.Empty(t, r.after(f, cursor))
		for _, kind := range needs.Kinds {
			require.Equal(t, kind != needs.Mishaps && kind != needs.Proposals, needs.Blocks(kind), kind)
		}
	})
}

// A gate that is reworded while it waits, or passed to a reviewer and back
// before a look, waited before and waits now. One passed to a reviewer and
// brought back after a look waits again.
func TestSignals_AChangeWhileItWaitsIsNoSignal(t *testing.T) {
	hash := func(r *wkRig) string {
		list := needs.Reader{DB: r.db, Now: time.Now()}.List(r.t.Context(), needs.Sources{Sources: wkAll})
		require.Len(r.t, list.Items, 1)
		return list.Items[0].Hash
	}
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		f, cursor := r.follow()
		id := r.ownerGate(wkOps)
		r.settle()
		first := r.after(f, cursor)
		require.Len(t, first, 1)

		before := hash(r)
		r.gate(id, ownerneeds.Owner, "decide something else")
		r.settle()
		require.NotEqual(t, before, hash(r), "the item changed")
		require.Empty(t, r.after(f, first[0].ID))

		r.gate(id, "reviewer:dana", "read it")
		r.gate(id, ownerneeds.Owner, "decide")
		r.settle()
		require.Empty(t, r.after(f, first[0].ID))

		r.gate(id, "reviewer:dana", "read it")
		r.settle()
		r.gate(id, ownerneeds.Owner, "decide")
		r.settle()
		require.Equal(t, []string{needs.ItemID(needs.Gates, id)}, wkItems(r.after(f, first[0].ID)))
	})
}

// An item can come into the list with a time before the consumer's cursor: a
// gate moved from a reviewer to the owner carries the time its task was made.
// It signals all the same, which a cursor in the items' own order would miss.
func TestSignals_AnItemOlderThanTheCursorSignals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		f, cursor := r.follow()
		old := r.task(core.Task{Gate: core.TaskGate{Who: "reviewer:dana", What: "read it"}})
		r.pass(time.Hour)
		r.ownerGate(wkOps)
		r.settle()
		first := r.after(f, cursor)
		require.Len(t, first, 1)

		r.gate(old, ownerneeds.Owner, "decide")
		r.settle()
		list := needs.Reader{DB: r.db, Now: time.Now()}.List(t.Context(), needs.Sources{Sources: wkAll})
		it, ok := list.Item(needs.ItemID(needs.Gates, old))
		require.True(t, ok)
		require.True(t, it.Since.Before(first[0].Time.Add(-time.Minute)), "its own time is behind the cursor")
		require.Equal(t, []string{it.ID}, wkItems(r.after(f, first[0].ID)))
	})
}

// A claim that lapses has no event. It signals as the lease ends, with nothing
// recorded in between, and each lease ends for itself.
func TestSignals_ALapseSignalsAtItsTimeWithoutAnEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		f, cursor := r.follow()
		a, b := r.task(core.Task{}), r.task(core.Task{})
		start := time.Now()
		r.claim(b, 3*time.Hour)
		r.claim(a, time.Hour)
		r.settle()
		require.Empty(t, r.after(f, cursor))
		events := func() (n int) {
			require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM events WHERE kind NOT LIKE 'need.%'`).Scan(&n))
			return n
		}
		recorded := events()

		<-f.More()                                   // the token it opened with
		r.pass(time.Until(start.Add(time.Hour)) - 1) // a moment before the lease ends
		require.Empty(t, f.More())
		require.Empty(t, r.after(f, cursor))

		<-f.More()
		sigs := r.after(f, cursor)
		require.Equal(t, []string{needs.ItemID(needs.Lapsed, a)}, wkItems(sigs))
		require.WithinDuration(t, start.Add(time.Hour), sigs[0].Time, lookDelay)

		<-f.More()
		sigs = r.after(f, sigs[0].ID)
		require.Equal(t, []string{needs.ItemID(needs.Lapsed, b)}, wkItems(sigs))
		require.WithinDuration(t, start.Add(3*time.Hour), sigs[0].Time, lookDelay)
		require.Equal(t, recorded, events(), "no event said so")
	})
}

// wkSequence makes n signals, settling some on the way, and returns them.
func wkSequence(r *wkRig, f *Follower, cursor string, n int) []Signal {
	r.t.Helper()
	for i := range n {
		id := r.ownerGate(wkOps)
		r.settle()
		if i%3 == 1 {
			r.clear(id)
			r.settle()
		}
	}
	all := r.after(f, cursor)
	require.Len(r.t, all, n)
	return all
}

// Whichever signal a consumer saw last, it is answered exactly the rest, in
// one page or in many, by the daemon it asked before or by the next one.
func TestAfter_EveryPositionGetsExactlyTheRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		f, start := r.follow()
		all := wkSequence(r, f, start, 7)
		check := func(f *Follower) {
			for i := range len(all) + 1 {
				cursor := start
				if i > 0 {
					cursor = all[i-1].ID
				}
				require.ElementsMatch(t, all[i:], r.after(f, cursor))
				for _, page := range []int{1, 2, 5} {
					got, at := []Signal{}, cursor
					for {
						sigs, err := f.After(t.Context(), at, page)
						require.NoError(t, err)
						require.LessOrEqual(t, len(sigs), page)
						if len(sigs) == 0 {
							break
						}
						require.LessOrEqual(t, len(got), len(all), "it goes on past the end")
						got, at = append(got, sigs...), sigs[len(sigs)-1].ID
					}
					require.Equal(t, append([]Signal{}, all[i:]...), got, "from %d, %d at a time", i, page)
				}
			}
		}
		check(f)
		f.Close()
		r.restart()
		f, _ = r.follow()
		r.settle()
		check(f)
	})
}

// A restart between two signals repeats none and skips none, whether the
// second wait began before the daemon stopped (its look never made), while it
// was down (a lease that ran out), or after it came back; and an item that was
// settled and waits again across the gap signals again.
func TestSignals_ARestartBetweenTwoSignals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		f, cursor := r.follow()
		standing, settled, leased := r.ownerGate(wkOps), r.ownerGate(wkOps), r.task(core.Task{})
		r.claim(leased, time.Minute)
		r.settle()
		before := r.after(f, cursor)
		require.Len(t, before, 2)
		last := before[1].ID

		late := r.ownerGate(wkOps) // the watch stops before it looks
		r.clear(settled)
		r.gate(settled, ownerneeds.Owner, "decide again")
		r.restart()
		for range f.More() { // a consumer of the stopped daemon is told: it is closed
		}
		r.pass(time.Hour)
		began, _ := r.needRows()
		require.Equal(t, 2, began, "nothing follows yet, nothing is recorded")

		f, _ = r.follow()
		after := r.ownerGate(wkOps)
		r.settle()
		require.ElementsMatch(t, []string{needs.ItemID(needs.Gates, late), needs.ItemID(needs.Gates, settled),
			needs.ItemID(needs.Lapsed, leased), needs.ItemID(needs.Gates, after)}, wkItems(r.after(f, last)))
		require.NotContains(t, wkItems(r.after(f, last)), needs.ItemID(needs.Gates, standing))

		// Three more restarts with nothing new say nothing new.
		last = r.after(f, last)[3].ID
		for range 3 {
			f.Close()
			r.restart()
			f, _ = r.follow()
			r.settle()
			require.Empty(t, r.after(f, last))
		}
	})
}

// Two consumers read one sequence at their own pace, and one leaving stops
// nothing for the other; the last one leaving stops the watch.
func TestFollow_TwoConsumersAtTheirOwnCursors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		a, start := r.follow()
		all := wkSequence(r, a, start, 2)

		b, joined := r.follow()
		require.Equal(t, all[1].ID, joined, "one that joins now starts at now")
		third := r.ownerGate(wkOps)
		r.settle()
		want := needs.ItemID(needs.Gates, third)
		require.Equal(t, []string{want}, wkItems(r.after(b, joined)))
		require.Equal(t, []string{all[1].Item, want}, wkItems(r.after(a, all[0].ID)))

		a.Close()
		a.Close()
		fourth := r.ownerGate(wkOps)
		r.settle()
		require.Equal(t, []string{want, needs.ItemID(needs.Gates, fourth)}, wkItems(r.after(b, joined)))

		b.Close()
		r.w.Wait()
		r.log.take()
		r.ownerGate(wkOps)
		r.pass(time.Hour)
		require.Empty(t, r.log.take(), "nobody follows, nothing is read")
	})
}

// A look costs the same whatever waits, a burst makes one, and nothing is read
// while nothing happens.
func TestWatch_WhatItCosts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		goroutines := func() int { return strings.Count(wkStacks(), "notify.(*Watch)") }
		r.ownerGate(wkOps)
		r.pass(time.Hour)
		require.Empty(t, r.log.take(), "nothing follows: no statement")
		require.Zero(t, goroutines(), "nor a goroutine")
		began, ended := r.needRows()
		require.Zero(t, began+ended, "nor a row")

		r.follow()
		r.settle()
		r.log.take()
		r.pass(24 * time.Hour)
		require.Empty(t, r.log.take(), "an idle daemon reads nothing")

		r.event(core.EventNoteWritten, wkOps, r.id(), nil)
		r.settle()
		one := r.log.take()
		require.NotEmpty(t, one)
		lists := 0
		for _, q := range one {
			if strings.Contains(q, "FROM access_approvals") {
				lists++
			}
		}
		require.Equal(t, 1, lists)

		for range 200 {
			r.event(core.EventNoteWritten, wkOps, r.id(), nil)
		}
		r.settle()
		require.Len(t, r.log.take(), len(one), "200 events, one look")

		for range 40 {
			r.ownerGate(wkOps)
		}
		r.settle()
		r.log.take()
		r.event(core.EventNoteWritten, wkOps, r.id(), nil)
		r.settle()
		require.Len(t, r.log.take(), len(one), "41 gates wait: no statement more")

		for _, kind := range cannotBegin {
			r.event(kind, wkOps, r.id(), nil)
		}
		r.pass(time.Hour)
		require.Empty(t, r.log.take(), "a read and a transport row are no reason to look")
	})
}

// The live fan-out drops an event for a full channel. A watch kept from
// listening while hundreds are recorded, by a look whose list was read before
// them, still sees what they brought.
func TestWatch_AFullChannelLosesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		f, cursor := r.follow()
		ch, unsubscribe := r.rec.Subscribe()
		defer unsubscribe()

		// A look that has read the list and stands still there.
		hold := make(chan struct{})
		r.log.before("t.gate_who, t.gate_cleared_at", func() { <-hold })
		r.event(core.EventNoteWritten, wkOps, r.id(), nil)
		r.settle()
		for range 300 {
			r.event(core.EventToolCall, wkOps, "", nil)
		}
		id := r.ownerGate(wkOps)
		for range 300 {
			r.event(core.EventToolCall, wkOps, "", nil)
		}
		for len(ch) > 0 {
			require.NotEqual(t, core.EventTaskTransition, (<-ch).Kind, "the fan-out dropped the gate's event")
		}
		close(hold)
		r.settle()
		require.Equal(t, []string{needs.ItemID(needs.Gates, id)}, wkItems(r.after(f, cursor)))
	})
}

// A cursor this log does not hold is a named answer. Now is the way on: what
// still waits, and a cursor that is good from there.
func TestAfter_AnUnknownCursorIsNamed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		f, start := r.follow()
		all := wkSequence(r, f, start, 3)
		var other string
		require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT id FROM events WHERE kind = 'need.ended'`).Scan(&other))
		for name, cursor := range map[string]string{
			"none": "", "another database's": r.id(), "no id at all": "last", "another event's": other,
		} {
			sigs, err := f.After(t.Context(), cursor, 0)
			require.ErrorIs(t, err, ErrUnknownCursor, name)
			require.Nil(t, sigs, name)
		}

		// The one the consumer kept is gone from the log.
		_, err := r.db.ExecContext(t.Context(), `DELETE FROM events WHERE id = ?`, all[1].ID)
		require.NoError(t, err)
		_, err = f.After(t.Context(), all[1].ID, 0)
		require.ErrorIs(t, err, ErrUnknownCursor)
		m, err := f.Now(t.Context())
		require.NoError(t, err)
		require.Equal(t, Moment{Cursor: all[2].ID, Waiting: []Signal{all[0], all[2]}}, m, "the second was settled")
		require.Empty(t, r.after(f, m.Cursor))
		next := r.ownerGate(wkOps)
		r.settle()
		require.Equal(t, []string{needs.ItemID(needs.Gates, next)}, wkItems(r.after(f, m.Cursor)))
	})
}

// What waited before anybody followed is behind a new consumer, not a burst in
// front of it, and is among what waits.
func TestNow_WhatWaitedBeforeIsBehind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		want := []string{needs.ItemID(needs.Gates, r.ownerGate(wkOps)), needs.ItemID(needs.Gates, r.ownerGate(wkOps))}
		f := r.w.Follow(wkEverything)
		defer f.Close()
		m, err := f.Now(t.Context())
		require.NoError(t, err)
		require.Equal(t, want, wkItems(m.Waiting))
		r.settle()
		require.Empty(t, r.after(f, m.Cursor))

		r.halt()
		_, err = r.w.Follow(nil).Now(t.Context())
		require.ErrorIs(t, err, ErrStopped)
		r.start()
	})
}

// A signal has two forms, and the consumer's rule chooses. A project the rule
// refuses leaves an id, a kind and a time, and no item's id; the rule is asked
// as the signal is read, so an unlock counts at once, for what was recorded
// before it too. The owner's own queues are judged by no rule. A sender, with
// none, gets nothing but the reduced form. No form says a project, a title or a
// session.
func TestSignals_FullAndReduced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		unlocked := false
		phone := r.w.Follow(func(project string) bool { return project != wkLocked || unlocked })
		defer phone.Close()
		sender := r.w.Follow(nil)
		defer sender.Close()
		start, err := phone.Now(t.Context())
		require.NoError(t, err)

		kinds := wkKinds()
		request, open, locked := wkAccess(r, wkLocked), r.ownerGate(wkOps), r.ownerGate(wkLocked)
		lock, device, conversation := kinds[needs.Locks].begin(r), kinds[needs.Device].begin(r), kinds[needs.Conversation].begin(r)
		odd := r.plan(wkOps, plans.StatusPresented)
		_, err = r.db.ExecContext(t.Context(), `UPDATE notes_index SET id = 'the-secret-plan' WHERE id = ?`, odd)
		require.NoError(t, err)
		r.settle()

		reduced := regexp.MustCompile(`^\{"id":"[0-9A-HJKMNP-TV-Z]{26}","ts":"[^"]+","kind":"[a-z-]+"\}$`)
		tell := func(f *Follower) map[string][]string {
			sigs := r.after(f, start.Cursor)
			require.Len(t, sigs, 7)
			told := map[string][]string{}
			for _, s := range sigs {
				told[s.Kind] = append(told[s.Kind], s.Item)
				raw, err := json.Marshal(s)
				require.NoError(t, err)
				for _, never := range []string{wkLocked, wkOps, "a step", "a plan", "secret", "example"} {
					require.NotContains(t, string(raw), never)
				}
				require.Equal(t, s.Item == "", reduced.Match(raw), "%s", raw)
				raw, err = json.Marshal(s.Reduced())
				require.NoError(t, err)
				require.Regexp(t, reduced, string(raw))
				for _, thing := range []string{request, open, locked, lock, device, conversation} {
					require.NotContains(t, string(raw), thing, "the reduced form has no item id")
				}
				_, err = f.After(t.Context(), s.Reduced().ID, 0)
				require.NoError(t, err, "its own id alone is the cursor")
			}
			return told
		}
		full := func(kind, thing string) string { return needs.ItemID(kind, thing) }

		want := map[string][]string{
			needs.Access: {full(needs.Access, request)}, needs.Locks: {full(needs.Locks, lock)}, needs.Device: {full(needs.Device, device)},
			needs.Gates:        {full(needs.Gates, open), ""},
			needs.Conversation: {""}, // it stands between two projects
			needs.Plans:        {""}, // an id that is no ULID is somebody's words
		}
		require.Equal(t, want, tell(phone))
		unlocked = true
		want[needs.Gates] = []string{full(needs.Gates, open), full(needs.Gates, locked)}
		require.Equal(t, want, tell(phone))
		require.Equal(t, map[string][]string{needs.Access: {""}, needs.Locks: {""}, needs.Device: {""}, needs.Gates: {"", ""},
			needs.Conversation: {""}, needs.Plans: {""}}, tell(sender), "a sender is told of no item")
	})
}

// The kinds no rule judges are the ones needs.Reader's own rule leaves alone:
// with every project refused, they are the items that stay.
func TestOwnersQueues_AreWhatNoViewHides(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		for _, k := range wkKinds() {
			k.begin(r)
		}
		list := needs.Reader{DB: r.db, Now: time.Now(), Visible: func(string) bool { return false }}.
			List(t.Context(), needs.Sources{Sources: wkAll})
		stay := []string{}
		for _, it := range list.Items {
			stay = append(stay, it.Kind)
		}
		require.ElementsMatch(t, ownersQueues, stay)
	})
}

// Every kind's item id is the kind and a ULID, which says when the thing was
// made and nothing else.
func TestSignals_AnItemIDSaysOnlyAKindAndAULID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		for _, k := range wkKinds() {
			k.begin(r)
		}
		list := needs.Reader{DB: r.db, Now: time.Now()}.List(t.Context(), needs.Sources{Sources: wkAll})
		kinds := map[string]bool{}
		for _, it := range list.Items {
			kinds[it.Kind] = true
			kind, thing, _ := strings.Cut(it.ID, ":")
			require.Equal(t, it.Kind, kind)
			_, err := ulid.ParseStrict(thing)
			require.NoError(t, err, it.ID)
		}
		require.Len(t, kinds, len(ownerneeds.Kinds))
	})
}

// A read that fails costs its kind an item for a moment: that is no end of its
// wait, so nothing signals twice when the read works again, and the watch
// looks again by itself.
func TestWatch_AFailedReadEndsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		f, cursor := r.follow()
		wkAccess(r, wkLocked)
		r.settle()
		first := r.after(f, cursor)
		require.Len(t, first, 1)

		_, err := r.db.ExecContext(t.Context(), `ALTER TABLE access_approvals RENAME TO access_approvals_gone`)
		require.NoError(t, err)
		id := r.ownerGate(wkOps)
		r.settle()
		require.Equal(t, []string{needs.ItemID(needs.Gates, id)}, wkItems(r.after(f, first[0].ID)), "the other kinds still signal")
		_, ended := r.needRows()
		require.Zero(t, ended)

		_, err = r.db.ExecContext(t.Context(), `ALTER TABLE access_approvals_gone RENAME TO access_approvals`)
		require.NoError(t, err)
		r.log.take()
		r.pass(3 * retryFloor)
		require.NotEmpty(t, r.log.take(), "it looked again with no event")
		require.Len(t, r.after(f, cursor), 2, "and nothing came twice")
		r.pass(time.Minute) // the look its own failure asked for is over
		r.log.take()
		r.pass(time.Hour)
		require.Empty(t, r.log.take(), "a look that worked ends the retries")
	})
}

// costsNoItem names what needs.Reader.List reports without losing an item.
// Every report in its source is a read whose kind is then missing, or one of
// these: a new one must be put on its side.
func TestCostsNoItem_IsEveryReportThatLosesNothing(t *testing.T) {
	src, err := os.ReadFile("../needs/reader.go")
	require.NoError(t, err)
	found := map[string]bool{}
	for _, m := range regexp.MustCompile(`r\.failed\("([^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		found[m[1]] = true
	}
	for what := range costsNoItem {
		require.True(t, found[what], "%q is no report of needs.Reader.List", what)
		delete(found, what)
	}
	want := []string{"access requests", "held writes", "lock declarations", "task queue", "proposed tasks",
		"warrants awaiting a signature", "plans awaiting approval", "board conversations", "device pairings",
		"mishaps to review", "gardener proposals"}
	got := []string{}
	for what := range found {
		got = append(got, what)
	}
	require.ElementsMatch(t, want, got)
}

// A task that leaves one of the list's three task reads for another one that
// already ran is in none of them. It still waits.
func TestLook_ATaskBetweenTwoReadsHasNotEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		// In progress behind its own gate on the owner, as an agent that asks
		// leaves it.
		id := r.task(core.Task{Status: core.TaskInProgress, Gate: core.TaskGate{Who: ownerneeds.Owner, What: "decide"}})
		f, cursor := r.follow()
		require.NotEqual(t, Beginning, cursor)

		// Reopened just as the last of the three reads begins: the list no
		// longer finds it anywhere.
		r.log.before(`WHERE status = ? ORDER BY updated_at`, func() {
			_, err := r.db.ExecContext(context.Background(), `UPDATE tasks SET status = 'open' WHERE id = ?`, id)
			require.NoError(t, err)
		})
		r.event(core.EventNoteWritten, wkOps, r.id(), nil)
		r.settle()
		require.True(t, r.log.fired(), "the task moved between the reads")
		r.event(core.EventTaskTransition, wkOps, id, map[string]any{"to": "open", "from": "in_progress"})
		r.settle()
		require.Empty(t, r.after(f, cursor))
		_, ended := r.needRows()
		require.Zero(t, ended)
	})
}

// The watch's own reads of the event log go through an index each: none walks
// the log, which grows with everything agents do, or all of its transitions.
func TestStore_NoReadWalksTheLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := wkNew(t)
		f, cursor := r.follow()
		r.ownerGate(wkOps)
		r.settle()
		sigs := r.after(f, cursor)
		r.event(core.EventNoteWritten, wkOps, r.id(), nil)
		r.settle()
		r.after(f, sigs[0].ID)
		_, err := f.Now(t.Context())
		require.NoError(t, err)

		steps := func(q string) (out []string) {
			rows, err := r.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+q, make([]any, strings.Count(q, "?"))...)
			require.NoError(t, err)
			defer func() { require.NoError(t, rows.Close()) }()
			for rows.Next() {
				var id, parent, unused int
				var step string
				require.NoError(t, rows.Scan(&id, &parent, &unused, &step))
				out = append(out, step)
			}
			require.NoError(t, rows.Err())
			return out
		}
		seen := map[string]bool{}
		for _, q := range r.log.take() {
			if !strings.Contains(q, "FROM events") || seen[q] {
				continue
			}
			seen[q] = true
			for _, step := range steps(q) {
				require.NotRegexp(t, `^SCAN (e|l|events)\b`, step, q)
				if strings.Contains(q, "json_extract") && strings.HasPrefix(step, "SEARCH e ") {
					require.Contains(t, step, "idx_events_item", "the waiting things' events, not every task's")
				}
			}
		}
		require.Len(t, seen, 5, "the open rows, the settlements, the cursor, the rest and the newest")
	})
}
