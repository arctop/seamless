package console

// The Mishaps screen's Insights tab: the analyses agents saved with the
// seam-mishaps skill, the newest (or the one ?analysis= names) drawn as what
// to do next. An analysis's words are its agent's (the headline, the causes,
// the actions); its figures are the server's, counted from the ratings when it
// was saved (store.MishapAnalysisStats), and what happened since is counted live:
// the reports each cause still drew after the analysis, and, for an action
// the owner marked done, its causes' reports before and after the mark. Under
// it sits the run card: how to run the skill now, over a window the owner
// picks, and how to schedule it in the owner's own agent, each as text to
// copy.

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

// mishapsSkill is the skill that rates the reports and writes the analyses.
const mishapsSkill = "seam-mishaps"

// mishapAnalysisBrief is an analysis in brief: the Overview's teaser, the
// tab bar's count, and the JSON's latest.
type mishapAnalysisBrief struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	Headline string    `json:"headline"`
	Reports  int       `json:"reports"`
	Open     int       `json:"openActions"`

	Window string `json:"-"`
	Scope  string `json:"-"` // the project it read, "" for every project
	Href   string `json:"-"`
}

// briefOf is a's brief, its open actions counted against decisions.
func briefOf(a store.MishapAnalysis, decisions map[string]store.MishapActionDecision) (mishapAnalysisBrief, error) {
	p, err := store.DecodeMishapPayload(a.Payload)
	if err != nil {
		return mishapAnalysisBrief{}, fmt.Errorf("analysis %s: %w", a.ID, err)
	}
	b := mishapAnalysisBrief{ID: a.ID, At: a.CreatedAt, Headline: p.Headline, Reports: p.Stats.Reports,
		Window: mishapWindowLabel(a.Since, a.Until), Scope: p.Project, Href: mishapsPath + "?tab=insights&analysis=" + a.ID}
	for _, act := range p.Actions {
		if _, decided := decisions[act.Key]; !decided {
			b.Open++
		}
	}
	return b, nil
}

// mishapWindowLabel is an analysis's window as a phrase ("Dec 3 to Dec 10",
// "all time to Dec 10"), in the server's local time.
func mishapWindowLabel(since, until time.Time) string {
	u := until.Local()
	if since.IsZero() {
		return "all time to " + u.Format("Jan 2")
	}
	s := since.Local()
	if s.Year() != u.Year() {
		return s.Format("Jan 2, 2006") + " to " + u.Format("Jan 2, 2006")
	}
	if s.YearDay() == u.YearDay() {
		return s.Format("Jan 2, 15:04") + " to " + u.Format("15:04")
	}
	return s.Format("Jan 2") + " to " + u.Format("Jan 2")
}

// mishapsInsights is the Insights tab's drawing.
type mishapsInsights struct {
	// Analysis is the analysis drawn, nil before the first is saved.
	Analysis *mishapInsight
	// History lists the analyses, newest first, the drawn one marked.
	History []mishapAnalysisBrief
	// Run is the run and schedule card.
	Run mishapRunCard
}

// mishapInsight is one analysis, drawn.
type mishapInsight struct {
	ID, Model, Session, SessionID string
	// Face is the face of the session that saved it (agent_face.go).
	Face              *bdFace
	CreatedAt         time.Time
	Window, Scope     string
	Headline, Summary string
	Reports, Rated    int
	// IsLatest says the newest analysis is drawn; Latest links it otherwise.
	IsLatest bool
	Latest   string
	// Tiles are the impact levels, the most costly first, each against the
	// previous analysis's count where there is one; Bar splits them.
	Tiles []mishapLevelCount
	Bar   template.HTML
	// Open are the actions to take, the weightiest first; Handled the ones
	// the owner marked done or dismissed.
	Open, Handled []mishapActionCard
	Causes        []mishapCauseRow
	Memories      []mishapVerdictRow
	// After counts the reports recorded since the analysis's window ended,
	// and AfterUnrated those of them no agent has rated yet.
	After, AfterUnrated int
	AfterHref           string
}

// mishapActionCard is one suggested action, drawn.
type mishapActionCard struct {
	Key, Kind, KindLabel, KindIcon, Title, Why string
	Causes                                     []mishapLink
	Memory, MemoryHref                         string
	Trigger                                    *store.MishapTriggerDoc
	TriggerMode                                string
	Instruction                                string
	// Copy is the text the copy button carries: the action as an
	// instruction to the owner's agent.
	Copy string
	// Evidence counts the reports the action's causes held in the window,
	// Mix splits them by impact, EvidenceHref lists them.
	Evidence     int
	Mix          template.HTML
	MixLabel     string
	EvidenceHref string
	State        string
	StateAt      time.Time
	// Again marks an action suggested again after the owner marked it done:
	// what was done did not hold.
	Again bool
	// Effect is a done action's causes' reports before and after the mark.
	Effect     *mishapEffect
	AnalysisID string
	Return     string
	// Rank is the card's place in its list, from 1.
	Rank   int
	weight int
}

// mishapEffect compares a done action's causes' rated reports over the span
// since the owner marked it done with the span of the same length before.
type mishapEffect struct {
	Before, After, Unrated int
	Span                   string
	Tone                   string // ok when fewer, warn when as many or more
}

// mishapCauseRow is one recurring cause, drawn.
type mishapCauseRow struct {
	Key, Title, Explanation, Prevention string
	Count                               int
	Share                               string
	Mix                                 template.HTML
	MixLabel                            string
	// MixWidth is the mix bar's width, in percent of the widest cause's:
	// the bar's length is the cause's count, its colors the impacts.
	MixWidth int
	Projects []string
	Examples []mishapExample
	Memories []mishapLink
	Href     string
	// After counts the rated reports with this cause recorded since the
	// analysis's window ended: the cause still at work.
	After  int
	weight int
}

// mishapExample is one report a cause holds.
type mishapExample struct {
	ID, Text, Label, Tone string
}

// mishapVerdictRow is the analysis's verdict on one memory.
type mishapVerdictRow struct {
	Name, Href, Verdict, Label, Note string
}

// mishapImpactWeight weighs an impact for ordering: what a cause or an
// action's reports cost, the costliest by far first.
func mishapImpactWeight(impacts map[string]int) int {
	w := 0
	for k, n := range impacts {
		w += n * map[string]int{"severe": 27, "major": 9, "minor": 3, "near-miss": 1}[k]
	}
	return w
}

// mishapMix is an impact split as a small bar and a phrase ("2 severe, 3 minor").
func mishapMix(label string, impacts map[string]int) (template.HTML, string) {
	var segs []rankSeg
	var words []string
	for i := len(core.MishapImpacts) - 1; i >= 0; i-- {
		lvl := core.MishapImpacts[i]
		if n := impacts[string(lvl)]; n > 0 {
			segs = append(segs, rankSeg{Name: lvl.Label(), Tone: impactTone(lvl), Value: int64(n)})
			words = append(words, strconv.Itoa(n)+" "+string(lvl))
		}
	}
	return splitBar(label, segs), strings.Join(words, ", ")
}

// mishapActionKind is a kind's label and icon.
func mishapActionKind(kind string) (label, icon string) {
	switch kind {
	case "trigger":
		return "Tool-time trigger", "shield-check"
	case "memory":
		return "New memory", "database"
	case "memory-edit":
		return "Sharpen a memory", "pencil"
	case "process":
		return "Process", "list-checks"
	case "tooling":
		return "Tooling", "wrench"
	}
	return kind, "sparkles"
}

// mishapVerdictLabel is a memory verdict as the owner reads it.
func mishapVerdictLabel(v string) string {
	return map[string]string{"not-heeded": "Seen, not heeded", "not-reaching": "Not reaching agents",
		"unclear": "Unclear", "missing": "Missing"}[v]
}

// mishapsInsights fills the Insights tab: the drawn analysis (?analysis=, or
// the newest), the history, and the run card.
func (s *Service) mishapsInsights(ctx context.Context, q mishapsQuery, data *mishapsData, analyses []store.MishapAnalysis,
	decisions map[string]store.MishapActionDecision, now time.Time) error {
	db := s.db(ctx)
	in := &mishapsInsights{}
	data.Insights = in
	var drawn *store.MishapAnalysis
	if q.analysis != "" {
		a, err := store.MishapAnalysisByID(ctx, db, q.analysis)
		if err != nil {
			return err
		}
		drawn = &a
	} else if len(analyses) > 0 {
		drawn = &analyses[0]
	}
	for _, a := range analyses {
		b, err := briefOf(a, decisions)
		if err != nil {
			return err
		}
		in.History = append(in.History, b)
	}
	if drawn != nil {
		ins, err := s.mishapInsight(ctx, q, *drawn, analyses, decisions, now)
		if err != nil {
			return err
		}
		in.Analysis = ins
	}
	run, err := s.mishapRun(ctx, q, now)
	if err != nil {
		return err
	}
	in.Run = run
	return nil
}

// mishapInsight draws one analysis.
func (s *Service) mishapInsight(ctx context.Context, q mishapsQuery, a store.MishapAnalysis, analyses []store.MishapAnalysis,
	decisions map[string]store.MishapActionDecision, now time.Time) (*mishapInsight, error) {
	db := s.db(ctx)
	p, err := store.DecodeMishapPayload(a.Payload)
	if err != nil {
		return nil, fmt.Errorf("analysis %s: %w", a.ID, err)
	}
	ins := &mishapInsight{ID: a.ID, Model: a.Model, SessionID: a.SessionID, CreatedAt: a.CreatedAt,
		Window: mishapWindowLabel(a.Since, a.Until), Scope: cmp.Or(p.Project, "every project"),
		Headline: p.Headline, Summary: p.Summary, Reports: p.Stats.Reports, Rated: p.Stats.Rated}
	if a.SessionID != "" {
		sess := s.sourceSessionResolver(ctx)(a.SessionID)
		ins.Session, ins.Face = cmp.Or(sess.Name, a.SessionID), faceIn(sess)
	}
	ins.IsLatest = len(analyses) > 0 && analyses[0].ID == a.ID
	if !ins.IsLatest {
		ins.Latest = q.scope(mishapsTabInsights).href()
	}
	scope := store.MishapFilter{}
	if p.Scoped {
		slug, err := validate.Project(p.Project)
		if err != nil {
			return nil, fmt.Errorf("analysis %s: project %q: %w", a.ID, p.Project, err)
		}
		scope.Project, scope.ByProject = slug, true
	}
	// Reports scope: the analysis's project, its window's end onward.
	rq := mishapsQuery{tab: mishapsTabReports}
	if p.Scoped {
		rq.project = p.Project
	}

	// The tiles: each level against the previous analysis.
	var split []rankSeg
	for _, key := range mishapImpactKeys() {
		lc := mishapLevelCount{Impact: key, Name: levelName(mishapsMeasureImpact, key), Tone: impactTone(core.MishapImpact(key))}
		if lvl := core.MishapImpact(key); lvl.Valid() {
			lc.Count, lc.Meaning = p.Stats.Impacts[key], lvl.Meaning()
			if p.Stats.Previous != "" {
				prior := p.Stats.PreviousImpacts[key]
				lc.Prior, lc.Delta = &prior, volumeDelta(lc.Count, prior, true, riseBad)
			}
		} else {
			lc.Count, lc.Meaning = p.Stats.Reports-p.Stats.Rated, "Reports in the window no agent had rated when the analysis was saved."
		}
		lc.Share = chartShare(int64(lc.Count), int64(p.Stats.Reports))
		ins.Tiles = append(ins.Tiles, lc)
		split = append(split, rankSeg{Name: lc.Name, Tone: lc.Tone, Value: int64(lc.Count)})
	}
	ins.Bar = splitBar("Reports by impact", split)

	// What happened since: every report after the window's end, by cause.
	after := scope
	after.Since = a.Until
	afterStamps, err := store.ListMishapStamps(ctx, db, after)
	if err != nil {
		return nil, err
	}
	afterByCause := map[string]int{}
	for _, st := range afterStamps {
		ins.After++
		if !st.Impact.Valid() {
			ins.AfterUnrated++
		}
		if st.Cause != "" {
			afterByCause[st.Cause]++
		}
	}
	if ins.After > 0 {
		aq := rq
		aq.days = max(1, int(now.Sub(a.Until).Hours()/24)+1)
		ins.AfterHref = aq.href()
	}

	// The texts the cards' memory names link to.
	memHref := func(name string) string {
		if id := p.Stats.Memories[name]; id != "" {
			return "/console/memories/" + id
		}
		return ""
	}
	causeTitle := map[string]string{}
	for _, c := range p.Causes {
		causeTitle[c.Key] = c.Title
	}

	// Causes, the costliest first.
	reportIDs := map[string]bool{}
	for _, c := range p.Causes {
		for _, id := range p.Stats.Causes[c.Key].Examples {
			reportIDs[id] = true
		}
	}
	examples, err := s.mishapExamples(ctx, reportIDs)
	if err != nil {
		return nil, err
	}
	for _, c := range p.Causes {
		cs := p.Stats.Causes[c.Key]
		key := c.Key
		row := mishapCauseRow{Key: c.Key, Title: c.Title, Explanation: c.Explanation, Prevention: c.Prevention,
			Count: cs.Count, Share: chartShare(int64(cs.Count), int64(p.Stats.Reports)), Projects: cs.Projects,
			After: afterByCause[c.Key], weight: mishapImpactWeight(cs.Impacts)}
		cq := rq
		cq.cause = key
		row.Href = cq.href()
		row.Mix, row.MixLabel = mishapMix("Reports of "+c.Title+" by impact", cs.Impacts)
		for _, id := range cs.Examples {
			if ex, ok := examples[id]; ok {
				row.Examples = append(row.Examples, ex)
			}
		}
		for _, m := range c.Memories {
			row.Memories = append(row.Memories, mishapLink{Label: m, Href: memHref(m)})
		}
		ins.Causes = append(ins.Causes, row)
	}
	slices.SortStableFunc(ins.Causes, func(x, y mishapCauseRow) int { return cmp.Or(y.weight-x.weight, y.Count-x.Count) })
	widest := 0
	for _, c := range ins.Causes {
		widest = max(widest, c.Count)
	}
	for i := range ins.Causes {
		if widest > 0 && ins.Causes[i].Count > 0 {
			ins.Causes[i].MixWidth = max(4, ins.Causes[i].Count*100/widest)
		}
	}

	// Actions: open ones to take, the weightiest first; the rest handled.
	var effectFrom time.Time
	for _, act := range p.Actions {
		if d, ok := decisions[act.Key]; ok && d.State == store.MishapActionDone {
			span := min(now.Sub(d.ChangedAt), 30*24*time.Hour)
			if from := d.ChangedAt.Add(-span); effectFrom.IsZero() || from.Before(effectFrom) {
				effectFrom = from
			}
		}
	}
	var effectStamps []store.MishapStamp
	if !effectFrom.IsZero() {
		ef := scope
		ef.Since = effectFrom
		if effectStamps, err = store.ListMishapStamps(ctx, db, ef); err != nil {
			return nil, err
		}
	}
	for _, act := range p.Actions {
		as := p.Stats.Actions[act.Key]
		label, icon := mishapActionKind(act.Kind)
		card := mishapActionCard{Key: act.Key, Kind: act.Kind, KindLabel: label, KindIcon: icon, Title: act.Title, Why: act.Why,
			Memory: act.Memory, MemoryHref: memHref(act.Memory), Trigger: act.Trigger, Instruction: act.Instruction,
			Evidence: as.Count, State: store.MishapActionOpen, AnalysisID: a.ID, weight: mishapImpactWeight(as.Impacts),
			Return: q.scope(mishapsTabInsights).href()}
		if q.analysis != "" {
			card.Return = mishapsPath + "?tab=insights&analysis=" + a.ID
		}
		if t := act.Trigger; t != nil {
			card.TriggerMode = cmp.Or(t.Mode, core.TriggerModeWarn)
		}
		card.Mix, card.MixLabel = mishapMix("Reports behind "+act.Title+" by impact", as.Impacts)
		for _, c := range act.Causes {
			cq := rq
			cq.cause = c
			card.Causes = append(card.Causes, mishapLink{Key: c, Label: cmp.Or(causeTitle[c], c), Href: cq.href()})
		}
		if len(act.Causes) == 1 {
			card.EvidenceHref = card.Causes[0].Href
		}
		card.Copy = mishapActionCopy(act, ins, a.ID)
		if d, ok := decisions[act.Key]; ok {
			card.State, card.StateAt = d.State, d.ChangedAt
			if d.State == store.MishapActionDone {
				card.Again = d.AnalysisID != a.ID && d.ChangedAt.Before(a.CreatedAt)
				card.Effect = mishapEffectOf(act.Causes, d.ChangedAt, now, effectStamps)
			}
		}
		if card.State == store.MishapActionOpen || card.Again {
			ins.Open = append(ins.Open, card)
		} else {
			ins.Handled = append(ins.Handled, card)
		}
	}
	slices.SortStableFunc(ins.Open, func(x, y mishapActionCard) int { return cmp.Or(y.weight-x.weight, y.Evidence-x.Evidence) })
	for i := range ins.Open {
		ins.Open[i].Rank = i + 1
	}
	for i := range ins.Handled {
		ins.Handled[i].Rank = i + 1
	}

	for _, m := range p.Memories {
		ins.Memories = append(ins.Memories, mishapVerdictRow{Name: m.Name, Href: memHref(m.Name), Verdict: m.Verdict,
			Label: mishapVerdictLabel(m.Verdict), Note: m.Note})
	}
	return ins, nil
}

// mishapEffectOf compares a done action's causes' reports since it was marked
// done (at) with the span of the same length before, at most 30 days each.
func mishapEffectOf(causes []string, at, now time.Time, stamps []store.MishapStamp) *mishapEffect {
	span := min(now.Sub(at), 30*24*time.Hour)
	if span <= 0 {
		return nil
	}
	e := &mishapEffect{}
	for _, st := range stamps {
		switch {
		case st.At.Before(at.Add(-span)) || st.At.After(at.Add(span)):
		case !st.At.Before(at) && !st.Impact.Valid():
			e.Unrated++
		case slices.Contains(causes, st.Cause) && st.At.Before(at):
			e.Before++
		case slices.Contains(causes, st.Cause):
			e.After++
		}
	}
	days := int(span.Hours() / 24)
	e.Span = plural(max(days, 1), "day", "days")
	if span < 24*time.Hour {
		e.Span = plural(max(int(span.Hours()), 1), "hour", "hours")
	}
	e.Tone = "ok"
	if e.After >= e.Before && (e.After > 0 || e.Before == 0) {
		e.Tone = "warn"
	}
	return e
}

// mishapExamples reads the reports ids name, through the request's handle,
// as a cause's examples.
func (s *Service) mishapExamples(ctx context.Context, ids map[string]bool) (map[string]mishapExample, error) {
	out := map[string]mishapExample{}
	if len(ids) == 0 {
		return out, nil
	}
	list := make([]string, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	reports, err := store.MishapsByIDs(ctx, s.db(ctx), list)
	if err != nil {
		return nil, err
	}
	for _, rep := range reports {
		ex := mishapExample{ID: rep.ID, Text: core.MishapText(rep.Description, rep.Type), Tone: seriesClass(0), Label: "not rated"}
		if rt := rep.Rating; rt != nil {
			ex.Label, ex.Tone = string(rt.Impact), impactTone(rt.Impact)
		}
		out[rep.ID] = ex
	}
	return out, nil
}

// mishapActionCopy is an action as an instruction to the owner's agent: what
// to do, why, the memory and trigger it concerns, and how to mark it done.
func mishapActionCopy(act store.MishapActionDoc, ins *mishapInsight, analysisID string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "From the Seamless mishap analysis of %s (%s, %s):\n\n", ins.Window, plural(ins.Reports, "report", "reports"), ins.Scope)
	fmt.Fprintf(&b, "%s\n", act.Title)
	fmt.Fprintf(&b, "Why: %s\n", strings.TrimSpace(act.Why))
	if act.Memory != "" {
		fmt.Fprintf(&b, "Memory: %s\n", act.Memory)
	}
	if t := act.Trigger; t != nil {
		fmt.Fprintf(&b, "Tool-time trigger to add to that memory's triggers: %s\n", compactJSON(t))
	}
	fmt.Fprintf(&b, "\nWhat to do: %s\n", strings.TrimSpace(act.Instruction))
	fmt.Fprintf(&b, "\nWhen it is done, mark it done: seam mishaps action %s done --analysis %s", act.Key, analysisID)
	return b.String()
}

// mishapRunCard is the Insights tab's run card: the windows a run can cover,
// each with its unrated reports, an estimate and the text to copy, and the
// cadences a schedule can take, each with its text.
type mishapRunCard struct {
	Windows  []mishapRunChoice
	Cadences []mishapRunChoice
	Skill    string
	// Unrated counts the scope's reports no agent has rated, all time.
	Unrated int
}

// mishapRunChoice is one window or cadence: its key and label, the count and
// estimate a window shows, and the text the copy button carries.
type mishapRunChoice struct {
	Key, Label, Detail, Copy string
	Count                    int
	Checked                  bool
}

// mishapRunWindows are the run card's windows: the ?since= each passes and
// its label.
var mishapRunWindows = []struct{ key, label string }{
	{"24h", "Last 24 hours"}, {"7d", "Last 7 days"}, {"30d", "Last 30 days"}, {"90d", "Last 90 days"}, {"all", "Everything unrated"},
}

// mishapRunCadences are the run card's schedules: the key, the label, and
// when the task runs, in the words the instruction uses.
var mishapRunCadences = []struct{ key, label, when, since string }{
	{"daily", "Daily", "every day at about 9:00 local time", "last"},
	{"weekly", "Weekly", "every Monday at about 9:00 local time", "last"},
	{"monthly", "Monthly", "on the first day of every month at about 9:00 local time", "last"},
}

// mishapRun fills the run card: per window, the scope's unrated reports and
// the text that has an agent rate them; per cadence, the text that has an
// agent schedule the same run on this computer.
func (s *Service) mishapRun(ctx context.Context, q mishapsQuery, now time.Time) (mishapRunCard, error) {
	card := mishapRunCard{Skill: mishapsSkill}
	scopeArg, scopeWords := "", ""
	if q.project != "" {
		scopeArg, scopeWords = " --project "+q.project, " in "+q.project
	}
	checked := false
	for _, w := range mishapRunWindows {
		f := store.MishapFilter{Project: q.slug, ByProject: q.project != ""}
		switch w.key {
		case "all":
		case "90d":
			f.Since = now.AddDate(0, 0, -90)
		default:
			f.Since = store.ResolveRetrievalWindow(w.key, now).Since
		}
		byImpact, err := store.CountMishapImpacts(ctx, s.db(ctx), f)
		if err != nil {
			return card, err
		}
		n := byImpact[""]
		if w.key == "all" {
			card.Unrated = n
		}
		c := mishapRunChoice{Key: w.key, Label: w.label, Count: n}
		phrase := strings.ToLower(w.label[:1]) + w.label[1:]
		if w.key == "all" {
			phrase = "all time"
		}
		c.Detail = "nothing to rate"
		if n > 0 {
			c.Detail = plural(n, "report", "reports") + " to rate, about " + mishapTokens(mishapTokenEstimate(n, n*mishapAvgReportBytes)) + " tokens"
		}
		c.Copy = "Use the " + mishapsSkill + " skill to review the Seamless mishap reports from " + phrase + scopeWords +
			": rate the impact of each report not rated yet, then save an analysis of what they show. Start with: seam mishaps pending --since " +
			w.key + scopeArg + "\n\nIf that skill is not installed, run seam mishaps pending --help and follow the steps it gives."
		if !checked && n > 0 && w.key != "24h" {
			c.Checked, checked = true, true
		}
		card.Windows = append(card.Windows, c)
	}
	if !checked {
		card.Windows[1].Checked = true
	}
	for i, cd := range mishapRunCadences {
		prompt := "Use the " + mishapsSkill + " skill to review the Seamless mishap reports since the last analysis" + scopeWords +
			" (seam mishaps pending --since " + cd.since + scopeArg + "): rate the impact of each report not rated yet, then save an analysis. " +
			"Run unattended: ask nothing, and when more reports wait than one run should rate, rate the oldest " +
			strconv.Itoa(mishapsPendingMax) + " and say so in the analysis."
		c := mishapRunChoice{Key: cd.key, Label: cd.label, Detail: cd.when, Checked: i == 1,
			Copy: "Set up a recurring scheduled task on this computer that runs " + cd.when + ", with this prompt:\n\n" + prompt +
				"\n\nIt must run on this computer, not in a cloud sandbox: it needs the local seam command and the Seamless daemon. " +
				"Use your own scheduler (in Claude Code, a durable scheduled task; in Codex, an automation). " +
				"If yours only schedules cloud runs, add a launchd or cron entry on this computer that runs your agent's CLI headless with that prompt. " +
				"Then tell me when the first run is due, and whether the schedule expires."}
		card.Cadences = append(card.Cadences, c)
	}
	return card, nil
}

// mishapAvgReportBytes is a report's text length the run card estimates
// with: about what agents write.
const mishapAvgReportBytes = 320

// mishapTokens is a token count rounded for reading ("40k", "1.2M").
func mishapTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1_000_000, 'f', 1, 64) + "M"
	case n >= 10_000:
		return strconv.Itoa((n+500)/1000) + "k"
	case n >= 1000:
		return strconv.FormatFloat(float64(n)/1000, 'f', 1, 64) + "k"
	}
	return strconv.Itoa(n)
}
