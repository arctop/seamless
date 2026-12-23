package console

// Tool-time rules (the tool_rules optional feature) in the console: the
// Settings row's data-kept line and chip and its prompt for an agent, a
// memory's triggers and match count on its own page while the feature is on,
// the owner's Confirm this content there while write screening is on too,
// and the rule.matched event's sentence. Home's getting-started path offers the
// feature with the others and says that it needs this prompt too
// (firstRunChoiceFor). The triggers themselves are written by agents
// (memory_write, memory_edit) or by hand in the memory's file; the console
// only shows them.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// featurePrompt is a feature row's prompt for an agent: a step the switch
// cannot take on its own, which an agent takes on each computer for the owner.
type featurePrompt struct {
	// Summary is the fold's line, and Lead the sentence above the prompt.
	Summary string
	Lead    string
	// Text is the prompt itself, what the Copy button copies.
	Text string
	// Open shows it unfolded: the switch just changed.
	Open bool
}

// The tool rules row's prompts. The switch turns the daemon's matching on and
// off at once, but the PreToolUse hook that asks it lives in Claude Code's
// settings on each computer: install-hooks writes it only while the feature
// is on, and an administrator's managed settings carry it only when their
// install says so. So the console hands the owner a prompt for an agent, which
// works from doctor's own rows rather than from what this page could guess
// about the computer it runs on, and never runs sudo: the managed settings
// are the administrator's.
const (
	toolRulesAddPrompt = "Seamless's tool-time rules are on. They check each Bash command an agent runs against the triggers memories carry, " +
		"through one Claude Code hook: PreToolUse on Bash and Monitor, `seam hook pre-tool-use`, which `seamlessd install-hooks` writes only while the feature is on. " +
		"Please add it on this computer:\n\n" +
		"1. Run `seamlessd doctor` (the seamlessd beside the seam that Seamless's hooks run, if it is not on PATH) and read its \"tool rules hook\" and \"hooks\" rows.\n" +
		"2. Run `seamlessd install-hooks --client claude --mcp=false --skills=false`. It rewrites only Seamless's own hooks in my Claude Code settings and leaves every other hook alone, " +
		"and it adds this one unless Claude Code's managed settings already carry it. If Seamless's other hooks in my settings name a --config or a seam path, pass the same --config and --seam.\n" +
		"3. If Claude Code's managed settings carry Seamless's other hooks but not this one, it belongs there too, so that every account's agents get it. " +
		"That file is an administrator's: find how this computer installs it, prepare that step, and give me the exact commands to run. Do not run sudo yourself. " +
		"Once the managed settings carry it, run step 2 again: it removes my own copy, which would otherwise run twice.\n" +
		"4. Run `seamlessd doctor` again and tell me what the \"tool rules hook\" row says now.\n" +
		"5. Claude Code reads its hooks when a session starts: tell me which running sessions need a restart, mine and any unattended agents'.\n"
	toolRulesRemovePrompt = "Seamless's tool-time rules are off. Their Claude Code hook (PreToolUse on Bash and Monitor, `seam hook pre-tool-use`) now starts seam before every Bash and Monitor command for nothing. " +
		"Please remove it on this computer:\n\n" +
		"1. Run `seamlessd doctor` (the seamlessd beside the seam that Seamless's hooks run, if it is not on PATH) and read its \"tool rules hook\" row. " +
		"No such row means no hook is left in the settings it reads.\n" +
		"2. If the row names my Claude Code settings or a project's, run `seamlessd install-hooks --client claude --mcp=false --skills=false`, " +
		"with `--settings <file>` for a project's .claude/settings.json. With the feature off it removes this hook and leaves every other hook alone. " +
		"If Seamless's other hooks in that file name a --config or a seam path, pass the same --config and --seam.\n" +
		"3. If the row names Claude Code's managed settings, that file is an administrator's: find how this computer installs it, " +
		"prepare the step that leaves the hook out, and give me the exact commands to run. Do not run sudo yourself.\n" +
		"4. Run `seamlessd doctor` again and tell me what it says now.\n" +
		"5. A running session keeps the hooks it started with: tell me which running sessions need a restart, mine and any unattended agents'.\n"
)

// toolRulesPrompt gives the tool rules row its prompt for an agent. Just
// switched (the features form's save or reset changed it), the prompt is open:
// the one that adds the hook while the feature is on, the one that removes it
// while it is off. On and not just switched, the adding prompt stays folded
// under the row, for a computer set up later. Off and not just switched, the
// row has none: nothing says a hook is left to remove, and doctor tells.
func toolRulesPrompt(cards []featureCard, switched bool) []featureCard {
	for i := range cards {
		c := &cards[i]
		if c.Key != string(features.ToolRules) {
			continue
		}
		c.SwitchNote = "Claude Code's hook does not follow it by itself: copy the prompt below into an agent."
		if !c.Enabled && !switched {
			continue
		}
		if c.Enabled {
			c.Prompt = &featurePrompt{
				Summary: "Claude Code's hook: a prompt for your agent",
				Lead: "Tool-time rules check commands through a Claude Code hook, which each computer installs. " +
					"Paste this into an agent on every computer whose Claude Code uses this Seamless.",
				Text: toolRulesAddPrompt,
				Open: switched,
			}
			continue
		}
		c.Prompt = &featurePrompt{
			Summary: "Remove Claude Code's hook: a prompt for your agent",
			Lead: "With tool-time rules off, their Claude Code hook starts seam before every Bash and Monitor command for nothing. " +
				"Paste this into an agent on every computer that installed it.",
			Text: toolRulesRemovePrompt,
			Open: true,
		}
	}
	return cards
}

// toolRulesKept fills the tool rules row's data-kept line and chip from the
// triggers index. featureDataKept reads only the nav counts, and the triggers
// are counted here, on the Settings page alone.
func (s *Service) toolRulesKept(ctx context.Context, cards []featureCard) []featureCard {
	for i := range cards {
		if cards[i].Key != string(features.ToolRules) {
			continue
		}
		counts, err := store.CountMemoryTriggers(ctx, s.db(ctx))
		if err != nil {
			s.logger.Warn("console: settings trigger count", "error", err)
			return cards
		}
		c := &cards[i]
		c.DataKept, c.Kept = toolRulesDataKept(counts)
		c.Hint = featureHint(c.Blurb, c.WhenOff, c.Kept, c.DataKept)
		c.HintPlain = featureHint(c.Blurb, c.WhenOffPlain, c.Kept, c.DataKept)
	}
	return cards
}

// toolRulesDataKept is the row's data-kept line and chip for counts. Turning
// the feature off deletes no trigger: they stay in the memories' files.
func toolRulesDataKept(counts store.TriggerCounts) (line, chip string) {
	if counts.Triggers == 0 {
		return "No triggers yet.", ""
	}
	return fmt.Sprintf("Data kept: %s on %s; turning this off deletes none of them.",
			plural(counts.Triggers, "trigger", "triggers"), plural(counts.Memories, "memory", "memories")),
		plural(counts.Triggers, "trigger", "triggers") + " kept"
}

// memoryTriggerFact is one of a memory's triggers as its page shows it.
type memoryTriggerFact struct {
	// Label is the trigger in a few words: "Bash: make install (refuse)".
	Label string
	// Message is the line the agent is shown when it matches, "" when the
	// memory's description is shown instead.
	Message string
	// Skipped is why the index does not apply it, "" when it does.
	Skipped string
}

// fillToolRules adds a memory's triggers and match count to its page while
// tool-time rules are on, and the owner's Confirm this content when it
// applies (confirmOffer). Off, the page is what it was before triggers
// existed. A failed read leaves them out, with a warning.
func (s *Service) fillToolRules(ctx context.Context, item *memoryItem, d memoryDetail) {
	fs := s.effectiveFeatures(ctx)
	if !features.Enabled(fs, features.ToolRules) {
		return
	}
	id := d.ID
	rows, err := store.MemoryTriggerRows(ctx, s.db(ctx), id)
	if err != nil {
		s.logger.Warn("console: memory triggers", "id", id, "error", err)
		return
	}
	if features.Enabled(fs, features.Screening) {
		item.Confirm = s.confirmOffer(ctx, d, rows)
	}
	for _, r := range rows {
		fact := memoryTriggerFact{Skipped: r.Problem}
		switch {
		case r.Position < 0:
			fact.Label = "triggers: unreadable"
		case r.Problem != "":
			fact.Label = fmt.Sprintf("trigger %d: skipped", r.Position+1)
		default:
			fact.Label = fmt.Sprintf("%s: %s (%s)", r.Tool, snippet(r.Command, 60), r.Mode)
			fact.Message = r.Message
		}
		item.Triggers = append(item.Triggers, fact)
	}
	n, err := store.RuleMatchCount(ctx, s.db(ctx), id)
	if err != nil {
		s.logger.Warn("console: memory rule matches", "id", id, "error", err)
		return
	}
	item.RuleMatches = n
}

// memoryConfirmOffer is Confirm this content on a memory's page: the digest
// of the content the page shows, which the form sends back, so the owner
// confirms exactly what they read (screening.ConfirmContent).
type memoryConfirmOffer struct {
	Digest string
}

// confirmOffer is a memory page's Confirm this content, or nil. A refuse
// trigger takes effect only on content the owner confirmed, and an agent's
// write that leaves one is held for the owner's release, which confirms it.
// This covers a memory with nothing held: one changed before such writes
// were held. It is offered on an active memory whose file was read for the
// page, with a refuse trigger the index applies, whose content the owner has
// not confirmed, and that is not in drift quarantine (Accept on Held lifts
// that, and confirms it).
func (s *Service) confirmOffer(ctx context.Context, d memoryDetail, rows []store.TriggerRow) *memoryConfirmOffer {
	if s.cfg.Screening == nil || d.Status != "active" || d.file.ID != d.ID {
		return nil
	}
	if !slices.ContainsFunc(rows, func(r store.TriggerRow) bool { return r.Problem == "" && r.Mode == core.TriggerModeRefuse }) {
		return nil
	}
	confirmed, err := store.OwnerConfirmations(ctx, s.db(ctx), []string{d.ID})
	if err != nil {
		s.logger.Warn("console: memory owner confirmation", "id", d.ID, "error", err)
		return nil
	}
	if digest, ok := confirmed[d.ID]; ok && core.MemoryDigestMatches(d.file, digest) {
		return nil
	}
	if rec, ok, err := store.CorpusRecordByPath(ctx, s.db(ctx), d.FilePath); err != nil {
		s.logger.Warn("console: memory corpus record", "id", d.ID, "error", err)
		return nil
	} else if ok && rec.Drifted() {
		return nil
	}
	return &memoryConfirmOffer{Digest: core.MemoryDigest(d.file)}
}

// memoryConfirm is the owner's Confirm this content: the memory's content,
// as its page showed it (digest=), stamped owner-confirmed, so a refuse
// trigger it carries refuses from then on. A memory that changed since, or
// went into drift quarantine, is refused with why, and nothing is recorded.
func (s *Service) memoryConfirm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.cfg.Screening == nil || s.cfg.Files == nil {
		s.serverError(w, r, errors.New("console: write screening is not wired on this daemon"))
		return
	}
	id := r.PathValue("id")
	back := libBack(r.PostFormValue("next"), memoriesListPath+"/"+id)
	idx, ok, err := store.MemoryByID(ctx, s.db(ctx), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		s.notFound(w, r, "No memory with id "+id+".")
		return
	}
	if !idx.Active() {
		libRefuse(w, r, back, &libRefusal{msg: "Not confirmed: " + idx.Name + " is no longer active."})
		return
	}
	digest := r.PostFormValue("digest")
	if digest == "" {
		libRefuse(w, r, back, &libRefusal{msg: "Not confirmed: digest= names no content. Confirm from the memory's own page."})
		return
	}
	err = s.cfg.Screening.ConfirmContent(ctx, idx.FilePath, digest)
	switch {
	case errors.Is(err, screening.ErrContentMoved):
		libRefuse(w, r, back, &libRefusal{msg: "Not confirmed: " + idx.Name +
			" changed after this page showed it. Read it again, then confirm what it says now."})
		return
	case errors.Is(err, screening.ErrInQuarantine):
		libRefuse(w, r, back, &libRefusal{msg: "Not confirmed: " + idx.Name +
			" changed outside Seamless. Accept it on the Held writes screen, which confirms it."})
		return
	case errors.Is(err, screening.ErrNotCorpus):
		s.notFound(w, r, "No memory file for "+id+".")
		return
	case err != nil:
		s.serverError(w, r, fmt.Errorf("console: confirm memory: %w", err))
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"id": idx.ID, "name": idx.Name, "confirmed": true})
		return
	}
	http.Redirect(w, r, withNotice(back, "Confirmed: "+idx.Name+" as it reads now. Its refuse triggers refuse; any later change lapses the confirmation."),
		http.StatusSeeOther)
}

// ruleMatchedSummary is a rule.matched event's sentence: what the rule did at
// the command. The event never carries the command, so neither does this.
func ruleMatchedSummary(p map[string]any) string {
	tool := payloadStr(p, "tool")
	if tool == "" {
		tool = "tool"
	}
	switch {
	case payloadStr(p, "outcome") == "refused":
		return "rule refused a " + tool + " command"
	case payloadStr(p, "mode") == core.TriggerModeRefuse:
		return "unconfirmed refuse rule warned at a " + tool + " command"
	default:
		return "rule warned at a " + tool + " command"
	}
}
