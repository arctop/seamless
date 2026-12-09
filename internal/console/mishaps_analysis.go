package console

// The Mishaps screen's analysis, over its list: the reports by hazard (a
// fixed property of each type, core.MishapType.Hazard) against the prior
// window of the same length, over time as stacked columns, and by project as
// split bars. Hazard rates a kind of mishap, never one report: what a report
// actually cost is its impact, which nothing here measures. The strip counts
// the scope and window whatever the type or hazard filter, as the type chips
// do; the timeline draws what the filters select; the project bars draw what
// the type or hazard filter and the window select in every scope the request
// reads, so a project filter still shows where its project stands.

import (
	"cmp"
	"context"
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

// mishapHazardCount is one hazard tile: a level, or "unrated" for the reports
// no level rates, with its count in the window and, while the page compares,
// in the prior one.
type mishapHazardCount struct {
	Hazard  string   `json:"hazard"`
	Meaning string   `json:"meaning"`
	Types   []string `json:"types"`
	Count   int      `json:"count"`
	Prior   *int     `json:"prior,omitempty"`

	Name   string `json:"-"`
	Tone   string `json:"-"`
	Share  string `json:"-"`
	Delta  delta  `json:"-"`
	Href   string `json:"-"`
	Active bool   `json:"-"`
}

// mishapBucket is one column of the timeline: where it starts (local time)
// and its reports, in all and by hazard (zeros left out).
type mishapBucket struct {
	Start  time.Time      `json:"start"`
	Total  int            `json:"total"`
	Counts map[string]int `json:"counts,omitempty"`
}

// mishapProjectCount is one scope's reports, in all and by hazard (zeros left
// out). Project "" is the global scope.
type mishapProjectCount struct {
	Project string         `json:"project,omitempty"`
	Count   int            `json:"count"`
	Counts  map[string]int `json:"counts,omitempty"`
}

// mishapHazardKeys are the hazard strip's keys in the order every surface
// draws them: the most hazardous first, then the unrated reports.
func mishapHazardKeys() []string {
	out := make([]string, 0, len(core.MishapHazards)+1)
	for i := len(core.MishapHazards) - 1; i >= 0; i-- {
		out = append(out, string(core.MishapHazards[i]))
	}
	return append(out, core.MishapUnrated)
}

// hazardKey is a type's key in the strip: its level, or "unrated".
func hazardKey(t core.MishapType) string {
	if h := t.Hazard(); h != "" {
		return string(h)
	}
	return core.MishapUnrated
}

// hazardTone is the class a level's marks and swatches wear: its step of the
// hazard ramp (hazard-1 for low to hazard-4 for critical), or the neutral for
// anything no level rates.
func hazardTone(h core.MishapHazard) string {
	if r := h.Rank(); r > 0 {
		return "hazard-" + strconv.Itoa(r)
	}
	return seriesClass(0)
}

// hazardName is a strip key as a heading ("Critical", "Unrated").
func hazardName(key string) string {
	if key == "" {
		return ""
	}
	return strings.ToUpper(key[:1]) + key[1:]
}

// mishapUnratedMeaning is the unrated tile's meaning.
const mishapUnratedMeaning = "Reports no hazard rates: the other type's, and the untyped ones, among them every report written before types existed."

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

// mishapsAnalysis fills the analysis: the hazard strip (byType is the scope
// and window's count by type) with the prior window's counts, the timeline,
// and the project bars, each read through the request's handle.
func (s *Service) mishapsAnalysis(ctx context.Context, q mishapsQuery, data *mishapsData, byType map[core.MishapType]int, now time.Time) error {
	db := s.db(ctx)
	scope := store.MishapFilter{Project: q.slug, ByProject: q.project != ""}

	// The prior window of the same length, when the scope's reports reach
	// back over all of it: before the scope's first report there is nothing
	// to compare with, and "new" would claim a rise that never happened.
	var prior map[core.MishapType]int
	if !data.Since.IsZero() {
		pSince, pUntil, ok := store.PriorWindow(store.RetrievalWindow{Since: data.Since}, now)
		first, has, err := store.FirstMishapAt(ctx, db, scope)
		if err != nil {
			return err
		}
		if ok && has && !first.After(pSince) {
			pf := scope
			pf.Since, pf.Until = pSince, pUntil
			if prior, err = store.CountMishapTypes(ctx, db, pf); err != nil {
				return err
			}
			data.Compared = true
		}
	}
	if data.Compared {
		for _, n := range prior {
			data.PriorTotal += n
		}
		data.TotalDelta = volumeDelta(data.Total, data.PriorTotal, true, riseBad)
	}

	data.Hazards = make([]mishapHazardCount, 0, len(core.MishapHazards)+1)
	var split []rankSeg
	for _, key := range mishapHazardKeys() {
		h := mishapHazardCount{Hazard: key, Name: hazardName(key), Count: mishapHazardTotal(byType, key),
			Active: q.hazard == key}
		if lvl := core.MishapHazard(key); lvl.Valid() {
			h.Meaning, h.Tone = lvl.Meaning(), hazardTone(lvl)
			for _, t := range lvl.Types() {
				h.Types = append(h.Types, string(t))
			}
		} else {
			h.Meaning, h.Tone = mishapUnratedMeaning, hazardTone("")
			h.Types = []string{string(core.MishapOther), core.MishapUntyped}
		}
		h.Share = chartShare(int64(h.Count), int64(data.Total))
		if data.Compared {
			p := mishapHazardTotal(prior, key)
			h.Prior = &p
			h.Delta = volumeDelta(h.Count, p, true, riseBad)
		}
		sel := q
		sel.typ, sel.hazard = "", key
		if h.Active {
			sel.hazard = "" // the selected tile clears its filter
		}
		h.Href = sel.href()
		data.Hazards = append(data.Hazards, h)
		split = append(split, rankSeg{Name: h.Name, Tone: h.Tone, Value: int64(h.Count)})
	}
	all := q
	all.typ, all.hazard = "", ""
	data.AllHazards = mishapLink{Label: "All", Count: data.Total, Active: q.typ == "" && q.hazard == "", Href: all.href()}
	data.HazardBar = splitBar("Mishaps by hazard", split)

	stamps, err := store.ListMishapStamps(ctx, db, store.MishapFilter{Type: q.typ, Hazard: q.hazard, Since: data.Since})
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

// mishapTimeline lays the selected reports out as the timeline's columns,
// from the window's start (all time: the oldest report's) through now, in the
// server's local time, and draws them stacked by hazard, the most hazardous
// at the baseline. No report draws nothing.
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
		k := hazardKey(st.Type)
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
			spec.Layers = append(spec.Layers, stackLayer{name: hazardName(k), tone: hazardTone(core.MishapHazard(k)), values: values[k]})
		}
	}
	data.TimelineChart = stackedColumns(spec)
	data.TimelineTable = stackTable(spec, hazardName(unit))
}

// mishapProjects counts stamps by scope and draws the busiest as bars split
// by hazard, each linking the page filtered to that scope, the rest folded
// into one row.
func mishapProjects(q mishapsQuery, data *mishapsData, stamps []store.MishapStamp) {
	by := map[string]*mishapProjectCount{}
	for _, st := range stamps {
		p := by[st.Project]
		if p == nil {
			p = &mishapProjectCount{Project: st.Project, Counts: map[string]int{}}
			by[st.Project] = p
		}
		p.Count++
		p.Counts[hazardKey(st.Type)]++
	}
	data.Projects = make([]mishapProjectCount, 0, len(by))
	for _, p := range by {
		data.Projects = append(data.Projects, *p)
	}
	slices.SortFunc(data.Projects, func(a, b mishapProjectCount) int {
		return cmp.Or(b.Count-a.Count, cmp.Compare(a.Project, b.Project))
	})
	if len(data.Projects) == 0 {
		return
	}
	keys := mishapHazardKeys()
	segs := func(counts map[string]int) []rankSeg {
		out := make([]rankSeg, 0, len(keys))
		for _, k := range keys {
			if n := counts[k]; n > 0 {
				out = append(out, rankSeg{Name: hazardName(k), Tone: hazardTone(core.MishapHazard(k)), Value: int64(n)})
			}
		}
		return out
	}
	spec := rankSpec{Label: "Mishaps by project", Unit: unitCount}
	for _, p := range data.Projects {
		name := cmp.Or(p.Project, validate.GlobalProject)
		sel := q
		sel.project = name
		title := "Only " + name + "'s mishaps"
		if p.Project == "" {
			title = "Only the global scope's mishaps"
		}
		spec.Rows = append(spec.Rows, rankRow{Name: name, Value: int64(p.Count), Href: sel.href(), Title: title, Segs: segs(p.Counts)})
	}
	// The table lists every scope; the bars the busiest, and a line counts
	// the rest when there are two or more of them (one more is drawn).
	data.ProjectTable = rankTable(spec)
	if n := len(spec.Rows) - mishapProjectRows; n > 1 {
		rest := 0
		for _, p := range data.Projects[mishapProjectRows:] {
			rest += p.Count
		}
		data.ProjectFolded = "and " + plural(n, "more project", "more projects") + " with " + plural(rest, "mishap", "mishaps")
		spec.Rows = spec.Rows[:mishapProjectRows]
	}
	data.ProjectChart = rankBars(spec)
}
