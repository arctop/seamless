package console

// The step track: a plan's steps as one picture. Every step is one cell, in
// the order the work runs (what closed first, then what is in hand, what can
// start, what waits, layer by layer), colored by what is true of it, so 400
// steps read as a bar that fills up from the left.
//
// It is drawn once, here, for every surface that shows a plan: the Plans
// board, a plan's page, a project's tab, and whatever else wants one.
//
//	{{stepTrack .Track}}
//
// with a stepTrackVM: build one with planTrack (from a card's columns) or
// newStepTrack (from cells in the order they are drawn). The markup is one
// small svg whatever the number of steps: a cell is a dash of a stroked line,
// and a run of cells in one state is one move in a path, so a plan of 431
// steps weighs what a plan of 12 does. Its script (static/page-track.js,
// linked with {{template "step-track-js"}} or its own script tag) tells the
// step under the pointer or the arrow keys and opens it in the reading panel;
// the titles are asked for when the track is first reached (Src), never sent
// with the page. Without script the track is a picture with its figures in
// words (its aria-label), and the plan's link beside it leads on.

import (
	"fmt"
	"html/template"
	"slices"
	"strconv"
	"strings"
)

// The states a cell of a track is drawn in, each one letter (the track's
// data-cells says them in order, a letter a step). Their colors are the
// status roles' (static/screen-work.css): done green, in hand indigo, waits
// on the owner amber, a claim nobody carries red, and the rest neutral, where
// what can start is lit and what waits is dim.
const (
	trackDone    = "d" // done
	trackDropped = "x" // dropped: closed without being done
	trackLive    = "l" // in progress, held by a live claim
	trackLoose   = "o" // in progress, but nobody's claim is live
	trackYou     = "w" // waits on the owner: a gate, an approval
	trackReady   = "r" // an agent can claim it now
	trackOthers  = "p" // waits on somebody else, or on an event
	trackBlocked = "b" // waits on another step
)

// trackStateDefs are the states in the order a track and its legend read,
// each in the task words (taskwords.go): a cell whose step is in progress
// with no live claim covers the two words such a step has (claim lapsed,
// unclaimed), and waiting is split by who must act, the owner or anyone else.
var trackStateDefs = []struct{ Key, Label string }{
	{trackDone, "done"},
	{trackDropped, "dropped"},
	{trackLive, "in progress"},
	{trackLoose, "no live claim"},
	{trackYou, "waiting on you"},
	{trackReady, "ready"},
	{trackOthers, "waiting on others"},
	{trackBlocked, "blocked"},
}

// trackCell is one step of a track.
type trackCell struct {
	ID    string
	Title string
	State string // one of the track states
	Word  string // the step's state in the owner's words (taskwords.go)
}

// The two sizes a track is drawn in: a line of a card, and a plan's page.
const (
	trackSizeLine = ""
	trackSizePage = "lg"
)

// stepTrackVM is a track to draw: its cells in order, where its script asks
// for their titles (Src: a JSON list in the cells' order, trackJSON; "" for a
// track that tells no step), and its size.
type stepTrackVM struct {
	Cells []trackCell
	Src   string
	Size  string
}

// newStepTrack is a track over cells in the order they are drawn.
func newStepTrack(cells []trackCell, src, size string) stepTrackVM {
	return stepTrackVM{Cells: cells, Src: src, Size: size}
}

// Count is how many cells are in state.
func (t stepTrackVM) Count(state string) int {
	n := 0
	for _, c := range t.Cells {
		if c.State == state {
			n++
		}
	}
	return n
}

// Closed is the cells of closed steps, done and dropped alike.
func (t stepTrackVM) Closed() int { return t.Count(trackDone) + t.Count(trackDropped) }

// Label says the track in words, for a reader who cannot see it: "12 of 40
// steps closed: 2 in progress, 1 waiting on you, 3 ready".
func (t stepTrackVM) Label() string {
	if len(t.Cells) == 0 {
		return "No steps"
	}
	head := strconv.Itoa(t.Closed()) + " of " + plural(len(t.Cells), "step", "steps") + " closed"
	var parts []string
	for _, def := range trackStateDefs {
		if def.Key == trackDone || def.Key == trackDropped {
			continue
		}
		if n := t.Count(def.Key); n > 0 {
			parts = append(parts, strconv.Itoa(n)+" "+def.Label)
		}
	}
	if len(parts) == 0 {
		return head
	}
	return head + ": " + strings.Join(parts, ", ")
}

// trackGeom is how a track of n cells is laid out: rows of cols cells, each
// cell pitch wide in the svg's own units and band high, with gap between two
// cells. A track up to perRow cells is one row that spans the width; a longer
// one wraps into rows of equal length, so its cells never get thinner than a
// pointer can aim at.
type trackGeom struct {
	cols, rows  int
	width       float64
	pitch, gap  float64
	band, cellH int
}

func trackGeomOf(n int, size string) trackGeom {
	perRow, band, cellH := 120, 10, 8
	if size == trackSizePage {
		perRow, band, cellH = 80, 20, 16
	}
	g := trackGeom{band: band, cellH: cellH, gap: 2, width: float64(perRow * 10)}
	g.rows = max(1, (n+perRow-1)/perRow)
	g.cols = max(1, (n+g.rows-1)/g.rows)
	g.pitch = g.width / float64(g.cols)
	return g
}

// trackNum writes a coordinate with no more digits than it needs.
func trackNum(v float64) string {
	return strings.TrimSuffix(strings.TrimRight(strconv.FormatFloat(v, 'f', 2, 64), "0"), ".")
}

// runs writes, into b, the path that draws every cell of state: one move and
// one line for each run of such cells in a row.
func (g trackGeom) runs(b *strings.Builder, cells []trackCell, state string) {
	for row := 0; row < g.rows; row++ {
		y := trackNum(float64(row*g.band) + float64(g.band)/2)
		start := -1
		flush := func(end int) {
			if start < 0 {
				return
			}
			b.WriteString("M" + trackNum(float64(start)*g.pitch) + " " + y + "h" + trackNum(float64(end-start)*g.pitch-g.gap))
			start = -1
		}
		for col := 0; col < g.cols; col++ {
			i := row*g.cols + col
			if i < len(cells) && (state == "" || cells[i].State == state) {
				if start < 0 {
					start = col
				}
				continue
			}
			flush(col)
		}
		flush(g.cols)
	}
}

// stepTrack draws a track (the file's head says how it is used). A track
// with no cell draws nothing.
func stepTrack(t stepTrackVM) template.HTML {
	n := len(t.Cells)
	if n == 0 {
		return ""
	}
	g := trackGeomOf(n, t.Size)
	var states strings.Builder
	for _, c := range t.Cells {
		states.WriteString(c.State)
	}
	var b strings.Builder
	class := "trk"
	if t.Size != "" {
		class += " is-" + t.Size
	}
	fmt.Fprintf(&b, `<div class="%s" data-track data-cells="%s" data-cols="%d"`, class, states.String(), g.cols)
	if t.Src != "" {
		b.WriteString(` data-src="` + template.HTMLEscapeString(t.Src) + `" tabindex="0" data-own-keys`)
	}
	fmt.Fprintf(&b, ` role="img" aria-label="%s">`, template.HTMLEscapeString(t.Label()))
	height := g.rows * g.band
	fmt.Fprintf(&b, `<svg class="trk-svg" viewBox="0 0 %s %d" height="%d" preserveAspectRatio="none" aria-hidden="true">`,
		trackNum(g.width), height, height)
	fmt.Fprintf(&b, `<g fill="none" stroke-width="%d" stroke-dasharray="%s %s">`, g.cellH, trackNum(g.pitch-g.gap), trackNum(g.gap))
	for _, def := range trackStateDefs {
		if !slices.ContainsFunc(t.Cells, func(c trackCell) bool { return c.State == def.Key }) {
			continue
		}
		b.WriteString(`<path class="trk-` + def.Key + `" d="`)
		g.runs(&b, t.Cells, def.Key)
		b.WriteString(`"/>`)
	}
	b.WriteString(`</g></svg></div>`)
	return template.HTML(b.String())
}

// trackJSON is what a track's script reads from its Src: each cell's id,
// title and word, in the cells' order.
func trackJSON(cells []trackCell) map[string]any {
	out := make([][3]string, len(cells))
	for i, c := range cells {
		out[i] = [3]string{c.ID, shownTitle(c.Title), c.Word}
	}
	return map[string]any{"cells": out}
}

// trackStateOf is the state a step's cell is drawn in, from its word.
func trackStateOf(st planStepVM) string {
	switch st.Word.Key {
	case wordDone:
		return trackDone
	case wordDropped:
		return trackDropped
	case wordInProgress:
		return trackLive
	case wordLapsed, wordUnclaimed:
		return trackLoose
	case wordProposed:
		return trackYou
	case wordWaiting:
		if st.Word.Tone == "warn" {
			return trackYou
		}
		return trackOthers
	case wordReady:
		if st.Claimable {
			return trackReady
		}
	}
	return trackBlocked
}

// Track is the state a step's mark is drawn in, its cell's on the track.
func (st planStepVM) Track() string { return trackStateOf(st) }

// trackRank orders the steps of one column for the track: what is in hand,
// what nobody carries, what waits on the owner, what can start, then the
// rest, each group in the column's own order.
func trackRank(state string) int {
	return slices.Index([]string{trackLive, trackLoose, trackYou, trackReady, trackOthers, trackBlocked}, state)
}

// planTrackSteps is a card's steps in the order its track draws them: the
// closed ones as they closed, oldest first, then each column of open work in
// turn (Now, Next, Then), a column's steps by trackRank.
func planTrackSteps(cols []planColVM) []planStepVM {
	var out []planStepVM
	for _, col := range cols {
		if !col.Done() {
			continue
		}
		steps := col.Steps()
		for i := len(steps) - 1; i >= 0; i-- {
			out = append(out, steps[i])
		}
	}
	for _, col := range cols {
		if col.Done() {
			continue
		}
		steps := col.Steps()
		slices.SortStableFunc(steps, func(a, b planStepVM) int {
			return trackRank(trackStateOf(a)) - trackRank(trackStateOf(b))
		})
		out = append(out, steps...)
	}
	return out
}

// planTrack is a plan's track from its card's columns: src is where the
// track's script asks for the steps' titles.
func planTrack(cols []planColVM, src, size string) stepTrackVM {
	steps := planTrackSteps(cols)
	cells := make([]trackCell, len(steps))
	for i, st := range steps {
		cells[i] = trackCell{ID: st.ID, Title: st.Title, State: trackStateOf(st), Word: st.Word.Text}
	}
	return newStepTrack(cells, src, size)
}

// workMixPart is one part of a mix: how many steps are in a state.
type workMixPart struct {
	Key   string // a track state
	Label string
	N     int
}

// workMix is steps counted by state, in the track's order, the states with
// none left out: the figures a legend says, and the bar that draws them.
type workMix []workMixPart

// add counts a track's cells into the mix.
func (m workMix) add(t stepTrackVM) workMix {
	if m == nil {
		m = make(workMix, len(trackStateDefs))
		for i, def := range trackStateDefs {
			m[i] = workMixPart{Key: def.Key, Label: def.Label}
		}
	}
	for i := range m {
		m[i].N += t.Count(m[i].Key)
	}
	return m
}

// Shown is the parts that count something.
func (m workMix) Shown() []workMixPart {
	var out []workMixPart
	for _, p := range m {
		if p.N > 0 {
			out = append(out, p)
		}
	}
	return out
}

// Total is every step the mix counts.
func (m workMix) Total() int {
	n := 0
	for _, p := range m {
		n += p.N
	}
	return n
}

// Of is how many steps are in state.
func (m workMix) Of(state string) int {
	for _, p := range m {
		if p.Key == state {
			return p.N
		}
	}
	return 0
}

// Closed is the steps done or dropped; Left the ones still open.
func (m workMix) Closed() int { return m.Of(trackDone) + m.Of(trackDropped) }
func (m workMix) Left() int   { return m.Total() - m.Closed() }

// workMixBar draws a mix as one bar, each state's share in its color: the
// picture over a legend. It says nothing to a reader who cannot see it; the
// legend beside it has the figures.
func workMixBar(m workMix) template.HTML {
	total := m.Total()
	if total == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<svg class="wk-mix" viewBox="0 0 1000 10" preserveAspectRatio="none" aria-hidden="true">`)
	x := 0.0
	for _, p := range m {
		if p.N == 0 {
			continue
		}
		w := float64(p.N) / float64(total) * 1000
		fmt.Fprintf(&b, `<rect class="mix-%s" x="%s" width="%s" height="10"/>`, p.Key, trackNum(x), trackNum(max(w-2, 1)))
		x += w
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}
