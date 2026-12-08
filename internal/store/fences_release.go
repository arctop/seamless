package store

import (
	"context"
	"database/sql"
	"fmt"
)

// RelocationReleases reports whether moving an item from from into to
// releases it from a fenced family (FF1 section 6, row 7b): out of a
// compartment, into any other project or the global scope, or out of the
// family, from any of its members. A relocation is a read of the source plus
// a write into the destination, and the matrix judges both halves; this is
// what a family member's move adds on top of them: the item was written
// inside the fence, so it may hold the compartment's or the family's content
// whatever the item says about itself, and letting it out is a release, the
// owner's alone -- never applied by itself, and refused to an agent's apply.
//
// A move inside one unit (between plain members of one family) releases
// nothing, and nor does any move that starts outside every fenced family
// (the matrix judges those as it always has). It reads no View and no
// clearance: it is a fact about the topology as it stands now.
func RelocationReleases(ctx context.Context, db *sql.DB, from, to string) (bool, error) {
	if from == to {
		return false, nil
	}
	f, t, err := fencePair(ctx, db, from, to)
	if err != nil {
		return false, fmt.Errorf("store.RelocationReleases: %w", err)
	}
	return relocationReleases(f, t), nil
}

// relocationReleases is RelocationReleases over two fences.
func relocationReleases(from, to Fence) bool {
	if from.Family == "" || from.SameUnit(to) {
		return false
	}
	return from.Compartment || !from.SameFamily(to)
}
