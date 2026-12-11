package store

// Mishap analyses: the document an agent sends when it has rated a window's
// reports (the seam-mishaps skill), its checks, and the counts the server
// makes from the ratings when it saves one. The console's handler and the
// demo fixture both save through AnalyzeMishaps.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/validate"
)

// MishapActionKinds are the kinds an analysis's action takes.
var MishapActionKinds = []string{"trigger", "memory", "memory-edit", "process", "tooling"}

// MishapMemoryVerdicts are the verdicts an analysis gives a memory.
var MishapMemoryVerdicts = []string{"not-heeded", "not-reaching", "unclear", "missing"}

// MishapAnalysisDoc is what seam mishaps analysis sends (POST
// /console/mishaps/analyses): the rating session and model, the window and
// scope it analyzed (as seam mishaps pending gave them), and its words. The
// server adds the counts (MishapAnalysisStats).
type MishapAnalysisDoc struct {
	Session  string            `json:"session,omitempty"`
	Model    string            `json:"model,omitempty"`
	Since    string            `json:"since"`
	Until    string            `json:"until"`
	Project  string            `json:"project,omitempty"`
	Headline string            `json:"headline"`
	Summary  string            `json:"summary"`
	Causes   []MishapCauseDoc  `json:"causes"`
	Actions  []MishapActionDoc `json:"actions"`
	Memories []MishapMemoryDoc `json:"memories,omitempty"`
}

// MishapCauseDoc is one recurring cause: its key (the one its reports'
// ratings carry), what it is, why it happens and what prevents it, and the
// memories that cover it.
type MishapCauseDoc struct {
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	Explanation string   `json:"explanation"`
	Prevention  string   `json:"prevention,omitempty"`
	Memories    []string `json:"memories,omitempty"`
}

// MishapActionDoc is one suggested action: its key (kept by an action
// suggested again), its kind, what to do and why, the causes it addresses,
// the memory it concerns, a tool-time trigger for kind trigger, and the
// instruction an agent follows to carry it out.
type MishapActionDoc struct {
	Key         string            `json:"key"`
	Kind        string            `json:"kind"`
	Title       string            `json:"title"`
	Why         string            `json:"why"`
	Causes      []string          `json:"causes"`
	Memory      string            `json:"memory,omitempty"`
	Trigger     *MishapTriggerDoc `json:"trigger,omitempty"`
	Instruction string            `json:"instruction"`
}

// MishapTriggerDoc is a suggested tool-time trigger, as a memory's triggers
// entry reads (core.MemoryTrigger).
type MishapTriggerDoc struct {
	Tool    string `json:"tool"`
	Command string `json:"command"`
	Mode    string `json:"mode,omitempty"`
	Message string `json:"message,omitempty"`
}

// MishapMemoryDoc is the analysis's verdict on one memory.
type MishapMemoryDoc struct {
	Name    string `json:"name"`
	Verdict string `json:"verdict"`
	Note    string `json:"note"`
}

// The analysis's limits.
const (
	mishapHeadlineMax    = 220
	mishapSummaryMax     = 1600
	mishapCausesMax      = 40
	mishapActionsMax     = 20
	mishapMemoriesMax    = 40
	mishapTitleMax       = 160
	mishapProseMax       = 900
	mishapInstructionMax = 2400
	mishapNameMax        = 128
)

// MishapAnalysisPayload is a saved analysis's payload: the document's words
// and the server's counts, and every project whose reports it read (which a
// filtered read handle hides the analysis by, store/view.go).
type MishapAnalysisPayload struct {
	Since    string              `json:"since"`
	Until    string              `json:"until"`
	Project  string              `json:"project,omitempty"`
	Scoped   bool                `json:"scoped,omitempty"`
	Headline string              `json:"headline"`
	Summary  string              `json:"summary"`
	Causes   []MishapCauseDoc    `json:"causes"`
	Actions  []MishapActionDoc   `json:"actions"`
	Memories []MishapMemoryDoc   `json:"memories,omitempty"`
	Stats    MishapAnalysisStats `json:"stats"`
	Projects []string            `json:"projects"`
}

// MishapAnalysisStats are the counts the server made when the analysis was
// saved, from the ratings in its window and scope.
type MishapAnalysisStats struct {
	Reports int            `json:"reports"`
	Rated   int            `json:"rated"`
	Impacts map[string]int `json:"impacts"`
	// Causes counts each cause's reports and their impacts, the projects
	// they came from, and up to three of them (the costliest, then the
	// newest), keyed by the cause.
	Causes map[string]MishapCauseStats `json:"causes"`
	// Actions counts the reports each action's causes hold, keyed by the
	// action.
	Actions map[string]MishapCauseStats `json:"actions"`
	// Memories resolves the memories the document names, by name: an id
	// once the index held one when it was saved.
	Memories map[string]string `json:"memories,omitempty"`
	// Previous is the analysis before this one, its reports and impacts, for
	// the comparison; "" for the first.
	Previous        string         `json:"previous,omitempty"`
	PreviousReports int            `json:"previousReports,omitempty"`
	PreviousImpacts map[string]int `json:"previousImpacts,omitempty"`
}

// MishapCauseStats counts one cause's (or one action's) reports.
type MishapCauseStats struct {
	Count    int            `json:"count"`
	Impacts  map[string]int `json:"impacts,omitempty"`
	Projects []string       `json:"projects,omitempty"`
	Examples []string       `json:"examples,omitempty"`
	First    time.Time      `json:"first,omitzero"`
	Last     time.Time      `json:"last,omitzero"`
}

// DecodeMishapPayload reads a saved analysis's payload.
func DecodeMishapPayload(raw []byte) (MishapAnalysisPayload, error) {
	var p MishapAnalysisPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, fmt.Errorf("payload: %w", err)
	}
	return p, nil
}

// mishapOneLine reports whether s is non-empty, one line, valid UTF-8 and at most
// max bytes.
func mishapOneLine(s string, max int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= max && !strings.ContainsAny(s, "\r\n") && utf8.ValidString(s)
}

// Check reports every problem with the document, in order: what a sending
// agent fixes before the analysis is saved.
func (d *MishapAnalysisDoc) Check() []string {
	var out []string
	add := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }
	if !mishapOneLine(d.Headline, mishapHeadlineMax) {
		add("headline is required: one line of at most %d bytes, the finding the owner reads first", mishapHeadlineMax)
	}
	if strings.TrimSpace(d.Summary) == "" || len(d.Summary) > mishapSummaryMax {
		add("summary is required: at most %d bytes, a few sentences on what the window's reports show", mishapSummaryMax)
	}
	if len(d.Causes) > mishapCausesMax {
		add("causes holds %d: at most %d", len(d.Causes), mishapCausesMax)
	}
	causes := map[string]bool{}
	for i, c := range d.Causes {
		switch {
		case !ValidMishapCause(c.Key):
			add("causes[%d].key %q: a cause key (lowercase letters, digits and single hyphens), the one its reports' ratings carry", i, c.Key)
		case causes[c.Key]:
			add("causes[%d].key %q is listed twice", i, c.Key)
		}
		causes[c.Key] = true
		if !mishapOneLine(c.Title, mishapTitleMax) {
			add("causes[%d].title is required: one line of at most %d bytes", i, mishapTitleMax)
		}
		if strings.TrimSpace(c.Explanation) == "" || len(c.Explanation) > mishapProseMax {
			add("causes[%d].explanation is required: at most %d bytes", i, mishapProseMax)
		}
		if len(c.Prevention) > mishapProseMax {
			add("causes[%d].prevention is %d bytes: at most %d", i, len(c.Prevention), mishapProseMax)
		}
		for j, m := range c.Memories {
			if !mishapOneLine(m, mishapNameMax) {
				add("causes[%d].memories[%d]: a memory's name", i, j)
			}
		}
	}
	if len(d.Actions) > mishapActionsMax {
		add("actions holds %d: at most %d", len(d.Actions), mishapActionsMax)
	}
	actions := map[string]bool{}
	for i, a := range d.Actions {
		switch {
		case !ValidMishapCause(a.Key):
			add("actions[%d].key %q: an action key (lowercase letters, digits and single hyphens); keep an earlier action's key when you suggest it again", i, a.Key)
		case actions[a.Key]:
			add("actions[%d].key %q is listed twice", i, a.Key)
		}
		actions[a.Key] = true
		if !slices.Contains(MishapActionKinds, a.Kind) {
			add("actions[%d].kind %q: valid values are %s", i, a.Kind, strings.Join(MishapActionKinds, ", "))
		}
		if !mishapOneLine(a.Title, mishapTitleMax) {
			add("actions[%d].title is required: one line of at most %d bytes", i, mishapTitleMax)
		}
		if strings.TrimSpace(a.Why) == "" || len(a.Why) > mishapProseMax {
			add("actions[%d].why is required: at most %d bytes", i, mishapProseMax)
		}
		if strings.TrimSpace(a.Instruction) == "" || len(a.Instruction) > mishapInstructionMax {
			add("actions[%d].instruction is required: at most %d bytes, what an agent does to carry the action out", i, mishapInstructionMax)
		}
		for _, c := range a.Causes {
			if !causes[c] {
				add("actions[%d].causes names %q, which causes does not list", i, c)
			}
		}
		if a.Memory != "" && !mishapOneLine(a.Memory, mishapNameMax) {
			add("actions[%d].memory: a memory's name", i)
		}
		switch {
		case a.Kind == "trigger" && a.Trigger == nil:
			add("actions[%d]: a trigger action carries its trigger (tool, command, mode, message)", i)
		case a.Kind == "trigger" && a.Memory == "":
			add("actions[%d]: a trigger action names the memory the trigger goes on", i)
		case a.Kind == "memory-edit" && a.Memory == "":
			add("actions[%d]: a memory-edit action names the memory to edit", i)
		}
		if t := a.Trigger; t != nil {
			if _, err := core.ValidateTrigger(0, core.MemoryTrigger{Tool: t.Tool, Command: t.Command, Mode: t.Mode, Message: t.Message}); err != nil {
				add("actions[%d].trigger: %s", i, strings.TrimPrefix(err.Error(), "triggers[0]."))
			}
		}
	}
	if len(d.Memories) > mishapMemoriesMax {
		add("memories holds %d: at most %d", len(d.Memories), mishapMemoriesMax)
	}
	for i, m := range d.Memories {
		if !mishapOneLine(m.Name, mishapNameMax) {
			add("memories[%d].name: a memory's name", i)
		}
		if !slices.Contains(MishapMemoryVerdicts, m.Verdict) {
			add("memories[%d].verdict %q: valid values are %s", i, m.Verdict, strings.Join(MishapMemoryVerdicts, ", "))
		}
		if strings.TrimSpace(m.Note) == "" || len(m.Note) > mishapProseMax {
			add("memories[%d].note is required: at most %d bytes", i, mishapProseMax)
		}
	}
	return out
}

// mishapStats counts the window's reports for an analysis: by impact, by the
// cause their ratings name, and for each action the reports its causes hold.
func mishapStats(stamps []MishapStamp, doc MishapAnalysisDoc) MishapAnalysisStats {
	st := MishapAnalysisStats{Impacts: map[string]int{}, Causes: map[string]MishapCauseStats{}, Actions: map[string]MishapCauseStats{}}
	byCause := map[string][]MishapStamp{}
	for _, s := range stamps {
		st.Reports++
		if s.Impact.Valid() {
			st.Rated++
			st.Impacts[string(s.Impact)]++
		}
		if s.Cause != "" {
			byCause[s.Cause] = append(byCause[s.Cause], s)
		}
	}
	count := func(list []MishapStamp) MishapCauseStats {
		cs := MishapCauseStats{Impacts: map[string]int{}}
		projects := map[string]bool{}
		for _, s := range list {
			cs.Count++
			if s.Impact.Valid() {
				cs.Impacts[string(s.Impact)]++
			}
			projects[cmp.Or(s.Project, validate.GlobalProject)] = true
			if cs.First.IsZero() || s.At.Before(cs.First) {
				cs.First = s.At
			}
			if s.At.After(cs.Last) {
				cs.Last = s.At
			}
		}
		for p := range projects {
			cs.Projects = append(cs.Projects, p)
		}
		slices.Sort(cs.Projects)
		ex := slices.Clone(list)
		slices.SortFunc(ex, func(a, b MishapStamp) int {
			return cmp.Or(b.Impact.Rank()-a.Impact.Rank(), b.At.Compare(a.At))
		})
		for _, s := range ex[:min(len(ex), 3)] {
			cs.Examples = append(cs.Examples, s.ID)
		}
		return cs
	}
	for _, c := range doc.Causes {
		st.Causes[c.Key] = count(byCause[c.Key])
	}
	for _, a := range doc.Actions {
		var list []MishapStamp
		for _, c := range a.Causes {
			list = append(list, byCause[c]...)
		}
		st.Actions[a.Key] = count(list)
	}
	return st
}

// ErrMishapWindowEmpty is AnalyzeMishaps's answer when the window and scope
// hold no report.
var ErrMishapWindowEmpty = errors.New("the window holds no report")

// MishapAnalyzeInput is one analysis to save: the checked document, the
// window and scope it read (Filter's Since, Until, Project and ByProject;
// Since zero for all time), the session that sent it and the model that
// wrote it, its id ("" for a new one) and the time it is saved.
type MishapAnalyzeInput struct {
	Doc    MishapAnalysisDoc
	Filter MishapFilter
	By     string
	Model  string
	ID     string
	Now    time.Time
}

// AnalyzeMishaps saves an analysis of the reports view shows in the input's
// window and scope: the document's words, the counts their ratings make
// (mishapStats), the analysis before it for the comparison, the memories
// the words name resolved to ids through view, and every project whose
// reports it read. The document must have passed Check. It answers
// ErrMishapWindowEmpty when the window holds no report.
func AnalyzeMishaps(ctx context.Context, view, db *sql.DB, in MishapAnalyzeInput) (MishapAnalysis, MishapAnalysisPayload, error) {
	doc, f := in.Doc, MishapFilter{Since: in.Filter.Since, Until: in.Filter.Until, Project: in.Filter.Project, ByProject: in.Filter.ByProject}
	payload := MishapAnalysisPayload{Until: core.FormatTime(f.Until), Headline: strings.TrimSpace(doc.Headline),
		Summary: strings.TrimSpace(doc.Summary), Causes: doc.Causes, Actions: doc.Actions, Memories: doc.Memories}
	if !f.Since.IsZero() {
		payload.Since = core.FormatTime(f.Since)
	}
	if f.ByProject {
		payload.Project, payload.Scoped = cmp.Or(f.Project, validate.GlobalProject), true
	}
	stamps, err := ListMishapStamps(ctx, view, f)
	if err != nil {
		return MishapAnalysis{}, payload, fmt.Errorf("store.AnalyzeMishaps: %w", err)
	}
	if len(stamps) == 0 {
		return MishapAnalysis{}, payload, ErrMishapWindowEmpty
	}
	payload.Stats = mishapStats(stamps, doc)
	prev, err := ListMishapAnalyses(ctx, view, 1)
	if err != nil {
		return MishapAnalysis{}, payload, fmt.Errorf("store.AnalyzeMishaps: %w", err)
	}
	if len(prev) > 0 {
		p, err := DecodeMishapPayload(prev[0].Payload)
		if err != nil {
			return MishapAnalysis{}, payload, fmt.Errorf("store.AnalyzeMishaps: analysis %s: %w", prev[0].ID, err)
		}
		payload.Stats.Previous = prev[0].ID
		payload.Stats.PreviousReports, payload.Stats.PreviousImpacts = p.Stats.Reports, p.Stats.Impacts
	}
	names := map[string]bool{}
	for _, c := range doc.Causes {
		for _, m := range c.Memories {
			names[m] = true
		}
	}
	for _, a := range doc.Actions {
		if a.Memory != "" {
			names[a.Memory] = true
		}
	}
	for _, m := range doc.Memories {
		names[m.Name] = true
	}
	for name := range names {
		ms, err := MemoriesByName(ctx, view, name)
		if err != nil {
			return MishapAnalysis{}, payload, fmt.Errorf("store.AnalyzeMishaps: %w", err)
		}
		if len(ms) > 0 {
			if payload.Stats.Memories == nil {
				payload.Stats.Memories = map[string]string{}
			}
			payload.Stats.Memories[name] = ms[0].ID
		}
	}
	projects := map[string]bool{}
	for _, st := range stamps {
		if st.Project != "" && !projects[st.Project] {
			projects[st.Project] = true
			payload.Projects = append(payload.Projects, st.Project)
		}
	}
	slices.Sort(payload.Projects)
	raw, err := json.Marshal(payload)
	if err != nil {
		return MishapAnalysis{}, payload, fmt.Errorf("store.AnalyzeMishaps: %w", err)
	}
	id := in.ID
	if id == "" {
		if id, err = core.NewID(); err != nil {
			return MishapAnalysis{}, payload, fmt.Errorf("store.AnalyzeMishaps: %w", err)
		}
	}
	a := MishapAnalysis{ID: id, CreatedAt: in.Now, SessionID: in.By, Model: strings.TrimSpace(in.Model), Since: f.Since, Until: f.Until, Payload: raw}
	if err := SaveMishapAnalysis(ctx, db, a); err != nil {
		return MishapAnalysis{}, payload, err
	}
	return a, payload, nil
}
