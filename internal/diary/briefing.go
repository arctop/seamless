package diary

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/store"
)

// The owner's briefing (plan:console-next, step I3): the span since a moment
// (since.go) told as a few sentences, the ones that wait on the owner first.
// It is the Diary's day page in short, over a span that is no calendar day:
// the same words for what a plan did (sinceText), the same scale for which
// plan leads (score), and no usage figure, so the console shows it with the
// Diary feature off.
//
// Briefing reads nothing. What moved is Since's answer; what waits on the
// owner, what nobody is on, how the unfinished plans stand and who works now
// are the caller's own models, handed in, so the sentences count what the
// screen around them counts. Code composes every word; no model writes one.

// BriefingMax is how many sentences a briefing has at most. What does not fit
// is one more line (Brief.More), which counts it.
const BriefingMax = 6

// briefingNames is how many tasks a sentence names before it counts the rest.
const briefingNames = 2

// Waiting is one thing that waits on the owner.
type Waiting struct {
	// ID is what the screen links it by; the briefing only carries it.
	ID string
	// What names it, as its row does.
	What string
	// Project and Plan are where it is; Plan is "" outside any plan.
	Project, Plan string
	// Since is when it began to wait.
	Since time.Time
}

// LooseEnd is a task in progress that nobody is on: its claim lapsed, or
// there never was one.
type LooseEnd struct {
	What          string
	Project, Plan string
	Lapsed        bool
	// Since is when it was left: the lease's end, or the task's last move.
	Since time.Time
}

// PlanStands is how an unfinished plan stands now.
type PlanStands struct {
	Plan  store.PlanRef
	Steps Count
	// Last is when a step of it last changed.
	Last time.Time
	// StalledAt is when it began to count as stalled, by the caller's rule;
	// zero while it does not.
	StalledAt time.Time
}

// Crew is who works now: the live agents, and how many of them have claimed a
// step of a plan.
type Crew struct {
	Live, OnPlans int
}

// News is what a briefing is told from.
type News struct {
	// Moved is what moved in the span; the span is Moved.From to Moved.To.
	Moved Changes
	Waits []Waiting
	Loose []LooseEnd
	Plans []PlanStands
	// Crew is nil when it could not be read: nothing is said then.
	Crew *Crew
	// Other is what else the span recorded. Only a span in which no task and
	// no plan moved is asked for it, so its tasks are never read here.
	Other *store.ActivitySince
}

// Brief is a briefing.
type Brief struct {
	// Quiet says the span recorded nothing at all: no task and no plan
	// moved, and nothing else happened that Other counts.
	Quiet bool
	// Sentences is at most BriefingMax, the ones that wait on the owner first.
	Sentences []Sentence
	// More is the line for the plans that did not fit, nil when all did.
	More *Sentence
}

// What a sentence is about.
const (
	SaysWaits   = "waits"   // a plan, or things outside plans, waiting on the owner
	SaysMoved   = "moved"   // a plan that moved
	SaysShipped = "shipped" // a plan that shipped
	SaysStalled = "stalled" // a plan that did not move, and should have
	SaysOutside = "outside" // the tasks outside any plan
	SaysOther   = "other"   // a span in which no plan and no task moved
	SaysAgents  = "agents"  // who works now
	SaysMore    = "more"    // the plans that did not fit
)

// Sentence is one sentence of a briefing: its words in pieces, one of which
// carries the sentence's link. The package knows no address: the screen
// builds the link from About with Plan or Item.
type Sentence struct {
	About string
	// Plan is the plan it is about, nil for a sentence about no one plan.
	Plan *store.PlanRef
	// Item is the Waiting.ID of the thing the link leads to, "" for none.
	Item   string
	Pieces []Piece
}

// Piece is a run of a sentence's words, or a time in it, which the screen
// words with its own clock: how long since At ("8d"), or, with Ago, how long
// ago that was ("25m ago").
type Piece struct {
	Text string
	At   time.Time
	Ago  bool
	// Link marks the words that carry the sentence's link.
	Link bool
}

// Text is the sentence as plain text, its times worded by clock.
func (s Sentence) Text(clock func(at time.Time, ago bool) string) string {
	var b strings.Builder
	for _, p := range s.Pieces {
		if p.At.IsZero() {
			b.WriteString(p.Text)
		} else {
			b.WriteString(clock(p.At, p.Ago))
		}
	}
	return b.String()
}

// SpanDays counts the local days from one moment to a later one, by the
// calendar: a day with a change of the clocks in it is one day.
func SpanDays(from, to time.Time, loc *time.Location) int {
	date := func(at time.Time) time.Time {
		l := at.In(loc)
		return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
	}
	return int(date(to).Sub(date(from)) / (24 * time.Hour))
}

// planNews is everything a briefing knows of one plan.
type planNews struct {
	ref    store.PlanRef
	change *PlanChange
	stands *PlanStands
	waits  []Waiting
	loose  []LooseEnd
	points float64
}

// The tiers of the plans' sentences, in the order they are told.
const (
	tierWaits = iota
	tierMoved
	tierStalled
)

func (p *planNews) tier() int {
	switch {
	case len(p.waits) > 0:
		return tierWaits
	case p.change != nil:
		return tierMoved
	}
	return tierStalled
}

func (p *planNews) about() string {
	switch p.tier() {
	case tierWaits:
		return SaysWaits
	case tierStalled:
		return SaysStalled
	}
	if p.change.Shipped {
		return SaysShipped
	}
	return SaysMoved
}

// trouble is when a plan that did not move last went wrong: it stalled, or a
// step of it was left.
func (p *planNews) trouble() time.Time {
	var at time.Time
	if p.stands != nil {
		at = p.stands.StalledAt
	}
	for _, l := range p.loose {
		if l.Since.After(at) {
			at = l.Since
		}
	}
	return at
}

// comparePlanNews orders the plans' sentences: what has waited on the owner
// longest first; then what moved, in the Diary's spotlight order (score, over
// what a span knows: shipping, closes and starts), the latest change deciding
// a tie; then what stalled, the latest first.
func comparePlanNews(a, b *planNews) int {
	if c := cmp.Compare(a.tier(), b.tier()); c != 0 {
		return c
	}
	c := 0
	switch a.tier() {
	case tierWaits:
		c = a.waits[0].Since.Compare(b.waits[0].Since)
	case tierMoved:
		c = cmp.Or(cmp.Compare(b.points, a.points), b.change.At.Compare(a.change.At))
	default:
		c = b.trouble().Compare(a.trouble())
	}
	return cmp.Or(c, comparePlans(a.ref, b.ref))
}

// planNewsOf gathers n by plan, in the order the plans are told.
func planNewsOf(n News, waits []Waiting) []*planNews {
	plans := map[store.PlanRef]*planNews{}
	of := func(ref store.PlanRef) *planNews {
		p, ok := plans[ref]
		if !ok {
			p = &planNews{ref: ref}
			plans[ref] = p
		}
		return p
	}
	for i := range n.Moved.Plans {
		c := &n.Moved.Plans[i]
		if c.Line == "" {
			continue
		}
		p := of(store.PlanRef{Project: c.Project, Slug: c.Slug})
		p.change = c
		f := threadFacts{shipped: c.Shipped}
		for _, st := range c.Steps {
			if st.Closed {
				f.closed++
			}
			if st.Created || st.Claimed {
				f.started++
			}
		}
		p.points, _ = score(f)
	}
	for _, w := range waits {
		if w.Plan != "" {
			p := of(store.PlanRef{Project: w.Project, Slug: w.Plan})
			p.waits = append(p.waits, w)
		}
	}
	for _, l := range n.Loose {
		if l.Plan != "" {
			p := of(store.PlanRef{Project: l.Project, Slug: l.Plan})
			p.loose = append(p.loose, l)
		}
	}
	for i := range n.Plans {
		// A plan that stalled before the span is no news of it.
		s := &n.Plans[i]
		if fresh := !s.StalledAt.IsZero() && !s.StalledAt.Before(n.Moved.From); fresh || plans[s.Plan] != nil {
			of(s.Plan).stands = s
		}
	}
	list := make([]*planNews, 0, len(plans))
	for _, p := range plans {
		list = append(list, p)
	}
	slices.SortFunc(list, comparePlanNews)
	return list
}

// Briefing tells n in at most BriefingMax sentences: one a plan that waits on
// the owner, one for what waits outside plans, one a plan that moved or
// stalled in the span, then what closed outside plans, then who works now.
func Briefing(n News) Brief {
	waits := slices.Clone(n.Waits)
	slices.SortStableFunc(waits, func(a, b Waiting) int { return a.Since.Compare(b.Since) })
	var apart []Waiting // what waits outside any plan
	for _, w := range waits {
		if w.Plan == "" {
			apart = append(apart, w)
		}
	}
	var outside []TaskChange
	for _, t := range n.Moved.Tasks {
		if t.Plan == "" {
			outside = append(outside, t)
		}
	}
	still := len(n.Moved.Plans)+len(n.Moved.Tasks) == 0

	var tail []Sentence
	if len(outside) > 0 {
		tail = append(tail, outsideSentence(outside))
	} else if still && n.Other != nil {
		if s, ok := otherSentence(*n.Other); ok {
			tail = append(tail, s)
		}
	}
	out := Brief{Quiet: still && len(tail) == 0}
	if n.Crew != nil {
		tail = append(tail, crewSentence(*n.Crew, len(n.Loose)))
	}
	room := BriefingMax - len(tail)
	if len(apart) > 0 {
		room--
	}
	plans := planNewsOf(n, waits)
	shown := plans[:min(room, len(plans))]
	first := 0 // how many of them wait on the owner
	for first < len(shown) && shown[first].tier() == tierWaits {
		first++
	}
	for _, p := range shown[:first] {
		out.Sentences = append(out.Sentences, p.sentence())
	}
	if len(apart) > 0 {
		out.Sentences = append(out.Sentences, apartSentence(apart, len(waits) > len(apart)))
	}
	for _, p := range shown[first:] {
		out.Sentences = append(out.Sentences, p.sentence())
	}
	out.Sentences = append(out.Sentences, tail...)
	if rest := plans[len(shown):]; len(rest) > 0 {
		more := moreSentence(rest)
		out.More = &more
	}
	return out
}

// sentence tells one plan: what waits on the owner and for how long, else
// what moved; then what nobody is on, and for how long nothing has moved.
func (p *planNews) sentence() Sentence {
	ref := p.ref
	s := Sentence{About: p.about(), Plan: &ref}
	s.link("plan:" + p.ref.Slug)
	s.say(" in " + cmp.Or(p.ref.Project, globalLabel))
	moved := ""
	if p.change != nil {
		moved = sinceText(*p.change, sinceForm{noun: "step", plan: true, span: true, waitsApart: len(p.waits) > 0})
	}
	var clauses []func() // after the first words
	if len(p.waits) > 0 {
		s.say(" has waited on you for ")
		s.since(p.waits[0].Since)
		s.say(": " + sinceTitle(p.waits[0].What))
		if n := len(p.waits) - 1; n > 0 {
			s.say(" and " + plural(n, "more thing"))
		}
		switch {
		case p.change != nil && len(p.change.Steps) > 0:
			clauses = append(clauses, func() { s.say(moved) })
		case p.stands != nil && p.stands.Steps.Total > 0:
			clauses = append(clauses, func() {
				s.say(fmt.Sprintf("no step moved, %d of %d closed", p.stands.Steps.Closed, p.stands.Steps.Total))
			})
		}
	} else if moved != "" {
		s.say(planVerb(*p.change, moved))
	}
	switch len(p.loose) {
	case 0:
	case 1:
		l := p.loose[0]
		clauses = append(clauses, func() {
			if !l.Lapsed {
				s.say(sinceTitle(l.What) + " is in progress with no claim")
				return
			}
			s.say("the claim on " + sinceTitle(l.What) + " lapsed ")
			s.ago(l.Since)
		})
	default:
		clauses = append(clauses, func() { s.say(fmt.Sprintf("%d steps are in progress with no live claim", len(p.loose))) })
	}
	if st := p.stands; st != nil && !st.StalledAt.IsZero() && len(p.waits) == 0 {
		clauses = append(clauses, func() {
			s.say("nothing has moved for ")
			s.since(st.Last)
			if p.change == nil {
				s.say(fmt.Sprintf(", %d of %d closed", st.Steps.Closed, st.Steps.Total))
			}
		})
	}
	for i, clause := range clauses {
		if i == 0 && len(p.waits) == 0 && moved == "" {
			s.say(": ")
		} else {
			s.say("; ")
		}
		clause()
	}
	s.stop()
	return s
}

// planVerb joins a plan's name to what it did (moved, sinceText's words for
// c): a stage of the plan is the sentence's verb ("plan:x shipped: the last
// step closed"), and what its steps did follows a colon.
func planVerb(c PlanChange, moved string) string {
	switch {
	case c.Drafted != "":
		return " was " + moved
	case c.New:
		return " is " + strings.Replace(moved, "new plan: ", "new: ", 1)
	case c.Shipped:
		return " " + moved
	}
	return ": " + moved
}

// apartSentence is what waits on the owner outside any plan; more says plans
// wait too.
func apartSentence(apart []Waiting, more bool) Sentence {
	s := Sentence{About: SaysWaits, Item: apart[0].ID}
	thing := "thing"
	if more {
		thing = "more thing"
	}
	n := len(apart)
	s.say(plural(n, thing) + " " + oneOrMany(n, "waits", "wait") + " on you outside a plan")
	if n > 1 {
		s.say(", the longest")
	}
	s.say(" for ")
	s.since(apart[0].Since)
	s.say(": ")
	s.link(sinceTitle(apart[0].What))
	s.stop()
	return s
}

// outsideSentence is what the tasks outside any plan did: the ones that
// closed, named, or, when none did, what else moved.
func outsideSentence(tasks []TaskChange) Sentence {
	s := Sentence{About: SaysOutside}
	var titles []string
	for _, t := range tasks {
		if t.Closed {
			titles = append(titles, sinceTitle(t.Title))
		}
	}
	if len(titles) == 0 {
		s.link("Outside a plan")
		s.say(": " + sinceText(PlanChange{Steps: tasks}, sinceForm{noun: "task"}))
		s.stop()
		return s
	}
	s.link(plural(len(titles), "task") + " closed")
	s.say(" outside a plan: ")
	named := titles[:min(briefingNames, len(titles))]
	if rest := len(titles) - len(named); rest > 0 {
		s.say(fmt.Sprintf("%s and %d more", strings.Join(named, ", "), rest))
	} else {
		s.say(strings.Join(named, " and "))
	}
	s.stop()
	return s
}

// otherSentence is a span in which no task and no plan moved, and something
// else happened. ok is false when nothing did.
func otherSentence(a store.ActivitySince) (Sentence, bool) {
	var parts []string
	for _, c := range []struct {
		n              int
		one, many, did string
	}{
		{a.Sessions, "session", "sessions", "started"}, {a.MemoriesWritten, "memory", "memories", "written"},
		{a.NotesWritten, "note", "notes", "written"}, {a.Proposals, "proposal", "proposals", "raised"},
		{a.Mishaps, "mishap", "mishaps", "reported"},
	} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s %s", c.n, oneOrMany(c.n, c.one, c.many), c.did))
		}
	}
	if len(parts) == 0 {
		return Sentence{}, false
	}
	s := Sentence{About: SaysOther}
	s.say("No plan and no task moved: ")
	s.link(strings.Join(parts, ", "))
	s.stop()
	return s, true
}

// crewSentence is who works now, and how many tasks in progress have nobody
// on them.
func crewSentence(c Crew, loose int) Sentence {
	s := Sentence{About: SaysAgents}
	if c.Live == 0 {
		s.link("No agent")
		s.say(" works now")
	} else {
		s.link(plural(c.Live, "agent"))
		s.say(oneOrMany(c.Live, " works", " work") + " now")
		switch {
		case c.OnPlans == 0:
		case c.OnPlans < c.Live:
			s.say(fmt.Sprintf(", %d on a plan", c.OnPlans))
		case c.Live == 1:
			s.say(", on a plan")
		default:
			s.say(", all on a plan")
		}
	}
	if loose > 0 {
		s.say(fmt.Sprintf("; %s in progress %s nobody on %s", plural(loose, "task"),
			oneOrMany(loose, "has", "have"), oneOrMany(loose, "it", "them")))
	}
	s.stop()
	return s
}

// moreSentence counts the plans that did not fit, by what they are.
func moreSentence(rest []*planNews) Sentence {
	s := Sentence{About: SaysMore}
	var n [tierStalled + 1]int
	for _, p := range rest {
		n[p.tier()]++
	}
	s.link(plural(len(rest), "more plan"))
	var parts []string
	for tier, word := range []string{oneOrMany(n[tierWaits], "waits", "wait") + " on you", "moved", "stalled"} {
		switch n[tier] {
		case 0:
		case len(rest): // all of them: said of the count itself
			s.say(" " + word)
		default:
			parts = append(parts, fmt.Sprintf("%d %s", n[tier], word))
		}
	}
	if len(parts) > 0 {
		s.say(": " + strings.Join(parts, ", "))
	}
	s.stop()
	return s
}

// oneOrMany is one for a count of one, many for any other.
func oneOrMany(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// say adds words to the sentence, to its last run of words where there is one.
func (s *Sentence) say(text string) {
	if n := len(s.Pieces); n > 0 && s.Pieces[n-1].At.IsZero() && !s.Pieces[n-1].Link {
		s.Pieces[n-1].Text += text
		return
	}
	s.Pieces = append(s.Pieces, Piece{Text: text})
}

func (s *Sentence) link(text string)   { s.Pieces = append(s.Pieces, Piece{Text: text, Link: true}) }
func (s *Sentence) since(at time.Time) { s.Pieces = append(s.Pieces, Piece{At: at}) }
func (s *Sentence) ago(at time.Time)   { s.Pieces = append(s.Pieces, Piece{At: at, Ago: true}) }

// stop ends the sentence, unless a title's own mark already did.
func (s *Sentence) stop() {
	if last := s.Pieces[len(s.Pieces)-1]; last.At.IsZero() {
		if r, _ := utf8.DecodeLastRuneInString(last.Text); strings.ContainsRune(".?!…", r) {
			return
		}
	}
	s.say(".")
}
