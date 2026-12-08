package storetest

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// FamilyChange previews change and applies it as the owner confirms it
// (store.PreviewFamilyChange, store.ApplyFamilyChange): the one path a fenced
// family is built by, so a test's family is exactly one the owner could
// build.
func FamilyChange(tb testing.TB, db *sql.DB, change store.FamilyChange) store.FamilyChangeRecord {
	tb.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	p, err := store.PreviewFamilyChange(ctx, db, change, now)
	if err != nil {
		tb.Fatalf("storetest.FamilyChange: preview %+v: %v", change, err)
	}
	rec, err := store.ApplyFamilyChange(ctx, db, change, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, now)
	if err != nil {
		tb.Fatalf("storetest.FamilyChange: apply %+v: %v", change, err)
	}
	return rec
}

// FenceFamily registers each project of members with its own isolation (open
// for a plain member, confidential or sealed for a compartment) and fences
// them as the family name at level.
func FenceFamily(tb testing.TB, db *sql.DB, name string, level core.Isolation, members map[string]core.Isolation) {
	tb.Helper()
	ctx := context.Background()
	slugs := make([]string, 0, len(members))
	for slug, own := range members {
		if _, err := store.EnsureProject(ctx, db, slug, slug); err != nil {
			tb.Fatalf("storetest.FenceFamily: register %s: %v", slug, err)
		}
		if own != "" && own != core.IsolationOpen {
			if err := store.SetProjectIsolation(ctx, db, slug, own); err != nil {
				tb.Fatalf("storetest.FenceFamily: isolate %s: %v", slug, err)
			}
		}
		slugs = append(slugs, slug)
	}
	FamilyChange(tb, db, store.FamilyChange{Kind: store.FamilyChangeFence, Family: name, Level: level, Members: slugs})
}
