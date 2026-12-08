package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

var wtNow = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// wtWarrant records a requested warrant with stand-in canonical bytes (the
// store never parses them).
func wtWarrant(t *testing.T, db *sql.DB, tier string, cleared bool) Warrant {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	canonical := []byte(`{"id":"` + id + `"}`)
	sum := sha256.Sum256(canonical)
	w := Warrant{ID: id, Hash: hex.EncodeToString(sum[:]), Canonical: canonical, Kind: "action", Catalog: "example-code-host",
		Action: "create_change", Executor: "example-code-host", CatalogHash: "c0", Tier: tier, State: WarrantRequested,
		Project: "example-app", RequesterAccount: "_example_dispatcher", RequesterSession: "01SESSION", Cleared: cleared,
		CreatedAt: wtNow, ExpiresAt: wtNow.Add(time.Hour)}
	require.NoError(t, InsertWarrant(context.Background(), db, w, WarrantActor{Kind: WarrantByRequester, ID: w.RequesterAccount}))
	return w
}

// Every warrant table refuses a DELETE, and a warrant's bytes and fields,
// a proof, a transition, a receipt and a precheck never change.
func TestWarrants_AppendOnlyTriggers(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	w := wtWarrant(t, db, WarrantTierAutomatic, true)
	_, err := DeclareWarrantCatalog(ctx, db, WarrantCatalog{Hash: "c0", Name: "example-code-host", Executor: "example-code-host",
		Canonical: []byte(`{}`)}, wtNow)
	require.NoError(t, err)
	require.NoError(t, AddWarrantPrecheck(ctx, db, WarrantPrecheck{Warrant: w.ID, Executor: "example-code-host", Flags: `[]`, At: wtNow}))
	_, err = ClaimWarrant(ctx, db, w.ID, w.Hash, "example-code-host", wtNow)
	require.NoError(t, err)
	_, err = RecordWarrantReceipt(ctx, db, WarrantReceipt{Warrant: w.ID, Executor: "example-code-host",
		Outcome: WarrantOutcomeExecuted, Refs: `{}`, At: wtNow})
	require.NoError(t, err)
	require.NoError(t, InsertWarrantBatch(ctx, db, WarrantBatch{ID: "01BATCH", Hash: "b0", Canonical: []byte(`{}`), CreatedAt: wtNow}))
	s := wtWarrant(t, db, WarrantTierSigned, false)
	_, err = SignWarrants(ctx, db, WarrantProof{Warrant: s.ID, Kind: WarrantProofSSHSIG, Proof: []byte(`{}`),
		Checked: WarrantProofFormat, AddedAt: wtNow}, nil, WarrantActor{Kind: WarrantByOwner})
	require.NoError(t, err)

	for _, table := range []string{"warrants", "warrant_catalogs", "warrant_batches", "warrant_proofs", "warrant_transitions",
		"warrant_receipts", "warrant_prechecks"} {
		_, err := db.ExecContext(ctx, `DELETE FROM `+table)
		require.Error(t, err, table)
		require.Contains(t, err.Error(), "append-only", table)
	}
	for _, stmt := range []string{
		`UPDATE warrants SET canonical = x'00'`,
		`UPDATE warrants SET tier = 'signed'`,
		`UPDATE warrants SET expires_at = '2030-01-01T00:00:00.000000000Z'`,
		`UPDATE warrants SET state = 'signed' WHERE id = '` + w.ID + `'`, // executed is final
		`UPDATE warrant_catalogs SET canonical = x'00'`,
		`UPDATE warrant_batches SET hash = 'b1'`,
		`UPDATE warrant_proofs SET checked = 'verified'`,
		`UPDATE warrant_transitions SET to_state = 'signed'`,
		`UPDATE warrant_receipts SET outcome = 'refused'`,
		`UPDATE warrant_prechecks SET flags = '["x"]'`,
	} {
		_, err := db.ExecContext(ctx, stmt)
		require.Error(t, err, stmt)
	}
	got, ok, err := WarrantByID(ctx, db, w.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, WarrantExecuted, got.State)
	require.Equal(t, w.Canonical, got.Canonical)
}

// A claim is never taken back, even while the warrant is claimed (not yet
// final).
func TestWarrants_ClaimIsFinal(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	w := wtWarrant(t, db, WarrantTierAutomatic, true)
	_, err := ClaimWarrant(ctx, db, w.ID, w.Hash, "example-code-host", wtNow)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE warrants SET claimed_by = '' WHERE id = ?`, w.ID)
	require.ErrorContains(t, err, "a claim is final")
	_, err = TransitionWarrant(ctx, db, w.ID, []string{WarrantClaimed}, WarrantRevoked, WarrantActor{Kind: WarrantByOwner}, "", wtNow)
	require.ErrorIs(t, err, ErrWarrantState, "only a receipt moves a claimed warrant")
}

// ClaimWarrant judges every rule in one compare-and-set: the audience, the
// hash, a prior claim, expiry and claimability.
func TestClaimWarrant_Rules(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	signed := wtWarrant(t, db, WarrantTierSigned, true)
	_, err := ClaimWarrant(ctx, db, signed.ID, signed.Hash, "example-code-host", wtNow)
	require.ErrorIs(t, err, ErrWarrantState, "signed tier, no signature yet")

	uncleared := wtWarrant(t, db, WarrantTierAutomatic, false)
	_, err = ClaimWarrant(ctx, db, uncleared.ID, uncleared.Hash, "example-code-host", wtNow)
	require.ErrorIs(t, err, ErrWarrantState, "automatic, but its executor was not cleared")

	w := wtWarrant(t, db, WarrantTierAutomatic, true)
	_, err = ClaimWarrant(ctx, db, w.ID, w.Hash, "example-other", wtNow)
	require.ErrorIs(t, err, ErrWarrantAudience)
	_, err = ClaimWarrant(ctx, db, w.ID, signed.Hash, "example-code-host", wtNow)
	require.ErrorIs(t, err, ErrWarrantHash)
	_, err = ClaimWarrant(ctx, db, w.ID, w.Hash, "example-code-host", wtNow.Add(time.Hour))
	require.ErrorIs(t, err, ErrWarrantExpired)
	_, err = ClaimWarrant(ctx, db, "01NOPE", w.Hash, "example-code-host", wtNow)
	require.ErrorIs(t, err, ErrWarrantNotFound)

	got, err := ClaimWarrant(ctx, db, w.ID, w.Hash, "example-code-host", wtNow)
	require.NoError(t, err)
	require.Equal(t, WarrantClaimed, got.State)
	_, err = ClaimWarrant(ctx, db, w.ID, w.Hash, "example-code-host", wtNow)
	require.ErrorIs(t, err, ErrWarrantClaimed)

	ts, err := WarrantTransitionsOf(ctx, db, w.ID)
	require.NoError(t, err)
	require.Len(t, ts, 2)
	require.Equal(t, []string{"", WarrantRequested}, []string{ts[0].From, ts[1].From})
	require.Equal(t, []string{WarrantRequested, WarrantClaimed}, []string{ts[0].To, ts[1].To})
	require.Equal(t, WarrantActor{Kind: WarrantByExecutor, ID: "example-code-host"}, ts[1].By)
}

// A batch proof signs all its members or none.
func TestSignWarrants_AllOrNothing(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	a := wtWarrant(t, db, WarrantTierSigned, false)
	b := wtWarrant(t, db, WarrantTierSigned, false)
	_, err := TransitionWarrant(ctx, db, b.ID, []string{WarrantRequested}, WarrantWithdrawn,
		WarrantActor{Kind: WarrantByRequester}, "", wtNow)
	require.NoError(t, err)
	require.NoError(t, InsertWarrantBatch(ctx, db, WarrantBatch{ID: "01BATCH", Hash: "b0", Canonical: []byte(`{}`), CreatedAt: wtNow}))
	_, err = SignWarrants(ctx, db, WarrantProof{Batch: "01BATCH", Kind: WarrantProofSSHSIG, Credential: "SHA256:x",
		Proof: []byte(`{}`), Checked: WarrantProofFormat, AddedAt: wtNow}, []string{a.ID, b.ID}, WarrantActor{Kind: WarrantByOwner})
	require.ErrorIs(t, err, ErrWarrantState)
	got, _, err := WarrantByID(ctx, db, a.ID)
	require.NoError(t, err)
	require.Equal(t, WarrantRequested, got.State, "nothing was written")
	proofs, err := WarrantProofsOf(ctx, db, got)
	require.NoError(t, err)
	require.Empty(t, proofs)

	signed, err := SignWarrants(ctx, db, WarrantProof{Warrant: a.ID, Kind: WarrantProofSSHSIG, Credential: "SHA256:x",
		Proof: []byte(`{}`), Checked: WarrantProofFormat, AddedAt: wtNow}, nil, WarrantActor{Kind: WarrantByOwner})
	require.NoError(t, err)
	require.Equal(t, WarrantSigned, signed[0].State)
	pending, err := PendingClaimNotices(ctx, db, a.RequesterSession)
	require.NoError(t, err)
	require.NotEmpty(t, pending)
}

// The executor's view: what its cleared_for covered, and whatever the owner
// signed -- never an uncleared request that got no signature.
func TestListWarrants_ExecutorSeesClearedOrSigned(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	cleared := wtWarrant(t, db, WarrantTierAutomatic, true)
	hidden := wtWarrant(t, db, WarrantTierSigned, false)
	declined := wtWarrant(t, db, WarrantTierSigned, false)
	_, err := TransitionWarrant(ctx, db, declined.ID, []string{WarrantRequested}, WarrantDeclined, WarrantActor{Kind: WarrantByOwner}, "", wtNow)
	require.NoError(t, err)
	signed := wtWarrant(t, db, WarrantTierSigned, false)
	_, err = SignWarrants(ctx, db, WarrantProof{Warrant: signed.ID, Kind: WarrantProofSSHSIG, Proof: []byte(`{}`),
		Checked: WarrantProofFormat, AddedAt: wtNow}, nil, WarrantActor{Kind: WarrantByOwner})
	require.NoError(t, err)
	expiredSigned := wtWarrant(t, db, WarrantTierSigned, false)
	_, err = SignWarrants(ctx, db, WarrantProof{Warrant: expiredSigned.ID, Kind: WarrantProofSSHSIG, Proof: []byte(`{}`),
		Checked: WarrantProofFormat, AddedAt: wtNow}, nil, WarrantActor{Kind: WarrantByOwner})
	require.NoError(t, err)
	expired, err := ExpireWarrants(ctx, db, wtNow.Add(2*time.Hour))
	require.NoError(t, err)
	require.Len(t, expired, 4, "the requested and signed warrants past their expiry; the declined one is final")

	rows, err := ListWarrants(ctx, db, WarrantFilter{Executor: "example-code-host", ClearedOnly: true})
	require.NoError(t, err)
	var ids []string
	for _, w := range rows {
		ids = append(ids, w.ID)
	}
	require.ElementsMatch(t, []string{cleared.ID, signed.ID, expiredSigned.ID}, ids)
	require.NotContains(t, ids, hidden.ID)
	require.NotContains(t, ids, declined.ID)
}

// Declaring a catalog: the same bytes change nothing; a new version
// supersedes the requested warrants made under another, and an executor
// may not take over another's catalog.
func TestDeclareWarrantCatalog(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	v1 := WarrantCatalog{Hash: "c0", Name: "example-code-host", Executor: "example-code-host", Canonical: []byte(`{"v":1}`)}
	d, err := DeclareWarrantCatalog(ctx, db, v1, wtNow)
	require.NoError(t, err)
	require.True(t, d.Changed)
	w := wtWarrant(t, db, WarrantTierSigned, false)
	d, err = DeclareWarrantCatalog(ctx, db, v1, wtNow)
	require.NoError(t, err)
	require.False(t, d.Changed)

	v2 := WarrantCatalog{Hash: "c1", Name: "example-code-host", Executor: "example-code-host", Canonical: []byte(`{"v":2}`)}
	d, err = DeclareWarrantCatalog(ctx, db, v2, wtNow)
	require.NoError(t, err)
	require.True(t, d.Changed)
	require.Len(t, d.Superseded, 1)
	require.Equal(t, w.ID, d.Superseded[0].ID)
	cur, ok, err := CurrentWarrantCatalog(ctx, db, "example-code-host")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "c1", cur.Hash)

	_, err = DeclareWarrantCatalog(ctx, db, WarrantCatalog{Hash: "c2", Name: "example-code-host", Executor: "example-other",
		Canonical: []byte(`{"v":3}`)}, wtNow)
	require.Error(t, err)

	// Back to v1: it is current again, its old row reused.
	d, err = DeclareWarrantCatalog(ctx, db, v1, wtNow)
	require.NoError(t, err)
	require.True(t, d.Changed)
	cur, _, err = CurrentWarrantCatalog(ctx, db, "example-code-host")
	require.NoError(t, err)
	require.Equal(t, "c0", cur.Hash)
}

// A warrant notice names the warrant, its catalog/action and how to read
// it, and never its params.
func TestWarrantNoticeText(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	w := wtWarrant(t, db, WarrantTierSigned, false)
	_, err := TransitionWarrant(ctx, db, w.ID, []string{WarrantRequested}, WarrantDeclined, WarrantActor{Kind: WarrantByOwner}, "", wtNow)
	require.NoError(t, err)
	notices, err := DeliverClaimNotices(ctx, db, []string{w.RequesterSession}, wtNow)
	require.NoError(t, err)
	require.Len(t, notices, 1)
	texts := ClaimNoticeTexts(ctx, db, notices)
	require.Len(t, texts, 1)
	require.Contains(t, texts[0], "Warrant declined: ")
	require.Contains(t, texts[0], w.ID)
	require.Contains(t, texts[0], "example-code-host/create_change")
	require.Contains(t, texts[0], "warrant_list id="+w.ID)
}
