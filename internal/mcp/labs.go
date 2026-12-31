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

// labState is what a connection remembers of one lab.
type labState struct {
	// opened: lab_open named it here, so a call that names no lab may mean it.
	opened bool
	// goal was given to lab_open and is on no trial yet: the next one recorded
	// in the lab carries it.
	goal string
	// checked: the prior work was looked up since the lab's last trial.
	checked bool
}

// setBindingLab records the current research lab on the connection's binding, so
// a later trial_record can inherit it. It is a no-op on a stateless transport
// (no client session id) -- such callers pass lab explicitly. On a connection
// with no session binding it deliberately creates a session-less entry: that
// preserves lab affinity, and getBinding refuses to report the entry as a
// session binding, so scope resolution still falls through to the ambient
// fallback or errNoScope.
func (s *Server) setBindingLab(ctx context.Context, lab string) {
	s.updateLab(ctx, lab, func(b *binding, st *labState) { b.lab, st.opened = lab, true })
}

// updateLab changes what the connection remembers of lab, under the lock its
// map is shared by.
func (s *Server) updateLab(ctx context.Context, lab string, fn func(*binding, *labState)) {
	id := s.mcpSessionID(ctx)
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, held := s.bindings[id]
	switch account := access.AccountOf(ctx); {
	case !held:
		b.account = account
	case b.account != account:
		return // another principal's connection, presented by its id (labsOf)
	}
	if b.labs == nil {
		b.labs = map[string]labState{}
	}
	st, known := b.labs[lab]
	fn(&b, &st)
	if known || len(b.labs) < labsPerConnection {
		b.labs[lab] = st
	}
	b.touchedAt = time.Now()
	s.bindings[id] = b
}

// boundLab returns the lab last opened on the connection, or "". It reads the
// raw entry, not the session binding: lab affinity survives on a connection
// that never ran session_start.
func (s *Server) boundLab(ctx context.Context) string {
	if b, ok := s.rawBinding(ctx); ok && b.account == access.AccountOf(ctx) {
		return b.lab
	}
	return ""
}

// labsOf returns what the connection remembers of its labs. The caller holds
// Server.mu. Like a session binding, it is the principal's that made it: a
// request speaking for anyone else that presents the same MCP session id is
// told no lab's name and no goal.
func (s *Server) labsOf(ctx context.Context) map[string]labState {
	b := s.bindings[s.mcpSessionID(ctx)]
	if b.account != access.AccountOf(ctx) {
		return nil
	}
	return b.labs
}

// labStateOf returns what the connection remembers of lab.
func (s *Server) labStateOf(ctx context.Context, lab string) labState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.labsOf(ctx)[lab]
}

// inheritedLab is the lab a call that names none means: the one opened on its
// connection, "" for none. A connection that opened several is refused rather
// than read as its latest: an agent and its subagents share one, so the latest
// may be another's, and a trial filed in the wrong lab stays there for good.
func (s *Server) inheritedLab(ctx context.Context) (string, error) {
	lab := s.boundLab(ctx)
	if lab == "" {
		return "", nil
	}
	s.mu.Lock()
	labs := s.labsOf(ctx)
	var opened []string
	for _, name := range slices.Sorted(maps.Keys(labs)) {
		if labs[name].opened {
			opened = append(opened, name)
		}
	}
	s.mu.Unlock()
	if len(opened) > 1 {
		return "", fmt.Errorf("ambiguous lab: %d labs were opened on this connection (%s), which an agent shares with its subagents; pass lab=<name>",
			len(opened), strings.Join(opened[:min(len(opened), similarLabsMax)], ", "))
	}
	return lab, nil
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
	s.updateLab(ctx, lab, func(_ *binding, st *labState) { st.checked = true })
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
