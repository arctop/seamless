package console

import (
	_ "embed" // the icon sprite below
	"encoding/json"
	"fmt"
	"html/template"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/store"
)

// anyCoverage reports whether any bucket in the window had at least one session.
func anyCoverage(buckets []store.CoverageBucket) bool {
	for _, b := range buckets {
		if b.Total > 0 {
			return true
		}
	}
	return false
}

// This file holds the console's self-contained visual primitives: Lucide
// icons and hand-rolled SVG/flex charts. They render server-side to
// template.HTML (no charting library, no client JS), matching the "Seamless
// Console Design Brief" reference UI kit. Every value fed in is
// server-controlled (counts, enum kinds); free-form strings are escaped.

// ---------------------------------------------------------------------------
// Icons -- a small Lucide set (1.75px stroke, rounded, geometric).
// ---------------------------------------------------------------------------

// The icons are one file, static/icons.svg: a sprite with a <symbol> for each
// glyph, 24x24, named by its Lucide name, one to a line. It is embedded,
// served and versioned like every static file, so a browser fetches it once
// and keeps it; a page names a glyph and carries none of its paths.
//
//go:embed static/icons.svg
var iconSprite []byte

// lucidePaths maps an icon name to the inner markup of its glyph, read from
// the sprite: the names icon draws, and what a test asks for.
var lucidePaths = readSprite(iconSprite)

var spriteSymbolRe = regexp.MustCompile(`^<symbol id="([a-z0-9-]+)" viewBox="0 0 24 24">(.+)</symbol>$`)

// readSprite reads the sprite's symbols. The file is this package's own, so a
// line that is not a symbol, or a name given twice, stops the daemon at start.
func readSprite(sprite []byte) map[string]string {
	lines := strings.Split(strings.TrimSpace(string(sprite)), "\n")
	if len(lines) < 3 || lines[0] != `<svg xmlns="http://www.w3.org/2000/svg">` || lines[len(lines)-1] != `</svg>` {
		panic("console: static/icons.svg is not a sprite")
	}
	paths := make(map[string]string, len(lines)-2)
	for _, line := range lines[1 : len(lines)-1] {
		m := spriteSymbolRe.FindStringSubmatch(line)
		if m == nil {
			panic("console: static/icons.svg: not a symbol: " + line)
		}
		if _, twice := paths[m[1]]; twice {
			panic("console: static/icons.svg: two symbols named " + m[1])
		}
		paths[m[1]] = m[2]
	}
	return paths
}

// iconHref is the sprite's address, which every icon names before its
// fragment. It carries the file's short version (staticSet.url's, cut to
// shortVersionLen): an icon is drawn hundreds of times on a list, and the
// whole digest in each would cost more than the paths it replaced.
var iconHref = staticPrefix + iconSpriteName + "?v=" + newStaticFile(svgType, iconSprite).version[:shortVersionLen]

// iconSpriteName is the sprite's name under /console/static/.
const iconSpriteName = "icons.svg"

// icon renders a named Lucide glyph: an <svg> that uses the glyph's symbol
// from the sprite. It carries no drawing attributes: the stylesheet gives
// every .ico its stroke (console.css, in the tokens layer, where any rule
// overrides it as it overrode the attributes), and the glyph takes its color
// from currentColor through the <use>. No rule can reach the paths inside:
// style the .ico. Unknown names render nothing so a typo can't break a page.
func icon(name string) template.HTML {
	if _, ok := lucidePaths[name]; !ok {
		return ""
	}
	return template.HTML(`<svg class="ico ico-` + name + `" aria-hidden="true"><use href="` + iconHref + `#` + name + `"/></svg>`)
}

// ---------------------------------------------------------------------------
// Color mappings
// ---------------------------------------------------------------------------

// kindColorVar returns the CSS color for a memory kind (the same per-kind hues
// the legend/chart dots use). Unknown kinds fall back to the muted tone.
func kindColorVar(kind string) string {
	switch kind {
	case "gotcha", "constraint", "convention", "reference", "decision", "runbook", "protocol", "stage", "refuted":
		return "var(--k-" + kind + ")"
	default:
		return "var(--muted)"
	}
}

// ---------------------------------------------------------------------------
// Kind legend -- memories by kind
// ---------------------------------------------------------------------------

// kindLegend renders the memories-by-kind breakdown as labeled bars, largest
// kind first, widths normalized to the largest. Each row opens the memories of
// its kind: base is the list's address, up to the kind's name.
func kindLegend(base string, items []kindCount) template.HTML {
	if len(items) == 0 {
		return ""
	}
	maxV := 1
	for _, it := range items {
		if it.N > maxV {
			maxV = it.N
		}
	}
	sorted := make([]kindCount, len(items))
	copy(sorted, items)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].N > sorted[j].N })
	var b strings.Builder
	b.WriteString(`<div class="legend">`)
	for _, it := range sorted {
		c := kindColorVar(it.Kind)
		fmt.Fprintf(&b, `<a class="legend-row" href="%s"><span class="kdot" style="background:%s"></span><span class="legend-label">%s</span><span class="legend-bar"><span style="width:%d%%;background:%s"></span></span><span class="legend-val">%d</span></a>`,
			template.HTMLEscapeString(base+url.QueryEscape(it.Kind)), c, template.HTMLEscapeString(it.Kind), percent(it.N, maxV), c, it.N)
	}
	b.WriteString(`</div>`)
	return template.HTML(b.String())
}

// kindBars renders per-kind injection volume for the Retrieval page: one bar per
// memory kind (width normalized to the busiest kind), annotated with the raw
// injection count and how many distinct memories of that kind were surfaced.
func kindBars(rows []store.KindReach) template.HTML {
	if len(rows) == 0 {
		return ""
	}
	maxV := 1
	for _, r := range rows {
		if r.Injects > maxV {
			maxV = r.Injects
		}
	}
	var b strings.Builder
	b.WriteString(`<div class="kindbars">`)
	for _, r := range rows {
		fmt.Fprintf(&b, `<div class="kindbar">%s<div class="bars"><div class="track"><span class="inj" style="width:%d%%"></span></div></div><span class="nums">%d &middot; %d mem</span></div>`,
			memKind(r.Kind), percent(r.Injects, maxV), r.Injects, r.Memories)
	}
	b.WriteString(`</div><div class="kindbar-legend"><span><i style="background:var(--brand)"></i> times reached</span><span class="kb-note">&middot; distinct memories that reached an agent</span></div>`)
	return template.HTML(b.String())
}

// ---------------------------------------------------------------------------
// Hover readout -- the payload static/charts.js snaps a crosshair to
// ---------------------------------------------------------------------------

// hoverPoint is one datum of a line chart's hover readout: where the crosshair
// snaps to (in viewBox units, so it needs no re-derivation client-side) and the
// already-formatted text the tooltip shows. The phrasing and the local-time
// labels are decided here for the same reason the rest of the chart is: the
// server is the only side that holds the window, the units, and the locale.
type hoverPoint struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Label string  `json:"label"`
	Value string  `json:"value"`
	Sub   string  `json:"sub,omitempty"`
}

// hoverData is a chart's whole hover payload: the viewBox (W x H) the client maps
// pointer pixels through, the Top/Bot the crosshair spans, and the points.
type hoverData struct {
	W   float64      `json:"w"`
	H   float64      `json:"h"`
	Top float64      `json:"top"`
	Bot float64      `json:"bot"`
	Pts []hoverPoint `json:"pts"`
}

// hoverAttr renders the data-hover attribute that arms a chart's hover readout.
// It is pure progressive enhancement -- charts.js is what reads this, and a chart
// still renders whole (with its aria-label, ticks and any <title> fallbacks)
// without it -- so nothing here may change the static drawing. Returns "" when the
// payload cannot be marshaled, dropping the readout rather than emitting a
// broken attribute.
func hoverAttr(w, h, top, bot float64, pts []hoverPoint) string {
	if len(pts) == 0 {
		return ""
	}
	b, err := json.Marshal(hoverData{W: w, H: h, Top: top, Bot: bot, Pts: pts})
	if err != nil {
		return ""
	}
	// json.Marshal already escapes <, > and &; HTMLEscapeString closes the quote
	// (a label is server-formatted, but this attribute is hand-written markup).
	return ` data-hover="` + template.HTMLEscapeString(string(b)) + `"`
}

// ---------------------------------------------------------------------------
// Area chart -- injection trend
// ---------------------------------------------------------------------------

// areaChart renders an injection trend as an SVG line + gradient fill with the
// peak bucket flagged in coral, and up to three ticks below. Points are plotted
// by index; each carries its own pre-formatted (local-time) tick label. Empty
// input renders nothing.
func areaChart(points []store.TrendBucket) template.HTML {
	n := len(points)
	if n == 0 {
		return ""
	}
	const w, h = 560.0, 150.0
	const padT, padR, padB, padL = 14.0, 12.0, 8.0, 12.0
	pw := w - padL - padR
	ph := h - padT - padB

	maxV, peak := 1, 0
	for i, p := range points {
		if p.Count > maxV {
			maxV = p.Count
		}
		if p.Count > points[peak].Count {
			peak = i
		}
	}
	x := func(i int) float64 {
		if n == 1 {
			return padL + pw/2
		}
		return padL + (float64(i)/float64(n-1))*pw
	}
	y := func(v int) float64 { return padT + ph - (float64(v)/float64(maxV))*ph }

	var line strings.Builder
	for i, p := range points {
		cmd := "L"
		if i == 0 {
			cmd = "M"
		}
		fmt.Fprintf(&line, "%s%.1f %.1f ", cmd, x(i), y(p.Count))
	}
	area := line.String() + fmt.Sprintf("L%.1f %.1f L%.1f %.1f Z", x(n-1), padT+ph, x(0), padT+ph)

	hov := make([]hoverPoint, 0, n)
	for i, p := range points {
		hov = append(hov, hoverPoint{
			X: x(i), Y: y(p.Count), Label: p.Label,
			Value: plural(p.Count, "time reached", "times reached"),
		})
	}

	alt := fmt.Sprintf("Memories reaching agents across %d periods; peak %d at %s", n, points[peak].Count, points[peak].Label)
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="area"%s><span class="area-max" aria-hidden="true">%d</span>`, hoverAttr(w, h, padT, padT+ph, hov), maxV)
	fmt.Fprintf(&b, `<svg viewBox="0 0 %g %g" class="area-svg" style="color:var(--brand)" role="img" aria-label="%s" tabindex="0">`, w, h, template.HTMLEscapeString(alt))
	b.WriteString(`<defs><linearGradient id="areaGrad" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="currentColor" stop-opacity="0.34"/><stop offset="100%" stop-color="currentColor" stop-opacity="0"/></linearGradient></defs>`)
	// baseline gridlines
	for _, g := range []float64{0, 0.5, 1} {
		yy := padT + ph*g
		fmt.Fprintf(&b, `<line x1="%g" x2="%g" y1="%.1f" y2="%.1f" stroke="var(--border)" stroke-width="1" stroke-dasharray="2 5" vector-effect="non-scaling-stroke"/>`, padL, padL+pw, yy, yy)
	}
	fmt.Fprintf(&b, `<path class="area-fill" d="%s" fill="url(#areaGrad)"/>`, area)
	// No vector-effect here, unlike the gridlines/peak: non-scaling-stroke moves the
	// dash pattern into screen space, which defeats the pathLength="1" normalization
	// the .area-line draw-on animation rides on. The dash then covers 1/scale of the
	// path, silently clipping the line's tail at any width past the 560-unit viewBox.
	fmt.Fprintf(&b, `<path class="area-line" d="%s" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linejoin="round" stroke-linecap="round" pathLength="1"/>`, line.String())
	if n == 1 {
		// A single point has no line/area to draw, and "peak" is meaningless, so
		// render the datum itself as a visible dot in the series color.
		fmt.Fprintf(&b, `<circle class="area-peak" cx="%.1f" cy="%.1f" r="4" fill="currentColor" stroke="var(--surface-solid)" stroke-width="2.5" vector-effect="non-scaling-stroke"/>`, x(0), y(points[0].Count))
	} else {
		// The latest point breathes: the series is live, and its newest value is
		// where the eye should land first.
		fmt.Fprintf(&b, `<g class="area-head"><circle class="area-head-halo" cx="%.1f" cy="%.1f" r="4" fill="currentColor"/><circle cx="%.1f" cy="%.1f" r="3.5" fill="currentColor" stroke="var(--surface-solid)" stroke-width="2" vector-effect="non-scaling-stroke"/></g>`,
			x(n-1), y(points[n-1].Count), x(n-1), y(points[n-1].Count))
		// peak marker
		fmt.Fprintf(&b, `<g class="area-peak"><line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="var(--pop)" stroke-width="1.5" stroke-dasharray="2 3" vector-effect="non-scaling-stroke"/><circle cx="%.1f" cy="%.1f" r="4" fill="var(--pop)" stroke="var(--surface-solid)" stroke-width="2.5" vector-effect="non-scaling-stroke"/></g>`,
			x(peak), x(peak), y(points[peak].Count), padT+ph, x(peak), y(points[peak].Count))
	}
	b.WriteString(`</svg>`)
	// ticks: first / middle / last, using each bucket's own label
	b.WriteString(`<div class="area-ticks">`)
	ticks := []int{0}
	if n > 2 {
		ticks = append(ticks, n/2)
	}
	if n > 1 {
		ticks = append(ticks, n-1)
	}
	for _, i := range ticks {
		fmt.Fprintf(&b, `<span>%s</span>`, template.HTMLEscapeString(points[i].Label))
	}
	b.WriteString(`</div></div>`)
	return template.HTML(b.String())
}

// ---------------------------------------------------------------------------
// Coverage trend -- retained-knowledge rate over time
// ---------------------------------------------------------------------------

// coverageTrend renders the windowed session-coverage rate as a line + area fill
// on a fixed 0-100% axis, in the coverage green. The rate is covered/total per
// bucket; buckets with no sessions are backfilled to 0% so a quiet stretch reads
// as a dip in retention rather than an implied ceiling, and only buckets that
// actually had sessions are marked with a dot. It expects a dense bucket series
// (SessionCoverageBuckets); when no bucket in the window had a session it renders
// nothing so the caller can fall back to an empty state.
func coverageTrend(buckets []store.CoverageBucket) template.HTML {
	n := len(buckets)
	if n == 0 {
		return ""
	}
	const w, h = 560.0, 150.0
	const padT, padR, padB, padL = 14.0, 12.0, 8.0, 30.0
	pw := w - padL - padR
	ph := h - padT - padB

	x := func(i int) float64 {
		if n == 1 {
			return padL + pw/2
		}
		return padL + (float64(i)/float64(n-1))*pw
	}
	y := func(pct float64) float64 { return padT + ph - (pct/100)*ph }

	// Coverage rate per bucket; buckets with no sessions count as 0% (backfilled)
	// so the line spans the whole window and quiet buckets visibly drop to the
	// floor.
	pctOf := func(b store.CoverageBucket) float64 {
		if b.Total == 0 {
			return 0
		}
		return float64(b.Covered) / float64(b.Total) * 100
	}
	if !anyCoverage(buckets) {
		return "" // no sessions anywhere in the window
	}

	var line, area, dots strings.Builder
	hov := make([]hoverPoint, 0, n)
	for i, d := range buckets {
		cmd := "L"
		if i == 0 {
			cmd = "M"
		}
		fmt.Fprintf(&line, "%s%.1f %.1f ", cmd, x(i), y(pctOf(d)))
		if d.Total > 0 { // mark only buckets that actually had sessions
			// The <title> is the no-JS readout: it survives as the fallback for the
			// charts.js hover layer, which masks it with its own capture rect (two
			// tooltips for one point would otherwise stack up).
			fmt.Fprintf(&dots, `<circle class="cov-dot" cx="%.1f" cy="%.1f" r="3.5" fill="var(--ok)" stroke="var(--surface-solid)" stroke-width="2" vector-effect="non-scaling-stroke"><title>%s: %d%% (%d of %d)</title></circle>`,
				x(i), y(pctOf(d)), template.HTMLEscapeString(d.Label), int(pctOf(d)+0.5), d.Covered, d.Total)
		}
		p := hoverPoint{X: x(i), Y: y(pctOf(d)), Label: d.Label}
		// A quiet bucket is drawn at the floor but is NOT 0% retention; say so
		// rather than let the reader take the dip at face value.
		if d.Total == 0 {
			p.Value = "No sessions"
		} else {
			p.Value = fmt.Sprintf("%d%% covered", int(pctOf(d)+0.5))
			p.Sub = fmt.Sprintf("%d of %s kept knowledge", d.Covered, plural(d.Total, "session", "sessions"))
		}
		hov = append(hov, p)
	}
	// One continuous area under the line, pinching to the baseline on empty buckets.
	fmt.Fprintf(&area, "M%.1f %.1f ", x(0), padT+ph)
	for i, d := range buckets {
		fmt.Fprintf(&area, "L%.1f %.1f ", x(i), y(pctOf(d)))
	}
	fmt.Fprintf(&area, "L%.1f %.1f Z", x(n-1), padT+ph)

	var cov, tot int
	for _, d := range buckets {
		cov += d.Covered
		tot += d.Total
	}
	rate := 0
	if tot > 0 {
		rate = int(float64(cov)/float64(tot)*100 + 0.5)
	}
	alt := fmt.Sprintf("Session coverage trend across %d periods; %d%% of %d sessions left a durable artifact", n, rate, tot)
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="area"%s>`, hoverAttr(w, h, padT, padT+ph, hov))
	fmt.Fprintf(&b, `<svg viewBox="0 0 %g %g" class="area-svg" style="color:var(--ok)" role="img" aria-label="%s" tabindex="0">`, w, h, template.HTMLEscapeString(alt))
	b.WriteString(`<defs><linearGradient id="covGrad" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="currentColor" stop-opacity="0.20"/><stop offset="100%" stop-color="currentColor" stop-opacity="0.01"/></linearGradient></defs>`)
	// horizontal gridlines with % axis labels at 100 / 50 / 0
	for _, g := range []struct {
		frac  float64
		label string
	}{{0, "100%"}, {0.25, ""}, {0.5, "50%"}, {0.75, ""}, {1, "0%"}} {
		yy := padT + ph*g.frac
		fmt.Fprintf(&b, `<line x1="%g" x2="%g" y1="%.1f" y2="%.1f" stroke="var(--border)" stroke-width="1" stroke-dasharray="2 5" vector-effect="non-scaling-stroke"/>`, padL, padL+pw, yy, yy)
		if g.label != "" {
			fmt.Fprintf(&b, `<text class="cov-axis" x="%.1f" y="%.1f" text-anchor="end" dominant-baseline="middle">%s</text>`, padL-6, yy, g.label)
		}
	}
	fmt.Fprintf(&b, `<path class="cov-fill" d="%s" fill="url(#covGrad)"/>`, area.String())
	fmt.Fprintf(&b, `<path class="cov-line" d="%s" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linejoin="round" stroke-linecap="round"/>`, line.String())
	b.WriteString(dots.String())
	b.WriteString(`</svg>`)
	// axis ticks: first / middle / last of the window
	b.WriteString(`<div class="area-ticks">`)
	ticks := []int{0}
	if n > 2 {
		ticks = append(ticks, n/2)
	}
	if n > 1 {
		ticks = append(ticks, n-1)
	}
	for _, i := range ticks {
		fmt.Fprintf(&b, `<span>%s</span>`, template.HTMLEscapeString(buckets[i].Label))
	}
	b.WriteString(`</div></div>`)
	return template.HTML(b.String())
}

// ---------------------------------------------------------------------------
// Bar chart -- events by kind (session detail)
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// Stacked bar -- task pipeline
// ---------------------------------------------------------------------------

// stackedBar renders the task pipeline as one proportional bar plus a legend.
// Zero-width segments are dropped from the bar but kept in the legend so the
// four-count rhythm stays intact. All-zero renders nothing.
func stackedBar(ready, inProgress, blocked, closed int) template.HTML {
	segs := []struct {
		label string
		n     int
		color string
	}{
		{"Ready", ready, "var(--ok)"},
		{"In progress", inProgress, "var(--brand)"},
		{"Blocked", blocked, "var(--warn)"},
		// A neutral mid-grey, not --surface-3: the latter is ~= the track fill
		// (--surface-2), which made a Closed segment vanish into the empty track.
		{"Closed", closed, "var(--muted)"},
	}
	total := ready + inProgress + blocked + closed
	if total == 0 {
		return ""
	}
	var bar, legend strings.Builder
	for _, s := range segs {
		if s.n > 0 {
			fmt.Fprintf(&bar, `<div class="stackseg" style="width:%.2f%%;background:%s" title="%s %d"></div>`,
				float64(s.n)/float64(total)*100, s.color, s.label, s.n)
		}
		fmt.Fprintf(&legend, `<div class="stackleg"><span class="kdot" style="background:%s"></span><span class="stackleg-l">%s</span><span class="stackleg-n">%d</span></div>`,
			s.color, s.label, s.n)
	}
	return template.HTML(`<div class="stackbar-wrap"><div class="stackbar">` + bar.String() + `</div><div class="stackbar-legend">` + legend.String() + `</div></div>`)
}

// ---------------------------------------------------------------------------
// Sparkline -- the shape behind a vital's headline number
// ---------------------------------------------------------------------------

// spark is a vital card's trailing series. Max pins the y-axis: a RATE always
// plots against 100, so a healthy-but-flat 88% reads flat instead of being
// stretched to fill the box, while a volume (Max 0) normalizes to its own peak
// because its ceiling is not a known quantity.
type spark struct {
	Points []store.TrendBucket
	Tone   string // "" = brand; "ok" = the retention green
	Max    int    // 0 = normalize to the series peak
	Label  string // aria-label; empty renders it decorative
}

// sparkLine renders a spark as a bare 96x26 polyline. Fewer than two points
// renders nothing: a single datum has no shape, and a flat line drawn from it
// would imply a trend that was never measured.
func sparkLine(s spark) template.HTML {
	n := len(s.Points)
	if n < 2 {
		return ""
	}
	const w, h, pad = 96.0, 26.0, 4.0
	maxV := s.Max
	if maxV <= 0 {
		for _, p := range s.Points {
			if p.Count > maxV {
				maxV = p.Count
			}
		}
	}
	if maxV <= 0 {
		maxV = 1
	}
	var pts strings.Builder
	var lastX, lastY float64
	for i, p := range s.Points {
		x := 2 + (float64(i)/float64(n-1))*(w-4)
		v := float64(p.Count)
		if v > float64(maxV) {
			v = float64(maxV)
		}
		y := h - pad - (v/float64(maxV))*(h-2*pad)
		if i > 0 {
			pts.WriteByte(' ')
		}
		fmt.Fprintf(&pts, "%.1f,%.1f", x, y)
		lastX, lastY = x, y
	}
	// A faint wash under the line and a dot on its newest value: the shape reads
	// as a quantity over time, and the eye lands on "now".
	fill := fmt.Sprintf("2,%g %s %.1f,%g", h, pts.String(), w-2, h)
	cls := "ov2-spark"
	if s.Tone != "" {
		cls += " " + s.Tone
	}
	attrs := ` aria-hidden="true"`
	if s.Label != "" {
		attrs = ` role="img" aria-label="` + template.HTMLEscapeString(s.Label) + `"`
	}
	return template.HTML(`<svg class="` + cls + `" viewBox="0 0 96 26"` + attrs +
		`><polygon class="spark-fill" points="` + fill + `"></polygon><polyline points="` + pts.String() +
		`"></polyline><circle class="spark-head" cx="` + fmt.Sprintf("%.1f", lastX) + `" cy="` + fmt.Sprintf("%.1f", lastY) + `" r="2.2"></circle></svg>`)
}

// paceStrip draws an agent's hour on its card (Now): one bar a five-minute
// cell, oldest at the left, the last five minutes in the accent and the rest
// in ink, over a ruled track that shows the silent cells as gaps. Every strip
// on a page is drawn against one peak (nowPaceVM.Peak), so a busy agent and a
// quiet one compare; a cell that holds anything is at least two units tall,
// so one event still shows. It is one svg of three paths, whatever the
// count, and carries its figures as its label.
func paceStrip(p nowPaceVM) template.HTML {
	n := len(p.Cells)
	if n == 0 {
		return ""
	}
	const cell, bar, h, least, round = 10.0, 8.0, 20.0, 2.0, 1.5
	peak := float64(max(p.Peak, 1))
	var track, past, last strings.Builder
	for i, v := range p.Cells {
		x := float64(i) * cell
		fmt.Fprintf(&track, "M%g %gh%g", x, h-0.5, bar)
		if v <= 0 {
			continue
		}
		top := h - max(least, float64(v)/peak*(h-1))
		r := min(round, (h-top)/2)
		into := &past
		if i == n-1 {
			into = &last
		}
		fmt.Fprintf(into, "M%g %gV%.1fQ%g %.1f %g %.1fH%gQ%g %.1f %g %.1fV%gZ",
			x, h, top+r, x, top, x+r, top, x+bar-r, x+bar, top, x+bar, top+r, h)
	}
	label := fmt.Sprintf("%s in the last hour, %d of them in the last five minutes", plural(p.Total, "event", "events"), p.Last())
	return template.HTML(fmt.Sprintf(`<svg class="pace" viewBox="0 0 %g %g" role="img" aria-label="%s"><path class="pace-track" d="%s"></path><path class="pace-past" d="%s"></path><path class="pace-last" d="%s"></path></svg>`,
		float64(n)*cell-(cell-bar), h, template.HTMLEscapeString(label), track.String(), past.String(), last.String()))
}

// ---------------------------------------------------------------------------
// Capture calendar -- the momentum contribution grid
// ---------------------------------------------------------------------------

// calendarGrid renders the momentum capture calendar: one cell per local day,
// weeks as Sunday-first columns, cell intensity from sessions per day, and a
// distinct dot on covered days (a session left a durable artifact). days must
// be contiguous daily buckets beginning at start -- a local midnight, ideally
// week-aligned so the first column is full -- as SessionCoverageBuckets
// produces over a synthetic window; the bucket axis ends at now, so the final
// bucket is today's cell and wears the breathing outline. A day with no
// sessions is an empty cell in the resting tone: a pause, never a warning.
// Each week column is a group carrying a staggered --d delay for the entry
// wave; live morphs preserve these nodes, so the wave plays on a fresh render
// and never on a data patch.
//
// The grid is an instrument, not wallpaper: every cell carries its local date
// as data-day, and charts.js turns that into a hover/keyboard readout and a
// click that focuses the Session map on exactly that day (the ?day filter in
// sessions.go). selected is that filter's current day ("" when unfocused); its
// cell wears the sel outline so the grid shows which day the list is answering
// about. The <title> children stay as the no-JS fallback -- the client lifts
// them into its own readout so the browser tooltip cannot double up.
func calendarGrid(days []store.CoverageBucket, start time.Time, selected string) template.HTML {
	if len(days) == 0 {
		return ""
	}
	const cell, pitch = 11.0, 14.0 // cell size and grid pitch (cell + 3 gap)
	const left, top = 30.0, 16.0   // gutters: weekday labels, month labels
	const wave = 12                // per-column entry-wave delay step, ms

	lead := int(start.Local().Weekday()) // empty rows above the first day, Sunday-first
	weeks := (lead + len(days) + 6) / 7
	maxN := 0
	for _, d := range days {
		maxN = max(maxN, d.Total)
	}

	var cells, months strings.Builder
	lastMonth := time.Month(0)
	lastCol := -1
	day := start.Local()
	for i, d := range days {
		row := (lead + i) % 7
		col := (lead + i) / 7
		x := left + float64(col)*pitch
		y := top + float64(row)*pitch

		if col != lastCol {
			if lastCol >= 0 {
				cells.WriteString(`</g>`)
			}
			fmt.Fprintf(&cells, `<g class="mom-cal-col" style="--d:%dms">`, col*wave)
			lastCol = col
		}

		// Month labels ride the first cell of each new month's week column.
		if row == 0 || i == 0 {
			if m := day.Month(); m != lastMonth {
				// A first month that ends within two weeks has no room for its
				// name: the next month's would be written over it.
				if i > 0 || day.AddDate(0, 0, 14).Month() == m {
					fmt.Fprintf(&months, `<text x="%.0f" y="11">%s</text>`, x, m.String()[:3])
				}
				lastMonth = m
			}
		}

		lvl := 0
		if d.Total > 0 && maxN > 0 {
			lvl = min(4, 1+(d.Total*4-1)/maxN)
		}
		title := day.Format("Mon, Jan 02") + ": no sessions"
		if d.Total > 0 {
			title = fmt.Sprintf("%s: %s, %d captured", day.Format("Mon, Jan 02"),
				plural(d.Total, "session", "sessions"), d.Covered)
		}
		key := day.Format("2006-01-02")
		cls := fmt.Sprintf("mom-cal-cell l%d", lvl)
		if key == selected {
			cls += " sel"
		}
		if i == len(days)-1 {
			cls += " today"
		}
		fmt.Fprintf(&cells, `<rect class="%s" x="%.0f" y="%.0f" width="%.0f" height="%.0f" rx="2" data-day="%s"><title>%s</title></rect>`,
			cls, x, y, cell, cell, key, template.HTMLEscapeString(title))
		if d.Covered > 0 {
			fmt.Fprintf(&cells, `<circle class="mom-cal-dot" cx="%.1f" cy="%.1f" r="1.8"></circle>`,
				x+cell/2, y+cell/2)
		}
		day = day.AddDate(0, 0, 1)
	}
	cells.WriteString(`</g>`)

	var wdays strings.Builder
	for row, label := range []string{"", "Mon", "", "Wed", "", "Fri", ""} {
		if label == "" {
			continue
		}
		fmt.Fprintf(&wdays, `<text x="0" y="%.0f">%s</text>`, top+float64(row)*pitch+cell-2, label)
	}

	w := left + float64(weeks)*pitch
	h := top + 7*pitch
	// tabindex makes the grid keyboard-walkable (the charts.js readout, same as
	// the trend charts); the aria-label stays the whole-grid summary because the
	// per-day readout is a sighted affordance.
	return template.HTML(fmt.Sprintf(
		`<svg class="mom-cal-grid" viewBox="0 0 %.0f %.0f" width="%.0f" height="%.0f" tabindex="0" role="img" aria-label="Sessions per day over the last year; a dot marks days that captured knowledge. Arrow keys walk the days; Enter focuses the session list on one.">`+
			`<g class="mom-cal-months">%s</g><g class="mom-cal-wdays">%s</g>%s</svg>`,
		w, h, w, h, months.String(), wdays.String(), cells.String()))
}
