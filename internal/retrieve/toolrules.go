package retrieve

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// Tool-time rules (the tool_rules optional feature): the PreToolUse hook asks
// here whether an agent's tool call matches a trigger of a memory in its
// session's scope -- the scope the prompt matcher reads (scopedActiveMemories:
// the project and, unless it is sealed, the global scope, with the targets of
// the conversation's live grants beside them), each hit checked against the
// caller's own reach.
//
// A scope's triggers are compiled once and cached, as the prompt corpus is,
// so a Bash call pays for no query and no compile unless it matches. A match
// is then checked against the index as it stands -- the memory still active,
// still in the scope, its trigger still there -- so an archived, superseded or
// moved memory, or a trigger removed, stops applying at once; a trigger added
// applies from the next rebuild, within toolRulesTTL.

const (
	// toolRulesTTL is the rebuild interval of a scope's rule set: how long a
	// new trigger may wait before it applies. A lapsed set is served while the
	// rebuild runs behind the hook, as the prompt corpus is.
	toolRulesTTL = 10 * time.Second
	// toolRulesRefreshTimeout bounds a background rebuild.
	toolRulesRefreshTimeout = 10 * time.Second
	// toolRulesRetryBackoff keeps a failing rebuild off the hot path.
	toolRulesRetryBackoff = time.Minute
	// ToolRulesMaxShown is the most memories one answer names: the rest of a
	// call's matches are left out, refusing rules first.
	ToolRulesMaxShown = 2
	// toolRulesMaxInput is how much of a command the triggers read: its first
	// 64 KiB. Matching is linear in the input, and a hook runs before every
	// Bash call.
	toolRulesMaxInput = 64 << 10
)

// ToolCall is the call a PreToolUse hook asks about: the agent tool's name as
// the client names it (Bash) and the input a trigger reads (the command).
type ToolCall struct {
	Tool  string
	Input string
}

// ToolRuleHit is one memory whose trigger matched a call.
type ToolRuleHit struct {
	MemoryID    string
	Name        string
	Kind        core.MemoryKind
	Description string
	Project     string
	// Account is the restricted account that wrote the memory's content, ""
	// for the owner's (account.go's label).
	Account string
	// Mode is refuse when any of the memory's matching triggers says refuse,
	// else warn.
	Mode string
	// Refuses is whether that refuse takes effect: only on a memory the owner
	// confirmed (MemoryProvenance's owner-confirmed, which checks the
	// confirmation against the memory's content, its triggers included). On
	// any other memory a refuse trigger acts as warn.
	Refuses bool
	// Message is the matching trigger's own line, which the block shows in
	// place of Description; "" when no matching trigger carries one. Of a
	// memory's matching triggers, the one that set Mode speaks first (a refuse
	// before a warn), then the others in list order.
	Message string
}

// ToolRulesAnswer is what a call matched: the memories an answer names, at
// most ToolRulesMaxShown, refusing ones first, and the text the hook sends.
type ToolRulesAnswer struct {
	Hits []ToolRuleHit
	// Matched counts the memories that matched, before the cap.
	Matched int
	// Refused says the call is refused: a named memory's refuse takes effect.
	Refused bool
	// Text is one <seam-rule> block per named memory, and, refused, the line
	// that says what to do. "" with no hit.
	Text string
}

// toolRule is one compiled trigger of a scope's rule set. Its mode is read
// afresh on a match (currentToolRuleHit), never from the cache.
type toolRule struct {
	memoryID string
	tool     string
	re       *regexp.Regexp
}

// toolRuleSet is one scope's compiled triggers.
type toolRuleSet struct {
	builtAt time.Time
	rules   []toolRule
}

// toolRulesCache holds one rule set per scope (promptScope.key()), rebuilt
// after toolRulesTTL with the prompt corpus's single-flight and retry rules.
type toolRulesCache struct {
	mu         sync.Mutex
	entries    map[string]*toolRuleSet
	refreshing map[string]struct{}
	retryAfter map[string]time.Time
	// builds counts rule-set builds, cold and background, for tests.
	builds atomic.Int64
}

func newToolRulesCache() *toolRulesCache {
	return &toolRulesCache{
		entries:    make(map[string]*toolRuleSet),
		refreshing: make(map[string]struct{}),
		retryAfter: make(map[string]time.Time),
	}
}

// ToolRules matches a call against the triggers of the (host, cwd) project's
// scope. A cwd in a project the caller may not reach (locked to it, closed to
// a restricted account) matches nothing.
func (s *Service) ToolRules(ctx context.Context, host, cwd string, call ToolCall) (ToolRulesAnswer, error) {
	project, err := s.cwdProject(ctx, host, cwd)
	if errors.Is(err, access.ErrNotReachable) {
		return ToolRulesAnswer{}, nil
	}
	if err != nil {
		return ToolRulesAnswer{}, err
	}
	return s.toolRulesIn(ctx, newPromptScope(project, nil), call)
}

// ProjectToolRules is ToolRules for a project the caller already resolved --
// a conversation's home under isolation.requests, with the targets of its
// live grants beside it (also), as ProjectPromptRecall reads it.
func (s *Service) ProjectToolRules(ctx context.Context, project string, also []string, call ToolCall) (ToolRulesAnswer, error) {
	if !access.Visible(ctx, project) {
		return ToolRulesAnswer{}, nil
	}
	return s.toolRulesIn(ctx, newPromptScope(project, also), call)
}

// toolRulesIn matches call against scope's rule set, checks each matched
// memory against the index as it stands, and renders the answer.
func (s *Service) toolRulesIn(ctx context.Context, scope promptScope, call ToolCall) (ToolRulesAnswer, error) {
	if call.Tool == "" || strings.TrimSpace(call.Input) == "" {
		return ToolRulesAnswer{}, nil
	}
	set, err := s.toolRuleSetIn(ctx, scope)
	if err != nil {
		return ToolRulesAnswer{}, err
	}
	input := call.Input
	if len(input) > toolRulesMaxInput {
		input = input[:toolRulesMaxInput]
	}
	var matched []string
	for _, r := range set.rules {
		if r.tool != call.Tool || slices.Contains(matched, r.memoryID) || !r.re.MatchString(input) {
			continue
		}
		matched = append(matched, r.memoryID)
	}
	if len(matched) == 0 {
		return ToolRulesAnswer{}, nil
	}
	scopes, err := s.toolRuleScopes(ctx, scope)
	if err != nil {
		return ToolRulesAnswer{}, err
	}
	var hits []ToolRuleHit
	for _, id := range matched {
		hit, ok, err := s.currentToolRuleHit(ctx, id, scopes, call.Tool, input)
		if err != nil {
			return ToolRulesAnswer{}, err
		}
		if ok {
			hits = append(hits, hit)
		}
	}
	if len(hits) == 0 {
		return ToolRulesAnswer{}, nil
	}
	sortToolRuleHits(hits)
	answer := ToolRulesAnswer{Matched: len(hits)}
	if len(hits) > ToolRulesMaxShown {
		hits = hits[:ToolRulesMaxShown]
	}
	answer.Hits = hits
	answer.Refused = slices.ContainsFunc(hits, func(h ToolRuleHit) bool { return h.Refuses })
	answer.Text = renderToolRules(call.Tool, hits, answer.Refused)
	return answer, nil
}

// currentToolRuleHit checks a cached match against the index as it stands:
// the memory still active and in one of scopes, within the caller's reach,
// and one of its triggers -- read afresh -- still matching input. A refuse
// takes effect only on a memory the owner confirmed (MemoryProvenance), and
// any doubt there leaves it a warn. The hit carries a matching trigger's
// message: a refuse trigger's first, since a refuse sets the hit's mode.
func (s *Service) currentToolRuleHit(ctx context.Context, id string, scopes []string, tool, input string) (ToolRuleHit, bool, error) {
	m, found, err := store.MemoryByID(ctx, s.db, id)
	if err != nil {
		return ToolRuleHit{}, false, err
	}
	if !found || !m.Active() || !slices.Contains(scopes, m.Project) || !access.Visible(ctx, m.Project) {
		return ToolRuleHit{}, false, nil
	}
	rows, err := store.MemoryTriggerRows(ctx, s.db, id)
	if err != nil {
		return ToolRuleHit{}, false, err
	}
	hit := ToolRuleHit{MemoryID: m.ID, Name: m.Name, Kind: m.Kind, Description: m.Description, Project: m.Project,
		Account: m.Account}
	var refuseMessage, warnMessage string
	for _, r := range rows {
		if r.Problem != "" || r.Tool != tool {
			continue
		}
		re, cerr := regexp.Compile(r.Command)
		if cerr != nil || !re.MatchString(input) {
			continue
		}
		if hit.Mode == "" || r.Mode == core.TriggerModeRefuse {
			hit.Mode = r.Mode
		}
		msg := strings.TrimSpace(r.Message)
		switch {
		case msg == "":
			continue
		case r.Mode == core.TriggerModeRefuse:
			refuseMessage = cmp.Or(refuseMessage, msg)
		default:
			warnMessage = cmp.Or(warnMessage, msg)
		}
	}
	if hit.Mode == "" {
		return ToolRuleHit{}, false, nil
	}
	hit.Message = cmp.Or(refuseMessage, warnMessage)
	if hit.Mode == core.TriggerModeRefuse {
		hit.Refuses = s.MemoryProvenance(ctx, []core.Memory{m})[m.ID].OwnerConfirmed
	}
	return hit, true, nil
}

// sortToolRuleHits orders hits for the cap: a refuse that takes effect first,
// then constraints, then by name.
func sortToolRuleHits(hits []ToolRuleHit) {
	slices.SortStableFunc(hits, func(a, b ToolRuleHit) int {
		if a.Refuses != b.Refuses {
			if a.Refuses {
				return -1
			}
			return 1
		}
		ac, bc := a.Kind == core.KindConstraint, b.Kind == core.KindConstraint
		if ac != bc {
			if ac {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// toolRulesRefusalLine ends a refusal's text: what the agent does next.
const toolRulesRefusalLine = "Refused by a rule the owner confirmed: rewrite the command, or tell the owner if the rule is wrong here."

// toolRulesWarnLine ends a warn's text, for that many blocks. Claude Code
// hands a PreToolUse hook's context to the agent with what came of the
// command: its result when it ran, or another PreToolUse hook's refusal when
// one blocked it (Claude Code runs every PreToolUse hook on the call, and a
// warn never stops the command itself). So the line holds either way: an
// agent that takes the block for a refusal, or for advice about the next
// command only, leaves a mistake in place, and one told a blocked command ran
// would check a result that does not exist.
func toolRulesWarnLine(rules int) string {
	rule := "the rule"
	if rules > 1 {
		rule = "the rules"
	}
	return "If the command ran, check its result against " + rule + " above before you go on; if it was blocked, rewrite it with " + rule + " in mind."
}

// renderToolRules is the answer's text: one <seam-rule> block per hit -- the
// memory's name and kind, the matching trigger's message or else the
// memory's description, and the call that reads it in full -- and the line
// that says what to do: refused, rewrite the command; warned, check the
// command's result, or rewrite it if another hook blocked it. The same blocks
// are a warn's context and a refusal's reason. Names render verbatim
// (sanitizeName), the message and the description as prose (sanitizeField; a
// message the scrub leaves empty falls back to the description), and a
// restricted account's memory carries its label (accountMark) as every other
// line does. Without a message a block reads as it did before messages
// existed.
func renderToolRules(tool string, hits []ToolRuleHit, refused bool) string {
	if len(hits) == 0 {
		return ""
	}
	var b strings.Builder
	for i, h := range hits {
		if i > 0 {
			b.WriteByte('\n')
		}
		name := sanitizeName(h.Name, 80)
		said := sanitizeField(h.Message, core.MaxTriggerMessageBytes)
		if said == "" {
			said = sanitizeField(h.Description, 160)
		}
		fmt.Fprintf(&b, "<seam-rule>This %s command matched %s (%s): %s", sanitizeName(tool, 20), name, h.Kind, said)
		if h.Mode == core.TriggerModeRefuse && !h.Refuses {
			b.WriteString(" [a refuse rule the owner has not confirmed, so it warns]")
		}
		b.WriteString(accountMark(h.Account))
		fmt.Fprintf(&b, " -- memory_read name=%s</seam-rule>", name)
	}
	if refused {
		b.WriteString("\n" + toolRulesRefusalLine)
	} else {
		b.WriteString("\n" + toolRulesWarnLine(len(hits)))
	}
	return b.String()
}

// Withholding is a for a caller some of whose hits' text may not be shown,
// those withheld names: what is shown reads as it does in any answer to a call
// of tool, a withheld warning is left out, since a warning is only text, and a
// withheld refusal still refuses, its block naming the memory by id alone. An
// answer that is left with no hit is the zero value.
func (a ToolRulesAnswer) Withholding(tool string, withheld func(ToolRuleHit) bool) ToolRulesAnswer {
	var shown, unnamed []ToolRuleHit
	for _, h := range a.Hits {
		switch {
		case !withheld(h):
			shown = append(shown, h)
		case a.Refused && h.Refuses:
			unnamed = append(unnamed, h)
		}
	}
	if len(shown)+len(unnamed) == 0 {
		return ToolRulesAnswer{}
	}
	out := ToolRulesAnswer{Hits: slices.Concat(shown, unnamed), Matched: a.Matched, Refused: a.Refused}
	var b strings.Builder
	for _, h := range unnamed {
		fmt.Fprintf(&b, "<seam-rule>This %s command matched a rule that refuses it -- memory_read id=%s</seam-rule>\n",
			sanitizeName(tool, 20), h.MemoryID)
	}
	if len(shown) > 0 {
		out.Text = b.String() + renderToolRules(tool, shown, a.Refused)
	} else {
		out.Text = b.String() + toolRulesRefusalLine
	}
	return out
}

// toolRuleScopes is the scopes a rule set reads: the project, the global
// scope unless the project is sealed (globalReadable, as scopedActiveMemories
// decides), and the projects read beside it.
func (s *Service) toolRuleScopes(ctx context.Context, scope promptScope) ([]string, error) {
	global, err := s.globalReadable(ctx, scope.project)
	if err != nil {
		return nil, err
	}
	scopes := []string{scope.project}
	if global && scope.project != "" {
		scopes = append(scopes, "")
	}
	for _, p := range scope.also {
		if !slices.Contains(scopes, p) {
			scopes = append(scopes, p)
		}
	}
	return scopes, nil
}

// buildToolRuleSet reads and compiles scope's triggers. A pattern that no
// longer compiles (the index held it valid) is skipped.
func (s *Service) buildToolRuleSet(ctx context.Context, scope promptScope) (*toolRuleSet, error) {
	if s.toolRules != nil {
		s.toolRules.builds.Add(1)
	}
	scopes, err := s.toolRuleScopes(ctx, scope)
	if err != nil {
		return nil, err
	}
	triggers, err := store.ActiveTriggersForScopes(ctx, s.db, scopes)
	if err != nil {
		return nil, err
	}
	set := &toolRuleSet{builtAt: time.Now(), rules: make([]toolRule, 0, len(triggers))}
	for _, t := range triggers {
		re, err := regexp.Compile(t.Command)
		if err != nil {
			s.logger.Warn("retrieve: a trigger the index holds valid does not compile; skipped",
				"memory", t.MemoryID, "position", t.Position, "error", err)
			continue
		}
		set.rules = append(set.rules, toolRule{memoryID: t.MemoryID, tool: t.Tool, re: re})
	}
	return set, nil
}

// toolRuleSetIn returns scope's rule set: built at once when none is cached,
// the cached one while it is fresh, and the cached one with a rebuild behind
// the hook once it is not (promptCorpusIn's rules). A Service built without
// New has no cache and builds every time.
func (s *Service) toolRuleSetIn(ctx context.Context, scope promptScope) (*toolRuleSet, error) {
	c := s.toolRules
	if c == nil {
		return s.buildToolRuleSet(ctx, scope)
	}
	key := scope.key()
	c.mu.Lock()
	if set, ok := c.entries[key]; ok {
		refresh := false
		if time.Since(set.builtAt) >= toolRulesTTL {
			_, inFlight := c.refreshing[key]
			refresh = !inFlight && !time.Now().Before(c.retryAfter[key])
			if refresh {
				c.refreshing[key] = struct{}{}
			}
		}
		c.mu.Unlock()
		if refresh {
			s.refreshToolRuleSet(ctx, scope)
		}
		return set, nil
	}
	c.mu.Unlock()
	set, err := s.buildToolRuleSet(ctx, scope)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.entries[key] = set
	c.mu.Unlock()
	return set, nil
}

// refreshToolRuleSet rebuilds scope's rule set behind the hook. The caller
// holds the scope's single-flight claim, which this releases on every path.
// ctx is the hook's request context, cancelled when the hook answers, so the
// rebuild keeps its values and drops its cancellation (refreshPromptCorpus).
func (s *Service) refreshToolRuleSet(ctx context.Context, scope promptScope) {
	ctx = context.WithoutCancel(ctx)
	c, key := s.toolRules, scope.key()
	go func() {
		ctx, cancel := context.WithTimeout(ctx, toolRulesRefreshTimeout)
		defer cancel()
		set, err := s.buildToolRuleSet(ctx, scope)
		c.mu.Lock()
		delete(c.refreshing, key)
		if err == nil {
			c.entries[key] = set
			delete(c.retryAfter, key)
		} else {
			c.retryAfter[key] = time.Now().Add(toolRulesRetryBackoff)
		}
		c.mu.Unlock()
		if err != nil {
			s.logger.Warn("retrieve: tool rules refresh failed, serving the stale set",
				"project", scope.project, "error", err)
		}
	}()
}
