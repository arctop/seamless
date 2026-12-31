package mcp

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
)

// The research lab's side of a connection, and the check an experiment starts
// with. A lab is only the label its trials carry, so what a connection holds of
// one is a convenience, never the record: it is gone with the daemon, and
// everything here has an answer for its being gone.

const (
	// labsPerConnection bounds the labs a connection remembers.
	labsPerConnection = 64
	// similarLabsMax and knownLabsMax bound the lab names an answer lists.
	similarLabsMax = 5
	knownLabsMax   = 20
	// priorQueryMax bounds the query text kept on a prior-work check's event.
	priorQueryMax = 500
	// priorSource names that event's source. It is not "recall": the check runs
	// by itself on every lab_open, so it is exposure, as a briefing is, and
	// never demand (closed-loop-utility-signal-contract).
	priorSource = "lab-prior"
)

// labKey names one lab of a connection's memory: a lab, in the scope of the
// calls that named it (callerScope).
type labKey struct{ scope, lab string }

// labState is what a connection remembers of one lab.
type labState struct {
	// opened: lab_open named it here, so a call that names no lab may mean it.
	opened bool
	// goal was given to lab_open and is on no trial yet: the next one recorded
	// in the lab carries it.
	goal string
	// checked: the prior work was looked up since the lab's last trial.
	checked bool
	// touchedAt is when it last changed: a full memory forgets the oldest.
	touchedAt time.Time
}

// labsTold says of which scopes' labs this call may be told. A connection
// outlives the session bound to it, so its memory may hold a lab opened in a
// project the present caller is fenced from: name and goal are that project's
// content. It is trialReach's rule, store.CanRead from the caller's present
// scope, less what only a grant opens: a goal is written onto a trial unasked,
// and content a grant let through is stamped where the agent carries it, which
// a goal it never read would not be. A scope that cannot be judged is not told.
func (s *Server) labsTold(ctx context.Context) (caller string, told map[string]bool) {
	caller, told = s.callerScope(ctx), map[string]bool{}
	s.mu.Lock()
	for k := range s.labsOf(ctx) {
		told[k.scope] = false
	}
	s.mu.Unlock()
	for scope := range told {
		ok, err := store.CanRead(ctx, s.cfg.DB, caller, scope)
		if err != nil {
			s.logger.Warn("mcp: a lab's project could not be judged; the lab is not told", "error", err)
			continue
		}
		told[scope] = ok && !access.ReadGranted(ctx, caller, scope)
	}
	return caller, told
}

// labsOf returns what the connection remembers of its labs. The caller holds
// Server.mu. Like a session binding, it is the principal's that made it: a
// request speaking for anyone else that presents the same MCP session id is
// told no lab's name and no goal.
func (s *Server) labsOf(ctx context.Context) map[labKey]labState {
	b := s.bindings[s.mcpSessionID(ctx)]
	if b.account != access.AccountOf(ctx) {
		return nil
	}
	return b.labs
}

// knownLabs returns the labs the connection remembers that this call may be
// told of, by name. A lab named from several scopes reads as one: the caller's
// own scope has the first word on its goal.
func (s *Server) knownLabs(ctx context.Context) map[string]labState {
	caller, told := s.labsTold(ctx)
	out := map[string]labState{}
	s.mu.Lock()
	defer s.mu.Unlock()
	labs := s.labsOf(ctx)
	for _, k := range slices.SortedFunc(maps.Keys(labs), func(a, b labKey) int { return strings.Compare(a.scope, b.scope) }) {
		if !told[k.scope] {
			continue
		}
		st, sum := labs[k], out[k.lab]
		sum.opened = sum.opened || st.opened
		sum.checked = sum.checked || st.checked
		if st.goal != "" && (sum.goal == "" || k.scope == caller) {
			sum.goal = st.goal
		}
		out[k.lab] = sum
	}
	return out
}

// editLab changes what the connection remembers of lab, under the lock its map
// is shared by: told is applied to every entry of it this call may be told of,
// then own to the caller's own scope's, which it makes. Either may be nil. It
// is a no-op on a stateless transport (no client session id) -- such callers
// pass lab explicitly.
func (s *Server) editLab(ctx context.Context, lab string, told, own func(*labState)) {
	id := s.mcpSessionID(ctx)
	if id == "" {
		return
	}
	caller, scopes := s.labsTold(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	b, held := s.bindings[id]
	switch account := access.AccountOf(ctx); {
	case !held && own == nil:
		return
	case !held:
		b.account = account
	case b.account != account:
		return // another principal's connection, presented by its id (labsOf)
	}
	now := time.Now()
	for k, st := range b.labs {
		if told != nil && k.lab == lab && scopes[k.scope] {
			told(&st)
			b.labs[k] = st
		}
	}
	if own != nil {
		if b.labs == nil {
			b.labs = map[labKey]labState{}
		}
		k := labKey{caller, lab}
		st := b.labs[k]
		own(&st)
		st.touchedAt = now
		b.labs[k] = st
		for len(b.labs) > labsPerConnection {
			oldest := k
			for other, st := range b.labs {
				if other != k && (oldest == k || st.touchedAt.Before(b.labs[oldest].touchedAt)) {
					oldest = other
				}
			}
			delete(b.labs, oldest)
		}
	}
	b.touchedAt = now
	s.bindings[id] = b
}

// openLab records on the connection that lab was opened, so a later
// trial_record can inherit it. On a connection with no session binding it
// deliberately creates a session-less entry: that preserves lab affinity, and
// getBinding refuses to report the entry as a session binding, so scope
// resolution still falls through to the ambient fallback or errNoScope.
func (s *Server) openLab(ctx context.Context, lab string) {
	s.editLab(ctx, lab, nil, func(st *labState) { st.opened = true })
}

// keepLabGoal keeps goal for the lab's next trial, in place of any it had.
func (s *Server) keepLabGoal(ctx context.Context, lab, goal string) {
	s.editLab(ctx, lab, func(st *labState) { st.goal = "" }, func(st *labState) { st.goal = goal })
}

// labChecked records that the lab's prior work was looked up.
func (s *Server) labChecked(ctx context.Context, lab string) {
	s.editLab(ctx, lab, nil, func(st *labState) { st.checked = true })
}

// labTrialRecorded records that a trial was: it carries the goal kept for it,
// and the next one wants a check of its own. A goal given since stays.
func (s *Server) labTrialRecorded(ctx context.Context, lab, goal string) {
	s.editLab(ctx, lab, func(st *labState) {
		st.checked = false
		if st.goal == goal {
			st.goal = ""
		}
	}, nil)
}

// inheritedLab is the lab a call that names none means: the one opened on its
// connection, "" for none. A connection that opened several is refused rather
// than read as its latest: an agent and its subagents share one, so the latest
// may be another's, and a trial filed in the wrong lab stays there for good.
func (s *Server) inheritedLab(ctx context.Context) (string, error) {
	labs := s.knownLabs(ctx)
	var opened []string
	for _, name := range slices.Sorted(maps.Keys(labs)) {
		if labs[name].opened {
			opened = append(opened, name)
		}
	}
	switch len(opened) {
	case 0:
		return "", nil
	case 1:
		return opened[0], nil
	}
	return "", fmt.Errorf("ambiguous lab: %d labs were opened on this connection (%s), which an agent shares with its subagents; pass lab=<name>",
		len(opened), strings.Join(opened[:min(len(opened), similarLabsMax)], ", "))
}

// priorWork runs the check an experiment starts with and renders it: what is
// already recorded about query in this lab, the other labs, the memories,
// notes, tasks and sessions the caller's recall would search. It never fails
// the call it rides on, and never passes a failure off as an empty answer: a
// check that could not run says so.
func (s *Server) priorWork(ctx context.Context, query, lab string, shown map[string]bool) map[string]any {
	out := map[string]any{"query": query}
	work, err := s.searchPrior(ctx, query, lab, shown)
	if err != nil {
		s.logger.Warn("mcp: prior-work check", "lab", lab, "error", err)
		out["unavailable"] = "the prior-work check could not run, so nothing here says what was tried or decided: " +
			err.Error() + ". Ask recall before the experiment"
		return out
	}
	for name, group := range map[string][]retrieve.PriorHit{
		"decisions": work.Decisions, "this_lab": work.ThisLab, "other_labs": work.OtherLabs,
		"knowledge": work.Knowledge, "work": work.Work,
	} {
		if len(group) > 0 {
			out[name] = group
		}
	}
	if len(work.IDs()) == 0 {
		out["note"] = "nothing recorded matches"
	}
	s.labChecked(ctx, lab)
	return out
}

func (s *Server) searchPrior(ctx context.Context, query, lab string, shown map[string]bool) (retrieve.PriorWork, error) {
	project, err := s.resolveReadScope(ctx, "")
	if err != nil {
		return retrieve.PriorWork{}, err
	}
	also, err := s.grantedScope(ctx, project)
	if err != nil {
		return retrieve.PriorWork{}, err
	}
	work, err := s.cfg.Retrieve.PriorWork(ctx, retrieve.PriorInput{
		Query: query, Project: project, Also: also, Lab: lab, Shown: shown,
	})
	if err != nil {
		return retrieve.PriorWork{}, err
	}
	if ids := work.IDs(); len(ids) > 0 {
		// The query is the caller's own words, filed as recall files its own.
		dest := s.recallEventScope(ctx, project)
		s.record(ctx, core.EventInjected, s.boundSession(ctx), dest.project, "", dest.payload(map[string]any{
			"query": events.Truncate(query, priorQueryMax), "item_ids": ids, "source": priorSource,
		}))
	}
	return work, nil
}

// labsInReach lists the labs the caller can read trials of, most recently
// active first.
func (s *Server) labsInReach(ctx context.Context) ([]store.LabSummary, error) {
	reach, err := s.trialReach(ctx, store.TrialFilter{})
	if err != nil {
		return nil, err
	}
	return store.ListLabsIn(ctx, s.cfg.DB, reach)
}

// labsJSON renders lab summaries for a tool response, at most limit of them.
func labsJSON(labs []store.LabSummary, limit int) []map[string]any {
	out := make([]map[string]any, 0, min(len(labs), limit))
	for _, l := range labs[:min(len(labs), limit)] {
		j := map[string]any{"lab": l.Lab, "trial_count": l.Trials, "last_trial_at": core.FormatTime(l.LastAt)}
		if l.Goal != "" {
			j["goal"] = l.Goal
		}
		out = append(out, j)
	}
	return out
}

// similarLabs are the labs whose names read like name: a typo of it, the same
// words in another shape, or a name one of them extends.
func similarLabs(labs []store.LabSummary, name string) []store.LabSummary {
	var out []store.LabSummary
	for _, l := range labs {
		if l.Lab != name && labNamesAlike(l.Lab, name) {
			out = append(out, l)
		}
	}
	return out
}

// labNamesAlike compares two lab names by their words, whatever their case and
// separators: alike when one spells out the other (from four letters on), when
// at least half their words are the same, or when they differ by a letter in
// five.
func labNamesAlike(a, b string) bool {
	aw, bw := labWords(a), labWords(b)
	aj, bj := strings.Join(aw, ""), strings.Join(bw, "")
	if aj == "" || bj == "" {
		return false
	}
	if aj == bj {
		return true
	}
	if short := min(len(aj), len(bj)); short >= 4 && (strings.Contains(aj, bj) || strings.Contains(bj, aj)) {
		return true
	}
	shared := 0
	for _, w := range aw {
		if slices.Contains(bw, w) {
			shared++
		}
	}
	if union := len(aw) + len(bw) - shared; shared > 0 && 2*shared >= union {
		return true
	}
	ar, br := []rune(aj), []rune(bj)
	return editsWithin(ar, br, max(1, min(len(ar), len(br))/5))
}

// labWords splits a lab name into its distinct lowercase words.
func labWords(name string) []string {
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	slices.Sort(words)
	return slices.Compact(words)
}

// editsWithin reports whether a becomes b in at most limit insertions,
// deletions or substitutions.
func editsWithin(a, b []rune, limit int) bool {
	if len(a)-len(b) > limit || len(b)-len(a) > limit {
		return false
	}
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i, ra := range a {
		diagonal := row[0]
		row[0] = i + 1
		for j, rb := range b {
			cost := diagonal
			if ra != rb {
				cost = 1 + min(diagonal, row[j], row[j+1])
			}
			diagonal, row[j+1] = row[j+1], cost
		}
	}
	return row[len(b)] <= limit
}
