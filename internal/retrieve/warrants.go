package retrieve

import (
	"context"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// The WARRANTS line of the owner's own briefings (the warrants optional
// feature, under peer_auth): how many warrants wait for the owner's signature,
// and where to sign them. A requester waits until the owner signs, and the
// owner's agents are where the owner is looking, so their briefing says so as
// the console's Warrants badge does: the same count, through the caller's view.

// warrantsPath is the console's Warrants screen, where the owner signs.
const warrantsPath = "/console/warrants"

// SetWarrants says whether warrants exist on this daemon: serve sets it when
// it builds the warrants service, which it does only under peer_auth. Off --
// the default, and always without peer_auth -- the briefing never reads
// warrants, whatever the feature's switch says, as the console offers no
// Warrants screen then either. Wiring-time, like the other setters.
func (s *Service) SetWarrants(on bool) { s.warrants = on }

func warrantProject(w store.Warrant) string { return w.Project }

// warrantsLine is the owner briefing's WARRANTS line, or "": warrants exist
// and are on, the caller is the owner (a restricted account and an executor
// never read it), and at least one warrant waits for a signature. It counts
// what the console's badge and its Overview item count
// (store.WarrantsAwaitingSignature, over store.Warrant.AwaitsSignature), each
// warrant's project judged against the caller's view, so a locked project's
// warrants count only under the owner's lease on it. A failed read costs the
// line, never the briefing.
func (s *Service) warrantsLine(ctx context.Context, feats func() config.Features) string {
	if !s.warrants || !access.OwnerOnly(ctx) || !features.Enabled(feats(), features.Warrants) {
		return ""
	}
	rows, err := store.WarrantsAwaitingSignature(ctx, s.db, time.Now())
	if err != nil {
		s.logger.Warn("retrieve: warrants unavailable, briefing omits the warrants line", "error", err)
		return ""
	}
	n := len(reachable(ctx, rows, warrantProject))
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("\nWARRANTS: %d awaiting your signature -- %s\n", n, warrantsPath)
}
