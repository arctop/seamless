package console

import (
	"context"
	"time"

	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// The parts of Seamless that need the owner's attention, read cheaply: the
// ones the System section draws as "Needs you" (partWarn), without the
// rest of its page. The Settings list says how System stands with it, and
// Home's health line names the part (partFacts). A test holds the two to one
// answer (TestPartsInTrouble_AreWhatSystemMarks).

// partTrouble is one such part.
type partTrouble struct {
	// ID and Label are the part's, as systemData has them.
	ID, Label string
	// Text is what is wrong, in a few words, for Home's health line; "" when
	// Home says it another way already: a request and a held write are items
	// of its queue, and an old backup, a new release and keyword-only recall
	// are facts of the same line.
	Text string
	// Title is the hover, and Href where it is mended or explained.
	Title, Href string
}

// hookFailedWords says how many hook calls failed in the last 24 hours: one
// figure in one wording, on Home's health line and on the System section's
// Hooks part.
func hookFailedWords(n int) string {
	return plural(n, "hook call", "hook calls") + " failed in the last 24 hours"
}

// partHref is a part's row on the System section.
func partHref(id string) string {
	sec, _ := settingsSectionByID("system")
	return sec.Href() + "#part-" + id
}

// partsInTrouble lists the parts that need attention, in the System section's
// order. A read that fails costs its part, never the page.
func (s *Service) partsInTrouble(ctx context.Context, now time.Time) []partTrouble {
	var out []partTrouble
	if s.cfg.APIKey == "" && !s.cfg.Deployment.PeerAuth {
		out = append(out, partTrouble{ID: "mcp", Label: "MCP", Text: "MCP refuses every call", Title: "No bearer key is set", Href: partHref("mcp")})
	}
	if f := s.hookFailures(ctx, now); f.Calls > 0 {
		out = append(out, partTrouble{ID: "hooks", Label: "Hooks", Text: hookFailedWords(f.Calls), Title: hookCost(f), Href: partHref("hooks")})
	}
	if s.cfg.Approvals != nil || s.grantsOn(ctx) {
		pending, err := store.PendingAccessApprovals(ctx, s.writeDB(), now)
		if err != nil {
			s.logger.Warn("console: parts in trouble", "error", err)
		}
		if len(pending) > 0 {
			out = append(out, partTrouble{ID: "approvals", Label: "Approvals", Href: partHref("approvals")})
		}
	}
	if features.Enabled(s.effectiveFeatures(ctx), features.Screening) {
		held, err := store.CountPendingHolds(ctx, s.db(ctx))
		if err != nil {
			s.logger.Warn("console: parts in trouble", "error", err)
		}
		if lockdown := s.cfg.Screening != nil && s.cfg.Screening.Lockdown(ctx).On; lockdown {
			out = append(out, partTrouble{ID: "screening", Label: "Write screening", Text: "lockdown is on",
				Title: "Every agent write is held until you lift it", Href: "/console/held"})
		} else if held > 0 {
			out = append(out, partTrouble{ID: "screening", Label: "Write screening", Href: partHref("screening")})
		}
	}
	if s.cfg.Updates != nil {
		if st := s.cfg.Updates.Status(); st.Settings.Check {
			switch {
			case st.Available && st.Newest != nil:
				out = append(out, partTrouble{ID: "updates", Label: "Updates", Href: updatesSectionHref})
			case st.CheckError != nil:
				out = append(out, partTrouble{ID: "updates", Label: "Updates", Text: "the last update check failed",
					Title: "Updates tries again by itself", Href: updatesSectionHref})
			}
		}
	}
	out = append(out, s.embeddingsTrouble(ctx)...)
	if s.cfg.Backups != nil {
		st := s.cfg.Backups.Status()
		p := partTrouble{ID: "backups", Label: "Backups", Href: backupsSectionHref}
		switch {
		case st.Stopped:
			p.Text, p.Title = "backups stopped", "The backup service stopped after an internal error"
		case st.Failures > 0:
			p.Text, p.Title = "backups are failing", countOf(st.Failures, "automatic backup failed", "automatic backups failed in a row")
		case st.Alert(now):
			p.Text, p.Title = "backups are overdue", "No automatic backup finished for three intervals"
		}
		if p.Text != "" {
			out = append(out, p)
		}
	}
	return out
}

// embeddingsTrouble is the Embeddings part: a mistake in its settings, or
// vectors from another model than the one in use.
func (s *Service) embeddingsTrouble(ctx context.Context) []partTrouble {
	p := partTrouble{ID: "embeddings", Label: "Embeddings", Href: partHref("embeddings")}
	if !s.cfg.Embedding.Enabled {
		if s.cfg.Embedding.Misconfigured {
			return []partTrouble{p} // the line says "semantic recall off"
		}
		return nil
	}
	panel, err := s.embeddingsPanel(ctx)
	if err != nil {
		s.logger.Warn("console: parts in trouble", "error", err)
		return nil
	}
	if panel.Stale == 0 {
		return nil
	}
	p.Text = plural(panel.Stale, "vector is", "vectors are") + " from an older model"
	p.Title = "Recall by meaning leaves them out until they are made again, in Settings, Knowledge engine"
	return []partTrouble{p}
}

// hookFailures counts the hook calls that failed in the last 24 hours, through
// the request's handle.
func (s *Service) hookFailures(ctx context.Context, now time.Time) store.HookFailures {
	f, err := store.HookFailuresSince(ctx, s.db(ctx), now.Add(-24*time.Hour))
	if err != nil {
		s.logger.Warn("console: hook failures", "error", err)
	}
	return f
}

// hookCost says what the calls that failed cost the agents: the ones that
// answer an agent by what it may have gone without, the rest as the records
// they are.
func hookCost(f store.HookFailures) string {
	var parts []string
	say := func(n int, one, many string) {
		if n > 0 {
			parts = append(parts, plural(n, one, many))
		}
	}
	briefings, prompts, commands, unnamed := f.ByHook["session-start"]+f.ByHook["subagent-start"],
		f.ByHook["user-prompt-submit"], f.ByHook["pre-tool-use"], f.ByHook[""]
	say(briefings, "agent may have started without its briefing", "agents may have started without their briefing")
	say(prompts, "prompt may have missed the memories it needed", "prompts may have missed the memories they needed")
	say(commands, "command may have run without its tool-time rules check", "commands may have run without their tool-time rules check")
	say(unnamed, "is from before Seamless recorded which hook failed", "are from before Seamless recorded which hook failed")
	rest := f.Calls - briefings - prompts - commands - unnamed
	if len(parts) == 0 {
		return "No agent went without anything: only record-keeping at the end of a turn or a session was skipped"
	}
	say(rest, "skipped only record-keeping", "skipped only record-keeping")
	return joinWithAnd(parts)
}

// partFacts are Home's health line's words for the parts in trouble that the
// line and the queue do not say already, each linked to its section, with the
// level that shows the section where this one hides it.
func (s *Service) partFacts(ctx context.Context, now time.Time) []healthFact {
	lvl := s.consoleLevel(ctx).Level
	var out []healthFact
	for _, p := range s.partsInTrouble(ctx, now) {
		if p.Text == "" {
			continue
		}
		f := healthFact{Icon: "triangle-alert", Text: p.Text, Title: p.Title, Href: p.Href, Tone: "warn", Part: p.ID, Trouble: true}
		if above := aboveLevel(p.Href, lvl); above != "" {
			f.Text += " (" + above + ")"
		}
		out = append(out, f)
	}
	return out
}
