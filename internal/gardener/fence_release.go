package gardener

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/arctop/seamless/internal/store"
)

// ReleasesFromFence reports whether applying p would move an item out of a
// compartment, or out of a fenced family (store.RelocationReleases; FF1
// section 6, row 7b). Only the relocating kinds can (reproject and relocate);
// both readings of the source count -- the project the payload froze and the
// one the memory sits in now -- as ResolveProposalScope reads them, since the
// payload discloses the first and the apply would move it out of the second.
//
// Such a proposal is the owner's alone: an agent's gardener_apply refuses it
// (mcp.fenceProposal), and automatic apply never takes it -- its kinds are
// not AutoSafe, and the daemon's own read is fenced from every family member
// (autoHold). An unreadable payload is no release here: it is unattributable,
// and ResolveProposalScope already refuses it to everyone but the owner.
func ReleasesFromFence(ctx context.Context, db *sql.DB, p store.Proposal) (bool, error) {
	if p.Kind != store.ProposalReproject && p.Kind != store.ProposalRelocate {
		return false, nil
	}
	to, ok := payloadProject(p.Payload, "to")
	if !ok {
		return false, nil
	}
	var sources []string
	if from, ok := payloadProject(p.Payload, "from"); ok {
		sources = append(sources, from)
	}
	if id := payloadString(p.Payload, "id"); id != "" {
		now, found, err := memoryAnchor(ctx, db, id)
		if err != nil {
			return false, fmt.Errorf("gardener.ReleasesFromFence: %w", err)
		}
		if found {
			sources = append(sources, now)
		}
	}
	for _, from := range sources {
		released, err := store.RelocationReleases(ctx, db, from, to)
		if err != nil {
			return false, fmt.Errorf("gardener.ReleasesFromFence: %w", err)
		}
		if released {
			return true, nil
		}
	}
	return false, nil
}
