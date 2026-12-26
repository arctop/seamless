package console

// The "needs you" model (plan:console-ux-pass UX 12, plan:console-next H1):
// everything that waits on the owner, as one ordered list of cards in three
// lanes (attnCard.Lane). The Overview's strip draws it, and the sidebar's
// badges count the same things through the same table (needBadges).
//
// Waiting on you is what an agent or a plan waits on the owner for right now
// (attnCard.Blocking): a pending access request, a held write, a lock
// declaration, an open gate waiting on the owner, a proposed task, a warrant
// waiting for the owner's signature, a plan awaiting approval, a lapsed
// claim and a claimless one. The strip's head counts these and nothing else
// (needsTotal).
//
// Waiting on others is the gates that wait on someone else, named: work is
// stopped behind them, but not on the owner, so they are one quiet line and
// are not counted.
//
// To tend is the owner's upkeep, each one quiet line with its own size,
// never counted: mishaps not yet reviewed, an update that failed or paused
// itself, backups failing, missing or older than a week, gardener
// proposals, what automatic apply applied, memories going stale, and last
// momentum's finish lines, the only positive entries.
//
// A card is one sentence (Title), a count and a link (Href). A group that
// can name its things hands each one a card of its own (Items), with its own
// action (Action) posting to the route the thing's own screen posts to, with
// the Overview as its next: an action never depends on how many things wait
// beside it. A gate is drawn as its question, with a field for the answer
// beside the action. A card whose optional feature is off does not exist:
// its read never runs. Every read goes through the request's handle
// (s.db(ctx)), so a locked project's gates, claims, plans and mishaps are
// absent from the read itself. A failed read costs its card, never the page.

import (
	"cmp"
	"context"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// The item kinds: stable keys for the strip's data-need attribute, the JSON
// answer and the sidebar.
const (
	needAccess      = "access"
	needHeld        = "held"
	needLocks       = "lock-declarations"
	needGates       = "gates"
	needGatesOthers = "gates-others"
	needPlans       = "plan-approval"
	needLapsed      = "claims-lapsed"
	needUnclaimed   = "claims-unclaimed"
	needMishaps     = "mishaps"
	needUpdates     = "updates"
	needBackups     = "backups"
	needProposals   = "proposals"
	needAutoApplied = "auto-applied"
	needStale       = "stale"
	needFinishLine  = "finish-line"
)

// needsAnchor is the strip's id: an inline action returns to it.
const needsAnchor = "needs"

// backupOldAfter is when the newest backup counts as old.
const backupOldAfter = 7 * 24 * time.Hour

// needItemsShown is how many of a group's things get a card of their own on
// the strip; the rest are one card that counts them and links to their list.
const needItemsShown = 3

// The strip's lanes (attnCard.Lane).
const (
	laneWaiting = "waiting" // Waiting on you: counted
	laneOthers  = "others"  // Waiting on others: not counted
	laneTend    = "tend"    // To tend: not counted
)

// needRowCards is how many cards one row of the Waiting on you lane holds
// on a desktop window, and needTendShown how many To tend lines stay drawn
// while that lane runs past one row: the rest fold behind Show all, so a
// long queue does not push the work below it off the first screen. A lane
// leads with its danger lines and To tend can hold three at most (mishaps,
// a failed update, failing backups), so a fold never hides one.
const (
	needRowCards  = 3
	needTendShown = 3
)

// needBadges is the one table of what waits on the owner: each kind an agent
// or a plan is blocked on, with the sidebar badge that counts it (a
// navCounts field name, screens.go). A kind in it is Blocking: it is drawn
// under Waiting on you, the strip's head counts it, and its badge is a queue
// (badgeQueue), which lights the collapsed rail's dot and the phone bar's
// mark. A gate on someone else is Waiting on others; every other kind is To
// tend. The strip, the head and the sidebar read this table and no other,
// so they cannot disagree.
var needBadges = map[string]string{
	needAccess:           "access",
	needHeld:             "held",
	needLocks:            "locks",
	needGates:            "tasks",
	needStepApproval:     "tasks",
	needWarrantSignature: "warrants",
	needPlans:            "plans",
	needLapsed:           "tasks",
	needUnclaimed:        "tasks",
}

// needTendBadges is the housekeeping kinds that keep a number on their own
// sidebar row (badgeTend): a size, never a count of something waiting.
var needTendBadges = map[string]string{
	needMishaps:   "mishaps",
	needProposals: "proposals",
}

// attnCard is one card of the needs-you model: something waiting on the
// owner, with the screen that answers it and, where one action settles it,
// that action. It stands for one thing (an item: ID set, Count 1) or for a
// group of them (Count says how many, Items the ones it can name). An empty
// bucket is no card at all -- an empty "0 mishaps" card would spend the most
// valuable strip on the page saying nothing.
type attnCard struct {
	// Kind is the card's stable key (the need* constants).
	Kind string
	Sev  string // "danger" | "warn" | "info" | "ok" (the finish-line cards, the strip's only positive entries)
	Icon string
	// Count is how many things the card stands for: requests, gates, reports.
	Count int
	Title string
	Sub   string
	// Href is the screen that answers the card, whatever the level (the JSON
	// answer is the same at every level); Linked says whether this request's
	// level offers it as a link (linkOffer).
	Href   string
	Linked bool `json:"-"`
	// Blocking marks what an agent or a plan waits on the owner for: the
	// Waiting on you lane, which the head counts. needsFor sets it from
	// needBadges, whatever the card's builder said.
	Blocking bool `json:",omitempty"`
	// Lane is where the strip draws the card: laneWaiting (Blocking),
	// laneOthers or laneTend. needsFor sets it with Blocking.
	Lane string
	// ID names the one thing an item stands for (a task, a lock, a request,
	// a captured plan); empty on a group's card. With Kind it keys the
	// card's element, so a live refresh morphs the card it means.
	ID string `json:",omitempty"`
	// Question is a gate's open question in the asking agent's words
	// (core.TaskGate.Decision); empty when the gate asks none.
	Question string `json:",omitempty"`
	// Action settles the card in one step, nil when none does.
	Action *needAction `json:",omitempty"`
	// Items are the things a group stands for, each a card of its own with
	// its own action: the first needItemsShown of them, in the group's
	// order. The strip draws them in the group's place.
	Items []attnCard `json:",omitempty"`
	// Bar is the finish-line card's progress draw (finishBar); empty on every
	// other card.
	Bar template.HTML
}

// needAction is an inline action: a form posting Fields to Post, with the
// one text field Answer beside its button when it takes one. Confirm, when
// set, arms the button in the page first (data-confirm).
type needAction struct {
	Label        string
	Icon         string
	Post         string
	Fields       []needField
	Answer       *needAnswer `json:",omitempty"`
	Title        string      `json:",omitempty"`
	Confirm      string      `json:",omitempty"`
	ConfirmLabel string      `json:",omitempty"`
}

// needField is one hidden field of an inline action.
type needField struct{ Name, Value string }

// needAnswer is the text field an inline action takes: the owner's answer
// to a gate's question, posted as the form field Name with the action. Mark
// identifies the question (store.GateMark), in the field's id: a changed
// question gets a field of its own.
type needAnswer struct {
	Name        string
	Mark        string
	Label       string
	Placeholder string
	Max         int
}

// gateAnswerMax is the longest gate note the task forms take.
const gateAnswerMax = 2000

// needsInput is what the overview already read that the model reuses.
type needsInput struct {
	now time.Time
	// next is where an inline action returns: this Overview, at the strip.
	next string
	// work is the work in motion (nowWork): its loose ends are the claims.
	work                   nowData
	pending                int
	staleUnseen, staleDays int
	offer                  linkOffer
}

// needsFor builds the model in its order, sorts each card into its lane
// (needBadges) and marks each card's link, its items' too.
func (s *Service) needsFor(ctx context.Context, in needsInput) []attnCard {
	feats := s.effectiveFeatures(ctx)
	var out []attnCard
	out = append(out, s.needAccessRequests(ctx, in.now)...)
	out = append(out, s.needHeldWrites(ctx)...)
	if features.Enabled(feats, features.RepoLocks) {
		out = append(out, s.needLockDeclarations(ctx, in.next)...)
	}
	gates, gated := s.needOpenGates(ctx, in.now, in.next)
	out = append(out, gates...)
	out = append(out, s.needProposedSteps(ctx)...)
	out = append(out, s.needWarrantSignatures(ctx, in.now)...)
	out = append(out, s.needPlanApprovals(ctx, in.next)...)
	out = append(out, needClaims(in.work.Loose, gated, in.next)...)
	out = append(out, s.needMishapReview(ctx)...)
	out = append(out, s.needUpdate(in.now)...)
	out = append(out, s.needBackup(in.now)...)
	out = append(out, s.needKnowledge(ctx, in)...)
	for i := range out {
		c := &out[i]
		_, c.Blocking = needBadges[c.Kind]
		c.Lane = needLane(c.Kind)
		c.Linked = in.offer.offers(c.Href)
		for j := range c.Items {
			c.Items[j].Blocking, c.Items[j].Lane = c.Blocking, c.Lane
			c.Items[j].Linked = in.offer.offers(c.Items[j].Href)
		}
	}
	return out
}

// needLane is the lane a kind is drawn in (needBadges).
func needLane(kind string) string {
	switch _, waits := needBadges[kind]; {
	case waits:
		return laneWaiting
	case kind == needGatesOthers:
		return laneOthers
	}
	return laneTend
}

// itemized hands a group's card the things it stands for: its count is
// theirs, each takes the group's kind, tone and icon and counts one, and
// the first needItemsShown ride along as Items. A group of one links to
// that one.
func itemized(group attnCard, items []attnCard) attnCard {
	group.Count = len(items)
	for i := range items {
		items[i].Kind, items[i].Sev, items[i].Icon, items[i].Count = group.Kind, group.Sev, group.Icon, 1
	}
	if len(items) == 1 {
		group.Href = items[0].Href
	}
	group.Items = items[:min(len(items), needItemsShown)]
	return group
}

// needsTotal is the strip's head: how many things an agent or a plan waits
// on the owner for, the Blocking cards' counts added up (36 gates waiting
// are 36, not one card), and the tooltip that says what is counted. To tend
// is never counted: 1,300 mishap reports to review are no agent's wait.
// Zero, with no tooltip, when nothing waits: the head then shows no number.
func needsTotal(cards []attnCard) (int, string) {
	n := 0
	var counted []string
	for _, c := range cards {
		if !c.Blocking {
			continue
		}
		n += c.Count
		counted = append(counted, c.Title)
	}
	if n == 0 {
		return 0, ""
	}
	return n, "Counts what an agent or a plan waits on you for: " + strings.Join(counted, ", ") + ". To tend is not counted."
}

// needMoreID is the ID of the card that stands for the rest of a group.
const needMoreID = "more"

// needStrip is the strip as the Overview draws it, lane by lane.
type needStrip struct {
	// Waiting is the Waiting on you lane: each Blocking group's items as
	// cards of their own, then one card for the rest of the group; a group
	// that names no items as its own card. Its counts add up to needsTotal.
	Waiting []attnCard
	// Others is the Waiting on others lane, one line each.
	Others []attnCard
	// Tend is the To tend lines always drawn, and TendFolded the ones behind
	// Show all (needTendShown); TendTotal is how many there are in all.
	Tend, TendFolded []attnCard
	TendTotal        int
}

// needStripOf lays the model out as the strip. Within a lane the danger
// cards come first, then the model's order; an unclaimed task is drawn as
// danger, as its word is (taskwords.go), but keeps its place behind what
// waits for the owner's answer. While Waiting on you runs past
// one row of cards, To tend keeps its first needTendShown lines and folds
// the rest.
func needStripOf(cards []attnCard) needStrip {
	var st needStrip
	for _, c := range cards {
		switch {
		case c.Lane == laneOthers:
			st.Others = append(st.Others, c)
		case !c.Blocking:
			st.Tend = append(st.Tend, c)
		case len(c.Items) == 0:
			st.Waiting = append(st.Waiting, c)
		default:
			st.Waiting = append(st.Waiting, c.Items...)
			if rest := c.Count - len(c.Items); rest > 0 {
				st.Waiting = append(st.Waiting, attnCard{
					Kind: c.Kind, Sev: c.Sev, Icon: c.Icon, Count: rest, Blocking: true, Lane: c.Lane, ID: needMoreID,
					Title: "+" + strconv.Itoa(rest) + " more", Sub: c.Title, Href: c.Href, Linked: c.Linked,
				})
			}
		}
	}
	first := func(c attnCard) bool { return c.Sev == "danger" && c.Kind != needUnclaimed }
	dangerFirst := func(a, b attnCard) int {
		switch {
		case first(a) == first(b):
			return 0
		case first(a):
			return -1
		}
		return 1
	}
	slices.SortStableFunc(st.Waiting, dangerFirst)
	slices.SortStableFunc(st.Tend, dangerFirst)
	st.TendTotal = len(st.Tend)
	if len(st.Waiting) > needRowCards && len(st.Tend) > needTendShown {
		st.Tend, st.TendFolded = st.Tend[:needTendShown], st.Tend[needTendShown:]
	}
	return st
}

// Needs is the strip as it is drawn (needStripOf).
func (d overviewData) Needs() needStrip { return needStripOf(d.Attention) }

// overviewNext is where an inline action on the Overview returns: the
// Overview as this request asked for it (its window kept; its format and
// one-shot flash not), at the strip.
func overviewNext(r *http.Request) string {
	u := *r.URL
	q := u.Query()
	q.Del("format")
	q.Del("notice")
	q.Del("error")
	u.RawQuery = q.Encode()
	return safeNext(u.RequestURI()) + "#" + needsAnchor
}

// needAccessRequests is the pending access requests, while a project is
// locked (peer_auth) or read grants are on. Approving one is a passkey
// ceremony on its own page, so each request links there and acts on nothing.
func (s *Service) needAccessRequests(ctx context.Context, now time.Time) []attnCard {
	if s.cfg.Approvals == nil && !s.grantsOn(ctx) {
		return nil
	}
	pending, err := store.PendingAccessApprovals(ctx, s.db(ctx), now)
	if err != nil {
		s.logger.Warn("console: access requests for the needs strip", "error", err)
		return nil
	}
	if len(pending) == 0 {
		return nil
	}
	var projects []string
	items := make([]attnCard, 0, len(pending))
	for _, a := range pending {
		if !slices.Contains(projects, a.Project) {
			projects = append(projects, a.Project)
		}
		items = append(items, attnCard{
			ID: a.ID, Title: "Access request for " + cmp.Or(a.Project, "the global scope"),
			Sub:  "asked " + agoPhrase(a.RequestedAt) + " · approve or deny it on its page",
			Href: "/console/access/" + url.PathEscape(a.ID),
		})
	}
	return []attnCard{itemized(attnCard{
		Kind: needAccess, Sev: "warn", Icon: "lock",
		Title: plural(len(pending), "access request waits for you", "access requests wait for you"),
		Sub:   "for " + approval.JoinAnd(projects) + " · oldest " + agoPhrase(pending[0].RequestedAt),
		Href:  "/console/access",
	}, items)}
}

// needHeldWrites is the writes held for the owner: every held write while
// write screening is on, the restricted accounts' proposals while it is off
// and they wait there. Releasing one is read first on the Held screen.
func (s *Service) needHeldWrites(ctx context.Context) []attnCard {
	n := 0
	switch s.heldModeFor(s.effectiveFeatures(ctx)) {
	case heldScreening:
		held, err := store.CountPendingHolds(ctx, s.db(ctx))
		if err != nil {
			s.logger.Warn("console: held writes for the needs strip", "error", err)
			return nil
		}
		n = held
	case heldProposals:
		held, err := s.pendingProposals(ctx)
		if err != nil {
			s.logger.Warn("console: held proposals for the needs strip", "error", err)
			return nil
		}
		n = len(held)
	}
	if n == 0 {
		return nil
	}
	sub := "read each one, then release or discard it"
	if n == 1 {
		sub = "read it, then release or discard it"
	}
	return []attnCard{{
		Kind: needHeld, Sev: "warn", Icon: "pause", Count: n,
		Title: plural(n, "write held for your review", "writes held for your review"),
		Sub:   sub, Href: "/console/held",
	}}
}

// needLockDeclarations is the restricted accounts' lock declarations waiting
// for the owner (the repo-locks feature), each approved on its own card.
func (s *Service) needLockDeclarations(ctx context.Context, next string) []attnCard {
	locks, err := store.ListRepoLocks(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: lock declarations for the needs strip", "error", err)
		return nil
	}
	var items []attnCard
	for _, l := range locks {
		if l.State != core.RepoLockRequested {
			continue
		}
		sub := "declared "
		if l.Account != "" {
			sub += "by " + l.Account + " "
		}
		items = append(items, attnCard{
			ID: l.ID, Title: l.Title(), Sub: sub + agoPhrase(l.CreatedAt),
			Href: "/console/locks/" + url.PathEscape(l.ID),
			Action: &needAction{
				Label: "Approve", Icon: "check", Post: "/console/locks/" + url.PathEscape(l.ID) + "/approve",
				Fields: []needField{{"next", next}},
				Title:  "Make the declaration an active lock, which agents may then hold",
			},
		})
	}
	if len(items) == 0 {
		return nil
	}
	return []attnCard{itemized(attnCard{
		Kind: needLocks, Sev: "warn", Icon: "git-branch",
		Title: plural(len(items), "lock declaration waits for you", "lock declarations wait for you"),
		Sub:   "approve or discard each on Repo locks",
		Href:  "/console/locks",
	}, items)}
}

// needOpenGates is the open gates: the gates and the steps whose own gate is
// open, that wait on the owner, each a card of its own (gateItem), the one
// that has waited longest first; then those waiting on anyone else, named,
// as one line that opens the one gate, or the Tasks list's Waiting on
// others with plan steps shown, where the owner can still mark any of them
// as handled. A step that waits only because a gate blocks it is counted
// through that gate.
//
// A step in progress whose own gate waits on the owner is among them
// (ownerGateOpen): the agent that needs an answer gates the step it holds,
// keeps its claim and waits. held names those steps, so needClaims does not
// count one again as a lapsed or claimless claim (ownerNeed's rule).
func (s *Service) needOpenGates(ctx context.Context, now time.Time, next string) (cards []attnCard, held map[string]bool) {
	db := s.db(ctx)
	gates, err := store.AllGateTasks(ctx, db)
	if err != nil {
		s.logger.Warn("console: gates for the needs strip", "error", err)
		return nil, nil
	}
	gated, err := store.AllGatedTasks(ctx, db)
	if err != nil {
		s.logger.Warn("console: gated steps for the needs strip", "error", err)
		return nil, nil
	}
	started, err := store.AllTasksByStatus(ctx, db, core.TaskInProgress)
	if err != nil {
		s.logger.Warn("console: steps in progress for the needs strip", "error", err)
		return nil, nil
	}
	var mine, others []core.Task
	for _, b := range slices.Concat(gates, gated) {
		t := b.Task
		// A gate is open until it closes; a step waits on its own gate only
		// while that gate is open.
		if !t.IsGate() && !t.Gate.Open() {
			continue
		}
		if ownerGateOpen(t) {
			mine = append(mine, t)
		} else {
			others = append(others, t)
		}
	}
	held = map[string]bool{}
	for _, t := range started {
		// The gates in progress are among gates already.
		if !t.IsGate() && ownerGateOpen(t) {
			mine = append(mine, t)
			held[t.ID] = true
		}
	}
	if len(mine) > 0 {
		slices.SortStableFunc(mine, func(a, b core.Task) int { return a.CreatedAt.Compare(b.CreatedAt) })
		namer := s.sessionNamer(ctx)
		items := make([]attnCard, 0, len(mine))
		for _, t := range mine {
			holder := shortID(t.ClaimedBy)
			if l := holderLink(t.ClaimedBy, namer); l != nil && l.ID != "" {
				holder = l.Name
			}
			items = append(items, gateItem(t, now, holder, next))
		}
		cards = append(cards, itemized(attnCard{
			Kind: needGates, Sev: "warn", Icon: "flag",
			Title: plural(len(mine), "gate waits on you", "gates wait on you"),
			Sub:   "oldest: " + shownTitle(mine[0].Title) + " · " + agoPhrase(mine[0].CreatedAt),
			Href:  "/console/tasks",
		}, items))
	}
	if len(others) > 0 {
		card := attnCard{
			Kind: needGatesOthers, Sev: "info", Icon: "flag", Count: len(others),
			Title: plural(len(others), "gate waits on ", "gates wait on ") + gateHolders(others),
			Sub:   "the work behind them waits until they are handled",
			Href:  "/console/tasks?steps=1#" + taskGroupID(taskGroupWaiting),
		}
		if len(others) == 1 {
			card.Sub = shownTitle(others[0].Title)
			card.Href = "/console/tasks/" + url.PathEscape(others[0].ID)
		}
		cards = append(cards, card)
	}
	return cards, held
}

// gateItem is one gate waiting on the owner, as a card: the task, what it
// waits for, who holds it while it is in progress (holder, the claim's
// session as it is named), and Mark as handled. A gate that asks a question
// (its Decision) is drawn as that question, with a field for the answer
// beside the action; the answer posts as the gate's note, which the waiting
// agent reads. A gate that asks none keeps the one-click action.
//
// The form names the gate it shows (mark), so an answer never clears a gate
// that asks something else by the time it arrives (taskGateClear).
func gateItem(t core.Task, now time.Time, holder, next string) attnCard {
	mark := store.GateMark(t.Gate)
	item := attnCard{
		ID: t.ID, Title: shownTitle(t.Title), Sub: "waits on you",
		Href:     "/console/tasks/" + url.PathEscape(t.ID),
		Question: strings.Join(strings.Fields(t.Gate.Decision), " "),
		Action: &needAction{
			Label: "Mark as handled", Icon: "check", Post: "/console/tasks/" + url.PathEscape(t.ID) + "/gate/clear",
			Fields: []needField{{"next", next}, {"mark", mark}},
			Title:  "The gate is cleared: what waits on it goes ahead once nothing else blocks it",
		},
	}
	if t.Gate.What != "" {
		item.Sub += ": " + t.Gate.What
	}
	// A step in progress says what became of its claim: a live holder is
	// waiting for this answer; a lapsed or absent claim is the next thing
	// to settle once the gate is cleared.
	switch {
	case t.Status != core.TaskInProgress || t.IsGate():
	case t.ClaimLive(now):
		item.Sub += " · claimed by " + holder
	case t.ClaimedBy != "":
		item.Sub += " · claim lapsed, was " + holder
	default:
		item.Sub += " · in progress with no claim"
	}
	if item.Question != "" {
		item.Action.Answer = &needAnswer{
			Name: "note", Mark: mark, Max: gateAnswerMax,
			Label:       "Your answer to: " + item.Question,
			Placeholder: "Your answer: the agent reads it",
		}
		item.Action.Title = "The gate is cleared with your answer as its note, and what waits on it goes ahead once nothing else blocks it"
	}
	return item
}

// gateHoldersNamed is how many holders the others card names before it
// counts the rest: the title is one line of a strip card, and a deployment
// with many gates on many people once named 14 there.
const gateHoldersNamed = 3

// gateHolders names who the gates wait on, for the others card's title: the
// holders with the most gates first, a name spelled two ways counted once
// (the first spelling wins), and past gateHoldersNamed the first two named
// and the rest counted ("dana, lee and 5 others").
func gateHolders(gates []core.Task) string {
	type holder struct {
		name string
		n    int
	}
	var hs []holder
	at := map[string]int{}
	for _, t := range gates {
		name := cmp.Or(strings.TrimSpace(t.Gate.Who), "people")
		key := strings.ToLower(name)
		if i, ok := at[key]; ok {
			hs[i].n++
			continue
		}
		at[key] = len(hs)
		hs = append(hs, holder{name: name, n: 1})
	}
	slices.SortStableFunc(hs, func(a, b holder) int { return cmp.Compare(b.n, a.n) })
	names := make([]string, 0, gateHoldersNamed)
	for _, h := range hs {
		names = append(names, h.name)
		if len(names) == gateHoldersNamed {
			break
		}
	}
	if len(hs) > gateHoldersNamed {
		rest := len(hs) - (gateHoldersNamed - 1)
		return strings.Join(names[:gateHoldersNamed-1], ", ") + " and " + strconv.Itoa(rest) + " others"
	}
	return approval.JoinAnd(names)
}

// needPlanApprovals is the captured Claude Code plans presented and awaiting
// the owner's approval (the board's count: plan-status presented), each
// approved on its own card.
func (s *Service) needPlanApprovals(ctx context.Context, next string) []attnCard {
	captures, err := store.NotesByTag(ctx, s.db(ctx), "", plans.TagPlan)
	if err != nil {
		s.logger.Warn("console: plans awaiting approval for the needs strip", "error", err)
		return nil
	}
	var (
		items []attnCard
		slugs []string
	)
	for _, n := range captures {
		if !planAwaitsApproval(n) {
			continue
		}
		slug := plans.SlugFromTags(n.Tags)
		slugs = append(slugs, "plan:"+slug)
		sub := "awaits your approval"
		if n.Project != "" {
			sub += " · in " + n.Project
		}
		items = append(items, attnCard{
			ID: n.ID, Title: "plan:" + slug, Sub: sub + " · presented " + agoPhrase(n.Updated),
			Href: planHref(n.Project, slug),
			Action: &needAction{
				Label: "Approve", Icon: "check", Post: planApproveHref(n.Project, slug),
				Fields: []needField{{"next", next}},
				Title:  "Approve the plan, as Claude Code's approval would, and create its tracking task",
				// No route takes an approval back, so it asks first (the decision contract, follow.go).
				Confirm:      "Approve this plan? Its tracking task is created, and the console cannot take an approval back.",
				ConfirmLabel: "Approve it",
			},
		})
	}
	if len(items) == 0 {
		return nil
	}
	return []attnCard{itemized(attnCard{
		Kind: needPlans, Sev: "warn", Icon: "map",
		Title: plural(len(items), "plan awaits your approval", "plans await your approval"),
		Sub:   approval.JoinAnd(slugs),
		Href:  "/console/plans",
	}, items)}
}

// needClaims is the in-progress work no live agent carries, from Now's loose
// ends: the lapsed claims, then the claimless starts, each released on its
// own card. A release cannot be taken back (the store reopens the task and
// tells the session that held the claim, and nothing claims for a session
// again), so the card asks in the page first, as Release claim does on a
// Tasks row and on the task's page (the decision contract, follow.go); a
// live claim whose holder went quiet is not an item.
// The rest of a group is on the Tasks list, which every level offers and
// where Needs you holds each with its Release claim: the group's link lands
// there on the first of its claims (claimsAt), not at the list's top. A step
// whose own gate waits on the owner (gated, from needOpenGates) is a gate
// item and no claim here: it is counted once.
func needClaims(loose []nowLooseVM, gated map[string]bool, next string) []attnCard {
	var lapsed, claimless []attnCard
	var lapsedEnds, claimlessEnds []nowLooseVM
	for _, l := range loose {
		if gated[l.ID] {
			continue
		}
		item := attnCard{
			ID: l.ID, Title: shownTitle(l.Title),
			Href: "/console/tasks/" + url.PathEscape(l.ID),
			Action: &needAction{
				Label: "Release claim", Icon: "undo-2", Post: "/console/tasks/" + url.PathEscape(l.ID) + "/release",
				Fields: []needField{{"next", next}},
				Title:  "No live agent holds it: the task reopens for any agent to claim",
				// The words of the same button on a Tasks row (task_shared.html).
				Confirm:      "Release the claim on this task? It reopens for any agent to claim.",
				ConfirmLabel: "Release it",
			},
		}
		switch l.State {
		case "lapsed":
			item.Sub = "claim lapsed"
			if l.LapsedAt != nil {
				item.Sub += " " + agoPhrase(*l.LapsedAt)
			}
			if l.Holder != "" {
				item.Sub += " · claimed by " + l.Holder
			}
			lapsed, lapsedEnds = append(lapsed, item), append(lapsedEnds, l)
		case "claimless":
			item.Sub = "in progress with no claim"
			claimless, claimlessEnds = append(claimless, item), append(claimlessEnds, l)
		}
	}
	var out []attnCard
	if len(lapsed) > 0 {
		out = append(out, itemized(attnCard{
			Kind: needLapsed, Sev: "danger", Icon: "timer",
			Title: plural(len(lapsed), "claim lapsed", "claims lapsed"),
			Sub:   "their holders' leases ran out mid-task: release them, or let an agent reclaim them",
			Href:  claimsAt(lapsedEnds),
		}, lapsed))
	}
	if len(claimless) > 0 {
		out = append(out, itemized(attnCard{
			Kind: needUnclaimed, Sev: "danger", Icon: "timer",
			Title: plural(len(claimless), "task in progress with no claim", "tasks in progress with no claim"),
			Sub:   "marked in progress without a claim: release them so an agent can take them",
			Href:  claimsAt(claimlessEnds),
		}, claimless))
	}
	return out
}

// claimsAt is the Tasks list at the first of ends' claims as its Needs you
// draws them: a part's claims oldest-created first, ties by id, under the
// list's default sort (sortTaskRowsOldest), each row under its task's id
// (tasks.html's tl-<id>). The list leads Needs you with the gates, so a link
// to its top showed none of the claims while many gates waited. ends holds
// at least one.
func claimsAt(ends []nowLooseVM) string {
	first := slices.MinFunc(ends, func(a, b nowLooseVM) int {
		return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.ID, b.ID))
	})
	return "/console/tasks#tl-" + url.PathEscape(first.ID)
}

// needMishapReview is the agent-reported mishaps since the owner last marked
// them reviewed on the Mishaps screen (every report before the first review),
// at their true count. Reviewing them is reading them, so the item links
// there and its Mark reviewed clears it.
func (s *Service) needMishapReview(ctx context.Context) []attnCard {
	if s.cfg.Events == nil {
		return nil
	}
	n, at, reviewed, err := s.unreviewedMishaps(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: mishaps for the needs strip", "error", err)
		return nil
	}
	if n == 0 {
		return nil
	}
	sub := ""
	if latest, lerr := s.recentMishaps(ctx, 1); lerr == nil && len(latest) > 0 {
		m := latest[0]
		where := "global scope"
		if m.Project != "" {
			where = m.Project
		}
		sub = "latest "
		if m.Type != "" {
			sub += m.Type + " "
		}
		sub += agoPhrase(m.When) + " in " + where + " · "
	}
	if reviewed {
		sub += "since you marked them reviewed " + agoPhrase(at)
	} else {
		sub += "review recurrence, then mark them reviewed"
	}
	return []attnCard{{
		Kind: needMishaps, Sev: "danger", Icon: "triangle-alert", Count: n,
		Title: plural(n, "mishap to review", "mishaps to review"),
		Sub:   sub, Href: mishapsPath,
	}}
}

// needUpdate is an update that failed, rolled back or paused itself: the
// trouble banner's words (updateAlertFor), built from parsed versions and
// fixed words only.
func (s *Service) needUpdate(now time.Time) []attnCard {
	if s.cfg.Updates == nil {
		return nil
	}
	a := updateAlertFor(s.cfg.Updates.Status(), now)
	if a == nil {
		return nil
	}
	sev := "warn"
	if a.Danger {
		sev = "danger"
	}
	return []attnCard{{
		Kind: needUpdates, Sev: sev, Icon: "refresh-cw", Count: 1,
		Title: strings.TrimSuffix(a.Head, "."), Sub: a.Line, Href: updatesSectionHref,
	}}
}

// needBackup is backups in trouble: the backup service stopped, automatic
// backups failing or overdue (the every-page alert's words), no backup at
// all, or a newest backup older than a week.
func (s *Service) needBackup(now time.Time) []attnCard {
	if s.cfg.Backups == nil {
		return nil
	}
	st := s.cfg.Backups.Status()
	card := attnCard{Kind: needBackups, Sev: "warn", Icon: "archive", Count: 1, Href: backupsSectionHref}
	switch {
	case st.Stopped:
		card.Sev, card.Title = "danger", "Backups stopped"
		card.Sub = "the backup service stopped after an internal error; Settings says what to do"
	case st.Alert(now):
		a := backupAlertFor(st, now)
		card.Title, card.Sub = strings.TrimSuffix(a.Head, "."), a.Line
		if st.Failures >= 2 {
			card.Sev = "danger"
		}
	case st.LastBackup == nil && st.Running == nil:
		card.Title = "No backup yet"
		card.Sub = "automatic backups are off: back up now, or turn them on in Settings"
		if st.Settings.Auto {
			card.Sub = "the first automatic backup has not finished yet"
		}
	case st.LastBackup != nil && now.Sub(st.LastBackup.At) > backupOldAfter:
		card.Title = "The newest backup is " + strconv.Itoa(int(now.Sub(st.LastBackup.At)/(24*time.Hour))) + " days old"
		card.Sub = "made " + agoPhrase(st.LastBackup.At) + "; automatic backups are off"
		if st.Settings.Auto {
			card.Sub = "made " + agoPhrase(st.LastBackup.At) + "; automatic backups run " + everyWords(st.Settings.Every)
		}
	default:
		return nil
	}
	return []attnCard{card}
}

// needKnowledge is the knowledge queue: gardener proposals, what automatic
// apply applied, memories going stale, and momentum's finish lines.
func (s *Service) needKnowledge(ctx context.Context, in needsInput) []attnCard {
	var out []attnCard
	// The memories a pending proposal already acts on: the stale line says
	// how many of its memories are among them, so the two lines are never
	// read as two piles of work.
	proposed := map[string]bool{}
	if in.pending > 0 {
		sub := "waiting for review"
		// The oldest pending proposal is what makes the queue feel stale, and
		// PendingProposals is newest-first, so it is the last row. A failure here
		// costs the age line, not the card.
		if props, err := store.PendingProposals(ctx, s.db(ctx), ""); err != nil {
			s.logger.Warn("console: pending proposals for the needs strip", "error", err)
		} else if len(props) > 0 {
			sub = "oldest " + ago(props[len(props)-1].CreatedAt) + " · merges and retirements"
			for _, p := range props {
				for _, id := range proposalMemoryIDs(p) {
					proposed[id] = true
				}
			}
		}
		out = append(out, attnCard{
			Kind: needProposals, Sev: "warn", Icon: "sprout", Count: in.pending,
			Title: plural(in.pending, "gardener proposal waiting", "gardener proposals waiting"),
			Sub:   sub, Href: "/console/gardener",
		})
	}
	for _, c := range s.autoAppliedCards(ctx) {
		c.Kind = needAutoApplied
		out = append(out, c)
	}
	if in.staleUnseen > 0 {
		// The stale memories themselves: Retrieval's quiet-knowledge list (the
		// Memories library has no stale filter).
		out = append(out, attnCard{
			Kind: needStale, Sev: "info", Icon: "timer", Count: in.staleUnseen,
			Title: plural(in.staleUnseen, "memory going stale", "memories going stale"),
			Sub:   "not updated, not read and reached no agent in " + strconv.Itoa(in.staleDays) + "d · " + s.staleNext(ctx, in, proposed),
			Href:  "/console/retrieval#retrieval-pressure-title",
		})
	}
	// Momentum's finish-line cards close the strip: the only positive entry, so
	// the problems keep the lead. The briefing's plan-line emphasis reads the
	// same rollup (store.PlanRollup), so an agent and the owner read one story.
	finish, err := store.FinishLinePlans(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: finish-line plans for the needs strip", "error", err)
	}
	for _, p := range finish {
		out = append(out, attnCard{
			Kind: needFinishLine, Sev: "ok", Icon: "flag", Count: p.StepsLeft(), ID: planAnchor(p.Project, p.Slug),
			Title: p.Slug + ": " + p.FinishLinePhrase(),
			Sub:   "left: " + shownTitle(strings.Join(p.Remaining, " · ")),
			Href:  planHref(p.Project, p.Slug),
			Bar:   finishBar(p.PlanRollup),
		})
	}
	return out
}

// staleNext is what the stale line says to do. Its count is Retrieval's
// rows and stays so; when a pending gardener proposal already acts on some
// of those memories (proposed, by memory id), the line says how many, so
// they are not taken for work beyond the proposals line. A failed read
// costs that count, never the line.
func (s *Service) staleNext(ctx context.Context, in needsInput, proposed map[string]bool) string {
	const retire = "consider retiring"
	if len(proposed) == 0 {
		return retire
	}
	stale, err := store.StaleMemories(ctx, s.db(ctx), staleCutoff(in.now, in.staleDays))
	if err != nil {
		s.logger.Warn("console: stale memories for the needs strip", "error", err)
		return retire
	}
	n := 0
	for _, m := range stale {
		if proposed[m.ID] {
			n++
		}
	}
	switch {
	case n == 0:
		return retire
	case n == len(stale):
		return "a gardener proposal already waits for each"
	}
	return plural(n, "already has a gardener proposal", "already have a gardener proposal")
}

// ownerNext resolves where an owner's action returns when its form named a
// next: that console page, carrying the action's one-shot flash (param is
// "notice" or "error"), a flash it already carried dropped and its fragment
// kept last. A next that is absent, or that safeNext refuses, returns
// fallback exactly as it is, so a route that adopts it answers every other
// caller as before. The task actions resolve theirs the same way (taskNext).
func ownerNext(raw, fallback, param, msg string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	next := safeNext(raw)
	if next == "/console/" {
		return fallback
	}
	dest, frag, hasFrag := strings.Cut(next, "#")
	path, query, _ := strings.Cut(dest, "?")
	var kept []string
	for _, part := range strings.Split(query, "&") {
		if part == "" || strings.HasPrefix(part, "notice=") || strings.HasPrefix(part, "error=") {
			continue
		}
		kept = append(kept, part)
	}
	kept = append(kept, param+"="+url.QueryEscape(msg))
	out := path + "?" + strings.Join(kept, "&")
	if hasFrag {
		out += "#" + frag
	}
	return out
}
