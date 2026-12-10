package gardener

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
)

// A proposal that rewrites a memory -- its kind, its project -- moves what an
// owner confirmation is stamped with (core.MemoryDigest). The owner's own
// apply and undo carry a confirmation the memory read as over to what they
// write; an agent's let it lapse; nothing confirms a memory the owner had not
// confirmed, except the owner's release of an apply write screening held for
// a refuse trigger (WithConfirmation), and only while the memory reads as the
// hold judged it.

// rewriteKinds are the proposals that rewrite a memory in place or move it,
// each with its payload for m.
var rewriteKinds = []struct {
	kind    string
	payload func(m core.Memory) map[string]any
}{
	{store.ProposalRekind, func(m core.Memory) map[string]any {
		return map[string]any{"key": "rekind:" + m.ID + ":reference", "id": m.ID, "name": m.Name,
			"project": m.Project, "from": string(m.Kind), "to": string(core.KindReference)}
	}},
	{store.ProposalReproject, func(m core.Memory) map[string]any {
		return map[string]any{"key": "reproject:" + m.ID, "id": m.ID, "name": m.Name,
			"from": m.Project, "to": "example-ios"}
	}},
	{store.ProposalRelocate, func(m core.Memory) map[string]any {
		return map[string]any{"key": "relocate:" + m.ID, "id": m.ID, "name": m.Name,
			"from": m.Project, "to": "example-ios"}
	}},
}

// refuseMemory writes an active memory carrying a refuse trigger, and returns
// it as its file holds it.
func refuseMemory(t *testing.T, db *sql.DB, mgr *files.Manager, now time.Time) core.Memory {
	t.Helper()
	w, err := mgr.WriteMemory(context.Background(), core.Memory{
		ID: mustID(t), Kind: core.KindGotcha, Name: "no-make-install", Description: "never make install here",
		Project: "example-app", Body: "Use make build.\n", Created: now, Updated: now, ValidFrom: now,
		Triggers: []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: `\bmake\s+install\b`, Mode: core.TriggerModeRefuse}},
	})
	require.NoError(t, err)
	return readActive(t, db, mgr, w.ID)
}

// readActive is a memory as its file holds it now.
func readActive(t *testing.T, db *sql.DB, mgr *files.Manager, id string) core.Memory {
	t.Helper()
	idx, ok, err := store.MemoryByID(context.Background(), db, id)
	require.NoError(t, err)
	require.True(t, ok)
	m, err := mgr.Store().ReadMemory(idx.FilePath)
	require.NoError(t, err)
	return m
}

// confirmation is the owner's confirmation of id: its digest and via, both
// "" for none.
func confirmation(t *testing.T, db *sql.DB, id string) (digest, via string) {
	t.Helper()
	err := db.QueryRow(`SELECT digest, via FROM owner_confirmations WHERE item_id = ?`, id).Scan(&digest, &via)
	if err == sql.ErrNoRows {
		return "", ""
	}
	require.NoError(t, err)
	return digest, via
}

func TestRewrite_SettlesTheOwnersConfirmation(t *testing.T) {
	type setup struct {
		confirmed bool // the owner confirmed the memory as it reads before the apply
		// decide is the apply's ctx, given the memory as it reads before it.
		decide func(ctx context.Context, before core.Memory) context.Context
	}
	owner := func(ctx context.Context, _ core.Memory) context.Context { return WithActor(ctx, ByOwner) }
	release := func(ctx context.Context, before core.Memory) context.Context {
		return WithConfirmation(WithActor(ctx, ByOwner), store.ConfirmedViaRelease, core.MemoryDigest(before))
	}
	for _, rk := range rewriteKinds {
		for _, tc := range []struct {
			name string
			setup
			wantKey string // the result's confirmation key, "" for none
			wantVia string // the confirmation's via after the apply, "" for none matching the memory
		}{
			{"the owner carries a confirmation", setup{true, owner}, "confirmation_carried", store.ConfirmedViaGardener},
			{"the owner confirms nothing the owner had not", setup{false, owner}, "", ""},
			{"an agent lets it lapse", setup{true, func(ctx context.Context, _ core.Memory) context.Context {
				return WithActor(ctx, AgentActor("cc/fixer"))
			}}, "confirmation_lapsed", ""},
			{"an agent gives none", setup{false, func(ctx context.Context, _ core.Memory) context.Context {
				return WithActor(ctx, AgentActor("cc/fixer"))
			}}, "", ""},
			{"the owner's release confirms what it writes", setup{false, release}, "confirmation_given", store.ConfirmedViaRelease},
			{"the owner's release of a confirmed memory confirms it anew", setup{true, release}, "confirmation_given", store.ConfirmedViaRelease},
			{"a release judged against other content confirms nothing", setup{false, func(ctx context.Context, before core.Memory) context.Context {
				before.Body += "A line the hold never saw.\n"
				return WithConfirmation(WithActor(ctx, ByOwner), store.ConfirmedViaRelease, core.MemoryDigest(before))
			}}, "", ""},
			{"a release judged against other content still carries a confirmation", setup{true, func(ctx context.Context, before core.Memory) context.Context {
				before.Body += "A line the hold never saw.\n"
				return WithConfirmation(WithActor(ctx, ByOwner), store.ConfirmedViaRelease, core.MemoryDigest(before))
			}}, "confirmation_carried", store.ConfirmedViaGardener},
			{"a confirmation asked by an agent is ignored", setup{false, func(ctx context.Context, before core.Memory) context.Context {
				return WithConfirmation(WithActor(ctx, AgentActor("cc/fixer")), store.ConfirmedViaRelease, core.MemoryDigest(before))
			}}, "", ""},
		} {
			t.Run(rk.kind+"/"+tc.name, func(t *testing.T) {
				g, mgr, cx := newApplyFixture(t)
				ctx := cx()
				now := time.Now().UTC()
				before := refuseMemory(t, g.db, mgr, now.Add(-time.Hour))
				if tc.confirmed {
					require.NoError(t, store.UpsertOwnerConfirmation(ctx, g.db, before.ID, core.MemoryDigest(before),
						store.ConfirmedViaRelease, now.Add(-time.Hour)))
				}
				p, err := store.CreateProposal(ctx, g.db, rk.kind, rk.payload(before))
				require.NoError(t, err)

				res, err := g.Apply(tc.decide(ctx, before), p.ID)
				require.NoError(t, err)
				require.Equal(t, "applied", res["status"])
				for _, key := range []string{"confirmation_carried", "confirmation_lapsed", "confirmation_given"} {
					if key == tc.wantKey {
						require.Equal(t, true, res[key], "%v", res)
					} else {
						require.NotContains(t, res, key)
					}
				}

				after := readActive(t, g.db, mgr, before.ID)
				require.NotEqual(t, core.MemoryDigest(before), core.MemoryDigest(after), "the apply rewrote what a confirmation covers")
				require.Equal(t, before.Triggers, after.Triggers, "the refuse trigger rides along")
				digest, via := confirmation(t, g.db, before.ID)
				if tc.wantVia == "" {
					require.False(t, digest != "" && core.MemoryDigestMatches(after, digest), "the memory reads unconfirmed")
					if tc.confirmed {
						require.Equal(t, store.ConfirmedViaRelease, via, "a lapsed confirmation is left as it was")
					}
					return
				}
				require.Equal(t, tc.wantVia, via)
				require.True(t, core.MemoryDigestMatches(after, digest), "the memory reads confirmed as it is now")
			})
		}
	}
}

// The owner's undo of a rekind or a move carries the confirmation back with
// it, as the undo of an add_trigger does.
func TestRewrite_TheOwnersUndoCarriesAConfirmation(t *testing.T) {
	for _, rk := range rewriteKinds {
		t.Run(rk.kind, func(t *testing.T) {
			g, mgr, cx := newApplyFixture(t)
			ctx := WithActor(cx(), ByOwner)
			now := time.Now().UTC()
			before := refuseMemory(t, g.db, mgr, now.Add(-time.Hour))
			require.NoError(t, store.UpsertOwnerConfirmation(ctx, g.db, before.ID, core.MemoryDigest(before),
				store.ConfirmedViaRelease, now.Add(-time.Hour)))
			p, err := store.CreateProposal(ctx, g.db, rk.kind, rk.payload(before))
			require.NoError(t, err)
			_, err = g.Apply(ctx, p.ID)
			require.NoError(t, err)

			require.NoError(t, g.Undo(ctx, p.ID))
			restored := readActive(t, g.db, mgr, before.ID)
			require.Equal(t, core.MemoryDigest(before), core.MemoryDigest(restored), "the undo restores the content")
			digest, via := confirmation(t, g.db, before.ID)
			require.Equal(t, store.ConfirmedViaGardener, via)
			require.True(t, core.MemoryDigestMatches(restored, digest), "and it still reads confirmed")
		})
	}
}
