package console

// Home: what waits on the owner (plan:console-next I2), as a deck and as a
// queue.
//
// Everything that waits on the owner is an item of the one model
// (internal/needs). Two pages draw the items:
//
//   - Home (homePath, the console's first screen): the deck, one decision at
//     a time in the order that matters now (home_deck.go), with what moved,
//     who works and what can start beside it (home_today.go);
//   - the queue (homeItemsPath), one click from it: every item on the
//     Gardener's frame (a rail and a reader, static/library.js), in lanes,
//     each decided where it is read.
//
// The queue's lanes:
//
//   - Waiting on you: what an agent or a plan waits on the owner for, a board
//     conversation and a device pairing among them.
//   - Loose ends: claims that lapsed and work in progress nobody holds.
//   - Waiting on others: the gates on someone else, one line, never counted.
//   - Housekeeping: the owner's upkeep, one line per group, never counted
//     (the lines of needs.go).
//
// A long lane is drawn by project, the project with the most first, and each
// project's rows oldest first. The number both pages say is the count every
// other surface says ("12 need you"; ownerneeds.Reader.Count, through the
// blocking items): the first two lanes added up, so it wears neither lane's
// words. Nothing here counts or judges again.
//
// A decision posts to the route its own screen posts to (needPost), with the
// origin check, the follow contract and the proof that route takes; this
// file adds no route that decides anything. A decision whose route takes a
// passkey or an approver key is a link to the item's own page. What Home
// adds to a decision is hidden fields (homeItemField, homeHashField,
// homeNextField, and homeDeckField from the deck), which fromHome reads
// around the route's own handler:
//
//   - the item is read again and its content hash compared with the one the
//     pane was drawn with; when it moved, nothing is decided and the owner
//     lands on the item as it stands now. That compare runs before the write,
//     not in its transaction; the two kinds a route compares inside its own
//     transaction keep doing so (a gate's mark, a proposed task's content
//     hash), and homeBoundInWrite names them;
//   - the handler's own redirect is answered as Home's: the next item after a
//     decision that landed, the item itself after one that did not, with the
//     handler's notice or error carried over. From the deck the landing is
//     the deck again (homeDeckLanding).
//
// On the queue, with no item named, the pane is the owner's briefing
// (inbox_brief.go) and no row is selected: a row opens when it is pressed or
// stepped to, Esc goes back to the briefing, and after the last decision the
// owner is on Home.
//
// Both addresses answer JSON as the queue always did. One item keeps its
// address under the queue's. The parts around them are home_frame.go's.

import (
	"cmp"
	"context"
	_ "embed" // the screen's stylesheet and script
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

//go:embed static/inbox.js
var inboxJS []byte

const (
	// homePath is where Home lives, the console's first address; the queue is
	// at homeItemsPath, and one item at homeItemsPath + "/" + its id
	// (homeItemHref).
	homePath      = "/console/"
	homeItemsPath = "/console/inbox"
	// homeScreenID is the screen's id in the registry.
	homeScreenID = "home"
	// homeTendPrefix leads the id of a Housekeeping line: its kind follows.
	// Such a line is a group of the console's own (needs.go), no item of the
	// model.
	homeTendPrefix = "tend:"
	// looseClaimField marks a release of a claim shown as loose (taskRelease).
	looseClaimField = "loose"
	// The fields a decision posted from Home carries (fromHome).
	homeItemField = "home_item"
	homeHashField = "home_hash"
	homeNextField = "home_next"
	// homeRecentShown is how many decisions Recently decided lists, and
	// homeRecentScan how many events it reads to find them.
	homeRecentShown = 10
	homeRecentScan  = 300
	// homeGroupOver is the rows a lane lists flat: a longer one is drawn by
	// project.
	homeGroupOver = 8
)

func init() {
	// Home draws every queue, so every event may change it. The entry sits
	// here, beside the screen, so screen_events.go takes no line of it.
	screenEvents[homeScreenID] = everyEvent
}

// The lanes.
const (
	homeLaneWaiting = "waiting"
	homeLaneLoose   = "loose"
	homeLaneOthers  = "others"
	homeLaneTend    = "tend"
)

// homeKind is how a kind of item is named and drawn.
type homeKind struct {
	Label string // the row's chip and the pane's eyebrow
	Icon  string
	Lane  string
}

// homeKinds is every kind of the model Home draws as a row of its own. The
// two review items (needs.Mishaps, needs.Proposals) are Housekeeping lines,
// drawn from the console's own builders with the rest of that lane.
var homeKinds = map[string]homeKind{
	needs.Access:       {"Access request", "lock", homeLaneWaiting},
	needs.Held:         {"Held write", "pause", homeLaneWaiting},
	needs.Locks:        {"Lock declaration", "git-branch", homeLaneWaiting},
	needs.Gates:        {"Gate", "flag", homeLaneWaiting},
	needs.Proposed:     {"Proposed task", "list-checks", homeLaneWaiting},
	needs.Warrants:     {"Warrant", "shield-check", homeLaneWaiting},
	needs.Plans:        {"Plan to approve", "map", homeLaneWaiting},
	needs.Conversation: {"Board conversation", "message-square", homeLaneWaiting},
	needs.Device:       {"Device pairing", "key-round", homeLaneWaiting},
	needs.Lapsed:       {"Claim lapsed", "timer", homeLaneLoose},
	needs.Unclaimed:    {"In progress, no claim", "timer", homeLaneLoose},
}

// homeBoundInWrite is the kinds whose route compares what the owner read
// with what is stored inside the write's own transaction: a gate's clearing
// names its mark (store.TaskGateClear.Mark), and a proposed task's approval
// names its content hash. Every other kind's hash is compared by fromHome
// before the route's handler runs, and a change between that read and the
// write is settled by the route's own rules (a held write that is no longer
// pending, a claim that left in progress, a declaration already active).
var homeBoundInWrite = map[string]bool{needs.Gates: true, needs.Proposed: true}

// homeRow is one line of the rail.
type homeRow struct {
	// ID is the item's id (needs.Item.ID), or a Housekeeping line's.
	ID string
	// Dom is the row element's id: stable, so a live refresh keeps the row
	// and its focus.
	Dom  string
	Href string
	Kind string
	// Label is the kind as words, Icon its glyph.
	Label, Icon string
	Title, Sub  string
	// Since is when it began to wait; zero for a line that says none.
	Since time.Time
	// Blocking marks a row the head counts.
	Blocking bool
	// Sev is a Housekeeping line's tone ("danger", "warn", "info").
	Sev      string
	Selected bool
	// Group is the project a long lane draws the row under, and In the row's
	// second line there, which does not say the project again.
	Group string `json:"-"`
	In    string `json:"-"`
}

// homeLane is one lane of the rail.
type homeLane struct {
	Key, Label, Gloss string
	// Counted says the head counts the lane's rows.
	Counted bool
	Rows    []homeRow
	// Groups is Rows by project, in the same order, for a lane longer than
	// homeGroupOver; nil for a lane that is drawn flat.
	Groups []homeGroup `json:"-"`
}

// homeGroup is one project's rows of a long lane.
type homeGroup struct {
	Dom, Label string
	Rows       []homeRow
}

// homeFact is one line of evidence as the pane draws it.
type homeFact struct {
	Label, Value string
	At           *time.Time
	Href         string
	// Peek opens Href in the reading panel.
	Peek bool
	// Live marks a fact read when the pane was drawn, which the content hash
	// does not cover.
	Live bool
	Mono bool
	// Ends marks At as an end still to come, drawn as the time left.
	Ends bool
	// Reported marks what an agent said of itself (homePane.Reported).
	Reported bool
}

// homeWords is text an agent wrote, shown as the agent's: plain text, which
// the template escapes.
type homeWords struct {
	Label, Text string
	// Cut says there is more than is shown; Altered that hidden characters
	// were dropped from it.
	Cut, Altered bool
	// Block keeps the text's lines (a held write, a plan's body).
	Block bool
}

// homeList is a list fact: the tasks a gate holds, a plan's steps.
type homeList struct {
	Label string
	Items []string
	More  int
	Live  bool
	// Diff draws the items as diff lines, led by "+", "-" or a space.
	Diff bool
	Cut  bool
	// Deck says the list is on Home's open card, where a long one folds.
	Deck bool
}

// homeDecision is one thing the owner can decide from the pane: a form to
// the route that settles it, or a link to the page its proof is given on.
type homeDecision struct {
	Name  string
	Label string
	Icon  string
	// Key is the decision's key: "a" the affirmative, "x" the refusal.
	Key string
	// Post is the route the form posts to; empty for a ceremony.
	Post   string
	Fields []needField
	// Answer is a gate's answer field, posted as the gate's note.
	Answer *needAnswer
	// Confirm arms the button first (data-confirm). EmptyConfirm is what a
	// gate asks before it clears with no answer; inbox.js keeps the button's
	// data-confirm to it while the field is empty.
	Confirm, ConfirmLabel string
	EmptyConfirm          string
	Title                 string
	Primary, Danger       bool
	// Destroys says the decision deletes what it is made on, for good: its
	// question before it acts is the one drawn in the color of what breaks.
	Destroys bool
	// Href is a ceremony's page, Proof what it takes there, in words.
	Href  string
	Proof string
}

// homePane is the open item: its evidence and, under it, its decisions.
type homePane struct {
	Row homeRow
	// Gone says the address names something that no longer waits: decided
	// here, elsewhere, or withdrawn. The pane says so and offers the next
	// item; it never opens another item by itself.
	Gone bool
	// Home is the queue's address, the way back to the briefing.
	Home string
	// Asked is who asks, as a session is named everywhere (homeAsker), and
	// AskedHref the asker's session. Waited is how long it has waited, in
	// words ("waiting 3mo").
	Asked, AskedHref string
	// AskedFace is the asker's face (agent_face.go), where it is linked.
	AskedFace     *bdFace
	Waited        string
	Project, Plan string
	PlanHref      string
	// Question is what the agent asks the owner, in the agent's words.
	Question *homeWords
	// Warnings are what the owner should weigh first, one sentence each.
	Warnings []string
	// What names the thing a held write acts on ("constraint memory"), and
	// Does says what releasing it does. Neither is ever behind a fold.
	What, Does string
	Facts      []homeFact
	// Reported are the facts of an access request that are the agent's own
	// word (approval.SelfReportedNote): the daemon cannot check them.
	Reported []homeFact
	Words    []homeWords
	Lists    []homeList
	// Screen is the item's own page, Linked whether this level offers it.
	Screen, ScreenLabel string
	Linked              bool
	Decisions           []homeDecision
	// Final says, before any key is pressed, that no route takes the
	// decision back.
	Final string
	// Next is the item that opens after a decision, "" for the queue's end,
	// where the briefing is what is left.
	Next, NextHref string
	Hash           string
	// Tend is the pane of a line nothing counts: its sentence and the screen
	// that answers it. Note says who it is left to.
	Tend bool
	Note string
	// Deck says the pane is the deck's open card (home_deck.go): Whys is why
	// it stands first, Picked that the owner chose it, and Later the address
	// that sets it aside, "" when no other card follows.
	// Mid, Long and Longer say how long what the card asks is, which sets
	// its type (homeAskMid, homeAskLong, homeAskLonger).
	Deck, Picked, Mid, Long, Longer bool `json:"-"`
	// Frees is the unfinished tasks behind the open card, which this
	// sitting's tally adds up in the browser (inbox.js).
	Frees int `json:"-"`
	// Lead is what the item says under its ask (a held write's body). Fold
	// names the one fold of the open card, "" for none, and Rest is what
	// stands behind it (homeDeckFold): the card shows what decides it, whole,
	// and the rest is one press away.
	// FoldOpen opens it from the start, where a decision under it approves
	// what it holds.
	Lead     *homeWords `json:"-"`
	Fold     string     `json:"-"`
	FoldOpen bool       `json:"-"`
	Rest     homeFolded `json:"-"`
	Whys     []homeWhy  `json:"-"`
	Later    string     `json:"-"`
}

// homeFolded is the evidence the open card keeps behind its fold.
type homeFolded struct {
	Facts, Reported []homeFact
	Lists           []homeList
	Words           []homeWords
}

// Any says the fold holds something.
func (r homeFolded) Any() bool {
	return len(r.Facts)+len(r.Reported)+len(r.Lists)+len(r.Words) > 0
}

// homeDecided is one line of Recently decided, from the event log.
type homeDecided struct {
	ID, What, Title string
	Href            string
	Peek            bool
	By              string
	At              time.Time
	// Final says why there is no Undo: no route takes this kind back.
	Final string
}

// homeData is the page.
type homeData struct {
	// Count is how many things need the owner: the blocking rows of the first
	// two lanes, which is the number on Home's row in the sidebar.
	Count    int
	CountTip string
	Lanes    []homeLane
	// Order is the ids of the rows the server draws, in order: inbox.js
	// reads it to say what arrived or went while the rail is held.
	Order string
	// Selected is the item the address names; Brief is the pane when it
	// names none. One of the two is set, unless Empty is.
	Selected *homePane
	Brief    *homeBrief
	// Home is the console's first address.
	Home   string
	Recent []homeDecided
	// Empty is the page's state while nothing at all is recorded and no row
	// is drawn.
	Empty *emptyState
	// Frame is what the page draws around its parts (home_frame.go), and
	// PathOnly that the page is the getting-started path alone, with the empty
	// queue as one quiet line under it (homeOnlyThePath).
	Frame    homeFrame `json:"-"`
	PathOnly bool      `json:"-"`
	// Today is Home's page (home_today.go); nil on the queue, whose address
	// Queue is.
	Today *homeToday `json:"-"`
	Queue string     `json:"-"`
}

// homeRest is Home before anything is recorded: nothing waits, and there is
// nothing to tell. While the getting-started path is open the path says how the
// page fills, and this is not drawn (homeOnlyThePath).
func homeRest() *emptyState {
	return &emptyState{ID: "home", Icon: "inbox", What: "Nothing waits on you.",
		How: "When an agent or a plan needs you, its question shows here with what your answer frees, and you decide it on this screen. Once agents have worked, this page also shows what moved since you last looked, who works now and what can start."}
}

// homeItemHref is an item's address in the queue, and the queue's own for no
// item.
func homeItemHref(id string) string {
	if id == "" {
		return homeItemsPath
	}
	return homeItemsPath + "/" + url.PathEscape(id)
}

// homeDom is a row's element id.
func homeDom(id string) string {
	return "hq-" + strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return '-'
	}, id)
}

// homeRead is what one request reads of the model.
type homeRead struct {
	// rows is the rail's rows: Waiting, then Loose ends, each in homeOrder;
	// items is the items they are drawn from.
	rows  []homeRow
	items []needs.Item
	// one is the open item, with its detail, when open is set; asker is the
	// face of the session that asks, where the request reads it.
	one   needs.Item
	open  bool
	asker *bdFace
	now   time.Time
	// offer is what this request's level links to.
	offer linkOffer
	// others is the open gates that wait on someone else.
	others []core.Task
}

// homeQueue reads the queues once and builds the rail's rows. want names
// the item to open, "" for none.
func (s *Service) homeQueue(r *http.Request, want string) homeRead {
	return s.homeQueueWith(r, func([]needs.Item) string {
		if strings.HasPrefix(want, homeTendPrefix) {
			return ""
		}
		return want
	})
}

// homeQueueWith is homeQueue for a page that chooses the open item from the
// items themselves (the deck's first card): pick is handed the items the
// page draws and names the one to open, "" for none.
func (s *Service) homeQueueWith(r *http.Request, pick func([]needs.Item) string) homeRead {
	ctx := r.Context()
	now := time.Now().UTC()
	reader := s.needsReaderFor(ctx, now, false)
	reader.Outside = s.needsOutside()
	out := homeRead{now: now, offer: s.linkOfferFor(ctx)}
	if wantsJSON(r) {
		out.offer = s.linkOfferAt(ctx, levelAdvanced)
	}
	fromOwner := needsFromOwner(r)
	drawn := func(it needs.Item) bool {
		_, known := homeKinds[it.Kind]
		// Every Warrants route refuses an agent's process and a paired
		// device, reads included (needsItems' rule).
		return known && (it.Kind != needs.Warrants || fromOwner)
	}
	_, one, ok := reader.ListWith(ctx, s.needsSources(ctx, false), func(res needs.Result) string {
		for _, it := range res.Items {
			if drawn(it) {
				out.items = append(out.items, it)
			}
		}
		out.rows, out.others = homeRows(out.items), res.Others
		return pick(out.items)
	})
	if ok && drawn(one) {
		one.Asker = s.homeAskerNamed(ctx, one.Asker)
		out.one, out.open = one, true
		out.asker = faceIn(s.sessionNamer(ctx)(one.Asker.Session))
	}
	return out
}

// homeRows is the rail's rows for items: the Waiting lane, then
// Loose ends, each with what ends by itself first, then what has waited
// longest. A lane longer than homeGroupOver is by project after what ends by
// itself, the project with the most rows first, and oldest first within it.
// The order moves only when something arrives or goes: an age is no part of
// it beyond the instant the wait began, and an end no more than the instant
// it names.
func homeRows(items []needs.Item) []homeRow {
	var waiting, loose []homeRow
	for _, it := range homeOrder(items) {
		k := homeKinds[it.Kind]
		row := homeRow{
			ID: it.ID, Dom: homeDom(it.ID), Href: homeItemHref(it.ID), Kind: it.Kind, Label: homeLabel(it), Icon: k.Icon,
			Title: homeTitle(it), Sub: homeSub(it, false), Since: it.Since, Blocking: it.Blocks,
			Group: it.Project, In: homeSub(it, true),
		}
		if _, ends := homeEnds(it); ends {
			// It heads its lane whatever its project, so it goes on saying which.
			row.Group, row.In = homeEndsGroup, row.Sub
		}
		if k.Lane == homeLaneLoose {
			loose = append(loose, row)
		} else {
			waiting = append(waiting, row)
		}
	}
	return append(homeLaneOrder(waiting), homeLaneOrder(loose)...)
}

// homeLaneOrder puts one lane's rows, which come in homeOrder, in the order
// the rail draws them. A lane it leaves flat names no group.
func homeLaneOrder(rows []homeRow) []homeRow {
	if len(rows) <= homeGroupOver {
		for i := range rows {
			rows[i].Group, rows[i].In = "", ""
		}
		return rows
	}
	size := map[string]int{}
	for _, r := range rows {
		size[r.Group]++
	}
	slices.SortStableFunc(rows, func(a, b homeRow) int {
		return cmp.Or(cmp.Compare(btoi(b.Group == homeEndsGroup), btoi(a.Group == homeEndsGroup)),
			cmp.Compare(size[b.Group], size[a.Group]), cmp.Compare(a.Group, b.Group))
	})
	return rows
}

// homeGroups is a lane's rows by project, in the order they stand; nil for
// a lane that is drawn flat.
func homeGroups(lane string, rows []homeRow) []homeGroup {
	if len(rows) <= homeGroupOver {
		return nil
	}
	var out []homeGroup
	for _, row := range rows {
		row.Sub = row.In // its project is the head it stands under
		if n := len(out); n > 0 && out[n-1].Label == cmp.Or(row.Group, homeNoProject) {
			out[n-1].Rows = append(out[n-1].Rows, row)
			continue
		}
		label := cmp.Or(row.Group, homeNoProject)
		out = append(out, homeGroup{Dom: "hq-g-" + lane + "-" + strings.TrimPrefix(homeDom(label), "hq-"), Label: label, Rows: []homeRow{row}})
	}
	return out
}

const (
	// homeNoProject heads the rows of a long lane that are in no project.
	homeNoProject = "No project"
	// homeEndsGroup heads the ones that end by themselves (homeEnds). It is no
	// project's name: a slug has no space in it.
	homeEndsGroup = "Ends by itself"
)

// homeEnds is when an item ends by itself, and whether it does: a request
// that expires (needs.Reader's "expires" line). The deck's order asks the
// same of it (homeTierEnds).
func homeEnds(it needs.Item) (time.Time, bool) {
	f, ok := it.Fact("expires")
	if !ok || f.At == nil || f.At.IsZero() {
		return time.Time{}, false
	}
	return *f.At, true
}

// homeOrder is items in Home's order: the Waiting lane, then Loose ends, each
// with what ends by itself first, the next to end on top, and then what has
// waited longest; then the reviews of Housekeeping. A request for access is
// good for minutes, and under questions that are weeks old nobody sees it in
// time. The rail and the paired phone's list (PhoneItems) both read it here;
// the rail alone then puts a long lane by project (homeLaneOrder), since the
// phone draws no project heads.
func homeOrder(items []needs.Item) []needs.Item {
	lane := func(it needs.Item) int {
		switch homeKinds[it.Kind].Lane {
		case homeLaneWaiting:
			return 0
		case homeLaneLoose:
			return 1
		}
		return 2
	}
	out := slices.Clone(items)
	slices.SortStableFunc(out, func(a, b needs.Item) int {
		aEnd, aEnds := homeEnds(a)
		bEnd, bEnds := homeEnds(b)
		return cmp.Or(cmp.Compare(lane(a), lane(b)), cmp.Compare(btoi(bEnds), btoi(aEnds)), aEnd.Compare(bEnd),
			a.Since.Compare(b.Since), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// homeTitle names an item on its row.
func homeTitle(it needs.Item) string {
	switch it.Kind {
	case needs.Access:
		return "Access to " + cmp.Or(it.Project, "the global scope")
	case needs.Conversation:
		return "A conversation into " + cmp.Or(it.Project, "the global scope")
	}
	return cmp.Or(shownTitle(it.Title), "(untitled)")
}

// homeLabel names an item's kind. A held write whose release writes no text
// says so by its name: what it lets through is a delete, or a proposal.
func homeLabel(it needs.Item) string {
	if it.Kind == needs.Held {
		switch it.Value("op") {
		case store.HeldOpDelete:
			return "Held delete"
		case store.HeldOpGardener:
			return "Held gardener apply"
		}
	}
	return homeKinds[it.Kind].Label
}

// homeSub is a row's second line: where the item is. Under its project's
// head (inGroup) it does not say the project again.
func homeSub(it needs.Item, inGroup bool) string {
	var parts []string
	if it.Project != "" && it.Kind != needs.Access && it.Kind != needs.Conversation && !inGroup {
		parts = append(parts, it.Project)
	}
	if plan := it.Value("plan"); plan != "" && it.Kind != needs.Plans {
		parts = append(parts, "plan:"+plan)
	}
	if it.Kind == needs.Gates {
		if n := it.Value("holds_count"); n != "" {
			parts = append(parts, "holds "+n)
		}
	}
	return strings.Join(parts, " · ")
}

// homeTendCards is the lines of the two lanes nothing counts: the gates that
// wait on someone else, then the owner's upkeep.
func (s *Service) homeTendCards(r *http.Request, now time.Time, others []core.Task) []attnCard {
	ctx := r.Context()
	in := needsInput{now: now, staleDays: s.staleDays()}
	if n, err := store.CountPendingProposals(ctx, s.db(ctx)); err != nil {
		s.logger.Warn("console: home: gardener proposals", "error", err)
	} else {
		in.pending = n
	}
	if n, err := store.CountStaleMemories(ctx, s.db(ctx), staleCutoff(now, in.staleDays)); err != nil {
		s.logger.Warn("console: home: stale memories", "error", err)
	} else {
		in.staleUnseen = n
	}
	var out []attnCard
	out = append(out, s.needMishapReview(ctx)...)
	out = append(out, s.needUpdate(now)...)
	out = append(out, s.needBackup(now)...)
	out = append(out, s.needKnowledge(ctx, in)...)
	// One line per group, the danger lines first.
	slices.SortStableFunc(out, func(a, b attnCard) int {
		return cmp.Compare(btoi(b.Sev == "danger"), btoi(a.Sev == "danger"))
	})
	seen := map[string]bool{}
	out = slices.DeleteFunc(out, func(c attnCard) bool {
		dup := seen[c.Kind]
		seen[c.Kind] = true
		return dup
	})
	return append(needOthers(others), out...)
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// homeTendRow is a Housekeeping line as a row.
func homeTendRow(c attnCard) homeRow {
	id := homeTendPrefix + c.Kind
	label := "Housekeeping"
	if c.Kind == needGatesOthers {
		label = "Waiting on others"
	}
	return homeRow{ID: id, Dom: homeDom(id), Href: homeItemHref(id), Kind: c.Kind, Label: label, Icon: c.Icon,
		Title: c.Title, Sub: c.Sub, Sev: c.Sev}
}

// homePageData builds the queue's page for the item want names, or, for "",
// with the briefing. since is the briefing's view, taken before anything else
// was read.
func (s *Service) homePageData(r *http.Request, want string, since *sinceView) homeData {
	q := s.homeQueue(r, want)
	tend := s.homeTendCards(r, q.now, q.others)
	data := homeData{Home: homePath, Queue: homeItemsPath}
	order := s.homeLanes(&data, q, tend, want)
	data.Order = strings.Join(order, " ")
	if data.Count > 0 {
		data.CountTip = homeCountTip
	}
	data.Recent = s.homeRecent(r)
	if want != "" {
		data.Selected = s.homePane(q, tend, want)
		return data
	}
	data.Brief = s.homeBriefing(r, q, since)
	if !wantsJSON(r) {
		data.Brief.Home = homeItemsPath // Caught up lands on the page it was pressed on
	}
	if len(order) == 0 && len(data.Recent) == 0 {
		data.Empty = data.Brief.First // no rail either: the page is this alone
	}
	return data
}

// homeCountTip says what the head's number counts.
const homeCountTip = "Waiting on you and Loose ends added up: the number on Home's row in the sidebar and in the tab's title. Housekeeping is not counted."

// homeLanes fills data's lanes and its count from what one request read, and
// answers the ids of the rows in the order drawn. want names the row that is
// open, "" for none.
func (s *Service) homeLanes(data *homeData, q homeRead, tend []attnCard, want string) []string {
	lanes := []homeLane{
		{Key: homeLaneWaiting, Label: "Waiting on you", Gloss: "an agent or a plan is stopped until you decide", Counted: true},
		{Key: homeLaneLoose, Label: "Loose ends", Gloss: "claims that lapsed, and work in progress nobody holds", Counted: true},
		{Key: homeLaneOthers, Label: "Waiting on others", Gloss: "gates on someone else, with work stopped behind them: never counted"},
		{Key: homeLaneTend, Label: "Housekeeping", Gloss: "upkeep for when there is time: never counted"},
	}
	var order []string
	for _, row := range q.rows {
		lane := &lanes[0]
		if homeKinds[row.Kind].Lane == homeLaneLoose {
			lane = &lanes[1]
		}
		if row.Blocking {
			data.Count++
		}
		row.Selected = row.ID == want || (want != "" && q.open && row.ID == q.one.ID)
		lane.Rows = append(lane.Rows, row)
		order = append(order, row.ID)
	}
	for _, c := range tend {
		row := homeTendRow(c)
		row.Selected = row.ID == want
		lane := &lanes[3]
		if c.Kind == needGatesOthers {
			lane = &lanes[2]
		}
		lane.Rows = append(lane.Rows, row)
		order = append(order, row.ID)
	}
	for i := range lanes[:2] {
		lanes[i].Groups = homeGroups(lanes[i].Key, lanes[i].Rows)
	}
	data.Lanes = lanes
	return order
}

// homePane is the open item's pane: the item the address names, a
// Housekeeping line, or, for an id that names nothing waiting, the pane that
// says so.
func (s *Service) homePane(q homeRead, tend []attnCard, want string) *homePane {
	if strings.HasPrefix(want, homeTendPrefix) {
		for _, c := range tend {
			if homeTendPrefix+c.Kind != want {
				continue
			}
			row := homeTendRow(c)
			row.Selected = true
			note := "No agent waits on this: tend it when there is time."
			if c.Kind == needGatesOthers {
				note = "Not waiting on you. When one is handled, mark it on its task: the work behind it goes on."
			}
			return &homePane{Row: row, Tend: true, Note: note, Screen: c.Href, Linked: q.offer.offers(c.Href),
				ScreenLabel: "Open " + homeScreenName(c.Href)}
		}
		return homeGone(q, want)
	}
	if !q.open {
		return homeGone(q, want)
	}
	return homePaneOf(q)
}

// homeScreenName names the screen a console path belongs to.
func homeScreenName(href string) string {
	u, err := url.Parse(href)
	if err != nil {
		return "its screen"
	}
	if sc, ok := screenForPath(knownScreens(), u.Path); ok {
		return sc.Label
	}
	return "its screen"
}

// homeGone is the pane for an address that names nothing waiting.
func homeGone(q homeRead, want string) *homePane {
	p := &homePane{Gone: true, Home: homeItemsPath, Row: homeRow{ID: want, Dom: homeDom(want), Href: homeItemHref(want), Icon: "check",
		Title: "This no longer waits on you"}}
	if len(q.rows) > 0 {
		p.Next, p.NextHref = q.rows[0].ID, q.rows[0].Href
	}
	return p
}

// homeNextOf is the row that opens after id is decided: the one below it,
// else the one above, "" when it is the only row.
func homeNextOf(rows []homeRow, id string) string {
	at := slices.IndexFunc(rows, func(r homeRow) bool { return r.ID == id })
	switch {
	case at < 0 && len(rows) > 0:
		return rows[0].ID
	case at < 0 || len(rows) == 1:
		return ""
	case at+1 < len(rows):
		return rows[at+1].ID
	}
	return rows[at-1].ID
}

// homeFactLabels names an item's evidence, kind by kind, in the order the
// pane draws it. A fact with no label here is drawn under its own name, so
// nothing the hash covers is left unsaid; the digests, and the facts the
// pane draws apart, are in homeFactsApart.
var homeFactLabels = map[string][][2]string{
	needs.Access: {{"request", "Asks for"}, {"from_project", "From project"}, {"access", "Access asked for"}, {"lease", "For"},
		{"repo", "Repository"}, {"model", "Model"}, {"expires", "Request ends"}},
	needs.Held: {{"op", "Operation"}, {"tool", "Written with"}, {"item_kind", "Lands on a"}, {"name", "Name"},
		{"memory_kind", "Memory kind"}, {"reasons", "Held because"}, {"proposal", "A restricted account's proposal"}},
	needs.Locks: {{"lock", "Lock on"}, {"name", "Repository"}, {"host", "Host"}, {"refs", "Refs"}, {"slots", "Slots"},
		{"aliases", "Also known as"}, {"projects", "Accounts of these projects may hold it"}},
	needs.Gates:    {{"who", "Waits on"}, {"what", "What must happen"}},
	needs.Proposed: {{"depends_on", "After"}, {"filed_for", "Filed for"}, {"filed_via", "Filed through"}},
	needs.Warrants: {{"warrant", "Warrant"}, {"catalog", "Catalog"}, {"action", "Action"}, {"executor", "Executor"},
		{"tier", "Tier"}, {"expires", "Ends"}, {"held", "The requester had read"}, {"target", "Target"}, {"params", "Parameters"},
		{"objects", "Objects"}, {"preconditions", "Preconditions"}, {"scope", "Scope"}, {"attachments", "Attachments"},
		{"issued", "Issued"}, {"principal", "Principal"}},
	needs.Plans: {{"note", "Narrative note"}, {"steps", "Steps"}},
	needs.Lapsed: {{"created", "Created"}, {"lease_expires", "The lease ran out"}, {"holder_status", "The holder's session is"},
		{"holder_seen", "The holder was last seen"}, {"holder_last_event", "Its last event"}, {"last_transition", "The task last moved"}},
	needs.Unclaimed: {{"created", "Created"}, {"last_transition", "The task last moved"}},
	needs.Conversation: {{"requester_home", "The asker's project"}, {"duration", "For"}, {"suggested_name", "Suggested counterpart"},
		{"reach", "Reach"}, {"expires", "Request ends"}},
	needs.Device: {{"device", "Kind"}, {"name", "Name"}, {"fingerprint", "Key fingerprint"}, {"in_place", "A relay approved in place"},
		{"expires", "Pairing ends"}},
}

// homeFactsApart is the facts the pane draws elsewhere (the head, the
// question, a list, a text) or not at all: a digest says nothing to a
// reader, and the hash already carries it.
var homeFactsApart = map[string]bool{
	"sum": true, "content_hash": true, "warrant_hash": true, "nonce": true, "question": true, "project": true, "plan": true,
	"status": true, "claim": true, "holds": true, "holds_count": true, "chain": true, "content": true, "text": true, "diff": true,
	"body": true, "opening": true, "reason": true, "mission": true, "justification": true, "suggested": true,
	"digest": true, "short": true, "pid": true, "uid": true, "session": true, "program": true, "agent": true,
	"item": true, "replaces": true, "moves_to": true, "supersedes": true, "proposal_kind": true, // heldEffect says them
}

// homeAccessLabels names the daemon's own account of an access request
// (needAccessFacts), which the pane draws live. Its warnings are drawn ahead
// of every fact (homePane.Warnings).
var homeAccessLabels = [][2]string{{"access", "Approving opens"}, {"access_choices", "Access offered"}, {"read_write", "Read and write lets it"},
	{"isolation", "The project is"}, {"locked", "Locked"}, {"from", "Asked from"}, {"cwd", "Working directory"},
	{"carry_home", "Carries from"}, {"carry_holds", "Holds content of"}, {"carry_write_to", "May write to"}}

// homeAccessReported is the facts of a request that are the agent's own word.
var homeAccessReported = map[string]bool{"repo": true, "model": true, "cwd": true}

// homeAccessAsks says what an access request asks for, by the kind its item
// names (needs/reader.go: a lock's request, a grant or a move).
var homeAccessAsks = map[string]string{
	"lock":                "the lock opened for this agent and the programs it started",
	store.AccessKindGrant: "a grant into the project",
	store.AccessKindMove:  "to move its conversation into the project, for good",
}

// homeAccessWords is one value of an access request in the words its own page
// uses (access_one.html). A value it does not know is shown as it is.
func homeAccessWords(name, value string) string {
	switch name {
	case "request":
		return cmp.Or(homeAccessAsks[value], value)
	case "access", "access_choices":
		switch value {
		case accessReadWrite, store.GrantAccessWrite:
			return "read and write"
		case store.GrantAccessRead, "read-only":
			return "read-only"
		}
	case "lease":
		return leaseWords(value)
	}
	return value
}

// homePaneOf builds the pane of the open item.
func homePaneOf(q homeRead) *homePane {
	it := q.one
	k := homeKinds[it.Kind]
	row := homeRow{ID: it.ID, Dom: homeDom(it.ID), Href: homeItemHref(it.ID), Kind: it.Kind, Label: homeLabel(it), Icon: k.Icon,
		Title: homeTitle(it), Sub: homeSub(it, false), Since: it.Since, Blocking: it.Blocks, Selected: true}
	p := &homePane{Row: row, Project: it.Project, Plan: it.Value("plan"), Hash: it.Hash}
	if p.Plan != "" {
		p.PlanHref = planHref(it.Project, p.Plan)
	}
	if p.Asked, p.AskedHref = homeAsker(it.Asker); p.AskedHref != "" {
		p.AskedFace = q.asker
	}
	p.Waited = homeWaited(it.Since, q.now)
	// The page of a thing that waits on the owner is offered at every level.
	// Where the level's sidebar has no row for its screen (Repo locks at
	// Basic), the link says which level has.
	p.Screen, p.Linked, p.ScreenLabel = needScreen(it), true, "Open its page"
	if above := aboveLevel(p.Screen, q.offer.lvl); above != "" {
		p.ScreenLabel += " (" + above + ")"
	}
	p.Next = homeNextOf(q.rows, it.ID)
	p.NextHref = homeItemHref(p.Next)

	every := slices.Concat(it.Evidence, it.Detail)
	if it.Question != nil {
		p.Question = &homeWords{Label: homeQuestionLabel, Text: it.Question.Value, Cut: it.Question.Cut, Altered: it.Question.Altered}
	}
	// The evidence by its labels, in the kind's order, then whatever has no
	// label under its own name.
	named := map[string]bool{}
	draw := func(labels [][2]string, facts []needs.Fact) {
		for _, l := range labels {
			named[l[0]] = true
			for _, f := range facts {
				if f.Name == l[0] {
					p.addFact(l[1], f)
				}
			}
		}
	}
	if it.Kind == needs.Access {
		// Two reads name an access: what was asked, and what the daemon says
		// approving opens. Each is drawn under its own label.
		named["warnings"] = true
		draw(homeFactLabels[it.Kind], homeAccessSaid(it.Evidence))
		draw(homeAccessLabels, homeAccessSaid(it.Detail))
		p.Warnings = homeWarnings(it.Detail)
		p.Facts, p.Reported = homeReported(p.Facts)
	} else {
		draw(homeFactLabels[it.Kind], every)
	}
	for _, f := range every {
		if !named[f.Name] && !homeFactsApart[f.Name] {
			p.addFact(strings.ReplaceAll(f.Name, "_", " "), f)
		}
	}
	if it.Kind == needs.Plans {
		// The steps by their status, in the console's own words.
		for i := range p.Lists {
			if p.Lists[i].Label != "Steps" {
				continue
			}
			for j, v := range p.Lists[i].Items {
				st, n, _ := strings.Cut(v, " ")
				p.Lists[i].Items[j] = n + " " + statusWord(st).Text
			}
		}
	}
	homeKindParts(p, it, every)
	p.Decisions, p.Final = homeDecisions(it, p.Next, every)
	return p
}

// addFact draws one fact under label: a list as a list, anything else as a
// line.
func (p *homePane) addFact(label string, f needs.Fact) {
	if len(f.Values) > 0 {
		l := homeList{Label: label, Items: f.Values, Live: f.Live, Cut: f.Cut}
		if f.Name == "reasons" {
			// A screening code in the console's words, as the Held screen says it.
			l.Items = make([]string, len(f.Values))
			for i, code := range f.Values {
				l.Items[i] = cmp.Or(screening.Describe(screening.Code(code)), code)
			}
		}
		p.Lists = append(p.Lists, l)
		return
	}
	if f.Words {
		p.Words = append(p.Words, homeWords{Label: label, Text: f.Value, Cut: f.Cut, Altered: f.Altered})
		return
	}
	if f.Value == "" && f.At == nil {
		return
	}
	value := f.Value
	if f.Name == "duration" {
		value = leaseWords(value)
	}
	p.Facts = append(p.Facts, homeFact{Label: label, Value: value, At: f.At, Live: f.Live, Ends: f.Name == "expires",
		Reported: homeAccessReported[f.Name] && p.Row.Kind == needs.Access})
}

// homeAccessSaid is an access request's facts with their values in words.
func homeAccessSaid(facts []needs.Fact) []needs.Fact {
	out := slices.Clone(facts)
	for i, f := range out {
		if f.Value != "" {
			out[i].Value = homeAccessWords(f.Name, f.Value)
		}
		if f.Name == "access_choices" {
			out[i].Values = slices.Clone(f.Values)
			for j, v := range f.Values {
				out[i].Values[j] = homeAccessWords(f.Name, v)
			}
		}
	}
	return out
}

// homeWarnings is a request's warnings as its page says them: the text, a
// sentence each, without the code a client reads.
func homeWarnings(detail []needs.Fact) []string {
	var out []string
	for _, f := range detail {
		if f.Name != "warnings" {
			continue
		}
		for _, v := range f.Values {
			_, text, ok := strings.Cut(v, ": ")
			if !ok {
				text = v
			}
			out = append(out, axSentence(text))
		}
	}
	return out
}

// homeReported parts what the daemon knows of a request from what the agent
// said of itself.
func homeReported(facts []homeFact) (known, reported []homeFact) {
	for _, f := range facts {
		if f.Reported {
			reported = append(reported, f)
		} else {
			known = append(known, f)
		}
	}
	return known, reported
}

// homeAsker says who asks, as a session is named on every other screen
// (agentHandle: "cc/4e28d0aa"), and links the asking session when one is
// named. An id names nobody: a session with no name is not said at all, and
// only its account is, where it has one.
func homeAsker(a needs.Asker) (words, href string) {
	name := homeAskerName(a)
	switch {
	case name != "" && a.Account != "":
		words = name + " (account " + a.Account + ")"
	case name != "":
		words = name
	case a.Account != "":
		words = "account " + a.Account
	}
	if a.Session != "" && name != "" {
		href = "/console/sessions/" + url.PathEscape(a.Session)
	}
	return words, href
}

// homeAskerName is the asking session's handle, "" when it has no name. The
// account its name may carry ahead of it is said beside it, not in it.
func homeAskerName(a needs.Asker) string {
	if a.Name == "" || homeLooksID(a.Name) {
		return ""
	}
	name := a.Name
	if a.Account != "" {
		name = strings.TrimPrefix(name, a.Account+":")
	}
	return agentHandle(name)
}

// homeAskerNamed resolves an asker the model names by a session's id alone
// (a task's creator is recorded so): one read of that session's name through
// the request's handle, for the open item only. A session the handle does
// not show stays unnamed.
func (s *Service) homeAskerNamed(ctx context.Context, a needs.Asker) needs.Asker {
	if a.Session != "" || !homeLooksID(a.Name) {
		return a
	}
	id := a.Name
	a.Name = ""
	refs, err := store.SessionRefs(ctx, s.db(ctx), []string{id})
	if err != nil {
		s.logger.Warn("console: home: the asking session's name", "error", err)
		return a
	}
	if ref, ok := refs[id]; ok {
		a.Session, a.Name = id, ref.Name
	}
	return a
}

// homeWaited says how long an item has waited, in the words its row's age
// uses: "waiting 3mo", and "asked just now" within its first minute.
func homeWaited(since, now time.Time) string {
	if since.IsZero() {
		return ""
	}
	if now.Sub(since) < time.Minute {
		return "asked just now"
	}
	return "waiting " + agoAt(since, now)
}

// homeKindParts adds what a kind draws apart from its plain facts: the
// requester's words, the lists a decision turns on, and the whole text.
func homeKindParts(p *homePane, it needs.Item, every []needs.Fact) {
	fact := func(name string) (needs.Fact, bool) {
		for _, f := range every {
			if f.Name == name {
				return f, true
			}
		}
		return needs.Fact{}, false
	}
	words := func(name, label string, block bool) {
		if f, ok := fact(name); ok && f.Value != "" {
			p.Words = append(p.Words, homeWords{Label: label, Text: f.Value, Cut: f.Cut, Altered: f.Altered, Block: block})
		}
	}
	switch it.Kind {
	case needs.Access:
		words("reason", "The reason the agent gave", false)
	case needs.Held:
		effect := homeHeldEffect(every)
		p.What, p.Does = effect.Item(), effect.Says()
		if f, ok := fact("text"); ok {
			p.Words = append(p.Words, homeWords{Label: "The write, as it would land", Text: f.Value, Cut: f.Cut, Altered: f.Altered, Block: true})
		} else {
			words("content", "The write, as it would land", false)
		}
		if f, ok := fact("diff"); ok {
			p.Lists = append(p.Lists, homeList{Label: "Against the file as it stands", Items: f.Values, Live: true, Diff: true, Cut: f.Cut})
		}
	case needs.Gates:
		claim := ""
		holder := homeAskerName(it.Asker)
		switch it.Value("claim") {
		case "live":
			claim = "claimed by an agent that waits for this answer"
			if holder != "" {
				claim = "claimed by " + holder + ", who waits for this answer"
			}
		case "lapsed":
			claim = "claim lapsed"
			if holder != "" {
				claim += ", was " + holder
			}
		case "none":
			claim = "in progress with no claim"
		}
		if claim != "" {
			p.Facts = append(p.Facts, homeFact{Label: "The step is", Value: claim})
		}
		// What the answer releases: the tasks the gate holds directly, from
		// the one-item read where it names all of them, and the chain below.
		holds, _ := fact("holds")
		for _, f := range it.Detail {
			if f.Name == "holds" {
				holds = f
			}
		}
		total := 0
		if n, err := strconv.Atoi(it.Value("holds_count")); err == nil {
			total = n
		}
		if len(holds.Values) > 0 {
			p.Lists = append(p.Lists, homeList{Label: "Your answer releases", Items: holds.Values, More: max(total-len(holds.Values), 0)})
		}
		behind := 0
		if f, ok := fact("chain"); ok {
			// The chain names every unfinished task behind the gate, each
			// under its status; the ones listed above are not said twice.
			var below []string
			for _, v := range f.Values {
				st, title, _ := strings.Cut(v, " ")
				if slices.Contains(holds.Values, title) {
					continue
				}
				if core.TaskStatus(st) != core.TaskOpen {
					title += " (" + statusWord(st).Text + ")"
				}
				below = append(below, title)
			}
			if len(below) > 0 {
				label := "And, further down the chain"
				if len(holds.Values) == 0 {
					label = "Then, once it is done" // the step's own gate: nothing waits on the answer itself
				}
				p.Lists = append(p.Lists, homeList{Label: label, Items: below, Live: true})
			}
			behind = len(below)
		}
		if len(holds.Values) == 0 {
			releases := "the task itself: no other task waits on it"
			if behind > 0 {
				releases = "the task itself, and " + plural(behind, "task", "tasks") + " once it is done"
			}
			p.Facts = append(p.Facts, homeFact{Label: "Your answer releases", Value: releases})
		}
	case needs.Proposed:
		if f, ok := fact("text"); ok {
			p.Words = append(p.Words, homeWords{Label: "The task, as proposed", Text: f.Value, Cut: f.Cut, Altered: f.Altered, Block: true})
		} else {
			words("body", "The task, as proposed", false)
		}
	case needs.Warrants:
		words("mission", "The mission, in the requester's words", false)
		words("justification", "The justification, in the requester's words", true)
	case needs.Plans:
		if f, ok := fact("body"); ok {
			p.Words = append(p.Words, homeWords{Label: "The plan", Text: f.Value, Cut: f.Cut, Altered: f.Altered, Block: true})
			if f.Live {
				p.Facts = append(p.Facts, homeFact{Label: "The plan's file", Value: "changed after it was indexed: what is shown is the file as it stands", Live: true})
			}
		} else {
			words("opening", "The plan opens", false)
		}
	case needs.Conversation:
		words("reason", "The reason the agent gave", false)
	}
}

// homeHeldEffect is what releasing a held write does, from the item's facts
// (needs/detail.go, heldEffect).
func homeHeldEffect(every []needs.Fact) heldEffect {
	value := func(name string) string {
		for _, f := range every {
			if f.Name == name {
				return f.Value
			}
		}
		return ""
	}
	return heldEffect{Op: value("op"), ItemKind: value("item_kind"), MemoryKind: value("memory_kind"), Replaces: value("replaces") != "",
		MovesTo: value("moves_to"), Supersedes: value("supersedes"), ProposalKind: value("proposal_kind")}
}

// Says is Note, and for a write that does nothing more than land, that.
func (e heldEffect) Says() string {
	return cmp.Or(e.Note(), "Releasing adds it as a new "+e.Item()+".")
}

// release makes hd the decision that releases the write: its button and its
// question name the operation. cut says the pane cannot show the whole of
// what it lets through; the button then leads to the page that does.
func (e heldEffect) release(hd *homeDecision, page string, cut bool) {
	hd.Icon = "check"
	hd.ConfirmLabel = "Release it"
	switch {
	case e.Op == store.HeldOpDelete:
		hd.Label, hd.Icon, hd.Destroys = "Release the delete", "trash-2", true
		hd.Confirm, hd.ConfirmLabel = "Delete this "+e.Item()+"? It leaves every briefing, and the console cannot bring it back.", "Delete it"
	case e.Op == store.HeldOpGardener:
		hd.readFirst(page, "Read the proposal, then release", "The proposal's own page shows what applying it changes")
	case cut:
		hd.readFirst(page, "Read it whole, then release", homeOnlyPart)
	case e.Replaces:
		hd.Label = "Release the update"
		hd.Confirm = "Release this update? It replaces what the " + e.ItemKind + " says now, as it is shown above" + e.also() + ". The console cannot take that back."
	default:
		hd.Label = "Release the write"
		hd.Confirm = "Release this write? It lands as it is shown above" + e.also() + ". The console cannot take that back."
	}
}

// also is what else a written release does, for the question before it.
func (e heldEffect) also() string {
	out := ""
	if e.MovesTo != "" {
		out += ", moves to " + e.MovesTo
	}
	if e.Supersedes != "" {
		out += ", and supersedes " + e.Supersedes
	}
	return out
}

// homeOnlyPart is why a decision is made on the item's own page.
const homeOnlyPart = "Only part of it is shown here: its page has the whole"

// homeShowsPart says the pane shows only part of what an approval of the item
// lets through: the text it draws (homeKindParts) is cut, or an update's
// changes are. A text's short form on the item counts only where the whole
// was not read.
func homeShowsPart(kind string, every []needs.Fact) bool {
	fact := func(name string) (needs.Fact, bool) {
		for _, f := range every {
			if f.Name == name {
				return f, true
			}
		}
		return needs.Fact{}, false
	}
	whole, short := "text", "content"
	switch kind {
	case needs.Proposed:
		short = "body"
	case needs.Plans:
		whole, short = "body", "opening"
	}
	if diff, ok := fact("diff"); ok && diff.Cut {
		return true
	}
	if f, ok := fact(whole); ok {
		return f.Cut
	}
	f, ok := fact(short)
	return ok && (f.Cut || kind == needs.Plans) // a plan's opening is never the plan
}

// readFirst makes a decision a link to the page that shows what it lets
// through, instead of a form that would let through what was not shown.
func (hd *homeDecision) readFirst(page, label, why string) {
	hd.Post, hd.Fields, hd.Confirm, hd.ConfirmLabel = "", nil, "", ""
	hd.Href, hd.Label, hd.Icon, hd.Title = page, label, "arrow-right", why
}

// What the pane says of a decision no route takes back: homeFinal where an
// answer may be typed, which the decision then goes with unasked, and
// homeFinalAsks for every other.
const (
	homeFinal     = "This has no undo, so with nothing typed it asks once more."
	homeFinalAsks = "This has no undo, so it asks once more."
)

// homeDecisions is the decisions the pane offers for it, from the model's
// own table (needs.DecisionsFor, on the item) and the routes this console
// answers them on (needPost): a form for one a POST settles, a link for a
// ceremony. final is the sentence under them.
func homeDecisions(it needs.Item, next string, every []needs.Fact) (out []homeDecision, final string) {
	// next names Home, so that a route which answers its notice only to a
	// page that says where it is (ownerNext) answers it here too: homeWriter
	// reads the notice off the redirect.
	fields := func(extra ...needField) []needField {
		return append([]needField{{homeItemField, it.ID}, {homeHashField, it.Hash}, {homeNextField, next}, {"next", homePath}}, extra...)
	}
	cut := homeShowsPart(it.Kind, every)
	for _, d := range it.Decisions {
		post := needPost(it, d.Name)
		hd := homeDecision{Name: d.Name, Post: post}
		affirm := homeAffirms(d.Name)
		hd.Key, hd.Primary, hd.Danger = "a", affirm, !affirm
		if !affirm {
			hd.Key = "x"
		}
		// A decision the owner makes with a passkey or an approver key, or
		// with choices its page offers, is made on that page.
		ceremony := post == "" || d.Proof == needs.ProofPasskey || d.Proof == needs.ProofApproverKey ||
			(len(d.Takes) > 0 && !homeBoundInWrite[it.Kind])
		if ceremony {
			hd.Post, hd.Href = "", needScreen(it)
			hd.Label, hd.Icon = homeCeremonyLabel(d.Name), "key-round"
			hd.Proof = homeProofWords(d)
			out = append(out, hd)
			continue
		}
		hd.Fields = fields()
		switch it.Kind + " " + d.Name {
		case needs.Gates + " " + needs.Clear:
			// The words of the same button on a row and on the task's own page
			// (gate-handle-btn).
			hd.Label, hd.Icon = "Mark as handled", "check"
			hd.Fields = fields(needField{"mark", it.Mark})
			label, hint := "A note for whoever waits (optional)", "What was done"
			var picks []string
			hd.EmptyConfirm, hd.ConfirmLabel = "The agent gets no note, and the console cannot take this back.", "Yes, handled"
			if it.Question != nil {
				picks = gatePicks(it.Question.Value)
				hd.Label, label, hint = "Send answer", "Your answer: the agent reads it", "Your answer"
				hd.EmptyConfirm, hd.ConfirmLabel = "Send no answer? The agent reads an empty note, and the console cannot take this back.", "Send it empty"
			}
			hd.Answer = &needAnswer{Name: "note", Mark: it.Mark, Max: gateAnswerMax, Label: label, Placeholder: hint, Picks: picks}
			hd.Title = "Press a to write, then Enter to send. The gate is cleared with your words as its note, and what waits on it goes ahead once nothing else blocks it"
		case needs.Held + " " + needs.Release:
			homeHeldEffect(every).release(&hd, needScreen(it), cut)
		case needs.Held + " " + needs.Discard:
			hd.Label, hd.Icon, hd.Destroys = "Discard", "x", true
			hd.Confirm, hd.ConfirmLabel = "Discard this write? Nothing lands, and its text is gone for good.", "Discard it"
		case needs.Locks + " " + needs.Approve:
			hd.Label, hd.Icon = "Approve", "check"
			hd.Confirm, hd.ConfirmLabel = "Approve this declaration? It becomes an active lock, which agents may then hold.", "Approve it"
		case needs.Locks + " " + needs.Discard:
			hd.Label, hd.Icon, hd.Destroys = "Discard", "x", true
			hd.Confirm, hd.ConfirmLabel = "Discard this declaration? The repository may be declared again.", "Discard it"
		case needs.Proposed + " " + needs.Approve:
			hd.Label, hd.Icon = "Approve", "check"
			hd.Fields = fields(needField{"confirm", "1"}, needField{"approve", it.Thing}, needField{"hash." + it.Thing, it.Value("content_hash")})
			hd.Confirm, hd.ConfirmLabel = "Approve this task as it is shown? It becomes ready and claimable.", "Approve it"
			if cut {
				hd.readFirst(needScreen(it), "Read it whole, then approve", homeOnlyPart)
			}
		case needs.Plans + " " + needs.Approve:
			hd.Label, hd.Icon = "Approve", "check"
			hd.Confirm, hd.ConfirmLabel = "Approve this plan? Its tracking task is created, and the console cannot take an approval back.", "Approve it"
			if cut {
				hd.readFirst(needScreen(it), "Read it whole, then approve", homeOnlyPart)
			}
		case needs.Lapsed + " " + needs.Release, needs.Unclaimed + " " + needs.Release:
			hd.Label, hd.Icon = "Release claim", "undo-2"
			hd.Confirm, hd.ConfirmLabel = "Release the claim on this task? It reopens for any agent to claim.", "Release it"
			hd.Title = "Releases the claim as it is shown: not one an agent has taken again meanwhile"
			hd.Fields = fields(needField{looseClaimField, "1"})
		case needs.Warrants + " " + needs.Decline:
			hd.Label, hd.Icon = "Decline", "x"
			hd.Confirm, hd.ConfirmLabel = "Decline this warrant? Its requester is told, and no executor will see it signed.", "Decline it"
		case needs.Access + " " + needs.Deny, needs.Conversation + " " + needs.Deny, needs.Device + " " + needs.Deny:
			hd.Label, hd.Icon = "Deny", "x"
			hd.Confirm, hd.ConfirmLabel = "Deny this request? Whoever asked is refused, and may ask again.", "Deny it"
		default:
			hd.Label, hd.Icon = strings.ToUpper(d.Name[:1])+strings.ReplaceAll(d.Name[1:], "-", " "), "check"
			hd.Confirm, hd.ConfirmLabel = "Go ahead? The console cannot take this back.", "Go ahead"
		}
		out = append(out, hd)
	}
	// The refusal first, the affirmative last, as the Gardener's reader
	// lays its buttons out.
	slices.SortStableFunc(out, func(a, b homeDecision) int { return cmp.Compare(btoi(a.Primary), btoi(b.Primary)) })
	if len(out) > 0 {
		final = homeFinalAsks
		if slices.ContainsFunc(out, func(d homeDecision) bool { return d.Answer != nil }) {
			final = homeFinal
		}
	}
	return out, final
}

// homeCeremonyLabel is the link to the page a ceremony is made on.
func homeCeremonyLabel(decision string) string {
	switch decision {
	case needs.Sign:
		return "Open it to sign"
	case needs.Open:
		return "Open it to answer"
	case needs.Deny, needs.Decline:
		return "Open it to refuse"
	}
	return "Open it to approve"
}

// homeProofWords says what a ceremony takes, from the model's proof.
func homeProofWords(d needs.Decision) string {
	what := "your choices, on its own page"
	switch d.Proof {
	case needs.ProofPasskey:
		what = "your passkey, on its own page"
	case needs.ProofApproverKey:
		what = "your approver key, on its own page"
	case needs.ProofHands:
		what = "your own hands, on its own page"
	}
	if d.Also != "" {
		what += " (or " + d.Also + ")"
	}
	return what
}

// homePage is GET /console/: Home, the deck with the day around it. A JSON
// caller is answered the queue, as this address always answered it.
//
// The address was the Overview's, whose window (?w=) judged the vitals: a
// bookmark that names one goes to the page that has them now.
func (s *Service) homePage(w http.ResponseWriter, r *http.Request) {
	if win := r.URL.Query().Get("w"); win != "" {
		http.Redirect(w, r, skyPath+"?"+r.URL.RawQuery, http.StatusFound)
		return
	}
	since := s.sinceShown(r.Context()) // before anything the page shows is read
	if wantsJSON(r) {
		s.render(w, r, "inbox", pageData{Data: s.homePageData(r, "", since)})
		return
	}
	r = s.navAhead(r)
	day, data := s.homeTodayData(r, since)
	data.Today = &day
	if data.Count > 0 {
		data.CountTip = homeCountTip
	}
	data.PathOnly = homeOnlyThePath(data)
	if !data.PathOnly && data.Empty == nil {
		day.Quiet, data.Frame.Health = homeSaidOnce(day.Quiet, data.Frame.Health)
	}
	s.render(w, r, "inbox", pageData{Title: "Home", Active: homeScreenID, Data: data, Since: since})
}

// homeQueuePage is GET /console/inbox: the queue, every item in its lane, and
// the briefing beside it; the briefing alone for an in-place swap
// (?reader=1), which Esc and the browser's Back ask for. The bare address
// opens no row.
func (s *Service) homeQueuePage(w http.ResponseWriter, r *http.Request) {
	since := s.sinceShown(r.Context()) // before anything the page shows is read
	if r.URL.Query().Get("reader") == "1" {
		b := s.homeBriefing(r, s.homeQueue(r, ""), since)
		b.Home = homeItemsPath
		s.renderReader(w, r, "inbox", "home-brief", b)
		return
	}
	r = s.navAhead(r)
	s.render(w, r, "inbox", pageData{Title: "Everything that waits on you · Home", Active: homeScreenID,
		Data: s.homePageData(r, "", since), Since: since})
}

// homeItemPage is GET /console/inbox/{id}: the queue with one item open; the
// pane alone for an in-place swap (?reader=1). An id that names nothing
// waiting answers the pane that says so, never a 404 and never another
// item: the usual way to reach one is a decision made a moment ago, here or
// elsewhere.
func (s *Service) homeItemPage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if r.URL.Query().Get("reader") == "1" {
		q := s.homeQueue(r, id)
		var tend []attnCard
		if strings.HasPrefix(id, homeTendPrefix) {
			tend = s.homeTendCards(r, q.now, q.others)
		}
		s.renderReader(w, r, "inbox", "home-reader", s.homePane(q, tend, id))
		return
	}
	data := s.homePageData(r, id, nil)
	title := "Home"
	if p := data.Selected; p != nil && !p.Gone {
		title = p.Row.Title + " · Home"
	}
	s.render(w, r, "inbox", pageData{Title: title, Active: homeScreenID, Data: data})
}

// fromHome wraps an owner POST's handler for a decision posted from Home
// (homeItemField set). Every other request passes through untouched.
//
// It decides nothing and lets nothing past: the route's own handler runs
// behind it with every check it has. Before the handler, the item is read
// again through the request's handle and its content hash compared with
// the one the pane was drawn with (homeHashField); a hash that moved lands
// the owner on the item as it stands, with nothing written. After the
// handler, a redirect it answered is rewritten to Home: the next item
// (homeNextField) with the handler's notice, or the same item with its
// error.
//
// The fields mean something only on a route that settles a decision of the
// item they name (needPost): posted anywhere else they are ignored. An item
// this request may not read, or that no longer waits, is left to the
// handler, which says what became of it.
//
// A decision posted from the deck (homeDeckField) lands on the deck: after a
// notice with the same items set aside, and with what waited behind the item
// said after the handler's words; after an error with the item itself on top.
func (s *Service) fromHome(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PostFormValue(homeItemField)
		if id == "" || r.Method != http.MethodPost {
			h(w, r)
			return
		}
		out := &homeWriter{ResponseWriter: w, item: id, next: r.PostFormValue(homeNextField)}
		if later, deck := r.PostForm[homeDeckField]; deck {
			out.deck, out.later = true, strings.Join(later, ",")
		}
		q := s.homeQueue(r, id)
		if q.open {
			mine, affirms := false, false
			for _, d := range q.one.Decisions {
				// A route's address may carry a query (a plan's project); the
				// path is what names the decision.
				post, _, _ := strings.Cut(needPost(q.one, d.Name), "?")
				if post != "" && post == r.URL.EscapedPath() {
					mine = true
					affirms = affirms || homeAffirms(d.Name)
				}
			}
			if !mine {
				h(w, r)
				return
			}
			// An item with no hash (its seal failed) can match nothing.
			if got := r.PostFormValue(homeHashField); got != q.one.Hash || got == "" {
				const changed = "Nothing was decided: this changed after the page showed it. Read it as it stands now, then decide."
				dest := homeItemHref(id) + "?error=" + url.QueryEscape(changed)
				if out.deck {
					dest = homeDeckLanding(homePath+"?error="+url.QueryEscape(changed), id, out.later, 0)
				}
				if wantsJSON(r) {
					writeJSON(w, http.StatusConflict, map[string]string{"error": "the item changed since it was read", "item": id, "hash": q.one.Hash})
					return
				}
				http.Redirect(w, r, dest, http.StatusSeeOther)
				return
			}
			if out.deck && affirms {
				out.freed = s.homeFreed(r, q.one)
			}
		}
		h(out, r)
	}
}

// homeAffirms reports a decision that lets the thing go ahead, as against
// one that refuses it.
func homeAffirms(decision string) bool {
	switch decision {
	case needs.Deny, needs.Discard, needs.Decline, needs.Dismiss:
		return false
	}
	return true
}

// homeWriter answers the redirect of a decision posted from Home as Home's
// own: the handler's notice lands on the next item, its error on the item
// itself; from the deck, on the deck (homeDeckLanding). Every other answer
// passes through.
type homeWriter struct {
	http.ResponseWriter
	item, next string
	// deck says the decision was posted from the deck, later the items it
	// had set aside, and freed the tasks that waited behind the item.
	deck  bool
	later string
	freed int
}

func (h *homeWriter) WriteHeader(code int) {
	switch code {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther:
		if loc := h.Header().Get("Location"); loc != "" {
			dest := homeLanding(loc, h.item, h.next)
			if h.deck {
				dest = homeDeckLanding(loc, h.item, h.later, h.freed)
			}
			h.Header().Set("Location", dest)
		}
	}
	h.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (h *homeWriter) Unwrap() http.ResponseWriter { return h.ResponseWriter }

// homeLanding is where a decision posted from the queue lands, given where
// its handler would have sent the owner: the queue at the next item with the
// handler's notice, or at the item itself with its error. With no next it is
// Home.
func homeLanding(loc, item, next string) string {
	q := url.Values{}
	if u, err := url.Parse(loc); err == nil {
		from := u.Query()
		if e := from.Get("error"); e != "" {
			q.Set("error", e)
			return homeItemHref(item) + "?" + q.Encode()
		}
		if n := from.Get("notice"); n != "" {
			q.Set("notice", n)
		}
	}
	dest := homeItemHref(strings.TrimSpace(next))
	if len(q) > 0 {
		dest += "?" + q.Encode()
	}
	return dest
}

// homeRecent is the last decisions made on what waited on the owner, newest
// first, from the event log through the request's handle: who decided, when,
// and what. Nothing is stored for it. None of these kinds has a route that
// takes the decision back, and each line says so.
func (s *Service) homeRecent(r *http.Request) []homeDecided {
	ctx := r.Context()
	log := s.eventLog(ctx)
	if log == nil {
		return nil
	}
	kinds := []core.EventKind{
		core.EventTaskTransition, core.EventTaskApproved, core.EventPlanApproved, core.EventRepoLockChanged,
		core.EventMemoryReleased, core.EventMemoryDiscarded, core.EventAccessApproved, core.EventAccessGranted,
		core.EventAccessDenied, core.EventDevicePaired, core.EventDeviceRevoked,
		core.EventBoardConversationOpened, core.EventBoardConversationClosed,
	}
	evs, err := log.ByKinds(ctx, kinds, "", "", homeRecentScan)
	if err != nil {
		s.logger.Warn("console: home: recent decisions", "error", err)
		return nil
	}
	var (
		out     []homeDecided
		taskIDs []string
		sessIDs []string
	)
	str := func(e core.Event, key string) string { v, _ := e.Payload[key].(string); return v }
	for _, e := range evs {
		if len(out) == homeRecentShown {
			break
		}
		d := homeDecided{ID: e.ID, At: e.TS, By: str(e, "by")}
		task := false
		switch e.Kind {
		case core.EventTaskTransition:
			switch {
			case str(e, "gate") == "cleared":
				d.What = "Gate cleared"
			case e.Payload["released"] == true && d.By == "console":
				d.What = "Claim released"
			default:
				continue
			}
			task = true
		case core.EventTaskApproved:
			d.What, task = "Proposed task approved", true
		case core.EventPlanApproved:
			slug := str(e, "plan_slug")
			if slug == "" {
				continue
			}
			d.What, d.Title, d.Href = "Plan approved", "plan:"+slug, planHref(e.ProjectSlug, slug)
		case core.EventRepoLockChanged:
			switch str(e, "action") {
			case core.RepoLockActionApproved:
				d.What = "Lock declaration approved"
			case core.RepoLockActionDiscarded:
				d.What = "Lock declaration discarded"
			default:
				continue
			}
			d.Title = str(e, "name")
		case core.EventMemoryReleased:
			d.What, d.Title = "Held write released", "a "+cmp.Or(str(e, "item_kind"), "write")
		case core.EventMemoryDiscarded:
			d.What, d.Title = "Held write discarded", "a "+cmp.Or(str(e, "item_kind"), "write")
		case core.EventAccessApproved, core.EventAccessGranted:
			d.What, d.Title, d.By = "Access approved", cmp.Or(e.ProjectSlug, "a project"), "console"
		case core.EventAccessDenied:
			d.What, d.Title, d.By = "Access denied", cmp.Or(e.ProjectSlug, "a project"), "console"
		case core.EventDevicePaired:
			if p := str(e, "proof"); p != approval.ProofPasskey && p != approval.ProofPhone {
				continue
			}
			d.What, d.Title, d.By = "Device approved", str(e, "name"), "console"
		case core.EventDeviceRevoked:
			if str(e, "action") != "deny" {
				continue
			}
			d.What, d.Title = "Device pairing denied", str(e, "name")
		case core.EventBoardConversationOpened:
			d.What, d.Title, d.By = "Board conversation opened", cmp.Or(str(e, "project"), "a project"), "console"
		case core.EventBoardConversationClosed:
			if str(e, "end_reason") != "denied" {
				continue
			}
			d.What, d.Title, d.By = "Board conversation denied", cmp.Or(str(e, "project"), "a project"), "console"
		}
		if task {
			d.Href, d.Peek = "/console/tasks/"+url.PathEscape(e.ItemID), true
			d.Title = e.ItemID
			taskIDs = append(taskIDs, e.ItemID)
		}
		if d.By == "" && e.SessionID != "" {
			d.By = e.SessionID
			sessIDs = append(sessIDs, e.SessionID)
		}
		d.Final = "No route takes this back"
		out = append(out, d)
	}
	// One read for the tasks' titles and one for the sessions' names, each
	// through the request's handle: a task or a session it does not show
	// leaves its line out, or unnamed.
	var tasks map[string]core.Task
	if len(taskIDs) > 0 {
		if tasks, err = store.TasksByIDs(ctx, s.db(ctx), taskIDs); err != nil {
			s.logger.Warn("console: home: recent decisions' tasks", "error", err)
		}
	}
	var names map[string]store.SessionRef
	if len(sessIDs) > 0 {
		if names, err = store.SessionRefs(ctx, s.db(ctx), sessIDs); err != nil {
			s.logger.Warn("console: home: recent decisions' sessions", "error", err)
		}
	}
	named := out[:0]
	for _, d := range out {
		if homeDecidedNamed(&d, tasks, names) {
			named = append(named, d)
		}
	}
	return named
}

// homeDecidedNamed fills in a line's title and who decided, and reports
// whether the line may be drawn.
func homeDecidedNamed(d *homeDecided, tasks map[string]core.Task, names map[string]store.SessionRef) bool {
	if d.Peek {
		t, ok := tasks[d.Title]
		if !ok {
			return false
		}
		d.Title = shownTitle(t.Title)
	}
	switch {
	case d.By == "console" || d.By == gateClearedByOwner:
		d.By = "you"
	case names[d.By].Name != "":
		d.By = agentHandle(names[d.By].Name)
	case d.By == "":
		d.By = "not recorded"
	case homeLooksID(d.By):
		d.By = "an agent" // a session this reader has no name for
	}
	return true
}
