package console

// Home: the queue, decided in place (plan:console-next I2).
//
// One screen on the Gardener's frame (a rail and a reader, static/library.js)
// that lists everything that waits on the owner as items of the one model
// (internal/needs), in lanes, and decides each where it is read:
//
//   - Waiting on you: what an agent or a plan waits on the owner for, a board
//     conversation and a device pairing among them.
//   - Loose ends: claims that lapsed and work in progress nobody holds.
//   - Waiting on others: the gates on someone else, one line, never counted.
//   - Housekeeping: the owner's upkeep, one line per group, never counted
//     (the lines of needs.go).
//
// The head's number is the count every other surface says ("12 need you";
// ownerneeds.Reader.Count, through the blocking items): the first two lanes
// added up, so it wears neither lane's words. Nothing here counts or judges
// again.
//
// A decision posts to the route its own screen posts to (needPost), with the
// origin check, the follow contract and the proof that route takes; this
// file adds no route that decides anything. A decision whose route takes a
// passkey or an approver key is a link to the item's own page. What Home
// adds to a decision is three hidden fields (homeItemField, homeHashField,
// homeNextField), which fromHome reads around the route's own handler:
//
//   - the item is read again and its content hash compared with the one the
//     pane was drawn with; when it moved, nothing is decided and the owner
//     lands on the item as it stands now. That compare runs before the write,
//     not in its transaction; the two kinds a route compares inside its own
//     transaction keep doing so (a gate's mark, a proposed task's content
//     hash), and homeBoundInWrite names them;
//   - the handler's own redirect is answered as Home's: the next item after a
//     decision that landed, the item itself after one that did not, with the
//     handler's notice or error carried over.
//
// With no item named the pane is the owner's briefing (inbox_brief.go) and no
// row is selected: a row opens when it is pressed or stepped to, Esc goes back
// to the briefing, and after the last decision the briefing is what is left.
//
// The address is homePath, the console's first screen, for a page and for
// JSON. The queue's old address (homeItemsPath) still answers: a browser is
// sent on, a client that asks for JSON is answered there. One item keeps its
// address under it. The parts around the queue are home_frame.go's.

import (
	"cmp"
	_ "embed" // the screen's stylesheet and script
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/store"
)

//go:embed static/inbox.js
var inboxJS []byte

const (
	// homePath is where Home lives, the console's first address; one item is
	// at homeItemsPath + "/" + its id (homeItemHref).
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
}

// homeLane is one lane of the rail.
type homeLane struct {
	Key, Label, Gloss string
	// Counted says the head counts the lane's rows.
	Counted bool
	Rows    []homeRow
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
	// Home is the bare address, the way back to the briefing.
	Home string
	// Asked is who asks, in words, and AskedHref the asker's session.
	Asked, AskedHref string
	Project, Plan    string
	PlanHref         string
	// Question is what the agent asks the owner, in the agent's words.
	Question *homeWords
	// Warnings are what the owner should weigh first, one sentence each.
	Warnings []string
	Facts    []homeFact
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
	// Home is the bare address, where the briefing is.
	Home   string
	Recent []homeDecided
	// Empty is the page's state while nothing at all is recorded and no row
	// is drawn.
	Empty *emptyState
	// Frame is what the page draws around the queue (home_frame.go), and
	// PathOnly that the page is the getting-started path alone, with the empty
	// queue as one quiet line under it (homeOnlyThePath).
	Frame    homeFrame `json:"-"`
	PathOnly bool      `json:"-"`
}

// homeRest is Home before anything is recorded: nothing waits, and there is
// nothing to tell. While the getting-started path is open the path says how the
// page fills, and this is not drawn (homeOnlyThePath).
func homeRest() *emptyState {
	return &emptyState{ID: "home", Icon: "inbox", What: "Nothing waits on you.",
		How: "When an agent or a plan needs you, it is listed here with what it asks and what your answer releases, and you decide it on this screen. Once agents have worked, this page also tells you what moved since you last looked."}
}

// homeItemHref is an item's address on Home.
func homeItemHref(id string) string {
	if id == "" {
		return homePath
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
	// rows is the rail's rows: Waiting, then Loose ends, each oldest first;
	// items is the items they are drawn from.
	rows  []homeRow
	items []needs.Item
	// one is the open item, with its detail, when open is set.
	one  needs.Item
	open bool
	now  time.Time
	// offer is what this request's level links to.
	offer linkOffer
	// others is the open gates that wait on someone else.
	others []core.Task
}

// homeQueue reads the queues once and builds the rail's rows. want names
// the item to open, "" for none.
func (s *Service) homeQueue(r *http.Request, want string) homeRead {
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
		if strings.HasPrefix(want, homeTendPrefix) {
			return ""
		}
		return want
	})
	if ok && drawn(one) {
		out.one, out.open = one, true
	}
	return out
}

// homeRows is the rail's rows for items: the Waiting lane, then
// Loose ends, each with what has waited longest first. The order moves only
// when something arrives or goes: an age is no part of it beyond the
// instant the wait began.
func homeRows(items []needs.Item) []homeRow {
	var waiting, loose []homeRow
	for _, it := range items {
		k := homeKinds[it.Kind]
		row := homeRow{
			ID: it.ID, Dom: homeDom(it.ID), Href: homeItemHref(it.ID), Kind: it.Kind, Label: k.Label, Icon: k.Icon,
			Title: homeTitle(it), Sub: homeSub(it), Since: it.Since, Blocking: it.Blocks,
		}
		if k.Lane == homeLaneLoose {
			loose = append(loose, row)
		} else {
			waiting = append(waiting, row)
		}
	}
	oldest := func(a, b homeRow) int {
		return cmp.Or(a.Since.Compare(b.Since), cmp.Compare(a.ID, b.ID))
	}
	slices.SortStableFunc(waiting, oldest)
	slices.SortStableFunc(loose, oldest)
	return append(waiting, loose...)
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

// homeSub is a row's second line: where the item is.
func homeSub(it needs.Item) string {
	var parts []string
	if it.Project != "" && it.Kind != needs.Access && it.Kind != needs.Conversation {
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

// homePageData builds the page for the item want names, or, for "", with the
// briefing. since is the briefing's view, taken before anything else was read.
func (s *Service) homePageData(r *http.Request, want string, since *sinceView) homeData {
	q := s.homeQueue(r, want)
	tend := s.homeTendCards(r, q.now, q.others)
	data := homeData{Home: homePath}
	if !wantsJSON(r) {
		data.Frame = s.homeFrameFor(r.Context())
	}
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
		row.Selected = row.ID == want || (q.open && row.ID == q.one.ID)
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
	data.Lanes = lanes
	data.Order = strings.Join(order, " ")
	if data.Count > 0 {
		data.CountTip = "Waiting on you and Loose ends added up: the number on Home's row in the sidebar and in the tab's title. Housekeeping is not counted."
	}
	data.Recent = s.homeRecent(r)
	if want != "" {
		data.Selected = s.homePane(q, tend, want)
		return data
	}
	data.Brief = s.homeBriefing(r, q, since)
	if homeOnlyThePath(data) {
		data.PathOnly, data.Order = true, ""
		return data
	}
	if len(order) == 0 && len(data.Recent) == 0 {
		data.Empty = data.Brief.First // no rail either: the page is this alone
	}
	return data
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
	p := &homePane{Gone: true, Home: homePath, Row: homeRow{ID: want, Dom: homeDom(want), Href: homeItemHref(want), Icon: "check",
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
	row := homeRow{ID: it.ID, Dom: homeDom(it.ID), Href: homeItemHref(it.ID), Kind: it.Kind, Label: k.Label, Icon: k.Icon,
		Title: homeTitle(it), Sub: homeSub(it), Since: it.Since, Blocking: it.Blocks, Selected: true}
	p := &homePane{Row: row, Project: it.Project, Plan: it.Value("plan"), Hash: it.Hash}
	if p.Plan != "" {
		p.PlanHref = planHref(it.Project, p.Plan)
	}
	p.Asked, p.AskedHref = homeAsker(it.Asker)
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
		p.Question = &homeWords{Label: "The agent asks", Text: it.Question.Value, Cut: it.Question.Cut, Altered: it.Question.Altered}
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

// homeAsker says who asks, and links the asking session when one is named.
func homeAsker(a needs.Asker) (words, href string) {
	name := cmp.Or(a.Name, shortID(a.Session))
	switch {
	case name != "" && a.Account != "":
		words = name + " (account " + a.Account + ")"
	case name != "":
		words = name
	case a.Account != "":
		words = "account " + a.Account
	}
	if a.Session != "" {
		href = "/console/sessions/" + url.PathEscape(a.Session)
	}
	return words, href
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
		holder := cmp.Or(it.Asker.Name, shortID(it.Asker.Session))
		switch it.Value("claim") {
		case "live":
			claim = "claimed by " + holder + ", who waits for this answer"
		case "lapsed":
			claim = "claim lapsed, was " + holder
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
				p.Lists = append(p.Lists, homeList{Label: "And, further down the chain", Items: below, Live: true})
			}
		}
		if len(holds.Values) == 0 {
			p.Facts = append(p.Facts, homeFact{Label: "Your answer releases", Value: "the task itself: no other task waits on it"})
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

// homeFinal is what the pane says of a decision no route takes back.
const homeFinal = "The console cannot take this back: no route undoes it. A decision asks once more before it acts; an answer you typed is sent as it is."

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
	cut := false // more than the pane shows: the whole of it is on its page
	for _, f := range every {
		if f.Cut && (f.Name == "text" || f.Name == "body" || f.Name == "content") {
			cut = true
		}
	}
	for _, d := range it.Decisions {
		post := needPost(it, d.Name)
		hd := homeDecision{Name: d.Name, Post: post}
		affirm := true
		switch d.Name {
		case needs.Deny, needs.Discard, needs.Decline, needs.Dismiss:
			affirm = false
		}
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
			hd.Label, hd.Icon = "Answer and clear", "check"
			hd.Fields = fields(needField{"mark", it.Mark})
			label, hint := "A note for whoever waits (optional)", "What was done"
			if it.Question != nil {
				label, hint = "Your answer: the agent reads it", "Your answer"
			}
			hd.Answer = &needAnswer{Name: "note", Mark: it.Mark, Max: gateAnswerMax, Label: label, Placeholder: hint}
			hd.EmptyConfirm = "Clear it with no answer? Whoever waits reads an empty note, and the console cannot take a clearing back."
			hd.ConfirmLabel = "Clear with no answer"
			hd.Title = "The gate is cleared with your answer as its note, and what waits on it goes ahead once nothing else blocks it"
		case needs.Held + " " + needs.Release:
			hd.Label, hd.Icon = "Release", "check"
			hd.Confirm, hd.ConfirmLabel = "Release this write? It lands as it is shown above, and the console cannot take that back.", "Release it"
			if cut {
				// A held write is read before it is released, and the pane
				// shows only part of this one.
				hd.Post, hd.Fields, hd.Href = "", nil, needScreen(it)
				hd.Label, hd.Icon, hd.Proof = "Read it whole, then release", "arrow-right", "the pane shows only part of it"
			}
		case needs.Held + " " + needs.Discard:
			hd.Label, hd.Icon = "Discard", "x"
			hd.Confirm, hd.ConfirmLabel = "Discard this write? Nothing lands, and its text is gone for good.", "Discard it"
		case needs.Locks + " " + needs.Approve:
			hd.Label, hd.Icon = "Approve", "check"
			hd.Confirm, hd.ConfirmLabel = "Approve this declaration? It becomes an active lock, which agents may then hold.", "Approve it"
		case needs.Locks + " " + needs.Discard:
			hd.Label, hd.Icon = "Discard", "x"
			hd.Confirm, hd.ConfirmLabel = "Discard this declaration? The repository may be declared again.", "Discard it"
		case needs.Proposed + " " + needs.Approve:
			hd.Label, hd.Icon = "Approve", "check"
			hd.Fields = fields(needField{"confirm", "1"}, needField{"approve", it.Thing}, needField{"hash." + it.Thing, it.Value("content_hash")})
			hd.Confirm, hd.ConfirmLabel = "Approve this task as it is shown? It becomes ready and claimable.", "Approve it"
			if cut {
				hd.Post, hd.Fields, hd.Href = "", nil, needScreen(it)
				hd.Label, hd.Icon, hd.Proof = "Read it whole, then approve", "arrow-right", "the pane shows only part of it"
			}
		case needs.Plans + " " + needs.Approve:
			hd.Label, hd.Icon = "Approve", "check"
			hd.Confirm, hd.ConfirmLabel = "Approve this plan? Its tracking task is created, and the console cannot take an approval back.", "Approve it"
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
		final = homeFinal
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

// homePage is GET /console/: the queue, and the briefing beside it; the
// briefing alone for an in-place swap (?reader=1), which Esc and the browser's
// Back ask for. A bare address opens no row.
//
// The address was the Overview's, whose window (?w=) judged the vitals: a
// bookmark that names one goes to the page that has them now.
func (s *Service) homePage(w http.ResponseWriter, r *http.Request) {
	if win := r.URL.Query().Get("w"); win != "" {
		http.Redirect(w, r, skyPath+"?"+r.URL.RawQuery, http.StatusFound)
		return
	}
	since := s.sinceShown(r.Context()) // before anything the page shows is read
	if r.URL.Query().Get("reader") == "1" {
		s.renderReader(w, r, "inbox", "home-brief", s.homeBriefing(r, s.homeQueue(r, ""), since))
		return
	}
	s.render(w, r, "inbox", pageData{Title: "Home", Active: homeScreenID, Data: s.homePageData(r, "", since), Since: since})
}

// homeAlias is GET /console/inbox, the items' address with no item: Home. A
// page is sent to Home's own address with its query (a notice, an error); a
// JSON caller, which may follow no redirect, is answered here.
func (s *Service) homeAlias(w http.ResponseWriter, r *http.Request) {
	if wantsJSON(r) {
		s.homePage(w, r)
		return
	}
	to := url.URL{Path: homePath, RawQuery: r.URL.RawQuery}
	http.Redirect(w, r, to.String(), http.StatusFound)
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
func (s *Service) fromHome(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PostFormValue(homeItemField)
		if id == "" || r.Method != http.MethodPost {
			h(w, r)
			return
		}
		q := s.homeQueue(r, id)
		if q.open {
			mine := false
			for _, d := range q.one.Decisions {
				// A route's address may carry a query (a plan's project); the
				// path is what names the decision.
				post, _, _ := strings.Cut(needPost(q.one, d.Name), "?")
				if post != "" && post == r.URL.EscapedPath() {
					mine = true
				}
			}
			if !mine {
				h(w, r)
				return
			}
			// An item with no hash (its seal failed) can match nothing.
			if got := r.PostFormValue(homeHashField); got != q.one.Hash || got == "" {
				dest := homeItemHref(id) + "?error=" + url.QueryEscape(
					"Nothing was decided: this changed after the page showed it. Read it as it stands now, then decide.")
				if wantsJSON(r) {
					writeJSON(w, http.StatusConflict, map[string]string{"error": "the item changed since it was read", "item": id, "hash": q.one.Hash})
					return
				}
				http.Redirect(w, r, dest, http.StatusSeeOther)
				return
			}
		}
		h(&homeWriter{ResponseWriter: w, item: id, next: r.PostFormValue(homeNextField)}, r)
	}
}

// homeWriter answers the redirect of a decision posted from Home as Home's
// own: the handler's notice lands on the next item, its error on the item
// itself. Every other answer passes through.
type homeWriter struct {
	http.ResponseWriter
	item, next string
}

func (h *homeWriter) WriteHeader(code int) {
	switch code {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther:
		if loc := h.Header().Get("Location"); loc != "" {
			h.Header().Set("Location", homeLanding(loc, h.item, h.next))
		}
	}
	h.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (h *homeWriter) Unwrap() http.ResponseWriter { return h.ResponseWriter }

// homeLanding is where a decision posted from Home lands, given where its
// handler would have sent the owner: Home at the next item with the
// handler's notice, or at the item itself with its error. A next that is
// not an item's id is the queue.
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
			if str(e, "proof") != "passkey" {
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
		d.By = names[d.By].Name
	case d.By == "":
		d.By = "not recorded"
	default:
		d.By = shortID(d.By)
	}
	return true
}
