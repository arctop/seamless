package console

// The Mishaps screen's Overview tab: the scope and window's reports by
// severity, against the prior window of the same length, over time as
// stacked columns, by project as split bars and by type as ranked bars, and
// the memories the reports named with what their numbers say.
//
// Severity is drawn by one of two measures. Hazard is a fixed property of a
// report's type (core.MishapType.Hazard): it rates the kind, never the
// report, and leaves the other type and the untyped reports unrated. Impact
// is what one report cost, as an agent rated it (the seam-mishaps skill,
// store.MishapRating): it leaves only the reports no agent has rated yet.
// Both draw in the four severity steps (--sev-1..4), distinct hues, so a
// level keeps its color on every chart, tile, chip and row; the reports no
// level covers wear Other's neutral.

import (
	"cmp"
	"context"
	"html/template"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

// mishapProjectRows is how many projects the project bars draw when two or
// more are left over; a line under them counts the rest.
const mishapProjectRows = 8

// mishapMemoryRows is how many memories the Overview draws before the rest
// fold into a list behind a toggle.
const mishapMemoryRows = 8

// mishapLevelCount is one severity tile: a level of the measure, or the
// reports no level covers ("unrated"), with its count in the window and,
// while the page compares, in the prior one.
type mishapLevelCount struct {
	Key     string   `json:"hazard,omitempty"`
	Impact  string   `json:"impact,omitempty"`
	Meaning string   `json:"meaning"`
	Types   []string `json:"types,omitempty"`
	Count   int      `json:"count"`
	Prior   *int     `json:"prior,omitempty"`

	Name  string `json:"-"`
	Tone  string `json:"-"`
	Share string `json:"-"`
	Delta delta  `json:"-"`
	Href  string `json:"-"`
	// Ask is an unrated tile's call to rate (impact only): the Insights tab.
	Ask string `json:"-"`
}

// mishapBucket is one column of the timeline: where it starts (local time)
// and its reports, in all and by the measure's level (zeros left out).
type mishapBucket struct {
	Start  time.Time      `json:"start"`
	Total  int            `json:"total"`
	Counts map[string]int `json:"counts,omitempty"`
}

// mishapProjectCount is one scope's reports, in all and by the measure's
// level (zeros left out). Project "" is the global scope.
type mishapProjectCount struct {
	Project string         `json:"project,omitempty"`
	Count   int            `json:"count"`
	Counts  map[string]int `json:"counts,omitempty"`
}

// mishapMemoryCount is a memory, the number of the window's reports naming
// it, and how many times it surfaced to agents in the window (all time:
// store.InjectCounts, the retrieval statistics as of their last rebuild; a
// window: store.CountInjections over the event log). Verdict reads the two
// together: surfaced many times for each report that named it, agents saw it
// and did not heed it ("not-heeded"); surfaced fewer times than the reports
// that named it, it is not reaching them ("not-reaching"); "" otherwise.
type mishapMemoryCount struct {
	mishapMemoryRef
	Count    int    `json:"count"`
	Surfaced int    `json:"surfaced"`
	Verdict  string `json:"verdict,omitempty"`

	VerdictLabel string `json:"-"`
	Advice       string `json:"-"`
	ReportsHref  string `json:"-"`
}

// The memory verdicts.
const (
	mishapMemoryNotHeeded   = "not-heeded"
	mishapMemoryNotReaching = "not-reaching"
)

// mishapNotHeededRatio is how many times a memory must have surfaced for each
// report that named it before the Overview calls it seen and not heeded.
const mishapNotHeededRatio = 5

// mishapsOverview is the Overview tab's drawing.
type mishapsOverview struct {
	Levels []mishapLevelCount
	Bar    template.HTML
	// All is the tiles' "every report" figure and its link.
	All mishapLink
	// MeasureNote says what the measure rates, in a line.
	MeasureNote string
	// TimelineChart and its table, ProjectChart and its table (with the
	// folded remainder), TypeChart and its table.
	TimelineChart, TimelineTable template.HTML
	ProjectChart, ProjectTable   template.HTML
	ProjectFolded                string
	TypeChart, TypeTable         template.HTML
	// Memories are the first memories drawn, Rest the ones behind the toggle.
	Memories, Rest []mishapMemoryCount
	// NotHeeded counts the memories seen and not heeded, for the heading.
	NotHeeded int
}

// sevTone is the class a severity step's marks and swatches wear: sev-1 (the
// least severe) to sev-4, or the neutral for rank 0, which no level covers.
func sevTone(rank int) string {
	if rank > 0 {
		return "sev-" + strconv.Itoa(rank)
	}
	return seriesClass(0)
}

// hazardTone is a hazard level's tone; the neutral for anything no level rates.
func hazardTone(h core.MishapHazard) string { return sevTone(h.Rank()) }

// impactTone is an impact level's tone; the neutral for an unrated report.
func impactTone(i core.MishapImpact) string { return sevTone(i.Rank()) }

// mishapHazardKeys are the hazard levels in the order every surface draws
// them: the most hazardous first, then the unrated reports.
func mishapHazardKeys() []string {
	out := make([]string, 0, len(core.MishapHazards)+1)
	for i := len(core.MishapHazards) - 1; i >= 0; i-- {
		out = append(out, string(core.MishapHazards[i]))
	}
	return append(out, core.MishapUnrated)
}

// mishapImpactKeys are the impact levels in the same order: the most costly
// first, then the reports not rated yet.
func mishapImpactKeys() []string {
	out := make([]string, 0, len(core.MishapImpacts)+1)
	for i := len(core.MishapImpacts) - 1; i >= 0; i-- {
		out = append(out, string(core.MishapImpacts[i]))
	}
	return append(out, core.MishapNotRated)
}

// hazardKey is a type's key in the hazard strip: its level, or "unrated".
func hazardKey(t core.MishapType) string {
	if h := t.Hazard(); h != "" {
		return string(h)
	}
	return core.MishapUnrated
}

// impactKey is a rating's key in the impact strip: its level, or "unrated".
func impactKey(i core.MishapImpact) string {
	if i.Valid() {
		return string(i)
	}
	return core.MishapNotRated
}

// hazardName is a strip key as a heading ("Critical", "Unrated").
func hazardName(key string) string {
	if key == "" {
		return ""
	}
	return strings.ToUpper(key[:1]) + key[1:]
}

// levelName is a key of the measure as a heading ("Near-miss", "Not rated").
func levelName(measure, key string) string {
	if measure == mishapsMeasureImpact {
		if key == core.MishapNotRated {
			return "Not rated"
		}
		return core.MishapImpact(key).Label()
	}
	return hazardName(key)
}

// levelTone is a key of the measure's tone.
func levelTone(measure, key string) string {
	if measure == mishapsMeasureImpact {
		return impactTone(core.MishapImpact(key))
	}
	return hazardTone(core.MishapHazard(key))
}

// stampKey is a report's key in the measure.
func stampKey(measure string, st store.MishapStamp) string {
	if measure == mishapsMeasureImpact {
		return impactKey(st.Impact)
	}
	return hazardKey(st.Type)
}

// mishapUnratedMeaning is the hazard strip's unrated tile's meaning, and
// mishapNotRatedMeaning the impact strip's.
const (
	mishapUnratedMeaning  = "Reports no hazard rates: the other type's, and the untyped ones, among them every report written before types existed."
	mishapNotRatedMeaning = "Reports no agent has rated yet. Run the impact review (the seam-mishaps skill) to rate them."
)

// mishapHazardTotal is how many of byType's reports key selects.
func mishapHazardTotal(byType map[core.MishapType]int, key string) int {
	n := 0
	for t, c := range byType {
		if hazardKey(t) == key {
			n += c
		}
	}
	return n
}

// mishapImpactTotal is how many of byImpact's reports key selects.
func mishapImpactTotal(byImpact map[core.MishapImpact]int, key string) int {
	n := 0
	for i, c := range byImpact {
		if impactKey(i) == key {
			n += c
		}
	}
	return n
}

// mishapsOverview fills the Overview tab: both measures' counts (byType and
// byImpact are the scope and window's) with the prior window's, the measure's
// strip, the timeline, the project and type bars, and the memories named,
// each read through the request's handle.
func (s *Service) mishapsOverview(ctx context.Context, q mishapsQuery, data *mishapsData,
	byType map[core.MishapType]int, byImpact map[core.MishapImpact]int, now time.Time) error {
	db := s.db(ctx)
	scope := store.MishapFilter{Project: q.slug, ByProject: q.project != ""}

	// The prior window of the same length, when the scope's reports reach
	// back over all of it: before the scope's first report there is nothing
	// to compare with, and "new" would claim a rise that never happened.
	var (
		priorType   map[core.MishapType]int
		priorImpact map[core.MishapImpact]int
	)
	if !data.Since.IsZero() {
		pSince, pUntil, ok := store.PriorWindow(store.RetrievalWindow{Since: data.Since}, now)
		first, has, err := store.FirstMishapAt(ctx, db, scope)
		if err != nil {
			return err
		}
		if ok && has && !first.After(pSince) {
			pf := scope
			pf.Since, pf.Until = pSince, pUntil
			if priorType, err = store.CountMishapTypes(ctx, db, pf); err != nil {
				return err
			}
			if priorImpact, err = store.CountMishapImpacts(ctx, db, pf); err != nil {
				return err
			}
			data.Compared = true
		}
	}
	if data.Compared {
		for _, n := range priorType {
			data.PriorTotal += n
		}
		data.TotalDelta = volumeDelta(data.Total, data.PriorTotal, true, riseBad)
	}

	ov := &mishapsOverview{}
	data.Overview = ov
	data.Hazards = make([]mishapLevelCount, 0, len(core.MishapHazards)+1)
	for _, key := range mishapHazardKeys() {
		lc := mishapLevelCount{Key: key, Name: hazardName(key), Count: mishapHazardTotal(byType, key), Tone: hazardTone(core.MishapHazard(key)),
			Href: q.reports(func(r *mishapsQuery) { r.hazard = key })}
		if lvl := core.MishapHazard(key); lvl.Valid() {
			lc.Meaning = lvl.Meaning()
			for _, t := range lvl.Types() {
				lc.Types = append(lc.Types, string(t))
			}
		} else {
			lc.Meaning = mishapUnratedMeaning
			lc.Types = []string{string(core.MishapOther), core.MishapUntyped}
		}
		if data.Compared {
			p := mishapHazardTotal(priorType, key)
			lc.Prior, lc.Delta = &p, volumeDelta(lc.Count, p, true, riseBad)
		}
		lc.Share = chartShare(int64(lc.Count), int64(data.Total))
		data.Hazards = append(data.Hazards, lc)
	}
	data.Impacts = make([]mishapLevelCount, 0, len(core.MishapImpacts)+1)
	for _, key := range mishapImpactKeys() {
		lc := mishapLevelCount{Impact: key, Name: levelName(mishapsMeasureImpact, key), Count: mishapImpactTotal(byImpact, key),
			Tone: impactTone(core.MishapImpact(key)), Href: q.reports(func(r *mishapsQuery) { r.impact = key })}
		if lvl := core.MishapImpact(key); lvl.Valid() {
			lc.Meaning = lvl.Meaning()
		} else {
			lc.Meaning = mishapNotRatedMeaning
			if lc.Count > 0 {
				lc.Ask = q.scope(mishapsTabInsights).href() + "#mishap-run"
			}
		}
		if data.Compared {
			p := mishapImpactTotal(priorImpact, key)
			lc.Prior, lc.Delta = &p, volumeDelta(lc.Count, p, true, riseBad)
		}
		lc.Share = chartShare(int64(lc.Count), int64(data.Total))
		data.Impacts = append(data.Impacts, lc)
	}
	ov.Levels = data.Hazards
	ov.MeasureNote = "rated by type: what a kind of mishap can do"
	if data.Measure == mishapsMeasureImpact {
		ov.Levels = data.Impacts
		ov.MeasureNote = "rated by an agent: what each report cost"
		if data.Rated < data.Total {
			ov.MeasureNote += " (" + strconv.Itoa(data.Rated) + " of " + strconv.Itoa(data.Total) + " rated)"
		}
	}
	var split []rankSeg
	for _, lc := range ov.Levels {
		split = append(split, rankSeg{Name: lc.Name, Tone: lc.Tone, Value: int64(lc.Count)})
	}
	ov.Bar = splitBar("Mishaps by "+data.Measure, split)
	ov.All = mishapLink{Label: "All", Count: data.Total, Href: q.scope(mishapsTabReports).href()}
	for _, m := range mishapsMeasureKeys {
		sel := q
		sel.measure = m
		data.Measures = append(data.Measures, mishapLink{Key: m, Label: hazardName(m), Active: data.Measure == m, Href: sel.href(),
			Title: map[string]string{mishapsMeasureHazard: "By type: what a kind of mishap can do",
				mishapsMeasureImpact: "As rated: what each report cost"}[m]})
	}

	stamps, err := store.ListMishapStamps(ctx, db, store.MishapFilter{Since: data.Since})
	if err != nil {
		return err
	}
	var mine []store.MishapStamp
	for _, st := range stamps {
		if q.project == "" || st.Project == q.slug {
			mine = append(mine, st)
		}
	}
	mishapTimeline(data, mine, now)
	mishapProjects(q, data, stamps)
	mishapTypeBars(q, data)
	return s.mishapMemoryVerdicts(ctx, q, data)
}

// mishapMemoryVerdicts counts the memories the scope and window's reports
// named, beside how often each surfaced to agents in the window, whatever
// the project: a memory reaches every scope it is visible to, and the count
// reads the request's handle. All time is the retrieval statistics as of
// their last rebuild (store.InjectCounts), the memory pages' surfaced count,
// never rebuilt here: replaying every injection ever recorded costs about a
// second on a large log, and the page re-renders on each one. A window counts
// its own events.
func (s *Service) mishapMemoryVerdicts(ctx context.Context, q mishapsQuery, data *mishapsData) error {
	db := s.db(ctx)
	tally, err := store.CountMishaps(ctx, db, store.MishapFilter{Project: q.slug, ByProject: q.project != "", Since: data.Since})
	if err != nil {
		return err
	}
	mems, err := s.mishapMemories(ctx, nil, tally.ByMemory)
	if err != nil {
		return err
	}
	named := slices.Collect(maps.Keys(tally.ByMemory))
	var surfaced map[string]int
	if data.Since.IsZero() {
		surfaced, err = store.InjectCounts(ctx, db, named)
	} else {
		surfaced, err = store.CountInjections(ctx, db, named, data.Since)
	}
	if err != nil {
		return err
	}
	data.Memories = make([]mishapMemoryCount, 0, len(tally.ByMemory))
	for id, n := range tally.ByMemory {
		mc := mishapMemoryCount{mishapMemoryRef: mems[id], Count: n, Surfaced: surfaced[id]}
		switch {
		case mc.Count >= 2 && mc.Surfaced >= mishapNotHeededRatio*mc.Count:
			mc.Verdict, mc.VerdictLabel = mishapMemoryNotHeeded, "Seen, not heeded"
			mc.Advice = "Agents read it and made the mistake anyway: a tool-time trigger on it warns at the moment of the command."
		case mc.Surfaced < mc.Count:
			mc.Verdict, mc.VerdictLabel = mishapMemoryNotReaching, "Not reaching agents"
			mc.Advice = "It reached agents fewer times than the reports that named it: sharpen its description, or widen its scope, so briefings and recall bring it up."
		}
		if mc.Name != "" {
			name := mc.Name
			mc.ReportsHref = q.reports(func(r *mishapsQuery) { r.q = name })
		}
		data.Memories = append(data.Memories, mc)
	}
	slices.SortFunc(data.Memories, func(a, b mishapMemoryCount) int {
		return cmp.Or(b.Count-a.Count, cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	ov := data.Overview
	// A verdict's advice shows on its first row alone: said once, it reads
	// as the verdict's meaning rather than as the same line down the list.
	advised := map[string]bool{}
	for i, m := range data.Memories {
		if m.Verdict == mishapMemoryNotHeeded {
			ov.NotHeeded++
		}
		if advised[m.Verdict] {
			data.Memories[i].Advice = ""
		}
		advised[m.Verdict] = true
	}
	ov.Memories = data.Memories[:min(len(data.Memories), mishapMemoryRows)]
	ov.Rest = data.Memories[len(ov.Memories):]
	return nil
}

// mishapBucketUnit is a timeline column's span: an hour for a window of up to
// two days, a day up to about three months, a week up to two years, and a
// month past that.
func mishapBucketUnit(span time.Duration) string {
	switch {
	case span <= 48*time.Hour:
		return "hour"
	case span <= 92*24*time.Hour:
		return "day"
	case span <= 2*366*24*time.Hour:
		return "week"
	}
	return "month"
}

// bucketStart is the start of the column t falls in, in t's location: weeks
// start on Monday.
func bucketStart(unit string, t time.Time) time.Time {
	y, m, d := t.Date()
	switch unit {
	case "hour":
		return time.Date(y, m, d, t.Hour(), 0, 0, 0, t.Location())
	case "week":
		day := time.Date(y, m, d, 0, 0, 0, 0, t.Location())
		return day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	case "month":
		return time.Date(y, m, 1, 0, 0, 0, 0, t.Location())
	}
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// bucketNext is the start of the column after the one starting at t.
func bucketNext(unit string, t time.Time) time.Time {
	y, m, d := t.Date()
	switch unit {
	case "hour":
		return time.Date(y, m, d, t.Hour()+1, 0, 0, 0, t.Location())
	case "week":
		return t.AddDate(0, 0, 7)
	case "month":
		return time.Date(y, m+1, 1, 0, 0, 0, 0, t.Location())
	}
	return t.AddDate(0, 0, 1)
}

// bucketCol is a column's readout label and its tick: the hours tick every
// six (a day's first with its date), the days every Monday (each of them when
// there are ten or fewer), the weeks and months where a month or a year
// turns, and the first column always.
func bucketCol(unit string, start, prev time.Time, first bool, n int) stackCol {
	switch unit {
	case "hour":
		c := stackCol{Label: start.Format("Jan 2, 15:04") + "-" + bucketNext(unit, start).Format("15:04")}
		if start.Hour()%6 == 0 {
			c.Tick = start.Format("15:04")
			if start.Hour() == 0 {
				c.Tick = start.Format("Jan 2")
			}
		}
		return c
	case "week":
		c := stackCol{Label: "Week of " + start.Format("Jan 2, 2006")}
		if first || start.Month() != prev.Month() {
			c.Tick = start.Format("Jan 2")
		}
		return c
	case "month":
		c := stackCol{Label: start.Format("January 2006")}
		if first || start.Year() != prev.Year() {
			c.Tick = start.Format("Jan 2006")
		}
		return c
	}
	c := stackCol{Label: start.Format("Mon, Jan 2")}
	if first || n <= 10 || start.Weekday() == time.Monday {
		c.Tick = start.Format("Jan 2")
	}
	return c
}

// mishapTimeline lays the scope's reports out as the timeline's columns, from
// the window's start (all time: the oldest report's) through now, in the
// server's local time, and draws them stacked by the measure's level, the
// most severe at the baseline. No report draws nothing.
func mishapTimeline(data *mishapsData, stamps []store.MishapStamp, now time.Time) {
	data.Timeline = []mishapBucket{}
	if len(stamps) == 0 {
		return
	}
	loc := now.Location()
	from := data.Since
	if from.IsZero() {
		from = stamps[0].At
	}
	unit := mishapBucketUnit(now.Sub(from))
	data.Bucket = unit
	var starts []time.Time
	for t := bucketStart(unit, from.In(loc)); !t.After(now); t = bucketNext(unit, t) {
		starts = append(starts, t)
	}
	keys := mishapHazardKeys()
	if data.Measure == mishapsMeasureImpact {
		keys = mishapImpactKeys()
	}
	values := make(map[string][]int64, len(keys))
	for _, k := range keys {
		values[k] = make([]int64, len(starts))
	}
	data.Timeline = make([]mishapBucket, len(starts))
	for i, st := range starts {
		data.Timeline[i] = mishapBucket{Start: st}
	}
	for _, st := range stamps {
		at := st.At.In(loc)
		i, found := slices.BinarySearchFunc(starts, at, func(b, t time.Time) int { return b.Compare(t) })
		if !found {
			i--
		}
		if i < 0 || i >= len(starts) {
			continue
		}
		k := stampKey(data.Measure, st)
		values[k][i]++
		b := &data.Timeline[i]
		b.Total++
		if b.Counts == nil {
			b.Counts = map[string]int{}
		}
		b.Counts[k]++
	}

	spec := stackSpec{Label: "Mishaps by " + unit, Noun: unit + "s", Class: "mishap-timeline", Unit: unitCount,
		TickMid: unit != "hour"}
	for i, st := range starts {
		var prev time.Time
		if i > 0 {
			prev = starts[i-1]
		}
		spec.Cols = append(spec.Cols, bucketCol(unit, st, prev, i == 0, len(starts)))
	}
	for _, k := range keys {
		var sum int64
		for _, v := range values[k] {
			sum += v
		}
		if sum > 0 {
			spec.Layers = append(spec.Layers, stackLayer{name: levelName(data.Measure, k), tone: levelTone(data.Measure, k), values: values[k]})
		}
	}
	if data.Overview != nil {
		data.Overview.TimelineChart = stackedColumns(spec)
		data.Overview.TimelineTable = stackTable(spec, hazardName(unit))
	}
}

// mishapProjects counts stamps by scope and draws the busiest as bars split
// by the measure's level, each linking the page filtered to that scope, the
// rest folded into one row.
func mishapProjects(q mishapsQuery, data *mishapsData, stamps []store.MishapStamp) {
	by := map[string]*mishapProjectCount{}
	for _, st := range stamps {
		p := by[st.Project]
		if p == nil {
			p = &mishapProjectCount{Project: st.Project, Counts: map[string]int{}}
			by[st.Project] = p
		}
		p.Count++
		p.Counts[stampKey(data.Measure, st)]++
	}
	data.Projects = make([]mishapProjectCount, 0, len(by))
	for _, p := range by {
		data.Projects = append(data.Projects, *p)
	}
	slices.SortFunc(data.Projects, func(a, b mishapProjectCount) int {
		return cmp.Or(b.Count-a.Count, cmp.Compare(a.Project, b.Project))
	})
	if len(data.Projects) == 0 || data.Overview == nil {
		return
	}
	keys := mishapHazardKeys()
	if data.Measure == mishapsMeasureImpact {
		keys = mishapImpactKeys()
	}
	segs := func(counts map[string]int) []rankSeg {
		out := make([]rankSeg, 0, len(keys))
		for _, k := range keys {
			if n := counts[k]; n > 0 {
				out = append(out, rankSeg{Name: levelName(data.Measure, k), Tone: levelTone(data.Measure, k), Value: int64(n)})
			}
		}
		return out
	}
	spec := rankSpec{Label: "Mishaps by project", Unit: unitCount}
	for _, p := range data.Projects {
		name := cmp.Or(p.Project, validate.GlobalProject)
		sel := q
		sel.project, sel.page = name, 1
		title := "Only " + name + "'s mishaps"
		if p.Project == "" {
			title = "Only the global scope's mishaps"
		}
		spec.Rows = append(spec.Rows, rankRow{Name: name, Value: int64(p.Count), Href: sel.href(), Title: title, Segs: segs(p.Counts)})
	}
	ov := data.Overview
	// The table lists every scope; the bars the busiest, and a line counts
	// the rest when there are two or more of them (one more is drawn).
	ov.ProjectTable = rankTable(spec)
	if n := len(spec.Rows) - mishapProjectRows; n > 1 {
		rest := 0
		for _, p := range data.Projects[mishapProjectRows:] {
			rest += p.Count
		}
		ov.ProjectFolded = "and " + plural(n, "more project", "more projects") + " with " + plural(rest, "mishap", "mishaps")
		spec.Rows = spec.Rows[:mishapProjectRows]
	}
	ov.ProjectChart = rankBars(spec)
}

// mishapTypeBars ranks the scope and window's types, each bar in its hazard's
// step, each linking the Reports tab filtered to it.
func mishapTypeBars(q mishapsQuery, data *mishapsData) {
	spec := rankSpec{Label: "Mishaps by type", Unit: unitCount}
	for _, tc := range data.Types {
		if tc.Count == 0 {
			continue
		}
		typ := tc.Type
		title := tc.Meaning
		if tc.Hazard != "" {
			title = hazardName(tc.Hazard) + " hazard. " + title
		}
		spec.Rows = append(spec.Rows, rankRow{Name: typ, Value: int64(tc.Count), Title: title,
			Href: q.reports(func(r *mishapsQuery) { r.typ = typ }),
			Segs: []rankSeg{{Name: hazardName(cmp.Or(tc.Hazard, core.MishapUnrated)) + " hazard",
				Tone: hazardTone(core.MishapHazard(tc.Hazard)), Value: int64(tc.Count)}}})
	}
	data.Overview.TypeChart = rankBars(spec)
	data.Overview.TypeTable = rankTable(spec)
}
