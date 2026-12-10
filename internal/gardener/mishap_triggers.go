package gardener

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/lifecycle"
	"github.com/arctop/seamless/internal/store"
)

// The mishap-trigger pass (tool-time rules, the tool_rules optional feature).
// A memory that agents' mishap reports keep naming is one that did not
// prevent what it warns against: it was in the briefing, or a recall away,
// and the agent ran the command anyway. A tool-time rule puts the memory in
// front of the agent when it runs the command. The pass finds each active
// memory with no trigger at all that at least gardener.trigger_mishaps
// reports of the last gardener.trigger_mishap_days days named, has the chat
// model draft one RE2 pattern over the Bash command line from the memory and
// the reports, and proposes adding it as a warn trigger (add_trigger), with
// the model's one line to the agent (why) as the trigger's message. Applying
// writes the trigger with mode warn whatever the payload says: a refuse takes
// effect only on a memory the owner confirmed, and is the owner's to write.
//
// Two kinds of draft are never proposed. A pattern that matches only the
// Seamless tool calls the reports quote (tasks_update ..., never seam call
// tasks_update ...) would never fire: the hook sees Bash commands alone. And
// a memory whose trigger was removed is not drafted again from the reports
// that came before the removal: like a dismissal, the removal holds until a
// newer report names the memory (triggerBlocked).
//
// The pass exists only while tool-time rules are on, and runs only with a
// chat model and both knobs above 0; otherwise it reads no report and asks
// the model nothing.
//
// The fences: a report counts for a memory only when the report's project
// may write into the memory's (the same project, or store.CanWrite), since
// the drafted pattern is made of the report's words. A confidential project's
// reports therefore never shape, or appear in, a proposal about a memory
// outside it. A project-less report (a session bound to no project) counts
// for nothing: it is no project's, and no global item either (the digest
// pass's rule).

// The pass's bounds.
const (
	// mishapTriggerMaxProposals caps the proposals one run raises, and
	// mishapTriggerMaxDrafts the completions it asks for.
	mishapTriggerMaxProposals = 3
	mishapTriggerMaxDrafts    = 5
	// mishapTriggerScanLimit bounds the reports one run reads.
	mishapTriggerScanLimit = 5000
	// mishapTriggerTimeout bounds one draft, inside the pass's own timeout.
	mishapTriggerTimeout = 30 * time.Second
	// mishapTriggerBodyBytes bounds the memory body a prompt carries.
	mishapTriggerBodyBytes = 4096
	// mishapTriggerReports is the most reports one prompt and one payload
	// list, newest first; mishapTriggerReportBytes bounds each one's text.
	mishapTriggerReports     = 10
	mishapTriggerReportBytes = 600
	// mishapTriggerWhyBytes bounds the model's one-line why, which the apply
	// writes as the trigger's message: no longer than a message may be.
	mishapTriggerWhyBytes = core.MaxTriggerMessageBytes
	// Quoted commands: the backtick spans of the listed reports' text that
	// hold a space, trimmed to quotedCommandMinBytes..quotedCommandMaxBytes,
	// at most quotedCommandMax of them; a payload lists payloadCommandsMax.
	quotedCommandMinBytes = 3
	quotedCommandMaxBytes = 500
	quotedCommandMax      = 20
	payloadCommandsMax    = 10
)

// triggerSystemPrompt asks for one pattern and the line the agent is shown,
// as JSON. It names Seamless's MCP tools (core.MCPToolNames), whose calls are
// no shell commands.
var triggerSystemPrompt = "You write one tool-time rule for a coding agent's memory. A rule is an RE2 regular " +
	"expression matched against the full command line of every Bash command an agent runs; when a command matches, " +
	"the agent is shown the rule's message and the memory's name. Write a pattern that matches the commands this " +
	"memory warns against, as the mishap reports below show agents running them, and that does not match ordinary " +
	"commands. Prefer a short pattern built from the command's distinctive words, with \\s+ between words. Write the " +
	"message to the agent who just ran a matching command, in one line of at most " +
	strconv.Itoa(core.MaxTriggerMessageBytes) + " bytes: what is wrong with the command and what to do instead, for " +
	"example \"Piping `seam lock acquire` hides a failed acquire: run it bare, then check `seam lock list --here`.\" " +
	"Answer with JSON only, no prose: {\"pattern\": \"<the RE2 regular expression>\", \"why\": \"<the message>\"}. " +
	"Seamless's MCP tool calls (" + strings.Join(core.MCPToolNames, ", ") + ") are not shell commands, and a rule " +
	"never sees them; `seam call <tool>` runs in the shell and is one. If the reports' mistakes happened in MCP tool " +
	"calls, or the memory is not about a shell command, answer {\"pattern\": \"\"}."

// quotedSpanRe is one inline code span: text between two backticks on one
// line. backtickRunRe is a run of them, read as one: the two that open a span
// which may hold a backtick, or the three of a code fence.
var (
	quotedSpanRe  = regexp.MustCompile("`([^`\r\n]+)`")
	backtickRunRe = regexp.MustCompile("`{2,}")
)

// addTriggerKey is a memory's add_trigger proposal key. The key is the
// memory's stable identity and reports keep accumulating under it, so a
// dismissal is compared against the newest report (seenKeys.blockedSince).
func addTriggerKey(memoryID string) string { return store.ProposalAddTrigger + ":" + memoryID }

// toolRulesOn reports whether tool-time rules are on, read live: the stored
// console override over the file/env base. A failed read falls back to the
// base, as every live feature read does.
func (s *Service) toolRulesOn(ctx context.Context) bool {
	cfg := s.cfg.Features
	if s.db != nil {
		got, _, err := store.FeaturesConfig(ctx, s.db, cfg)
		if err != nil {
			s.logger.Warn("gardener: optional features unreadable; using the config file's", "error", err)
		}
		cfg = got
	}
	return features.Enabled(cfg, features.ToolRules)
}

// mishapTriggersOn reports whether the pass may run: tool-time rules on, both
// knobs above 0, a chat model. The pass asks it itself, so one called
// directly does nothing the run would have skipped.
func (s *Service) mishapTriggersOn(ctx context.Context) bool {
	return s.skipReason(PassMishapTrigger) == "" && s.toolRulesOn(ctx)
}

// triggerCandidate is one memory the window's reports named often enough:
// its index row and the reports that count for it, newest first.
type triggerCandidate struct {
	mem     core.Memory
	reports []store.MishapReport
}

// proposeMishapTriggers proposes a warn trigger for each memory the window's
// mishap reports keep naming, most-named first, at most
// mishapTriggerMaxProposals a run from at most mishapTriggerMaxDrafts drafts.
// A draft that comes to nothing usable is remembered (draftFailed), so the
// memory is drafted again only once a newer report names it; a provider error
// is not, so the next run asks again.
func (s *Service) proposeMishapTriggers(ctx context.Context, seen seenKeys) (int, error) {
	if !s.mishapTriggersOn(ctx) {
		return 0, nil
	}
	days := s.cfg.TriggerMishapDays
	since := s.now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	reports, err := store.ListMishaps(ctx, s.db, store.MishapFilter{Since: since, Limit: mishapTriggerScanLimit})
	if err != nil {
		return 0, err
	}
	cands, err := s.triggerCandidates(ctx, reports)
	if err != nil {
		return 0, err
	}
	if len(cands) == 0 {
		return 0, nil
	}
	candIDs := make([]string, 0, len(cands))
	for _, c := range cands {
		candIDs = append(candIDs, c.mem.ID)
	}
	removals, err := store.TriggerRemovals(ctx, s.db, candIDs)
	if err != nil {
		return 0, err
	}
	appliedOnly, err := store.AppliedOnlyProposalKeys(ctx, s.db, store.ProposalAddTrigger)
	if err != nil {
		return 0, err
	}
	// A decision on the evidence so far -- a proposal's, or a removal of the
	// memory's triggers -- or a draft that already failed on it, holds until a
	// newer report names the memory.
	open := cands[:0]
	for _, c := range cands {
		removal, removed := removals[c.mem.ID]
		if triggerBlocked(seen, appliedOnly, c, removal, removed) || s.draftHeld(c.mem.ID, c.reports[0].At) {
			continue
		}
		open = append(open, c)
	}
	if len(open) == 0 {
		return 0, nil
	}
	ids := make([]string, 0, len(open))
	for _, c := range open {
		ids = append(ids, c.mem.ID)
	}
	surfaced, err := store.CountInjections(ctx, s.db, ids, since)
	if err != nil {
		return 0, err
	}

	created, drafts := 0, 0
	for _, c := range open {
		if created == mishapTriggerMaxProposals || drafts == mishapTriggerMaxDrafts {
			break
		}
		if err := ctx.Err(); err != nil {
			return created, err
		}
		// The file is the source of truth for the triggers too: one written by
		// hand since the last index is a trigger all the same.
		full, err := s.files.Store().ReadMemory(c.mem.FilePath)
		if err != nil {
			s.logger.Warn("gardener: mishap-trigger: memory unreadable", "id", c.mem.ID, "error", err)
			continue
		}
		if !full.Active() || hasAnyTrigger(full) {
			continue
		}
		listed := c.reports[:min(len(c.reports), mishapTriggerReports)]
		ref := lifecycle.MemoryRef(full.Project, full.Name)
		drafts++
		d, err := s.draftTrigger(ctx, full, listed)
		var failed draftError
		switch {
		case errors.As(err, &failed):
			s.noteDraftFailed(c.mem.ID, c.reports[0].At)
			s.logger.Info("gardener: mishap-trigger: no usable pattern", "memory", ref, "why", failed.reason)
			continue
		case err != nil:
			s.logger.Warn("gardener: mishap-trigger completion", "memory", ref, "error", err)
			continue
		}
		payload, err := s.addTriggerPayload(ctx, full, d, c.reports, listed, days, surfaced[c.mem.ID])
		if err != nil {
			return created, err
		}
		if _, err := s.createProposal(ctx, store.ProposalAddTrigger, addTriggerKey(c.mem.ID), payload, seen); err != nil {
			return created, err
		}
		created++
	}
	return created, nil
}

// triggerCandidates groups the window's reports by the memories they named
// and keeps each active memory with no trigger that at least TriggerMishaps
// of them count for (the fences above), most-counted first, then the newest
// counted report first.
func (s *Service) triggerCandidates(ctx context.Context, reports []store.MishapReport) ([]triggerCandidate, error) {
	named := map[string][]store.MishapReport{}
	var order []string
	for _, r := range reports {
		if r.Project == "" {
			continue // no project's report (see above)
		}
		var ids []string
		for _, id := range r.ItemIDs {
			if slices.Contains(ids, id) {
				continue
			}
			ids = append(ids, id)
			if _, ok := named[id]; !ok {
				order = append(order, id)
			}
			named[id] = append(named[id], r)
		}
	}
	type pair struct{ from, into string }
	writes := map[pair]bool{}
	mayWrite := func(from, into string) (bool, error) {
		if from == into {
			return true, nil
		}
		k := pair{from, into}
		if ok, done := writes[k]; done {
			return ok, nil
		}
		ok, err := store.CanWrite(ctx, s.db, from, into)
		if err != nil {
			return false, err
		}
		writes[k] = ok
		return ok, nil
	}
	var out []triggerCandidate
	for _, id := range order {
		if len(named[id]) < s.cfg.TriggerMishaps {
			continue
		}
		m, ok, err := store.MemoryByID(ctx, s.db, id)
		if err != nil {
			return nil, err
		}
		if !ok || !m.Active() {
			continue
		}
		var counted []store.MishapReport
		for _, r := range named[id] {
			ok, err := mayWrite(r.Project, m.Project)
			if err != nil {
				return nil, err
			}
			if ok {
				counted = append(counted, r)
			}
		}
		if len(counted) < s.cfg.TriggerMishaps {
			continue
		}
		// Any trigger at all, valid or not, is a rule someone wrote: the pass
		// proposes for a memory that has none (the mirror holds every entry).
		rows, err := store.MemoryTriggerRows(ctx, s.db, id)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			continue
		}
		out = append(out, triggerCandidate{mem: m, reports: counted})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := len(out[i].reports), len(out[j].reports); a != b {
			return a > b
		}
		if a, b := out[i].reports[0].At, out[j].reports[0].At; !a.Equal(b) {
			return a.After(b)
		}
		return out[i].mem.ID < out[j].mem.ID
	})
	return out, nil
}

// triggerBlocked reports whether a decision holds c's memory back. The key's
// own block holds as for any pass with an evidence clock (seenKeys.
// blockedSince): a pending or hidden proposal always, a dismissal until a
// newer report. A recorded removal of the memory's triggers (store.
// TriggerRemovals) holds like a dismissal made at the removal: until a report
// newer than it names the memory, from a session other than the one that
// removed them -- that session's own report at its end is no news about the
// removal. And it lifts an applied proposal's block once it came after the
// apply: the trigger the apply added is gone, and the removal is now the
// decision to beat. A removal by hand edit is recorded nowhere, so an applied
// proposal keeps holding the key then, as before removals were read.
func triggerBlocked(seen seenKeys, appliedOnly map[string]time.Time, c triggerCandidate, removal store.TriggerRemoval,
	removed bool) bool {
	key := addTriggerKey(c.mem.ID)
	newest := c.reports[0].At
	if !removed {
		return seen.blockedSince(key, newest)
	}
	if b, ok := seen[key]; ok {
		if !b.Hard {
			if !newest.After(b.DismissedAt) {
				return true
			}
		} else if appliedAt, applied := appliedOnly[key]; !applied || !removal.At.After(appliedAt) {
			return true
		}
	}
	for _, r := range c.reports {
		if removal.SessionID == "" || r.SessionID != removal.SessionID {
			return !r.At.After(removal.At)
		}
	}
	return true
}

// hasAnyTrigger reports whether m carries a trigger, as its file holds it:
// any entry, or a triggers value that is not a list at all.
func hasAnyTrigger(m core.Memory) bool {
	return len(m.Triggers) > 0 || files.TriggersKeptRaw(m)
}

// draftHeld reports whether a draft for the memory already failed on reports
// no older than newest.
func (s *Service) draftHeld(id string, newest time.Time) bool {
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	at, ok := s.draftFailed[id]
	return ok && !newest.After(at)
}

// noteDraftFailed remembers that the memory's draft over reports up to newest
// came to nothing usable.
func (s *Service) noteDraftFailed(id string, newest time.Time) {
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	if s.draftFailed == nil {
		s.draftFailed = map[string]time.Time{}
	}
	s.draftFailed[id] = newest
}

// draftError is a completion that came back but holds no usable pattern: not
// the JSON asked for, no pattern, a pattern that is not a valid trigger, one
// that matches every command or nearly every one, or one that matches none of
// the commands the reports quote. The memory is not drafted again until a
// newer report.
type draftError struct{ reason string }

func (e draftError) Error() string { return e.reason }

// triggerDraft is a usable draft: the pattern, the model's one-line why, and
// each command the listed reports quote with whether the pattern matches it.
type triggerDraft struct {
	pattern, why string
	commands     []quotedCommand
}

// quotedCommand is one command a report quoted, and whether the drafted
// pattern matches it.
type quotedCommand struct {
	command string
	matches bool
}

// draftTrigger asks the chat model for one pattern for m from the listed
// reports, and checks it. A provider error is returned as is; a completion
// with no usable pattern is a draftError.
func (s *Service) draftTrigger(ctx context.Context, m core.Memory, listed []store.MishapReport) (triggerDraft, error) {
	cctx, cancel := context.WithTimeout(ctx, mishapTriggerTimeout)
	defer cancel()
	out, err := s.chat.Complete(cctx, triggerSystemPrompt, triggerUserPrompt(m, listed))
	if err != nil {
		return triggerDraft{}, err
	}
	pattern, why, err := parseTriggerDraft(out)
	if err != nil {
		return triggerDraft{}, draftError{err.Error()}
	}
	cmds, err := checkTriggerPattern(pattern, quotedCommands(listed))
	if err != nil {
		return triggerDraft{}, draftError{err.Error()}
	}
	return triggerDraft{pattern: pattern, why: why, commands: cmds}, nil
}

// triggerUserPrompt renders the memory and the listed reports, each bounded.
func triggerUserPrompt(m core.Memory, listed []store.MishapReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Memory: %s (%s)\nDescription: %s\nBody:\n%s\n\n", m.Name, m.Kind, m.Description,
		clipBytes(strings.TrimSpace(m.Body), mishapTriggerBodyBytes))
	b.WriteString("Mishap reports that named this memory, newest first:\n")
	for _, r := range listed {
		fmt.Fprintf(&b, "- %s: %s\n", r.At.UTC().Format("2006-01-02"),
			strings.Join(strings.Fields(reportText(r)), " "))
	}
	return b.String()
}

// reportText is a report's text as a prompt and a payload carry it.
func reportText(r store.MishapReport) string {
	return clipBytes(strings.TrimSpace(r.Description), mishapTriggerReportBytes)
}

// parseTriggerDraft reads {"pattern": ..., "why": ...} from a completion,
// tolerating a code fence or prose around it (parseRequestPlan's rule). It
// never fabricates: an answer that does not unmarshal, or names no pattern,
// is an error.
func parseTriggerDraft(raw string) (pattern, why string, err error) {
	s := stripCodeFence(strings.TrimSpace(raw))
	if !strings.HasPrefix(s, "{") {
		if i, j := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}'); i >= 0 && j > i {
			s = s[i : j+1]
		}
	}
	var d struct {
		Pattern *string `json:"pattern"`
		Why     string  `json:"why"`
	}
	if err := json.Unmarshal([]byte(s), &d); err != nil {
		return "", "", fmt.Errorf("the answer is not the JSON asked for: %w", err)
	}
	if d.Pattern == nil {
		return "", "", errors.New("the answer names no pattern")
	}
	line, _, _ := strings.Cut(strings.TrimSpace(d.Why), "\n")
	return *d.Pattern, clipBytes(strings.TrimSpace(line), mishapTriggerWhyBytes), nil
}

// ordinaryCommands are command lines no memory is about. A pattern that
// matches one matches nearly every command (".", "\S", "[a-z]"), which the
// empty command line alone does not catch.
var ordinaryCommands = []string{"ls", "pwd"}

// checkTriggerPattern judges a drafted pattern: a valid warn trigger
// (core.ValidateTrigger: RE2, at most MaxTriggerPatternBytes), one that
// matches neither every command (an empty command line) nor nearly every one
// (ordinaryCommands), and, when the reports quote commands, one that matches
// at least one of them that is a shell command: a pattern that matches only
// quoted calls of Seamless's MCP tools (mcpToolCall) would never fire, since
// the hook sees Bash commands alone. It returns each quoted command with
// whether the pattern matches it.
func checkTriggerPattern(pattern string, quoted []string) ([]quotedCommand, error) {
	if pattern == "" {
		return nil, errors.New("the model found no shell command the memory is about")
	}
	re, err := core.ValidateTrigger(0, core.MemoryTrigger{Tool: core.TriggerToolBash, Command: pattern, Mode: core.TriggerModeWarn})
	if err != nil {
		return nil, err
	}
	if re.MatchString("") {
		return nil, errors.New("the pattern matches every command")
	}
	for _, c := range ordinaryCommands {
		if re.MatchString(c) {
			return nil, fmt.Errorf("the pattern matches nearly every command (even %q)", c)
		}
	}
	out := make([]quotedCommand, 0, len(quoted))
	hit, shellHit := false, false
	for _, q := range quoted {
		m := re.MatchString(q)
		hit = hit || m
		shellHit = shellHit || (m && !mcpToolCall(q))
		out = append(out, quotedCommand{command: q, matches: m})
	}
	switch {
	case len(quoted) > 0 && !hit:
		return nil, errors.New("the pattern matches none of the commands the reports quote")
	case hit && !shellHit:
		return nil, errors.New("the pattern matches only MCP tool calls the reports quote, which no Bash command runs")
	}
	return out, nil
}

// mcpToolCall reports whether a quoted command is a call of one of
// Seamless's MCP tools rather than a shell command: its first word names one
// (core.IsMCPToolName, bare or with its client's mcp__<server>__ prefix),
// read up to a ( or a : glued to it (tasks_update(...), notes_append:). A
// quote that starts with seam (seam call tasks_update ...) is the CLI, which
// runs in the shell.
func mcpToolCall(quote string) bool {
	fields := strings.Fields(quote)
	if len(fields) == 0 {
		return false
	}
	word, _, _ := strings.Cut(fields[0], "(")
	word = strings.TrimRight(word, ":")
	return core.IsMCPToolName(word)
}

// quotedCommands are the commands the listed reports quote: each inline code
// span of their text (as listed) that holds a space, trimmed, within the
// bounds above, each once, in report order.
func quotedCommands(listed []store.MishapReport) []string {
	var out []string
	for _, r := range listed {
		text := backtickRunRe.ReplaceAllString(reportText(r), "`")
		for _, m := range quotedSpanRe.FindAllStringSubmatch(text, -1) {
			c := strings.TrimSpace(m[1])
			if len(c) < quotedCommandMinBytes || len(c) > quotedCommandMaxBytes ||
				!strings.ContainsFunc(c, unicode.IsSpace) || slices.Contains(out, c) {
				continue
			}
			out = append(out, c)
			if len(out) == quotedCommandMax {
				return out
			}
		}
	}
	return out
}

// addTriggerPayload is an add_trigger proposal's payload: the memory, the
// drafted trigger and its why, the evidence (the listed reports, how many
// counted, the window, how often briefings and recall surfaced the memory in
// it), the quoted commands and whether the pattern matches each, and the
// model. The listed reports' sessions' provenance stamps ride along
// (payloadStampsKey), since the pattern is made of their words.
func (s *Service) addTriggerPayload(ctx context.Context, m core.Memory, d triggerDraft, counted, listed []store.MishapReport,
	days, surfaced int) (map[string]any, error) {
	reports := make([]map[string]any, 0, len(listed))
	var sessions []string
	for _, r := range listed {
		row := map[string]any{
			"id": r.ID, "at": core.FormatTime(r.At), "project": r.Project, "type": string(r.Type),
			"text": reportText(r),
		}
		if r.Attribution != "" {
			row["attribution"] = r.Attribution
		}
		reports = append(reports, row)
		if r.SessionID != "" {
			sessions = append(sessions, r.SessionID)
		}
	}
	payload := map[string]any{
		"id": m.ID, "project": m.Project, "name": m.Name, "description": m.Description,
		"memory_kind": string(m.Kind),
		"trigger": map[string]any{
			"tool": core.TriggerToolBash, "command": d.pattern, "mode": core.TriggerModeWarn,
		},
		"why":          d.why,
		"reports":      reports,
		"report_count": len(counted),
		"window_days":  days,
		"surfaced":     surfaced,
		"model":        s.chat.Model(),
	}
	if len(d.commands) > 0 {
		// The ones the pattern matches first, each list in report order.
		cmds := slices.Clone(d.commands)
		sort.SliceStable(cmds, func(i, j int) bool { return cmds[i].matches && !cmds[j].matches })
		rows := make([]map[string]any, 0, min(len(cmds), payloadCommandsMax))
		for _, c := range cmds[:min(len(cmds), payloadCommandsMax)] {
			rows = append(rows, map[string]any{"command": c.command, "matches": c.matches})
		}
		payload["commands"] = rows
	}
	stamps, err := s.foldedStamps(ctx, core.ItemKindSession, sessions, m.Project)
	if err != nil {
		return nil, err
	}
	if len(stamps) > 0 {
		payload[payloadStampsKey] = stamps
	}
	return payload, nil
}

// clipBytes bounds s to n bytes, never splitting a rune, ending a cut text
// with an ellipsis (within n).
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := max(n-len(core.Ellipsis), 0)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRightFunc(s[:cut], unicode.IsSpace) + core.Ellipsis
}

// errToolRulesOff refuses an add_trigger apply while tool-time rules are off:
// the proposal stays pending, to apply once they are on.
var errToolRulesOff = errors.New("tool-time rules are off; turn them on in Settings to apply this")

// applyAddTrigger adds the proposal's trigger to the memory, always as warn:
// a refuse is the owner's to write, on a memory the owner confirmed. The
// proposal's why becomes the trigger's message (triggerMessage), the line the
// agent is shown in place of the memory's description. A memory
// that gained a trigger by another route since the proposal was raised makes
// it moot. Applied by the owner, a confirmation the memory still read as
// carries over to the memory with the trigger (store.ConfirmedViaGardener):
// the owner approved exactly this change. Any other decider's apply lets it
// lapse, as any change does, and the result says so.
func (s *Service) applyAddTrigger(ctx context.Context, p store.Proposal, now time.Time) (map[string]any, error) {
	if !s.toolRulesOn(ctx) {
		return nil, errToolRulesOff
	}
	trigger := core.MemoryTrigger{
		Tool:    core.TriggerToolBash,
		Command: payloadString(payloadMap(p.Payload, "trigger"), "command"),
		Mode:    core.TriggerModeWarn,
		Message: triggerMessage(payloadString(p.Payload, "why")),
	}
	if _, err := core.ValidateTrigger(0, trigger); err != nil {
		return nil, fmt.Errorf("add_trigger proposal carries no usable pattern: %w", err)
	}
	stamps, err := payloadStamps(p.Payload, payloadStampsKey)
	if err != nil {
		return nil, err
	}
	var written core.Memory
	var confirmation string
	if err := s.mutateActiveMemory(ctx, payloadString(p.Payload, "id"), func(ctx context.Context, mem core.Memory) error {
		if hasAnyTrigger(mem) {
			return errWentMoot{reason: fmt.Sprintf("memory %s has a trigger now", lifecycle.MemoryRef(mem.Project, mem.Name))}
		}
		confirmed, err := s.confirmedAsRead(ctx, mem)
		if err != nil {
			return err
		}
		mem.Triggers = []core.MemoryTrigger{trigger}
		if err := core.ValidateTriggers(mem.Triggers); err != nil {
			return err
		}
		mem.MayContain, _ = core.MergeStamps(mem.MayContain, stamps, mem.Project)
		mem.Updated = now
		w, err := s.files.WriteMemory(ctx, mem)
		if err != nil {
			return err
		}
		written = w
		confirmation = s.carryConfirmation(ctx, w, confirmed, now)
		return nil
	}); err != nil {
		return nil, err
	}
	s.recordMemory(ctx, core.EventMemoryWritten, written, map[string]any{
		"name": written.Name, "trigger_added": true, "by": "gardener",
	})
	added := map[string]any{"tool": trigger.Tool, "command": trigger.Command, "mode": trigger.Mode}
	if trigger.Message != "" {
		added["message"] = trigger.Message
	}
	out := map[string]any{
		"memory":  lifecycle.MemoryRef(written.Project, written.Name),
		"trigger": added,
	}
	switch confirmation {
	case confirmationCarried:
		out["confirmation_carried"] = true
	case confirmationLapsed:
		out["confirmation_lapsed"] = true
	}
	return out, nil
}

// undoAddTrigger removes the trigger the apply added, when the memory still
// carries it exactly (tool, pattern, warn; its message may have been reworded
// since, and goes with it); every other trigger stays. A
// trigger removed or changed since (by hand, or by an agent) is the world
// having moved on: the undo refuses and the proposal stays applied, as every
// inverse does (Undo). The owner's undo carries a confirmation over as the
// owner's apply does.
func (s *Service) undoAddTrigger(ctx context.Context, p store.Proposal, now time.Time) error {
	command := payloadString(payloadMap(p.Result, "trigger"), "command")
	if command == "" {
		command = payloadString(payloadMap(p.Payload, "trigger"), "command")
	}
	if command == "" {
		return errors.New("this trigger proposal recorded no pattern -- remove the trigger by hand")
	}
	var written core.Memory
	if err := s.mutateActiveMemory(ctx, payloadString(p.Payload, "id"), func(ctx context.Context, mem core.Memory) error {
		i := slices.IndexFunc(mem.Triggers, func(t core.MemoryTrigger) bool {
			return t.Tool == core.TriggerToolBash && t.Command == command &&
				t.EffectiveMode() == core.TriggerModeWarn && len(t.Extra) == 0
		})
		if i < 0 {
			return fmt.Errorf("memory %s no longer carries the trigger this proposal added -- change its triggers by hand",
				lifecycle.MemoryRef(mem.Project, mem.Name))
		}
		confirmed, err := s.confirmedAsRead(ctx, mem)
		if err != nil {
			return err
		}
		mem.Triggers = slices.Delete(slices.Clone(mem.Triggers), i, i+1)
		mem.Updated = now
		w, err := s.files.WriteMemory(ctx, mem)
		if err != nil {
			return err
		}
		written = w
		s.carryConfirmation(ctx, w, confirmed, now)
		return nil
	}); err != nil {
		return err
	}
	s.recordMemory(ctx, core.EventMemoryWritten, written, map[string]any{
		"name": written.Name, store.PayloadTriggerRemoved: true, "restored": store.ProposalAddTrigger, "by": "gardener",
	})
	return nil
}

// triggerMessage is a proposal's why as a trigger's message: its first line,
// control characters read as spaces, runs of space as one, cut to
// core.MaxTriggerMessageBytes. A draft's why already fits; this also holds a
// payload from before messages, whose why could run to 300 bytes, and one
// edited by hand.
func triggerMessage(why string) string {
	line, _, _ := strings.Cut(why, "\n")
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(line, ""))
	return clipBytes(strings.Join(strings.Fields(line), " "), core.MaxTriggerMessageBytes)
}

// What a trigger write did to the owner's confirmation of the memory.
const (
	confirmationNone    = ""        // the memory read as no confirmed content
	confirmationCarried = "carried" // stamped anew for the written content
	confirmationLapsed  = "lapsed"  // left to lapse
)

// confirmedAsRead reports whether the owner's confirmation matches mem as
// read under its file's lock.
func (s *Service) confirmedAsRead(ctx context.Context, mem core.Memory) (bool, error) {
	conf, err := store.OwnerConfirmations(ctx, s.db, []string{mem.ID})
	if err != nil {
		return false, err
	}
	digest, ok := conf[mem.ID]
	return ok && core.MemoryDigestMatches(mem, digest), nil
}

// carryConfirmation settles the owner's confirmation of a memory a trigger
// apply or undo just wrote as w. Only the owner's own decision carries it
// over, and only when the memory read as confirmed before the write; a
// failed re-stamp is logged and lets it lapse.
func (s *Service) carryConfirmation(ctx context.Context, w core.Memory, confirmed bool, now time.Time) string {
	if !confirmed {
		return confirmationNone
	}
	if ActorOf(ctx) != ByOwner {
		return confirmationLapsed
	}
	if err := store.UpsertOwnerConfirmation(ctx, s.db, w.ID, core.MemoryDigest(w), store.ConfirmedViaGardener, now); err != nil {
		s.logger.Warn("gardener: owner confirmation not carried over; it lapses", "id", w.ID, "error", err)
		return confirmationLapsed
	}
	return confirmationCarried
}

// addTriggerMoot is an add_trigger proposal's moot reason past the shared
// inactivity check: its memory carries a trigger now, written by another
// route (the mirror holds every entry, valid or not).
func (s *Service) addTriggerMoot(ctx context.Context, p store.Proposal) (string, error) {
	id := payloadString(p.Payload, "id")
	if id == "" {
		return "", nil
	}
	rows, err := store.MemoryTriggerRows(ctx, s.db, id)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	m, ok, err := store.MemoryByID(ctx, s.db, id)
	if err != nil || !ok {
		return "", err
	}
	return fmt.Sprintf("memory %s has a trigger now", lifecycle.MemoryRef(m.Project, m.Name)), nil
}
