package console

import (
	"context"
	"fmt"
	"strconv"

	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
)

// Reach, judged (plan:console-next S6). Reach was a share of every active
// memory against a fixed 55% target, at every window: a number the owner
// could not move, failing on the first screen. Now:
//
//   - it is a share of the memories that could have reached an agent: those a
//     session in the window could have received, by the briefing's own rule
//     (retrieve.MemoryFlows, store.ReachOver). A window nobody worked in has
//     no reach, so each window differs for a reason;
//   - it has no target. What the owner can do about a low one is a cause on
//     Review's ledger (passed over), and every reach figure links there;
//   - a delta against the prior window stays only where both sides divide by
//     the same number (a project's page).

// ledgerHref is where a reach figure sends its reader: the ledger, whose
// passed-over cause can be decided. That cause has a row only while something
// was passed over, so the link names the ledger, which is always there.
const ledgerHref = "/console/gardener#ledger"

// reachVital is the Knowledge sky's reach vital over the window: how many of
// the memories that could have reached an agent did, with Review's ledger as
// its next step. It carries no delta: the prior window's reach was over
// another set of projects, and a chip comparing the two would be a verdict on
// which projects were worked in.
func reachVital(surfaced, could int, report store.RetrievalReport, win store.RetrievalWindow) vital {
	reach := vital{Label: "Memory reach", Icon: "gauge", Sub: "no session in this window, so nothing could have reached an agent",
		Href: ledgerHref, HrefTitle: "What kept memories from agents, on Review"}
	if could > 0 {
		reach.Value = strconv.Itoa(percent(surfaced, could)) + "%"
		reach.Sub = fmt.Sprintf("%d of %d memories that could have reached an agent did", surfaced, could)
		reach.Band = reachBand(win)
		reach.Spark = spark{Points: report.SurfacedTrend, Label: "Distinct memories that reached an agent per period"}
	}
	return reach
}

// reachBand says what a reach over projects is a share of.
func reachBand(win store.RetrievalWindow) band {
	return noteBand("of the memories a session in " + win.Label + " could have received")
}

// memoryFlows is which projects' sessions each project's memories reach, as
// the briefing gives them under the knobs in force.
func (s *Service) memoryFlows(ctx context.Context) (store.MemoryFlows, error) {
	cfg, _, err := store.BriefingConfig(ctx, s.db(ctx), s.cfg.BriefingCfg)
	if err != nil {
		return store.MemoryFlows{}, err
	}
	return retrieve.MemoryFlows(ctx, s.db(ctx), cfg)
}

// sessionScopes is where a memory could have reached an agent in the window.
func (s *Service) sessionScopes(ctx context.Context, win store.RetrievalWindow) (store.SessionScopes, error) {
	flows, err := s.memoryFlows(ctx)
	if err != nil {
		return store.SessionScopes{}, err
	}
	return store.ProjectsWithSessions(ctx, s.db(ctx), win.Since, flows)
}

// projectReachBand is the line under a project's reach: nothing while a
// session that could have received its memories ran in the window (the figure
// speaks, and its next step is the ledger), and the reason for a zero when
// none did.
func (s *Service) projectReachBand(ctx context.Context, project string, win store.RetrievalWindow, has bool) band {
	if !has {
		return band{}
	}
	scopes, err := s.sessionScopes(ctx, win)
	if err != nil {
		s.logger.Warn("console: project sessions in the window", "project", project, "error", err)
		return band{}
	}
	if scopes.Could(project) {
		return band{}
	}
	return noteBand("no session in " + win.Label + ": nothing could have reached an agent")
}
