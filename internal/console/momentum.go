package console

// Momentum's console-side helpers for project maturity stages: evaluation
// and its latch, crossing events, and the glyph the board rows and the
// project detail header share.

import (
	"context"
	"fmt"
	"html/template"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// projectStages evaluates the momentum maturity stages for the given board
// rows, failure-soft -- an error costs the glyphs (nil), never the page. Latch
// advances are recorded as project.stage_reached events, once per crossing by
// construction (the latch only moves forward, and a project it first sees is
// seeded rather than crossed).
//
// The last stage asks how far a project's memories reach, so rows whose board
// was read without the reach over win (reach false) get it here. While it is
// still being read there are no marks, and nothing is judged: a stage judged
// without it is one too low, and it would be kept as the project's own.
func (s *Service) projectStages(ctx context.Context, rows []store.ProjectBoardRow, win store.RetrievalWindow, now time.Time, reach bool) map[string]store.ProjectStageInfo {
	if !reach {
		report, ok, err := s.retrievalReportSoon(ctx, win)
		if err != nil {
			s.logger.Warn("console: project stages: reach", "error", err)
			return nil
		}
		if !ok {
			return nil
		}
		rows = store.WithReach(rows, report)
	}
	events, ok, err := s.eventsByProject(ctx)
	if err != nil {
		s.logger.Warn("console: project stages", "error", err)
		return nil
	}
	if !ok {
		return nil
	}
	stages, crossings, err := store.EvaluateProjectStagesOver(ctx, s.db(ctx), s.writeDB(), rows, events, now)
	if err != nil {
		s.logger.Warn("console: project stages", "error", err)
		return nil
	}
	if s.cfg.Events != nil {
		for _, c := range crossings {
			if _, err := s.eventLog(ctx).Record(ctx, core.Event{
				Kind: core.EventProjectStage, ProjectSlug: c.Project,
				Payload: map[string]any{"stage": string(c.To), "from": string(c.From)},
			}); err != nil {
				s.logger.Warn("console: record stage crossing", "project", c.Project, "error", err)
			}
		}
	}
	return stages
}

// glintKind reports whether an event kind is one of the momentum-born
// celebration kinds whose row on Now's wire wears the mom-glint class -- the
// hook the live-arrival wash rides (see console.css): projectStages here, the
// first-reuse latch and the milestone ledger in store.
func glintKind(kind string) bool {
	return kind == string(core.EventMemoryFirstReuse) || kind == string(core.EventProjectStage) ||
		kind == string(store.EventMilestoneReached)
}

// stageIcons maps each stage to its Lucide glyph.
var stageIcons = map[store.ProjectStage]string{
	store.StageSeedling:    "circle",
	store.StageSprouting:   "sprout",
	store.StageEstablished: "leaf",
	store.StageDeepRooted:  "tree-pine",
}

// stageGlyph renders a maturity stage as the small pill both surfaces share:
// the stage's glyph and name, with the "why not the next stage yet" progress
// in the title so the owner can see what the project is growing toward.
func stageGlyph(info store.ProjectStageInfo, now time.Time) template.HTML {
	icon := icon(stageIcons[info.Stage])
	return template.HTML(fmt.Sprintf(`<span class="mom-stage" data-stage="%s" title="%s">%s%s</span>`,
		template.HTMLEscapeString(string(info.Stage)),
		template.HTMLEscapeString(stageTitle(info, now)),
		icon, template.HTMLEscapeString(string(info.Stage))))
}

// stageTitle composes the tooltip: the stage held, and -- below the top stage
// -- the exact bars the next one asks for beside where the project stands,
// from the same exported constants the computation reads.
func stageTitle(info store.ProjectStageInfo, now time.Time) string {
	age := info.Inputs.AgeDays(now)
	state := fmt.Sprintf("now %dd, %s, %s", age,
		plural(info.Inputs.Memories, "memory", "memories"), plural(info.Inputs.Events, "event", "events"))
	if info.Inputs.HasReach {
		state += fmt.Sprintf(", %d%% reach", info.Inputs.ReachRate)
	}
	switch info.Stage {
	case store.StageDeepRooted:
		return "deep-rooted: " + state
	case store.StageEstablished:
		return fmt.Sprintf("established: deep-rooted at %dd, %d memories, %d events, %d%%+ reach (%s)",
			store.StageDeepRootedMinAgeDays, store.StageDeepRootedMinMemories,
			store.StageDeepRootedMinEvents, store.StageDeepRootedMinReachPct, state)
	case store.StageSprouting:
		return fmt.Sprintf("sprouting: established at %dd, %d memories, %d events (%s)",
			store.StageEstablishedMinAgeDays, store.StageEstablishedMinMemories,
			store.StageEstablishedMinEvents, state)
	default:
		return fmt.Sprintf("seedling: sprouting at %dd, %d memories, %d events (%s)",
			store.StageSproutingMinAgeDays, store.StageSproutingMinMemories,
			store.StageSproutingMinEvents, state)
	}
}
