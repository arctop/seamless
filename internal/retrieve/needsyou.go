package retrieve

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/ownerneeds"
)

// The NEEDS YOU line of the owner's own briefings: how many things wait on
// the owner right now, kind by kind, and the screen that answers them. An
// agent or a plan is stopped behind each one, and the owner's agents are
// where the owner is looking, so it reaches them with no browser open. It is
// the count the console's Home badge and its tab title show, from the
// same predicates (internal/ownerneeds), through the caller's view.

// needsYouPath is where the console lists what waits on the owner: Home, its
// first screen.
const needsYouPath = "/console/"

// needsYouWords is the line's kinds in the order it names them, each with its
// singular and plural. Warrants are the one kind of ownerneeds.Kinds left out:
// they have a line of their own (warrantsLine), with the screen that signs
// them, and a count named twice would read as two things. So this line and
// that one add up to the console's number.
var needsYouWords = []struct{ kind, one, many string }{
	{ownerneeds.Gates, "answer", "answers"},
	{ownerneeds.Access, "access request", "access requests"},
	{ownerneeds.Held, "held write", "held writes"},
	{ownerneeds.Locks, "lock declaration", "lock declarations"},
	{ownerneeds.Proposed, "proposed task", "proposed tasks"},
	{ownerneeds.Plans, "plan to approve", "plans to approve"},
	{ownerneeds.Lapsed, "lapsed claim", "lapsed claims"},
	{ownerneeds.Unclaimed, "task with no claim", "tasks with no claim"},
	{ownerneeds.Conversation, "board conversation", "board conversations"},
	{ownerneeds.Device, "device pairing", "device pairings"},
}

// SetOwnerQueues says which of the owner's queues this daemon has, as the
// console's own wiring says it (console.Config). The zero value, the default,
// is a daemon without peer_auth and without access requests. Wiring-time,
// like the other setters.
func (s *Service) SetOwnerQueues(d ownerneeds.Daemon) { s.ownerQueues = d }

// needsYouLine is the owner briefing's NEEDS YOU line, or "": the caller is
// the owner (a restricted account and an executor never read it) and at least
// one thing waits on them. Each row is judged against the caller's view, so a
// locked project's gates, claims, plans and holds count only under the
// owner's lease on it, and the line names kinds and numbers only. A failed
// read costs the line, never the briefing: a number short of what waits would
// be a wrong one.
//
// The reader is an agent, so the line says whose the answers are: a gate on
// the owner is not the session's to clear.
func (s *Service) needsYouLine(ctx context.Context, feats func() config.Features) string {
	if !access.OwnerOnly(ctx) {
		return ""
	}
	src := ownerneeds.SourcesFor(feats(), s.ownerQueues)
	src.Warrants = false // warrantsLine's
	failed := false
	reader := ownerneeds.Reader{DB: s.db, Now: time.Now(), Failed: func(what string, err error) {
		failed = true
		s.logger.Warn("retrieve: "+what+" unavailable, briefing omits the needs-you line", "error", err)
	}}
	if _, ok := access.FromContext(ctx); ok {
		reader.Visible = func(project string) bool { return access.Visible(ctx, project) }
	}
	counts, _ := reader.Count(ctx, src)
	if failed {
		return ""
	}
	var waiting []string
	for _, w := range needsYouWords {
		if n := counts[w.kind]; n > 0 {
			waiting = append(waiting, countNoun(n, w.one, w.many))
		}
	}
	if len(waiting) == 0 {
		return ""
	}
	return fmt.Sprintf("\nNEEDS YOU: %s -- the owner answers at %s\n", strings.Join(waiting, ", "), needsYouPath)
}
