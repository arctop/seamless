package console

// Home's deck: one decision at a time, in the order that matters now.
//
// The queue (inbox.go) lists everything that waits on the owner, by where it
// is. The deck is the same items in another order, one of them open as a
// card and the next few named under it:
//
//   - first what an agent waits on right now (a step it holds whose gate is
//     the owner's, a request from a session that is live), then what ends by
//     itself (a request that expires);
//   - then what was touched lately: it began to wait, or its plan moved,
//     within three days, then within two weeks;
//   - within each of those, what holds the most work back first: every
//     unfinished task behind it, through the whole chain (waitingBehind);
//   - last, what nobody touched for two weeks.
//
// The order is read, never stored: an item's place is a function of the
// record at the moment of the request. Two things the address carries, for
// this browser alone: later, the items set aside with Not now, which go to
// the back; and card, the item the owner picked from the ones named under
// the card. Neither writes anything.
//
// A decision made on the card posts to the item's own route with Home's
// fields, as the queue's pane does (fromHome), and one more, homeDeckField,
// which says the landing is the deck again with the same items set aside.

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/store"
)

const (
	// homePeeksShown is how many cards the deck names under the open one.
	homePeeksShown = 4
	// homeFreshWithin and homeOlderAfter part what was touched lately from
	// what nobody touched for weeks.
	homeFreshWithin = 3 * 24 * time.Hour
	homeOlderAfter  = 14 * 24 * time.Hour
	// homeLaterParam carries the items set aside, homeCardParam the one the
	// owner picked, and homeLaterMax bounds the first.
	homeLaterParam = "later"
	homeCardParam  = "card"
	homeLaterMax   = 100
	// homeDeckField marks a decision posted from the deck; its value is the
	// items set aside, as the address carries them.
	homeDeckField = "home_deck"
	// What a card asks is set by its length, so it never takes the card:
	// past homeAskMid bytes a size smaller where the card is narrow, past
	// homeAskLong a size smaller everywhere, and past homeAskLonger as plain
	// text. homeAskMax is where the card cuts it: the whole is on its page.
	homeAskMid    = 78
	homeAskLong   = 96
	homeAskLonger = 220
	homeAskMax    = 360
	// homeFactsShown is how many facts the open card shows ahead of its fold.
	homeFactsShown = 3
	// homeFoldMore names the fold of what the card does not show at once.
	homeFoldMore = "More"
)

// The deck's tiers, first to last.
const (
	homeTierNow    = iota // an agent waits on it right now
	homeTierEnds          // it ends by itself
	homeTierFresh         // touched within homeFreshWithin
	homeTierRecent        // touched within homeOlderAfter
	homeTierOlder         // nobody touched it for longer
)

// homeRank is where an item stands in the deck, and why.
type homeRank struct {
	Tier int
	// Live says an agent waits on it right now.
	Live bool
	// Ends is when it ends by itself, zero when it does not.
	Ends time.Time
	// Frees is the unfinished tasks behind it, through the whole chain.
	Frees int
	// PlanMoved is when its plan last moved, zero outside a plan; Touched the
	// later of that and the moment it began to wait.
	PlanMoved, Touched time.Time
}

// homeRanker is what one request knows that the ranks are made of.
type homeRanker struct {
	now time.Time
	// live is the sessions that are live, by id.
	live map[string]bool
	// behind counts the unfinished tasks behind a task, by its id.
	behind map[string]int
	// planAt is when a plan last moved, by nowPlanKey.
	planAt map[string]time.Time
}

// homeTaskKinds are the kinds whose thing is a task, which other tasks may
// wait behind.
var homeTaskKinds = map[string]bool{needs.Gates: true, needs.Proposed: true, needs.Lapsed: true, needs.Unclaimed: true}

// homeRankerFor reads what the ranks need: one batched read of what waits
// behind the items' tasks, through the request's handle. live and rollups
// are the caller's reads. A read that fails costs the counts, never the deck.
func (s *Service) homeRankerFor(ctx context.Context, now time.Time, items []needs.Item, live map[string]bool, rollups []store.ProjectPlan) homeRanker {
	rk := homeRanker{now: now, live: live, behind: map[string]int{}, planAt: make(map[string]time.Time, len(rollups))}
	for _, p := range rollups {
		rk.planAt[nowPlanKey(p.Project, p.Slug)] = p.LastActivity
	}
	var ids []string
	for _, it := range items {
		if homeTaskKinds[it.Kind] {
			ids = append(ids, it.Thing)
		}
	}
	behind, err := s.waitingBehind(ctx, ids)
	if err != nil {
		s.logger.Warn("console: home: what waits behind", "error", err)
	}
	for id, tasks := range behind {
		rk.behind[id] = len(tasks)
	}
	return rk
}

// of ranks one item.
func (rk homeRanker) of(it needs.Item) homeRank {
	r := homeRank{Touched: it.Since}
	if homeTaskKinds[it.Kind] {
		r.Frees = rk.behind[it.Thing]
	}
	if plan := it.Value("plan"); plan != "" {
		r.PlanMoved = rk.planAt[nowPlanKey(it.Project, plan)]
		if r.PlanMoved.After(r.Touched) {
			r.Touched = r.PlanMoved
		}
	}
	if f, ok := it.Fact("expires"); ok && f.At != nil && f.At.After(rk.now) {
		r.Ends = *f.At
	}
	// A claim that lapsed holds nobody up: its asker is who held it, and may
	// be at work on something else.
	r.Live = it.Kind != needs.Lapsed && (it.Value("claim") == "live" || (it.Asker.Session != "" && rk.live[it.Asker.Session]))
	untouched := rk.now.Sub(r.Touched)
	switch {
	case r.Live:
		r.Tier = homeTierNow
	case !r.Ends.IsZero():
		r.Tier = homeTierEnds
	case untouched <= homeFreshWithin:
		r.Tier = homeTierFresh
	case untouched <= homeOlderAfter:
		r.Tier = homeTierRecent
	default:
		r.Tier = homeTierOlder
	}
	return r
}

// homeRanked is an item with its rank.
type homeRanked struct {
	item needs.Item
	rank homeRank
}

// homeRankBefore is the deck's order.
func homeRankBefore(a, b homeRanked) int {
	ends := func(r homeRank) int64 {
		if r.Ends.IsZero() || r.Tier > homeTierEnds {
			return 1<<62 - 1
		}
		return r.Ends.Unix()
	}
	return cmp.Or(
		cmp.Compare(a.rank.Tier, b.rank.Tier),
		cmp.Compare(ends(a.rank), ends(b.rank)),
		cmp.Compare(b.rank.Frees, a.rank.Frees),
		b.rank.Touched.Compare(a.rank.Touched),
		cmp.Compare(a.item.ID, b.item.ID),
	)
}

// homeDeckOrder is items as the deck holds them: by rank, with the ones set
// aside at the back in the order they were set aside, and the picked one
// first. alive is the ids of later that still wait.
func homeDeckOrder(items []needs.Item, rk homeRanker, later []string, pick string) (deck []homeRanked, alive []string) {
	deck = make([]homeRanked, 0, len(items))
	for _, it := range items {
		deck = append(deck, homeRanked{item: it, rank: rk.of(it)})
	}
	slices.SortStableFunc(deck, homeRankBefore)
	aside := make(map[string]int, len(later))
	for i, id := range later {
		aside[id] = i + 1
	}
	place := func(c homeRanked) int {
		if c.item.ID == pick {
			return -1 // a picked card is on top, set aside before or not
		}
		return aside[c.item.ID]
	}
	slices.SortStableFunc(deck, func(a, b homeRanked) int { return cmp.Compare(place(a), place(b)) })
	for _, id := range later {
		if id != pick && slices.ContainsFunc(deck, func(c homeRanked) bool { return c.item.ID == id }) {
			alive = append(alive, id)
		}
	}
	return deck, alive
}

// homeLaterOf is the items the address sets aside: ids as the model writes
// them, each once, the last homeLaterMax of them: past that the first one set
// aside comes back, so the deck goes round. Anything else in the list is left
// out, and an id that names nothing waiting is dropped where the deck is
// ordered.
func homeLaterOf(raw string) []string {
	var out []string
	for _, id := range strings.Split(raw, ",") {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > 120 || !strings.Contains(id, ":") || slices.Contains(out, id) {
			continue
		}
		out = append(out, id)
	}
	return out[max(0, len(out)-homeLaterMax):]
}

// homeDeckHref is the deck's address with these items set aside and this one
// picked.
func homeDeckHref(later []string, pick string) string {
	q := url.Values{}
	if pick != "" {
		q.Set(homeCardParam, pick)
	}
	if len(later) > 0 {
		q.Set(homeLaterParam, strings.Join(later, ","))
	}
	if len(q) == 0 {
		return homePath
	}
	return homePath + "?" + q.Encode()
}

// homeWhy is one reason a card stands where it does, in a few words.
type homeWhy struct {
	Key, Text, Title string
	// Tone is the role its words wear: "wait" for what an agent waits on,
	// "good" for what an answer frees, "" for a plain fact.
	Tone string
	// Ends is a moment still to come, drawn as the time left after Text; At a
	// moment past, which the words' hover tells.
	Ends, At *time.Time
}

// homeWhys says why an item stands where it does, the strongest reason
// first. Its age is always the last.
func homeWhys(it needs.Item, r homeRank, now time.Time) []homeWhy {
	var out []homeWhy
	if r.Live {
		out = append(out, homeWhy{Key: "live", Text: "An agent waits on this now", Tone: "wait",
			Title: "The agent that asks is live, and goes no further until you decide"})
	}
	if !r.Ends.IsZero() {
		at := r.Ends
		out = append(out, homeWhy{Key: "ends", Text: "Ends in", Ends: &at, Tone: "wait",
			Title: "The request ends by itself then, and whoever asked must ask again"})
	}
	if r.Frees > 0 {
		out = append(out, homeWhyFrees(it, r.Frees))
	}
	if !r.PlanMoved.IsZero() && now.Sub(r.PlanMoved) <= homeFreshWithin {
		at := r.PlanMoved
		out = append(out, homeWhy{Key: "moved", Text: "Its plan moved " + agoPhraseAt(at, now), At: &at,
			Title: "A step of its plan changed lately, so the work around it is under way"})
	}
	if !it.Since.IsZero() {
		at, age := it.Since, "Waiting "+agoAt(it.Since, now)
		if now.Sub(at) < time.Minute {
			age = "Asked just now"
		}
		out = append(out, homeWhy{Key: "age", Text: age, At: &at})
	}
	return out
}

// homeWhyFrees says what waits behind an item. A gate that holds tasks
// frees them; a step that only waits on its own gate can start once it is
// answered, and what waits behind it goes on when the step is done, so it
// frees nothing yet and does not say so.
func homeWhyFrees(it needs.Item, behind int) homeWhy {
	title := plural(behind, "unfinished task waits", "unfinished tasks wait") + " behind this one, through the whole chain"
	if it.Kind == needs.Gates && it.Value("holds_count") == "" {
		return homeWhy{Key: "behind", Text: plural(behind, "task", "tasks") + " behind it", Tone: "good",
			Title: title + ": they follow when it is done"}
	}
	return homeWhy{Key: "frees", Text: "Frees " + plural(behind, "task", "tasks"), Tone: "good", Title: title}
}

// homePeek is a card named under the open one.
type homePeek struct {
	ID, Dom, Href string
	// N is its place in the deck, from 2.
	N                  int
	Icon, Label, Title string
	// Where is its project and plan, Why its strongest reason.
	Where string
	Why   homeWhy
	Since time.Time
	// Ask is what it asks, as its card shows it, with its label: what stands
	// in for the card while the whole of it is on its way (inbox.js). Fit is
	// the size its card sets that in.
	Ask, AskLabel, Fit string
}

// homeDeck is the deck as the page draws it.
type homeDeck struct {
	// Count is how many things need the owner: the head's number, and the
	// sidebar's. Cards is how many the deck holds, which adds the waiting
	// things no badge counts.
	Count, Cards int
	// Top is the open card, nil when nothing waits.
	Top *homePane
	// Peeks are the next few, More how many follow them.
	Peeks []homePeek
	More  int
	// Now, Current and Older part the cards: what an agent waits on right
	// now or ends by itself, what else was touched within two weeks, and the
	// rest.
	Now, Current, Older int
	// OldestHref is the queue open on the card that waits longest of the older
	// ones, "" with none.
	OldestHref string
	// Later is how many are set aside, LaterIDs their ids as the address
	// carries them, and Back the address that brings them back.
	Later    int
	LaterIDs string
	Back     string
	// Picked says the open card is one the owner chose, and TopHref is the
	// deck in its own order.
	Picked  bool
	TopHref string
	// Order is the ids drawn, in order: the open card, then the peeks.
	Order string
	// All is the queue with the deck's own first card open in it: whoever asks
	// for everything lands on something to decide, not on the briefing.
	All string
}

// homeDeckOf builds the deck from the ranked cards and the open item's pane.
func homeDeckOf(q homeRead, deck []homeRanked, alive []string, pick string, count int) homeDeck {
	d := homeDeck{Count: count, Cards: len(deck), Later: len(alive), LaterIDs: strings.Join(alive, ","), All: homeItemsPath,
		TopHref: homeDeckHref(alive, "")}
	if len(alive) > 0 {
		d.Back = homePath
	}
	var oldest time.Time
	for _, c := range deck {
		switch {
		case c.rank.Live:
			d.Now++
		case c.rank.Tier < homeTierOlder:
			d.Current++
		default:
			d.Older++
			if d.OldestHref == "" || c.item.Since.Before(oldest) {
				oldest, d.OldestHref = c.item.Since, homeItemHref(c.item.ID)
			}
		}
	}
	if len(deck) == 0 {
		return d
	}
	var order []string
	top := deck[0]
	d.All = homeItemHref(top.item.ID)
	if q.open && q.one.ID == top.item.ID {
		p := homePaneOf(q)
		p.Deck = true
		p.Picked = pick != "" && pick == top.item.ID
		d.Picked = p.Picked
		p.Whys = homeWhys(top.item, top.rank, q.now)
		homeDeckAsk(p, top.item)
		homeDeckFold(p, top.item)
		ask := p.Row.Title
		if q := p.Question; q != nil {
			if text, cut := homeCutWords(q.Text, homeAskMax); cut {
				q.Text, q.Cut = text, true
			}
			ask = q.Text
		}
		p.Mid, p.Long, p.Longer = len(ask) > homeAskMid, len(ask) > homeAskLong, len(ask) > homeAskLonger
		p.Frees = top.rank.Frees
		homeDeckDecisions(p, alive, len(deck) > 1)
		d.Top = p
		order = append(order, top.item.ID)
	}
	rest := deck[1:]
	for i, c := range rest[:few(homePeeksShown, len(rest))] {
		k := homeKinds[c.item.Kind]
		peek := homePeek{ID: c.item.ID, Dom: "hd-" + strings.TrimPrefix(homeDom(c.item.ID), "hq-"), N: i + 2,
			Href: homeDeckHref(alive, c.item.ID), Icon: k.Icon, Label: homeLabel(c.item), Title: homeTitle(c.item),
			Where: homeWhere(c.item), Since: c.item.Since}
		if whys := homeWhys(c.item, c.rank, q.now); len(whys) > 0 {
			peek.Why = whys[0]
		}
		peek.Ask, peek.AskLabel, peek.Fit = homePeekAsk(c.item)
		d.Peeks = append(d.Peeks, peek)
		order = append(order, c.item.ID)
	}
	d.More = len(rest) - len(d.Peeks)
	d.Order = strings.Join(order, " ")
	return d
}

// homeWhere is where an item is, in words: its project and its plan.
func homeWhere(it needs.Item) string {
	var parts []string
	if it.Project != "" {
		parts = append(parts, it.Project)
	}
	if plan := it.Value("plan"); plan != "" && it.Kind != needs.Plans {
		parts = append(parts, "plan:"+plan)
	}
	return strings.Join(parts, " · ")
}

// homeDeckDecisions makes the open card's decisions the deck's: each form
// carries homeDeckField, so its landing is the deck with the same items set
// aside, and the card offers Not now while another card follows it.
func homeDeckDecisions(p *homePane, alive []string, more bool) {
	later := strings.Join(alive, ",")
	for i := range p.Decisions {
		d := &p.Decisions[i]
		if d.Post == "" {
			continue
		}
		fields := make([]needField, 0, len(d.Fields)+1)
		for _, f := range d.Fields {
			if f.Name == homeNextField {
				f.Value = "" // the deck names what follows, not the row below
			}
			fields = append(fields, f)
		}
		d.Fields = append(fields, needField{homeDeckField, later})
	}
	if more {
		p.Later = homeDeckHref(append(slices.Clone(alive), p.Row.ID), "")
	}
}

// homeDeckLanding is where a decision posted from the deck lands: the deck
// again with the same items set aside and the handler's notice, or, after an
// error, with the item itself on top as it stands now. freed is the tasks
// that waited behind the item when it was decided, said after the notice.
func homeDeckLanding(loc, item, later string, freed int) string {
	q := url.Values{}
	if aside := homeLaterOf(later); len(aside) > 0 {
		q.Set(homeLaterParam, strings.Join(aside, ","))
	}
	if u, err := url.Parse(loc); err == nil {
		from := u.Query()
		if e := from.Get("error"); e != "" {
			q.Set(homeCardParam, item)
			q.Set("error", e)
			return homePath + "?" + q.Encode()
		}
		if n := from.Get("notice"); n != "" {
			if freed > 0 {
				n += " " + homeFreedWords(freed)
			}
			q.Set("notice", n)
		}
	}
	if len(q) == 0 {
		return homePath
	}
	return homePath + "?" + q.Encode()
}

// homeFreedWords says what waited behind a decided item.
func homeFreedWords(n int) string {
	if n == 1 {
		return "1 task waited behind it."
	}
	return strconv.Itoa(n) + " tasks waited behind it."
}

// homeFreed counts the unfinished tasks behind an item's task, for the
// landing's words; 0 for a kind with none, or when the read fails.
func (s *Service) homeFreed(r *http.Request, it needs.Item) int {
	if !homeTaskKinds[it.Kind] {
		return 0
	}
	behind, err := s.waitingBehind(r.Context(), []string{it.Thing})
	if err != nil {
		s.logger.Warn("console: home: what waited behind", "error", err)
		return 0
	}
	return len(behind[it.Thing])
}

// The labels the open card reads its ask from (homeFactLabels, homeKindParts).
const (
	homeGateAsk = "What must happen"
	// homeQuestionLabel heads a question in the asker's own words.
	homeQuestionLabel = "The agent asks"
	homeGateWho       = "Waits on"
	homeHeldFold      = "The file, and how it was written"
	// homeReleasing heads what a release does, where the write has no words
	// of its own.
	homeReleasing = "What releasing does"
	// homeLeadMax is the longest text the card sets as a paragraph. A longer
	// one is shown whole too, in a box that scrolls.
	homeLeadMax = 320
	// homeBoxHolds and homeBoxLines are about what that box shows at once.
	homeBoxHolds = 800
	homeBoxLines = 13
)

// homePeekAsk is what a card named under the open one asks, for the kinds
// whose own words are read already: its label, the text as the card cuts it,
// and the size it is set in. "" where the card's ask is made from its page's
// read: the title stands in for it alone.
func homePeekAsk(it needs.Item) (ask, label, fit string) {
	if it.Question != nil {
		ask, label = it.Question.Value, homeQuestionLabel
	} else if it.Kind == needs.Gates {
		ask, label = it.Value("what"), homeGateAsk
	}
	if ask == "" {
		return "", "", ""
	}
	ask, _ = homeCutWords(ask, homeAskMax)
	switch {
	case len(ask) > homeAskLonger:
		fit = "is-longer"
	case len(ask) > homeAskLong:
		fit = "is-long"
	case len(ask) > homeAskMid:
		fit = "is-mid"
	}
	return ask, label, fit
}

// homeDeckAsk gives the open card its ask where the item has no question of
// its own, so the first thing under the title is what is asked or the one
// sentence that decides it, never a table of fields: a gate's what must
// happen; a held write's description, or what releasing it does; and for the
// other kinds the console's own sentence of what the decision does. The
// queue's pane keeps every fact in the open.
func homeDeckAsk(p *homePane, it needs.Item) {
	for i := range p.Lists {
		// A long list folds, but never one that says what an approval lets
		// through.
		p.Lists[i].Deck = !homeShownWhole[it.Kind]
		if p.Lists[i].Diff {
			p.Lists[i].Label = homeScrolls(p.Lists[i].Label, strings.Join(p.Lists[i].Items, "\n"))
		}
	}
	for i := range p.Words {
		if p.Words[i].Block {
			p.Words[i].Label = homeScrolls(p.Words[i].Label, p.Words[i].Text)
		}
	}
	if it.Kind == needs.Gates {
		// Every card waits on the owner: the card says who only when it is
		// somebody else's name for them.
		p.Facts = slices.DeleteFunc(slices.Clone(p.Facts), func(f homeFact) bool { return f.Label == homeGateWho && f.Value == "owner" })
	}
	if p.Question != nil {
		return
	}
	ask := func(label, text string) { p.Question = &homeWords{Label: label, Text: text} }
	switch it.Kind {
	case needs.Gates:
		for i, f := range p.Facts {
			if f.Label == homeGateAsk && f.Value != "" {
				ask(f.Label, f.Value)
				p.Facts = slices.Delete(p.Facts, i, i+1)
				return
			}
		}
	case needs.Held:
		homeHeldCard(p, map[string]string{"name": p.Row.Title, "kind": it.Value("memory_kind"), "project": it.Project})
	case needs.Locks:
		ask("What approving does", "An agent declared this lock. Approved, it becomes an active lock, which agents may then hold.")
	case needs.Plans:
		ask("What approving does", "Approved, the plan's tracking task is created and agents may start on it.")
	case needs.Proposed:
		ask("What approving does", "An agent proposed this task. Approved, it becomes ready and claimable.")
	case needs.Lapsed:
		ask("What releasing does", "Its holder's lease ran out. Released, the task reopens for any agent to claim.")
	case needs.Unclaimed:
		ask("What releasing does", "It is in progress, but no agent holds it. Released, it reopens for any agent to claim.")
	case needs.Access:
		for i, w := range p.Words {
			if !w.Block && w.Text != "" {
				p.Question = &homeWords{Label: w.Label, Text: w.Text, Cut: w.Cut, Altered: w.Altered}
				p.Words = slices.Delete(slices.Clone(p.Words), i, i+1)
				return
			}
		}
		ask("What approving does", "The agent may read and write this project for the time it asked for.")
	case needs.Conversation:
		ask("What approving does", "The two sessions may exchange messages across the projects, and nothing else of them.")
	case needs.Warrants:
		ask("What signing does", "Signed, the warrant lets its executor do exactly what it names, and nothing else. Nothing runs without your signature.")
	case needs.Device:
		ask("What approving does", "The device is paired with this server and reaches it with a key of its own.")
	}
}

// homeShownWhole is the kinds whose affirming decision lets something
// through that somebody else wrote. The card shows all of it above the
// button, or the button leads to the page that does (homeDecision.readFirst):
// nothing is approved that the card cut or folded away.
var homeShownWhole = map[string]bool{needs.Held: true, needs.Locks: true, needs.Plans: true, needs.Proposed: true}

// homeHeldCard lays a held write out on the open card. In the open is
// everything a release lets through: what it does, why it is held, and the
// write itself, as its description, the rest of its header and its text; an
// update's changes against the file stand in for those. Behind the fold is
// the same file again, in its raw form, with the fields of the call that
// wrote it. said is the header's values the card already says elsewhere.
func homeHeldCard(p *homePane, said map[string]string) {
	p.Fold = homeHeldFold
	p.Rest = homeFolded{Facts: p.Facts, Words: p.Words}
	p.Facts, p.Words = nil, nil
	releasing := func() { p.Question, p.Does = &homeWords{Label: homeReleasing, Text: p.Does}, "" }
	if len(p.Rest.Words) == 0 {
		releasing() // a delete, or a proposal's apply
		p.Fold = homeFoldMore
		return
	}
	w := p.Rest.Words[0]
	if w.Cut {
		// Only part of it is here, and the button leads to the page.
		p.Words, p.Rest.Words = p.Rest.Words, nil
	}
	changes := slices.ContainsFunc(p.Lists, func(l homeList) bool { return l.Diff })
	says, header, body := homeHeldLead(w.Text, said)
	switch {
	case says == "" && len(body) <= homeAskMax:
		says, body = body, ""
	case len(says) > homeAskMax:
		// Too long to be the ask: the file is in the open as it is.
		says, header, body = "", "", ""
		if !changes && !w.Cut {
			p.Words, p.Rest.Words = p.Rest.Words, nil
		}
	}
	if says == "" {
		releasing()
	} else {
		p.Question = &homeWords{Label: "The write says", Text: says, Altered: w.Altered}
	}
	if changes || w.Cut {
		return
	}
	if header != "" {
		p.Words = append(p.Words, homeWords{Label: "Also in its header", Text: header, Block: true})
	}
	switch {
	case len(body) > homeLeadMax:
		p.Words = append(p.Words, homeWords{Label: homeScrolls("Its text", body), Text: body, Block: true})
	case body != "":
		p.Lead = &homeWords{Text: body}
	}
}

// homeCutWords cuts text to at most limit bytes, between two words where it
// can, and reports whether it cut. What is left ends in an ellipsis, so a
// cut is never read as the end.
func homeCutWords(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	cut := strings.ToValidUTF8(text[:limit], "")
	if at := strings.LastIndexAny(cut, " \n\t"); at > limit/2 {
		cut = cut[:at]
	}
	return strings.TrimRight(cut, " \n\t,;:") + "…", true
}

// homeDeckFirst names, for the kinds whose first facts are not the ones a
// decision turns on, the facts the open card shows ahead of its fold, by
// their labels (homeFactLabels).
var homeDeckFirst = map[string][]string{
	needs.Lapsed:    {"The lease ran out", "The holder's session is", "The holder was last seen"},
	needs.Unclaimed: {"The task last moved", "Created"},
}

// homeDeckFold keeps the open card to what decides it. Under the ask it
// shows one block, whole: the first few facts, else the first list, else the
// first text. Whatever else the item has stands behind one fold
// (homePane.Rest), a press away and never cut: the card stays a size the
// decision under it can be reached at. What an approval lets through is never
// behind it (homeShownWhole): a lock's declaration and a proposed task are in
// the open whole, and a plan's fold is open from the start.
func homeDeckFold(p *homePane, it needs.Item) {
	if it.Kind == needs.Held { // homeHeldCard
		if !p.Rest.Any() {
			p.Fold = ""
		}
		return
	}
	if it.Kind == needs.Locks || it.Kind == needs.Proposed {
		return // short, and all of it is what an approval lets through
	}
	p.FoldOpen = homeShownWhole[it.Kind]
	switch {
	case len(p.Facts) > 0:
		first, rest := homeFactsFirst(p.Facts, homeDeckFirst[it.Kind])
		p.Rest = homeFolded{Facts: rest, Reported: p.Reported, Lists: p.Lists, Words: p.Words}
		p.Facts, p.Reported, p.Lists, p.Words = first, nil, nil, nil
	case len(p.Lists) > 0:
		p.Rest = homeFolded{Reported: p.Reported, Lists: p.Lists[1:], Words: p.Words}
		p.Reported, p.Lists, p.Words = nil, p.Lists[:1], nil
	case len(p.Words) > 0:
		p.Rest = homeFolded{Reported: p.Reported, Words: p.Words[1:]}
		p.Reported, p.Words = nil, p.Words[:1]
	default:
		p.Rest = homeFolded{Reported: p.Reported}
		p.Reported = nil
	}
	if p.Rest.Any() {
		p.Fold = homeFoldMore
	}
}

// homeFactsFirst parts facts into the ones the card shows and the rest:
// the ones lead names, in its order, else the first homeFactsShown.
func homeFactsFirst(facts []homeFact, lead []string) (first, rest []homeFact) {
	if len(lead) == 0 {
		n := min(homeFactsShown, len(facts))
		return facts[:n], facts[n:]
	}
	taken := map[int]bool{}
	for _, label := range lead {
		for i, f := range facts {
			if f.Label == label && !taken[i] && len(first) < homeFactsShown {
				first, taken[i] = append(first, f), true
			}
		}
	}
	for i, f := range facts {
		if !taken[i] {
			rest = append(rest, f)
		}
	}
	if len(first) == 0 {
		return homeFactsFirst(facts, nil)
	}
	return first, rest
}

// homeHeldLead parts the file a held write would land: the value of its
// description line, the header lines the card says nowhere else, and the text
// under the header. The header is the lines between a first line "---" and
// the next such line (the Held screen's rule, heldLeadOf); a text without one
// is body throughout. A line is left out of header only when the card loses
// nothing by it: it is empty, a stamp the server writes, or a value the card
// says already (said, homeSaidOf). Every other line, and any second line of one name, is
// in header, so nothing in the file goes unshown.
func homeHeldLead(text string, said map[string]string) (says, header, body string) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	at := 0
	if lines[0] == "---" {
		at = slices.Index(lines[1:], "---") + 2 // 1 when nothing closes it
		if at == 1 {
			at = 0
		}
	}
	var rest []string
	seen := map[string]bool{}
	for i := 1; i < at-1; i++ {
		name, value, pair := strings.Cut(lines[i], ":")
		// A line that opens a block, or goes on under one, is never dropped.
		block := !pair || homeUnder(lines[i]) || i+1 < at-1 && homeUnder(lines[i+1])
		again := seen[name]
		seen[name] = true
		value = homeUnquoted(strings.TrimSpace(value))
		switch {
		case again || block:
		case name == "description" && value != "":
			says = value
			continue
		case homeSaidOf(said, name, value):
			continue
		case homeHeldStamps[name] && !strings.Contains(value, " "):
			continue
		}
		rest = append(rest, lines[i])
	}
	return says, strings.Join(rest, "\n"), strings.TrimSpace(strings.Join(lines[at:], "\n"))
}

// homeSaidOf says the card loses nothing by leaving a header's line out: its
// value is the one the card says under that name, empty or not, or the card
// says nothing under it and neither does the line.
func homeSaidOf(said map[string]string, name, value string) bool {
	if says, ok := said[name]; ok {
		return says == value
	}
	return value == "" || value == "null" || value == "[]"
}

// homeUnder says a header's line goes on under the one before it: it is
// indented, or an item of a list.
func homeUnder(line string) bool { return strings.TrimLeft(line, " \t-") != line }

// homeScrolls is a text's label on the card, which says so when the text is
// longer than its box: a scroll bar may not show before it is used.
func homeScrolls(label, text string) string {
	if len(text) > homeBoxHolds || strings.Count(text, "\n") >= homeBoxLines {
		return label + ", longer than this box: scroll to its end"
	}
	return label
}

// homeHeldStamps is the header lines the server writes itself.
var homeHeldStamps = map[string]bool{"id": true, "created": true, "updated": true, "valid_from": true, "source_session": true, "model": true}

// homeUnquoted is a header's value without the quotes YAML wraps it in; the
// fold shows them.
func homeUnquoted(v string) string {
	for _, q := range []string{"'", `"`} {
		if len(v) >= 2 && strings.HasPrefix(v, q) && strings.HasSuffix(v, q) {
			return v[1 : len(v)-1]
		}
	}
	return v
}

// homeLooksID says a name is an id and nothing else: 26 characters of the
// ULID alphabet.
func homeLooksID(name string) bool {
	if len(name) != 26 {
		return false
	}
	for _, r := range name {
		if !(r >= '0' && r <= '9' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}
