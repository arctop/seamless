package console

import (
	"context"
	"fmt"
	"strconv"

	"github.com/arctop/seamless/internal/store"
)

// Reach, judged (plan:console-next S6). Reach was a share of every active
// memory against a fixed 55% target, at every window: a number the owner
// could not move, failing on the first screen. Now:
//
//   - it is a share of the memories that could have reached an agent: those
//     of projects with a session in the window (store.ReachOver). A window
//     nobody worked in has no reach, so each window differs for a reason;
//   - it has no target. What the owner can do about a low one is a cause on
//     Review's ledger (passed over), and every reach figure links there;
//   - a delta against the prior window stays only where both sides divide by
//     the same number (a project's page).

// ledgerPassedHref is where a reach figure sends its reader: the cause that
// can be decided.
const ledgerPassedHref = "/console/gardener#lg-passed-over"

// reachBand is the line under a reach figure that is over every active memory
// (Projects' summary): no judgment. It stays a function so the one place that
// would judge it is here.
func reachBand(has bool) band {
	return band{}
}

// reachVital is the Knowledge sky's reach vital over the window: how many of
// the memories that could have reached an agent did, with Review's ledger as
// its next step. It carries no delta: the prior window's reach was over
// another set of projects, and a chip comparing the two would be a verdict on
// which projects were worked in.
func reachVital(surfaced, could int, report store.RetrievalReport, win store.RetrievalWindow) vital {
	reach := vital{Label: "Memory reach", Icon: "gauge", Sub: "no session in this window, so nothing could have reached an agent",
		Href: ledgerPassedHref, HrefTitle: "What was passed over, on Review"}
	if could > 0 {
		reach.Value = strconv.Itoa(percent(surfaced, could)) + "%"
		reach.Sub = fmt.Sprintf("%d of %d memories that could have reached an agent did", surfaced, could)
		reach.Band = noteBand("of memories in projects with a session in " + win.Label)
		reach.Spark = spark{Points: report.SurfacedTrend, Label: "Distinct memories that reached an agent per period"}
	}
	return reach
}

// projectReachBand is the line under a project's reach: nothing while a
// session ran in the window (the figure speaks, and its next step is the
// ledger), and the reason for a zero when none did.
func (s *Service) projectReachBand(ctx context.Context, project string, win store.RetrievalWindow, has bool) band {
	if !has {
		return band{}
	}
	scopes, err := store.ProjectsWithSessions(ctx, s.db(ctx), win.Since)
	if err != nil {
		s.logger.Warn("console: project sessions in the window", "project", project, "error", err)
		return band{}
	}
	if scopes.Could(project) {
		return band{}
	}
	return noteBand("no session in " + win.Label + ": nothing could have reached an agent")
}
