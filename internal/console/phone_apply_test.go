package console

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

// What a phone's decision is held to beside the table test's rows
// (phone_decide_test.go): what moves under an ask, a bad signature and the
// pause, the cap on begins, a locked project, an ask of another shape, and
// what a phone never decides.

// decideRowOf is the table test's row of a decision.
func decideRowOf(t *testing.T, kind, decision string) decideRow {
	t.Helper()
	for _, row := range decideRows {
		if row.kind == kind && row.decision == decision {
			return row
		}
	}
	t.Fatalf("no row for %s %s", kind, decision)
	return decideRow{}
}

// decideAccessFrom files an access request on the locked project by the
// process tok, working in session (may be "").
func decideAccessFrom(r *decideRig, tok access.ProcessToken, session string) string {
	r.t.Helper()
	a, err := store.CreateAccessApproval(context.Background(), r.db, store.AccessRequest{
		Project: lockedSlug, Kind: store.AccessKindRequest, Lease: time.Hour, TTL: 15 * time.Minute,
		PeerUID: 501, PeerPID: tok.PID, ProcessKey: tok.Key(), Program: "/Users/owner/.local/share/claude/versions/2.1.319",
		SessionID: session, SessionName: "cc/ledger-close", CWD: "/work/ledger", Repo: "ledger", Model: "example-model-7",
		Reason: "reconcile the ledger",
	}, time.Now())
	require.NoError(r.t, err)
	return needs.ItemID(needs.Access, a.ID)
}

// decideWaitingPhone begins the pairing of one more phone and leaves it
// waiting for its code, as a phone that paired and was not yet approved in a
// terminal.
func decideWaitingPhone(r *decideRig, name string) store.Device {
	r.t.Helper()
	gen := func() ([]byte, []byte) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(r.t, err)
		spki, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
		require.NoError(r.t, err)
		point, err := k.PublicKey.Bytes()
		require.NoError(r.t, err)
		return spki, point
	}
	transportSPKI, transportPoint := gen()
	approverSPKI, approverPoint := gen()
	waiting, _, err := store.BeginPhonePairing(context.Background(), r.db, store.NewPhone{Name: name, TransportKey: transportSPKI,
		TransportPoint: transportPoint, ApproverKey: approverPoint, ApproverSPKI: approverSPKI, From: "203.0.113.9",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}, time.Now())
	require.NoError(r.t, err)
	d, err := store.DeviceByID(context.Background(), r.db, waiting.ID)
	require.NoError(r.t, err)
	require.Equal(r.t, store.DevicePhoneKind, d.Kind)
	require.Equal(r.t, store.DevicePending, d.Status)
	return d
}

// decideBlocking counts the items that block.
func decideBlocking(items []needs.Item) int {
	n := 0
	for _, it := range items {
		if it.Blocks {
			n++
		}
	}
	return n
}

// refusedBegin asks phone one's begin and requires one of the refusals want,
// with nothing written.
func (r *decideRig) refusedBegin(why string, ask approval.PhoneAsk, want ...error) {
	r.t.Helper()
	state := r.state()
	_, err := r.cs.PhoneDecideBegin(r.reach(r.one), r.one.dev, ask)
	require.Error(r.t, err, why)
	ok := false
	for _, w := range want {
		ok = ok || errors.Is(err, w)
	}
	require.True(r.t, ok, "%s: %v", why, err)
	r.wroteNothing(state, why)
}

// The facts of an access request move while its item does not: the same agent
// files another request, or its session reads outside text. A decision begun
// before answers that it changed, as often as it is sent, and no answer is a
// bad signature: nothing an agent does spends the phone's failures.
func TestPhoneDecide_FactsThatMovedAnswerChangedAndCountNothing(t *testing.T) {
	row := decideRowOf(t, needs.Access, needs.Approve)
	moves := map[string]func(r *decideRig, tok access.ProcessToken, session string) (undo func()){
		"the same agent files another request": func(r *decideRig, tok access.ProcessToken, session string) func() {
			other := decideThing(decideAccessFrom(r, tok, session))
			return func() { r.exec(`DELETE FROM access_approvals WHERE id = ?`, other) }
		},
		"the session reads outside text": func(r *decideRig, _ access.ProcessToken, session string) func() {
			first, err := store.SetSessionTaint(context.Background(), r.db, session, "web", "tool", time.Now().UTC())
			require.NoError(r.t, err)
			require.True(r.t, first)
			return func() {
				cleared, err := store.ClearSessionTaint(context.Background(), r.db, session)
				require.NoError(r.t, err)
				require.True(r.t, cleared)
			}
		},
	}
	for name, move := range moves {
		t.Run(name, func(t *testing.T) {
			r := decideNew(t)
			tok := access.ProcessToken{PID: 777, Version: 7770, Boot: accessBoot}
			session := ndSession(t, r.db, "cc/ledger-close", openSlug, true)
			id := decideAccessFrom(r, tok, session)
			factsBefore, err := r.cs.PhoneFacts(r.reach(r.one), decideThing(id))
			require.NoError(t, err)
			b := r.begin(r.one, r.ask(row, id))

			undo := move(r, tok, session)
			state := r.state()
			require.Equal(t, b.ask.Items[0].Hash, state.waiting[id], "the item's hash is what the phone showed")
			factsAfter, err := r.cs.PhoneFacts(r.reach(r.one), decideThing(id))
			require.NoError(t, err)
			require.NotEqual(t, phonemsg.Hash(factsBefore), phonemsg.Hash(factsAfter), "and the facts are not")

			// More often than the pause counts failures.
			for range approval.PhonePauseFailures + 3 {
				_, err := r.finish(r.one, b.answer)
				var changed *approval.PhoneChangedError
				require.ErrorAs(t, err, &changed)
				require.Equal(t, []string{id}, changed.Items)
				require.NotErrorIs(t, err, approval.ErrPhoneSignature)
			}
			r.wroteNothing(state, "facts that moved")
			require.NoError(t, r.cs.phonePause.Check(r.one.dev.DeviceID), "the phone is not paused")
			require.Zero(t, r.refusals(devices.RefusedSignature), "no bad signature was recorded")
			require.Zero(t, r.refusals(unlockRefusedPaused))
			require.Positive(t, r.refusals(phoneRefusedChanged))

			// A begin now is answered a ticket over the facts as they stand.
			again := r.begin(r.one, r.ask(row, id))
			require.NotEqual(t, b.ticket.Bind[needs.BindFacts], again.ticket.Bind[needs.BindFacts])

			// The control: with the facts back, the first answer is past every
			// check of the ticket, and is the signature it always was.
			undo()
			_, err = r.finish(r.one, b.answer)
			require.NoError(t, err)
		})
	}
}

// A signature that does not verify is refused, writes nothing, leaves the
// ticket good for the right one, and counts: after PhonePauseFailures of them
// the phone begins and decides nothing until the pause ends, and another
// phone is not paused with it.
func TestPhoneDecide_ABadSignatureCountsAndPauses(t *testing.T) {
	row := decideRowOf(t, needs.Gates, needs.Clear)
	r := decideNew(t)
	id := row.seed(r)
	b := r.begin(r.one, r.ask(row, id))
	state := r.state()

	// By another phone's key, over the right message.
	other, _ := decideSign(t, r.two.key, b.ticket, b.ask)
	// By the phone's own key, over a message the server did not hand out.
	forged := b.ticket
	forged.Challenge = append([]byte{}, b.ticket.Challenge...)
	forged.Challenge[0] ^= 1
	wrong, _ := decideSign(t, r.one.key, forged, b.ask)
	// By the phone's own key, over another decision's words.
	said := b.ask
	said.Params = phonemsg.Values{needs.ParamNote: "do not renew it"}
	another, _ := decideSign(t, r.one.key, b.ticket, said)
	bad := [][]byte{other, wrong, another, []byte("no signature at all"), nil}
	require.GreaterOrEqual(t, len(bad), approval.PhonePauseFailures)

	for i, sig := range bad[:approval.PhonePauseFailures-1] {
		answer := b.answer
		answer.Signature = sig
		_, err := r.finish(r.one, answer)
		require.ErrorIs(t, err, approval.ErrPhoneSignature, "bad signature %d", i)
		r.wroteNothing(state, "a bad signature")
	}
	require.NoError(t, r.cs.phonePause.Check(r.one.dev.DeviceID), "one short of the pause")
	require.Positive(t, r.refusals(devices.RefusedSignature))

	// The ticket was not spent by any of them: the right signature applies.
	_, err := r.finish(r.one, b.answer)
	require.NoError(t, err)

	// One more bad signature inside the window, and the phone is paused.
	id = row.seed(r)
	b = r.begin(r.one, r.ask(row, id))
	state = r.state()
	answer := b.answer
	answer.Signature = bad[len(bad)-1]
	_, err = r.finish(r.one, answer)
	require.ErrorIs(t, err, approval.ErrPhoneSignature)
	var paused *approval.PhonePausedError
	require.ErrorAs(t, r.cs.phonePause.Check(r.one.dev.DeviceID), &paused)

	_, err = r.finish(r.one, b.answer)
	require.ErrorAs(t, err, &paused, "the right signature, while paused")
	require.WithinDuration(t, time.Now().Add(approval.PhonePauseLength), paused.Until, time.Minute)
	_, err = r.cs.PhoneDecideBegin(r.reach(r.one), r.one.dev, b.ask)
	require.ErrorAs(t, err, &paused, "a begin, while paused")
	r.wroteNothing(state, "a paused phone")
	require.Positive(t, r.refusals(unlockRefusedPaused))

	// The pause is the phone's own.
	two := r.begin(r.two, r.ask(row, id))
	_, err = r.finish(r.two, two.answer)
	require.NoError(t, err)
}

// A ticket decides once, whatever the store would allow. A denied pairing is
// put back exactly as it waited, which nothing in the product does: the item
// waits again with the hash it had, every check of the item passes, and the
// same body is still refused, for its ticket. The stores' own compare-and-sets
// are not what refuses a replay here.
func TestPhoneDecide_ATicketDecidesOnce(t *testing.T) {
	row := decideRowOf(t, needs.Device, needs.Deny)
	r := decideNew(t)
	id := row.seed(r)
	var status, revokedBy, codeHash string
	var revokedAt sql.NullString
	require.NoError(t, r.db.QueryRow(`SELECT status, revoked_at, revoked_by, code_hash FROM devices WHERE id = ?`, decideThing(id)).
		Scan(&status, &revokedAt, &revokedBy, &codeHash))

	b := r.begin(r.one, r.ask(row, id))
	_, err := r.finish(r.one, b.answer)
	require.NoError(t, err)
	require.NotContains(t, r.waiting(), id)

	r.exec(`UPDATE devices SET status = ?, revoked_at = ?, revoked_by = ?, code_hash = ? WHERE id = ?`,
		status, revokedAt, revokedBy, codeHash, decideThing(id))
	state := r.state()
	require.Equal(t, b.ask.Items[0].Hash, state.waiting[id], "it waits again, as it did")
	_, err = r.finish(r.one, b.answer)
	require.ErrorIs(t, err, approval.ErrPhoneTicket, "the same body, on a spent ticket")
	r.wroteNothing(state, "a spent ticket")

	// The control: a ticket of its own decides it again.
	again := r.begin(r.one, r.ask(row, id))
	_, err = r.finish(r.one, again.answer)
	require.NoError(t, err)
}

// A session begins approval.PhoneBeginsMax decisions and no more, whether or
// not a begin was answered a ticket; another session of the phone begins
// again.
func TestPhoneDecide_ASessionBeginsSoMany(t *testing.T) {
	row := decideRowOf(t, needs.Gates, needs.Clear)
	r := decideNew(t)
	ask := r.ask(row, row.seed(r))
	refused := ask
	refused.Decision = "settle"
	ctx := r.reach(r.one)
	for i := range approval.PhoneBeginsMax {
		if i%2 == 1 {
			_, err := r.cs.PhoneDecideBegin(ctx, r.one.dev, refused)
			require.ErrorIs(t, err, approval.ErrPhoneRow)
			continue
		}
		_, err := r.cs.PhoneDecideBegin(ctx, r.one.dev, ask)
		require.NoError(t, err, "begin %d", i)
	}
	state := r.state()
	_, err := r.cs.PhoneDecideBegin(ctx, r.one.dev, ask)
	require.ErrorIs(t, err, approval.ErrPhoneLimit)
	r.wroteNothing(state, "a begin past the cap")
	require.Positive(t, r.refusals(devices.RefusedLimit))

	again := r.one
	again.dev.Session = "s-another"
	b := r.begin(again, ask)
	_, err = r.finish(again, b.answer)
	require.NoError(t, err, "another session of the phone decides")
}

// What a phone reads of a locked project it has not opened: the access
// request in full, and nothing else of it. Its count of blocking items is
// Home's for a browser that opened as much. A decision on what it does not
// read answers as one on nothing. Its own unlock opens the rest, for that
// phone alone.
func TestPhoneDecide_ALockedProjectsItems(t *testing.T) {
	r := decideNew(t)
	request := decideSeedAccess(r)
	open := decideSeedGate(r)
	hidden := needs.ItemID(needs.Gates, ndTask(t, r.db, core.Task{ProjectSlug: lockedSlug, Title: "Sign the ledger close",
		Kind: core.TaskKindGate, Gate: core.TaskGate{Who: "owner", What: "sign the close", Decision: "close the quarter?"}}))

	waiting := r.waiting()
	require.Contains(t, waiting, request, "a request for the locked project, in full")
	require.NotEmpty(t, waiting[request])
	it, err := r.cs.PhoneItem(r.reach(r.one), request)
	require.NoError(t, err)
	require.Equal(t, lockedSlug, it.Project)
	require.Equal(t, "reconcile the ledger", it.Value("reason"))
	require.Contains(t, waiting, open)
	require.NotContains(t, waiting, hidden, "the locked project's gate is not listed")
	_, err = r.cs.PhoneItem(r.reach(r.one), hidden)
	require.ErrorIs(t, err, approval.ErrPhoneGone)

	// The same model, for the same reach: a browser of the owner that opened
	// nothing reads the base handle, as this phone does.
	home := r.cs.needsModel(r.ctx, time.Now().UTC(), true)
	items, err := r.cs.PhoneItems(r.reach(r.one))
	require.NoError(t, err)
	require.Equal(t, home.Blocking(), needs.Result{Items: items}.Blocking())
	require.Equal(t, 2, decideBlocking(items), "the request and the open project's gate")

	// Phone two opens the project: its own unlock, so its own reach.
	unlockPhoneOpen(t, &lockedConsole{db: r.db, cs: r.cs, policy: r.policy}, r.two)
	seen, err := r.cs.PhoneItem(r.reach(r.two), hidden)
	require.NoError(t, err, "phone two opened the project and reads its gate")
	two, err := r.cs.PhoneItems(r.reach(r.two))
	require.NoError(t, err)
	require.Equal(t, 3, decideBlocking(two))
	require.NotContains(t, r.waiting(), hidden, "and phone one still does not")

	// A decision on the gate from phone one, with the hash it truly has.
	gate := decideRowOf(t, needs.Gates, needs.Clear)
	ask := approval.PhoneAsk{Items: []phonemsg.Item{{ID: seen.ID, Hash: seen.Hash}}, Decision: needs.Clear, Params: gate.params(r, seen)}
	r.refusedBegin("a locked project's gate, from a phone that did not open it", ask, approval.ErrPhoneGone)

	// Phone one sends the answer phone two signed: it reads no such item.
	b := r.begin(r.two, ask)
	state := r.state()
	_, err = r.finish(r.one, b.answer)
	require.ErrorIs(t, err, approval.ErrPhoneGone)
	r.wroteNothing(state, "another phone's reach")
	_, err = r.finish(r.two, b.answer)
	require.NoError(t, err)

	// The decision's record stays with the project it is about.
	var project string
	require.NoError(t, r.db.QueryRow(`SELECT project_slug FROM events WHERE kind = ? ORDER BY rowid DESC LIMIT 1`,
		string(core.EventPhoneDecision)).Scan(&project))
	require.Equal(t, lockedSlug, project)
}

// On a server whose file keeps phones away from its locked projects no phone
// decides anything of one, a denial included; what is of no locked project is
// decided as before.
func TestPhoneDecide_KeptOutOfLockedProjects(t *testing.T) {
	r := decideNew(t, func(c *approval.Config) { c.PhonesKeptOut = true })
	request := decideSeedAccess(r)
	for _, decision := range []string{needs.Approve, needs.Deny} {
		row := decideRowOf(t, needs.Access, decision)
		r.refusedBegin("a locked project's request: "+decision, r.ask(row, request), approval.ErrPhoneKeptOut)
	}
	require.Positive(t, r.refusals(phoneRefusedRow))

	row := decideRowOf(t, needs.Gates, needs.Clear)
	b := r.begin(r.one, r.ask(row, row.seed(r)))
	_, err := r.finish(r.one, b.answer)
	require.NoError(t, err)
}

// A batch of proposed tasks is one decision: every task approved or none,
// each task's event naming the phone's proof and one batch, and one
// access.phone_decision for each project the tasks are in.
func TestPhoneDecide_ABatchOfProposedTasks(t *testing.T) {
	row := decideRowOf(t, needs.Proposed, needs.Approve)
	r := decideNew(t)
	other := needs.ItemID(needs.Proposed, opTask(t, r.db, "example-co-app", "a step of another project", func(k *core.Task) {
		k.Approval = core.TaskApproval{State: core.TaskApprovalProposed}
		k.Body = "do the other step"
	}))
	ids := []string{row.seed(r), row.seed(r), other}
	slices.Sort(ids)
	batch := func(ids ...string) approval.PhoneAsk {
		ask := approval.PhoneAsk{Decision: needs.Approve, Params: phonemsg.Values{}}
		for _, id := range ids {
			ask.Items = append(ask.Items, phonemsg.Item{ID: id, Hash: r.item(id).Hash})
		}
		return ask
	}

	// The shape a batch has: sorted by id, none twice, no more than the most.
	r.refusedBegin("not sorted", batch(ids[1], ids[0], ids[2]), approval.ErrPhoneParams)
	r.refusedBegin("one twice", batch(ids[0], ids[0], ids[1]), approval.ErrPhoneParams)
	many := batch(ids...)
	for len(many.Items) <= needs.PhoneApprovalsMax {
		many.Items = append(many.Items, many.Items[len(many.Items)-1])
	}
	r.refusedBegin("more than the most", many, approval.ErrPhoneParams)
	mixed := batch(ids...)
	gate := r.item(decideSeedGate(r))
	mixed.Items = append(mixed.Items, phonemsg.Item{ID: gate.ID, Hash: gate.Hash})
	r.refusedBegin("two kinds", mixed, approval.ErrPhoneParams)

	// One task edited after the phone signed: that one is named, none is
	// approved.
	b := r.begin(r.one, batch(ids...))
	require.NotEmpty(t, b.ticket.Bind[needs.BindBatch])
	r.exec(`UPDATE tasks SET title = title || ' (moved)' WHERE id = ?`, decideThing(ids[1]))
	state := r.state()
	_, err := r.finish(r.one, b.answer)
	var changed *approval.PhoneChangedError
	require.ErrorAs(t, err, &changed)
	require.Equal(t, []string{ids[1]}, changed.Items)
	r.wroteNothing(state, "a batch with a task that moved")

	// Fewer tasks than were signed for: the ticket is for the batch.
	b = r.begin(r.one, batch(ids...))
	short := b.answer
	short.Items = slices.Clone(b.answer.Items[:2])
	_, err = r.finish(r.one, short)
	require.ErrorIs(t, err, approval.ErrPhoneTicket)
	r.wroteNothing(state, "a part of the batch")

	before := len(r.events())
	done, err := r.finish(r.one, b.answer)
	require.NoError(t, err)
	require.Equal(t, ids, done.Items)
	require.Equal(t, "3", done.Result["approved"])
	require.Equal(t, b.ticket.Bind[needs.BindBatch], done.Result["batch_hash"])

	batches := map[any]bool{}
	approved := 0
	decided := map[string][]any{}
	for _, e := range r.events()[before:] {
		switch core.EventKind(e.Kind) {
		case core.EventTaskApproved:
			approved++
			require.Equal(t, approval.ProofPhone, e.Payload["proof"])
			require.Equal(t, r.one.cred.ID, e.Payload["credential"])
			batches[e.Payload["batch"]] = true
		case core.EventPhoneDecision:
			require.NotContains(t, decided, e.Project, "one for a project")
			for _, it := range e.Payload["items"].([]any) {
				decided[e.Project] = append(decided[e.Project], it.(map[string]any)["id"])
			}
		}
	}
	require.Equal(t, 3, approved)
	require.Len(t, batches, 1, "one batch")
	require.Len(t, decided, 2, "the tasks are in two projects")
	require.Equal(t, []any{other}, decided["example-co-app"])
	require.Len(t, decided[openSlug], 2)
	for _, id := range ids {
		task, err := store.TaskByID(context.Background(), r.db, decideThing(id))
		require.NoError(t, err)
		require.False(t, task.Approval.Proposed(), id)
	}
}

// A relay its one-time code alone paired is approved in place: the phone
// signs that it is, and the relay stays paired, now approved.
func TestPhoneDecide_ARelayApprovedInPlace(t *testing.T) {
	row := decideRowOf(t, needs.Device, needs.Approve)
	r := decideNew(t)
	relay := ipCodeOnly(t, r.db, "example-laptop")
	require.True(t, relay.CodeOnlyRelay())
	id := needs.ItemID(needs.Device, relay.ID)
	require.Equal(t, "yes", r.item(id).Value("in_place"))

	// It is active: its denial would end a paired device, which is a
	// revocation and stays the console's.
	for _, d := range r.item(id).Decisions {
		if d.Name == needs.Deny {
			require.Equal(t, needs.PhonePage, d.Phone, "and the phone is not offered it")
		}
	}
	denial := r.ask(decideRowOf(t, needs.Device, needs.Deny), id)
	r.refusedBegin("the denial of a relay that is paired", denial, approval.ErrPhoneRow)
	state := r.state()
	_, err := r.cs.phoneDeviceDeny(r.reach(r.one), &phoneDecision{phone: r.one.dev, credential: r.one.cred.ID, kind: needs.Device,
		ask: denial, items: []needs.Item{r.item(id)}})
	require.ErrorIs(t, err, approval.ErrPhoneRow, "what applies a denial refuses it by itself")
	r.wroteNothing(state, "the denial of a relay that is paired")
	still, err := store.DeviceByID(context.Background(), r.db, relay.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceActive, still.Status)

	b := r.begin(r.one, r.ask(row, id))
	require.Equal(t, approval.PhoneFlag(true), b.ticket.Bind[needs.BindInPlace])
	require.Equal(t, relay.Fingerprint, b.ticket.Bind[needs.BindFingerprint])
	require.Equal(t, phonemsg.Hash(relay.PublicKey), b.ticket.Bind[needs.BindKey])
	before := len(r.events())
	_, err = r.finish(r.one, b.answer)
	require.NoError(t, err)

	got, err := store.DeviceByID(context.Background(), r.db, relay.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceActive, got.Status)
	require.False(t, got.CodeOnlyRelay(), "approved where it stands")
	require.Equal(t, r.one.cred.ID, got.ApprovedBy)
	paired := false
	for _, e := range r.events()[before:] {
		if core.EventKind(e.Kind) == devices.EventPaired {
			paired = true
			require.Equal(t, approval.ProofPhone, e.Payload["proof"])
			require.Equal(t, r.one.cred.ID, e.Payload["credential"])
			require.Equal(t, true, e.Payload["in_place"])
		}
	}
	require.True(t, paired)
	require.NotContains(t, r.waiting(), id)
}

// An ask of another shape gets no ticket, so nothing is ever signed over it:
// the items, the params' names and each param's form are the decision's own.
func TestPhoneDecide_AnAskOfAnotherShapeGetsNoTicket(t *testing.T) {
	r := decideNew(t)
	gateRow := decideRowOf(t, needs.Gates, needs.Clear)
	gate := r.ask(gateRow, gateRow.seed(r))
	gateTwo := r.ask(gateRow, gateRow.seed(r))
	accessRow := decideRowOf(t, needs.Access, needs.Approve)
	request := r.ask(accessRow, decideSeedAccess(r))
	convRow := decideRowOf(t, needs.Conversation, needs.Open)
	conv := r.ask(convRow, convRow.seed(r))
	mishapRow := decideRowOf(t, needs.Mishaps, needs.MarkReviewed)
	mishapRow.seed(r)
	mishaps := r.ask(mishapRow, mishapRow.seed(r))
	proposalRow := decideRowOf(t, needs.Proposals, needs.Apply)
	proposalRow.seed(r)
	proposalRow.seed(r)
	proposals := r.ask(proposalRow, proposalRow.seed(r))
	pending := decidePending(r)
	require.Len(t, pending, 3)
	newest := decideNewest(r)

	with := func(ask approval.PhoneAsk, change func(*approval.PhoneAsk)) approval.PhoneAsk {
		out := approval.PhoneAsk{Items: slices.Clone(ask.Items), Decision: ask.Decision, Params: phonemsg.Values{}}
		for k, v := range ask.Params {
			out.Params[k] = v
		}
		change(&out)
		return out
	}
	param := func(ask approval.PhoneAsk, name string, value any) approval.PhoneAsk {
		return with(ask, func(a *approval.PhoneAsk) { a.Params[name] = value })
	}
	hash := func(ask approval.PhoneAsk, h string) approval.PhoneAsk {
		return with(ask, func(a *approval.PhoneAsk) { a.Items[0].Hash = h })
	}
	digest := strings.TrimPrefix(gate.Items[0].Hash, "sha256:")
	var tooMany []string
	for i := range needs.PhoneEntriesMax + 1 {
		tooMany = append(tooMany, fmt.Sprintf("01ENTRY%019d", i))
	}

	cases := []struct {
		why  string
		ask  approval.PhoneAsk
		want error
	}{
		{"no item", with(gate, func(a *approval.PhoneAsk) { a.Items = nil }), approval.ErrPhoneParams},
		{"no decision", with(gate, func(a *approval.PhoneAsk) { a.Decision = "" }), approval.ErrPhoneParams},
		{"two items where the decision takes one", with(gate, func(a *approval.PhoneAsk) { a.Items = append(a.Items, gateTwo.Items[0]) }),
			approval.ErrPhoneParams},
		{"the same item twice", with(gate, func(a *approval.PhoneAsk) { a.Items = append(a.Items, a.Items[0]) }), approval.ErrPhoneParams},
		{"items of two kinds", with(gate, func(a *approval.PhoneAsk) { a.Items = append(a.Items, request.Items[0]) }), approval.ErrPhoneParams},
		{"an id of no kind", with(gate, func(a *approval.PhoneAsk) { a.Items[0].ID = decideThing(a.Items[0].ID) }), approval.ErrPhoneParams},
		{"an id of no thing", with(gate, func(a *approval.PhoneAsk) { a.Items[0].ID = needs.Gates + ":" }), approval.ErrPhoneParams},
		{"no hash", hash(gate, ""), approval.ErrPhoneParams},
		{"a hash without its prefix", hash(gate, digest), approval.ErrPhoneParams},
		{"a hash in capitals", hash(gate, "sha256:"+strings.ToUpper(digest)), approval.ErrPhoneParams},
		{"a short hash", hash(gate, "sha256:"+digest[:62]), approval.ErrPhoneParams},
		{"a hash of another name", hash(gate, "sha512:"+digest), approval.ErrPhoneParams},

		{"a param too many", param(gate, "extra", "x"), approval.ErrPhoneParams},
		{"a param missing", with(gate, func(a *approval.PhoneAsk) { delete(a.Params, needs.ParamNote) }), approval.ErrPhoneParams},
		{"a param of another name", with(gate, func(a *approval.PhoneAsk) {
			delete(a.Params, needs.ParamNote)
			a.Params["notes"] = "renew it"
		}), approval.ErrPhoneParams},
		{"a list where a text is", param(gate, needs.ParamNote, []string{"renew it"}), approval.ErrPhoneParams},
		{"a note of two lines", param(gate, needs.ParamNote, "renew it\nfor a year"), approval.ErrPhoneParams},
		{"a note with space around it", param(gate, needs.ParamNote, " renew it "), approval.ErrPhoneParams},
		{"a note too long", param(gate, needs.ParamNote, strings.Repeat("a", phoneNoteMax+1)), approval.ErrPhoneParams},
		{"a note that is no text", param(gate, needs.ParamNote, "renew \xff it"), approval.ErrPhoneParams},

		{"no access named", param(request, needs.ParamAccess, ""), approval.ErrPhoneParams},
		{"an access the facts do not offer", param(request, needs.ParamAccess, "everything"), approval.ErrPhoneParams},
		{"an access with space around it", param(request, needs.ParamAccess, request.Params[needs.ParamAccess].(string)+" "), approval.ErrPhoneParams},
		{"no duration", param(request, needs.ParamDuration, ""), approval.ErrPhoneParams},
		{"a duration that is none", param(request, needs.ParamDuration, "a week"), approval.ErrPhoneParams},

		{"no counterpart", param(conv, needs.ParamCounterpart, ""), approval.ErrPhoneParams},
		{"a counterpart that is no session of the project", param(conv, needs.ParamCounterpart, "01NOSUCHSESSION00000000000"), approval.ErrPhoneParams},
		{"a release that is no yes or no", param(conv, needs.ParamRelease, "true"), approval.ErrPhoneParams},
		{"a conversation's length that is none", param(conv, needs.ParamDuration, "a week"), approval.ErrPhoneParams},

		{"through a time that has not been", param(mishaps, needs.ParamThrough, approval.PhoneTime(time.Now().Add(24*time.Hour))), approval.ErrPhoneParams},
		{"through a time after the newest report", param(mishaps, needs.ParamThrough, approval.PhoneTime(newest.Add(time.Second))), approval.ErrPhoneParams},
		{"through a time in another spelling", param(mishaps, needs.ParamThrough, newest.UTC().Format(time.RFC3339)), approval.ErrPhoneParams},
		{"through no time", param(mishaps, needs.ParamThrough, "yesterday"), approval.ErrPhoneParams},

		{"no entry", param(proposals, needs.ParamEntries, []string{}), approval.ErrPhoneParams},
		{"a text where the entries are", param(proposals, needs.ParamEntries, pending[0]), approval.ErrPhoneParams},
		{"entries not sorted", param(proposals, needs.ParamEntries, []string{pending[1], pending[0]}), approval.ErrPhoneParams},
		{"an entry twice", param(proposals, needs.ParamEntries, []string{pending[0], pending[0]}), approval.ErrPhoneParams},
		{"an empty entry", param(proposals, needs.ParamEntries, []string{"", pending[0]}), approval.ErrPhoneParams},
		{"more entries than the most", param(proposals, needs.ParamEntries, tooMany), approval.ErrPhoneParams},
		{"an entry that does not wait", param(proposals, needs.ParamEntries, []string{"01NOSUCHPROPOSAL0000000000"}), approval.ErrPhoneGone},
	}
	for _, c := range cases {
		r.refusedBegin(c.why, c.ask, c.want)
	}
	require.Zero(t, r.refusals(devices.RefusedSignature))
	require.NoError(t, r.cs.phonePause.Check(r.one.dev.DeviceID))

	// The controls: each ask as it was is answered a ticket.
	for _, ask := range []approval.PhoneAsk{gate, request, conv, mishaps, proposals} {
		_, err := r.cs.PhoneDecideBegin(r.reach(r.one), r.one.dev, ask)
		require.NoError(t, err, ask.Items[0].ID)
	}
	// Through the newest report itself, and every entry that waits.
	_, err := r.cs.PhoneDecideBegin(r.reach(r.one), r.one.dev, param(mishaps, needs.ParamThrough, approval.PhoneTime(newest)))
	require.NoError(t, err)
	_, err = r.cs.PhoneDecideBegin(r.reach(r.one), r.one.dev, param(proposals, needs.ParamEntries, pending))
	require.NoError(t, err)
}

// An access request that the server's key alone may approve says so in the
// item the phone reads, as the request's page on the console does.
func TestPhoneItem_SaysWhenTheApprovalIsAdvisory(t *testing.T) {
	r := decideNew(t)
	for _, tc := range []struct {
		sub  string
		tier needs.Tier
		want bool
	}{
		{store.AccessKindGrant, needs.Tier{Advisory: true}, true},
		{store.AccessKindMove, needs.Tier{Advisory: true}, true},
		{store.AccessKindGrant, needs.Tier{PeerAuth: true}, false},
		{"lock", needs.Tier{Advisory: true}, false},
	} {
		it := needs.Item{ID: needs.ItemID(needs.Access, mustID(t)), Kind: needs.Access, Decisions: needs.DecisionsFor(needs.Access, tc.sub, tc.tier)}
		extra, err := r.cs.PhoneItemExtra(context.Background(), it, "", 0)
		require.NoError(t, err)
		require.Equal(t, tc.want, extra.Advisory, "%s %+v", tc.sub, tc.tier)
	}
}

// decideMoveInto files a move request of a conversation working in the open
// project into target.
func decideMoveInto(r *decideRig, target string) string {
	r.t.Helper()
	n := r.next()
	ctx := context.Background()
	tok := access.ProcessToken{PID: int32(900 + n), Version: uint64(9000 + n), Boot: accessBoot}
	at := time.Now().UTC()
	left := core.Session{ID: mustID(r.t), Name: fmt.Sprintf("cc/mover-%d", n), ProjectSlug: openSlug, Status: core.SessionActive,
		ExternalClient: "claude-code", ExternalSessionID: fmt.Sprintf("conv-%d", n), Ambient: true, Source: "startup",
		CreatedAt: at, UpdatedAt: at}
	require.NoError(r.t, store.CreateSession(ctx, r.db, left))
	carry, err := store.CarryOf(openSlug, []string{target}, []string{target})
	require.NoError(r.t, err)
	a, err := store.MoveRequestCreate(ctx, r.db, store.MoveRequest{Project: target, From: openSlug, Carry: carry,
		Lease: time.Hour, TTL: 10 * time.Minute, PeerUID: 501, PeerPID: tok.PID, ProcessKey: tok.Key(),
		ConversationClient: left.ExternalClient, ConversationID: left.ExternalSessionID,
		SessionID: left.ID, SessionName: left.Name, Reason: "the work is the other project's"}, at)
	require.NoError(r.t, err)
	return needs.ItemID(needs.Access, a.ID)
}

// A move into a project no lock covers is for good: the approve core takes
// any duration there and applies none. A phone signs "session" for it, the
// word the console's page signs, and every other length is refused before a
// ticket and again at the finish. A move into a locked project opens the lock
// for the length chosen, so every length is its own there.
func TestPhoneDecide_AMoveForGoodTakesNoLength(t *testing.T) {
	r := decideNew(t)
	ask := func(id, duration string) approval.PhoneAsk {
		it := r.item(id)
		var f struct {
			Access string `json:"access"`
		}
		raw, err := r.cs.PhoneFacts(r.reach(r.one), it.Thing)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &f))
		return approval.PhoneAsk{Items: []phonemsg.Item{{ID: it.ID, Hash: it.Hash}}, Decision: needs.Approve,
			Params: phonemsg.Values{needs.ParamAccess: f.Access, needs.ParamDuration: duration}}
	}
	facts := func(id string) approval.Facts {
		_, f, err := r.cs.phoneRequest(r.reach(r.one), decideThing(id))
		require.NoError(t, err)
		return f
	}

	// A confidential project that no lock covers.
	const fenced = "example-legal"
	_, err := store.EnsureProject(context.Background(), r.db, fenced, fenced)
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(context.Background(), r.db, fenced, core.IsolationConfidential))

	// Why the rule: the approve core is told an hour and makes the move for
	// good, with no lease to end.
	shown := decideMoveInto(r, fenced)
	moved, err := r.cs.cfg.Grants.ApproveMove(context.Background(), approval.Decision{ID: decideThing(shown), Duration: approval.For1h,
		Digest: facts(shown).Digest, Proof: approval.Proof{Kind: approval.ProofDaemon}})
	require.NoError(t, err)
	require.Nil(t, moved.Lease, "an hour was said, and nothing ends in an hour")

	open := decideMoveInto(r, fenced)
	require.Equal(t, store.AccessKindMove, facts(open).Kind)
	require.False(t, facts(open).Locked, "no lock covers the target")
	for _, duration := range approval.Durations {
		if duration == approval.ForSession {
			continue
		}
		r.refusedBegin("a move for good, for "+duration, ask(open, duration), approval.ErrPhoneParams)
	}
	b := r.begin(r.one, ask(open, approval.ForSession))

	// At the finish: the ticket is for "session", and an answer that says a
	// length is refused for the length, before the ticket or any proof is
	// looked at, however it is signed.
	state := r.state()
	for _, duration := range []string{approval.For1h, approval.For4h} {
		said := ask(open, duration)
		sig, _ := decideSign(t, r.one.key, b.ticket, said)
		_, err := r.finish(r.one, approval.PhoneAnswer{PhoneAsk: said, Ticket: b.ticket.Ticket, Signature: sig})
		require.ErrorIs(t, err, approval.ErrPhoneParams, duration)
		_, err = r.cs.phoneAsked(r.reach(r.one), r.one.dev, said, true)
		require.ErrorIs(t, err, approval.ErrPhoneParams, duration)
	}
	r.wroteNothing(state, "a move for good with a length")
	require.Zero(t, r.refusals(devices.RefusedSignature))

	// Into a locked project every length is the lock's own.
	locked := decideMoveInto(r, lockedSlug)
	require.Equal(t, store.AccessKindMove, facts(locked).Kind)
	require.True(t, facts(locked).Locked, "the target is locked")
	for _, duration := range approval.Durations {
		got := r.begin(r.one, ask(locked, duration))
		require.NotEmpty(t, got.ticket.Ticket, duration)
	}

	// The control: the move for good, signed for "session", is past every
	// check here and goes to the approve core.
	_, err = r.finish(r.one, b.answer)
	require.NoError(t, err)
}

// A mark through a report at or before the stamp marks nothing, so it is no
// decision: once the reports are reviewed through one, an older time is
// refused.
func TestPhoneDecide_MishapsAreMarkedForwardOnly(t *testing.T) {
	row := decideRowOf(t, needs.Mishaps, needs.MarkReviewed)
	r := decideNew(t)
	row.seed(r)
	id := row.seed(r)
	older := decideNewest(r)
	b := r.begin(r.one, r.ask(row, id))
	done, err := r.finish(r.one, b.answer)
	require.NoError(t, err)
	require.Equal(t, approval.PhoneTime(older), done.Result["reviewed_at"])
	require.Equal(t, "2", done.Result["reviewed"])

	row.seed(r)
	ask := r.ask(row, id)
	ask.Params = phonemsg.Values{needs.ParamThrough: approval.PhoneTime(older)}
	r.refusedBegin("through the stamp itself", ask, approval.ErrPhoneParams)
	ask.Params = phonemsg.Values{needs.ParamThrough: approval.PhoneTime(older.Add(-time.Minute))}
	r.refusedBegin("through a time before the stamp", ask, approval.ErrPhoneParams)
}

// What a phone never decides, each by a refusal that writes nothing: a
// warrant's signature, the pairing of a phone, the revocation of a paired
// device, the end of an open conversation, a request of a kind this code does
// not know, and everything that is no item of Home at all (an approver's
// enrollment, a lock's change, a restore, a sign-in, a family's change, a
// pairing code, a setting).
func TestPhoneDecide_NeverFromAPhone(t *testing.T) {
	r := decideNew(t)
	ctx := context.Background()
	hash := "sha256:" + strings.Repeat("0", 64)
	forged := func(id, decision string) approval.PhoneAsk {
		return approval.PhoneAsk{Items: []phonemsg.Item{{ID: id, Hash: hash}}, Decision: decision, Params: phonemsg.Values{}}
	}
	// decided is a decision as nothing but a fault in the checks could hand
	// one to what applies it: on thing, unread.
	decided := func(kind, thing, decision string) *phoneDecision {
		id := needs.ItemID(kind, thing)
		return &phoneDecision{phone: r.one.dev, credential: r.one.cred.ID, kind: kind, ask: forged(id, decision),
			items: []needs.Item{{ID: id, Kind: kind, Thing: thing}}, device: store.Device{ID: thing},
			proof: &approval.PhoneProof{Device: r.one.dev.DeviceID, Signature: []byte("x")}}
	}

	// A warrant's signature stays the page's.
	warrant := decideSeedWarrant(r)
	r.refusedBegin("a warrant's signature", forged(warrant, needs.Sign), approval.ErrPhoneRow)
	sign := r.ask(decideRowOf(t, needs.Warrants, needs.Decline), warrant)
	sign.Decision = needs.Sign
	r.refusedBegin("a warrant's signature, with its hash", sign, approval.ErrPhoneRow)

	// The pairing of a phone: no item, and no decision of the item it would be.
	waiting := decideWaitingPhone(r, "phone-three")
	phoneItem := needs.ItemID(needs.Device, waiting.ID)
	require.NotContains(t, r.waiting(), phoneItem, "a waiting phone is no item")
	for _, decision := range []string{needs.Approve, needs.Deny} {
		r.refusedBegin("a phone's pairing: "+decision, forged(phoneItem, decision), approval.ErrPhoneGone, approval.ErrPhoneRow)
	}
	// Were it listed, its own decisions say a phone signs none of them, though
	// the table's row for the kind says "signs": the item decides.
	listed := needs.Item{ID: phoneItem, Kind: needs.Device, Thing: waiting.ID,
		Decisions: needs.DecisionsFor(needs.Device, store.DevicePhoneKind, needs.Tier{PeerAuth: true})}
	require.NotEmpty(t, listed.Decisions)
	for _, decision := range []string{needs.Approve, needs.Deny} {
		_, table := phoneTableRow(needs.Device, decision)
		require.True(t, table, "the table names the kind, not the thing")
		_, signs := phoneItemRow(listed, decision)
		require.False(t, signs, "a phone's pairing: %s", decision)
	}
	// And what applies a device's decision refuses it by itself.
	state := r.state()
	_, err := phoneDevice(ctx, r.db, waiting.ID)
	require.ErrorIs(t, err, approval.ErrPhoneRow)
	_, err = r.cs.phoneDeviceDeny(r.reach(r.one), decided(needs.Device, waiting.ID, needs.Deny))
	require.ErrorIs(t, err, approval.ErrPhoneRow)
	_, err = r.cs.phoneDeviceApprove(r.reach(r.one), decided(needs.Device, waiting.ID, needs.Approve))
	require.ErrorIs(t, err, approval.ErrPhoneRow)
	still, err := store.DeviceByID(ctx, r.db, waiting.ID)
	require.NoError(t, err)
	require.Equal(t, store.DevicePending, still.Status, "the phone still waits for the terminal")
	r.wroteNothing(state, "a phone's pairing")

	// Revoking a paired device: a denial is for a pairing that waits.
	key := decideSeedDevice(r)
	approve := r.begin(r.one, r.ask(decideRowOf(t, needs.Device, needs.Approve), key))
	denial := r.begin(r.one, r.ask(decideRowOf(t, needs.Device, needs.Deny), key))
	_, err = r.finish(r.one, approve.answer)
	require.NoError(t, err)
	state = r.state()
	_, err = r.finish(r.one, denial.answer)
	require.ErrorIs(t, err, approval.ErrPhoneGone, "a denial signed while it waited, sent once it is paired")
	r.refusedBegin("the denial of a paired device", forged(key, needs.Deny), approval.ErrPhoneGone)
	r.refusedBegin("the revocation of a paired device", forged(key, "revoke"), approval.ErrPhoneRow)
	_, err = r.cs.phoneDeviceDeny(r.reach(r.one), decided(needs.Device, decideThing(key), needs.Deny))
	require.ErrorIs(t, err, approval.ErrPhoneGone, "what applies a denial reads the device again")
	// Another phone, or itself.
	for _, p := range []unlockPhoneDevice{r.one, r.two} {
		own := needs.ItemID(needs.Device, p.dev.DeviceID)
		r.refusedBegin("the revocation of a phone", forged(own, needs.Deny), approval.ErrPhoneGone, approval.ErrPhoneRow)
		_, err = r.cs.phoneDeviceDeny(r.reach(r.one), decided(needs.Device, p.dev.DeviceID, needs.Deny))
		require.ErrorIs(t, err, approval.ErrPhoneRow)
	}
	for _, id := range []string{decideThing(key), r.one.dev.DeviceID, r.two.dev.DeviceID} {
		d, err := store.DeviceByID(ctx, r.db, id)
		require.NoError(t, err)
		require.Equal(t, store.DeviceActive, d.Status, "%s (%s) is still paired", d.Name, d.Kind)
	}
	r.wroteNothing(state, "a paired device")

	// Closing an open conversation.
	convRow := decideRowOf(t, needs.Conversation, needs.Open)
	conv := convRow.seed(r)
	opened := r.begin(r.one, r.ask(convRow, conv))
	_, err = r.finish(r.one, opened.answer)
	require.NoError(t, err)
	r.refusedBegin("closing an open conversation", forged(conv, "close"), approval.ErrPhoneRow)
	r.refusedBegin("denying an open conversation", forged(conv, needs.Deny), approval.ErrPhoneGone)
	state = r.state()
	_, err = r.cs.phoneConversationDeny(r.reach(r.one), decided(needs.Conversation, decideThing(conv), needs.Deny))
	require.ErrorIs(t, phoneApplyError(err, nil), approval.ErrPhoneGone, "the store denies a request, never an open conversation")
	r.wroteNothing(state, "an open conversation")
	c, err := store.BoardConversationByID(ctx, r.db, decideThing(conv))
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationOpen, c.StateAt(time.Now().UTC()))

	// An access request of a kind this code does not know: the model lists it
	// as a lock's, and a phone refuses it.
	unknown := decideSeedAccess(r)
	r.exec(`UPDATE access_approvals SET kind = 'mystery' WHERE id = ?`, decideThing(unknown))
	listedAs := r.item(unknown)
	approveUnknown := approval.PhoneAsk{Items: []phonemsg.Item{{ID: unknown, Hash: listedAs.Hash}}, Decision: needs.Approve,
		Params: phonemsg.Values{needs.ParamAccess: "read-write", needs.ParamDuration: approval.For1h}}
	r.refusedBegin("a request of an unknown kind: approve", approveUnknown, approval.ErrPhoneRow, approval.ErrPhoneGone)
	denyUnknown := approval.PhoneAsk{Items: approveUnknown.Items, Decision: needs.Deny, Params: phonemsg.Values{}}
	r.refusedBegin("a request of an unknown kind: deny", denyUnknown, approval.ErrPhoneRow, approval.ErrPhoneGone)
	a, err := store.AccessApprovalByID(ctx, r.db, decideThing(unknown))
	require.NoError(t, err)
	state = r.state()
	for _, apply := range []phoneApplier{(*Service).phoneAccessApprove, (*Service).phoneAccessDeny} {
		d := decided(needs.Access, a.ID, needs.Approve)
		d.request = a
		_, err = apply(r.cs, r.reach(r.one), d)
		require.ErrorIs(t, err, approval.ErrPhoneRow, "what applies it refuses the kind by itself")
	}
	r.wroteNothing(state, "a request of an unknown kind")
	a, err = store.AccessApprovalByID(ctx, r.db, a.ID)
	require.NoError(t, err)
	require.Equal(t, store.ApprovalPending, a.Status)

	// What is no item of Home is no decision here, whatever it is called.
	for _, ask := range []approval.PhoneAsk{
		forged("approver:new", "enroll"),
		forged("passkey:new", needs.Approve),
		forged("console-lock:"+lockedSlug, "off"),
		forged(needs.Locks+":"+lockedSlug, "unlock"),
		forged("backup:latest", "restore"),
		forged("sign-in:browser", needs.Approve),
		forged("family:example-co", "change"),
		forged("pairing-code:new", "mint"),
		forged("settings:update.auto", needs.Apply),
		forged(needs.Warrants+":"+decideThing(warrant), needs.Approve),
		forged(needs.Access+":"+decideThing(unknown), needs.Release),
	} {
		r.refusedBegin(ask.Items[0].ID+" "+ask.Decision, ask, approval.ErrPhoneRow)
	}
	require.Zero(t, r.refusals(devices.RefusedSignature))
}

// A decision a phone signed is the owner's, and the surfaces that tell the
// owner from an agent's session read it so: the task's history, and Home's
// last decisions, which list a claim's release only when the owner made it.
// The event says how it was proven beside that.
func TestPhoneDecide_TheOwnersSurfacesReadItAsTheOwners(t *testing.T) {
	r := decideNew(t)
	gateRow := decideRowOf(t, needs.Gates, needs.Clear)
	gate := gateRow.seed(r)
	b := r.begin(r.one, r.ask(gateRow, gate))
	_, err := r.finish(r.one, b.answer)
	require.NoError(t, err)
	claimRow := decideRowOf(t, needs.Lapsed, needs.Release)
	claim := claimRow.seed(r)
	b = r.begin(r.one, r.ask(claimRow, claim))
	_, err = r.finish(r.one, b.answer)
	require.NoError(t, err)

	history, _, err := r.cs.taskHistory(r.ctx, decideThing(gate), func(string) core.Session { return core.Session{} })
	require.NoError(t, err)
	require.NotEmpty(t, history)
	require.True(t, history[len(history)-1].Owner, "the gate's clearing is the owner's in the task's history")

	recent := r.cs.homeRecent(httptest.NewRequest(http.MethodGet, homePath, nil).WithContext(r.ctx))
	said := map[string]string{}
	for _, d := range recent {
		said[d.What] = d.By
	}
	require.Equal(t, "you", said["Gate cleared"])
	require.Equal(t, "you", said["Claim released"], "a claim the owner released from a phone is listed as the owner's")

	for _, e := range r.events() {
		if core.EventKind(e.Kind) == core.EventTaskTransition && (e.Item == decideThing(gate) || e.Item == decideThing(claim)) {
			require.Equal(t, "console", e.Payload["by"])
			require.Equal(t, approval.ProofPhone, e.Payload["proof"])
			require.Equal(t, r.one.cred.ID, e.Payload["credential"])
			require.Equal(t, r.one.dev.DeviceID, e.Payload["device"])
		}
	}
}

// A decision is a paired phone's own request: one that came with a paired
// computer's credential or over the socket decides nothing here, whatever
// phone it names.
func TestPhoneDecide_OnlyAPhonesOwnRequest(t *testing.T) {
	row := decideRowOf(t, needs.Gates, needs.Clear)
	r := decideNew(t)
	id := row.seed(r)
	ask := r.ask(row, id)
	b := r.begin(r.one, ask)
	state := r.state()

	for why, c := range map[string]struct {
		ctx context.Context
		p   devices.Phone
	}{
		"over the socket": {r.as(wrtDispatcher), r.one.dev},
		"with a relay's credential": {devices.WithCredential(r.ctx, devices.Credential{DeviceID: "01RELAY0000000000000000000",
			Kind: devices.KindRelay, Name: "example-laptop", Approved: true}), r.one.dev},
		"with a key device's credential": {devices.WithCredential(r.ctx, devices.Credential{DeviceID: "01KEY000000000000000000000",
			Kind: devices.KindKey, Name: "example-ci", Approved: true}), r.one.dev},
		"a phone unnamed":  {r.ctx, devices.Phone{}},
		"a phone half-set": {r.ctx, devices.Phone{DeviceID: r.one.dev.DeviceID}},
	} {
		_, err := r.cs.PhoneDecideBegin(c.ctx, c.p, ask)
		require.ErrorIs(t, err, errNotAPhone, why)
		_, err = r.cs.PhoneDecide(c.ctx, c.p, b.answer)
		require.ErrorIs(t, err, errNotAPhone, why)
	}
	r.wroteNothing(state, "a request that is no phone's")

	// The control: the phone's own request decides.
	_, err := r.finish(r.one, b.answer)
	require.NoError(t, err)
}
