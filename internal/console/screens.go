package console

// The screen registry: the ONE list of console screens every navigation surface
// derives from -- the sidebar and the phone drawer (layout.html ranges over it),
// the g-chords and the ? sheet (shell.js reads the rendered links), the
// palette's Jump to (search.js, likewise), the level banner, and the docs
// matrix. A new screen or nav entry is a registry entry with a minimum level;
// nothing else hand-maintains a list of screens.
//
// Levels REMOVE; they never rename or rearrange what remains. The registry
// order is the sidebar order at every level, and a screen's label is the same
// everywhere it appears. The g-chord keys belong to screens, not to
// positions: moving a screen never moves its key.

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// screen is one console screen.
type screen struct {
	// ID is the stable identifier: the pageData.Active key that highlights the
	// nav entry, and the id features.NavIDs name.
	ID string
	// Label is the owner-facing name, identical at every level.
	Label string
	// Icon is the lucide glyph the nav entry carries.
	Icon string
	// Href is where the screen lives.
	Href string
	// Items is where the screen's items live when that is not below Href:
	// Home's, whose own address every console path begins with.
	Items string
	// Group is the sidebar section heading; empty for the entries pinned below
	// the groups (Settings) and for screens with no nav row.
	Group string
	// Key is the g-chord (g then Key) that opens the screen.
	Key string
	// Min is the lowest level whose sidebar shows the screen. A screen is
	// reachable by URL at every level regardless.
	Min level
	// Feature is the optional feature owning the screen ("" = core). A screen
	// is visible iff its feature is on AND the level is at least Min.
	Feature features.Key
	// Badge names the navCounts field the entry's count shows ("" = none:
	// an inventory total is no badge), BadgeKind says what that number is
	// (every badge has one), and BadgeTitle is the count's tooltip.
	Badge      string
	BadgeKind  badgeKind
	BadgeTitle string
	// Class is an extra class on the nav link (Settings' nav-settings).
	Class string
	// NavRow is false for screens that are real pages with no sidebar entry
	// (Search, Context): the palette and the docs matrix still know them.
	NavRow bool
	// Purpose says what the screen is for in at most two sentences: the (i)
	// beside its title (pageAbout) and Help's This screen tab. Its first
	// sentence stands alone (brief): the palette's line for the screen and
	// the Experience card's.
	Purpose string
	// Doc is the guide's section on the screen, "<page>#<anchor>" of docs-src/
	// ("reference/console#mishaps"): where the (i)'s Read more leads (help.go).
	Doc string
	// Words are the glossary's terms the screen uses, for the same tab.
	Words []string
	// Scope is the search scope this screen owns ("" = none): the scope is
	// offered wherever the screen is visible (see searchScopesFor).
	Scope string
}

// badgeKind is what a sidebar number means (plan:console-ux-pass UX 13,
// plan:console-next H1). A number that never asks for anything trains the
// eye to ignore the ones that do, so the sidebar shows three kinds and no
// totals, and only the first asks.
type badgeKind string

const (
	// badgeQueue is something an agent or a plan waits on the owner for:
	// drawn as a pill while it is non-zero and not at all at zero. Any queue
	// the sidebar shows lights the collapsed rail's dot on its entry and the
	// phone bar's menu button (navSections.Waiting). A queue counts kinds of
	// the needs model's needBadges, the ones Home's head counts.
	badgeQueue badgeKind = "queue"
	// badgeTend is housekeeping the owner tends when there is time (the
	// gardener's proposals, the mishaps to review): its own size on its own
	// row, drawn quietly while it is non-zero and not at all at zero. It is
	// never an attention mark and never part of Home's count
	// (needTendBadges).
	badgeTend badgeKind = "tend"
	// badgePulse is a live reading (the agents live now): drawn quietly at
	// every value, dimmed at zero, and never an attention mark.
	badgePulse badgeKind = "pulse"
)

// Sidebar groups, in the owner's job order (plan:console-ux-pass UX 14, the
// owner's decision of 2026-11-21): what is happening, the work being followed
// (the owner's main job, so it comes before Knowledge), what the fleet knows
// and how it circulates, the research domain, and this machine. The Access
// group (groupAccess, below) goes ahead of all of them whenever it exists.
const (
	groupLive      = "Live"
	groupWork      = "Work"
	groupKnowledge = "Knowledge"
	groupResearch  = "Research"
	// groupServer is this machine's own picture: the parts of Seamless and
	// what agents can reach.
	groupServer = "Server"
)

// screens is the ordered registry: the sidebar order at every level.
var screens = []screen{
	// Home (inbox.go): the console's first screen, everything that waits on
	// the owner, decided in place. The same screen at every level. It has no
	// badge: its count is the queues' badges added up, and they are on the
	// rows below it.
	{ID: homeScreenID, Label: "Home", Icon: "inbox", Href: homePath, Items: homeItemsPath, Group: groupLive, Key: "o",
		Purpose: "Everything that waits on you, one item a row: read what it asks, then decide it here. Loose ends and housekeeping follow, and what you decided last.",
		Doc:     "reference/console#home", Words: []string{"waits on you", "Gate", "Held write", "Claim", "claim lapsed"},
		Min: levelBasic, NavRow: true},
	{ID: "now", Label: "Now", Icon: "radar", Href: "/console/now", Group: groupLive, Key: "n",
		Purpose: "Every live agent across every project, with the claims it holds. Around them: what they just produced, the loose ends nobody is carrying, and the work ready to pick up next.",
		Doc:     "reference/console#now", Words: []string{"Session", "claimed by", "claim lapsed", "Ready"},
		Min: levelStandard, NavRow: true, Badge: "now", BadgeKind: badgePulse, BadgeTitle: "Agents live now"},
	{ID: "interactions", Label: "Interactions", Icon: "activity", Href: "/console/interactions", Group: groupLive, Key: "i",
		Purpose: "A live stream of prompts, tool calls, context reaching agents, session changes and plan activity. The newest arrives at the top.",
		Doc:     "reference/console#interactions", Words: []string{"Session", "reached", "asked for"},
		Min: levelAdvanced, NavRow: true},
	// The Mishaps screen (mishaps.go): Basic, like Home's mishap line,
	// with the size of what there is to tend: the reports since the
	// owner last marked them reviewed -- the line's own count
	// (unreviewedMishaps). No agent waits on a review.
	{ID: "mishaps", Label: "Mishaps", Icon: "triangle-alert", Href: mishapsPath, Group: groupLive, Key: "f",
		Purpose: "What agents reported going wrong, what each report cost, and what to change so it stops. Hazard rates a kind of mishap by its type; impact is what one report actually cost.",
		Doc:     "reference/console#mishaps", Words: []string{"Session"},
		Min: levelBasic, NavRow: true, Badge: "mishaps", BadgeKind: badgeTend,
		BadgeTitle: "Mishaps reported since you last marked them reviewed"},
	// The Diary (diary.go): one entry per day of work. Basic, and the Work
	// group's first row, because "what happened today" is the first question
	// an owner who turns it on asks.
	{ID: "diary", Label: "Diary", Icon: "book-open", Href: "/console/diary", Group: groupWork, Key: "d",
		Purpose: "A page for each day of work: what was worked on, which agents did it, and what it took. Short question-and-answer sessions are folded away, and everything named opens beside the page.",
		Doc:     "reference/console#diary", Words: []string{"Session", "Agent time", "Model tokens"},
		Min: levelBasic, Feature: features.Diary, NavRow: true},
	// Projects, Plans and Tasks are Basic: following plans and tasks is the
	// owner's main job, and a new installation starts at Basic.
	{ID: "projects", Label: "Projects", Icon: "table-2", Href: "/console/projects", Group: groupWork, Key: "w",
		Purpose: "Where the work is: the live agents, plans and tasks of each project, and what needs you. Then what each project knows.",
		Doc:     "reference/console#projects", Words: []string{"Project", "Family", "Isolation", "Global"},
		Min: levelBasic, NavRow: true, Scope: "projects"},
	{ID: "plans", Label: "Plans", Icon: "map", Href: "/console/plans", Group: groupWork, Key: "p",
		Purpose: "Every project's plans, one card each, grouped by the state the plan is in. What needs you comes first, then what is in progress, stalled, ready and shipped.",
		Doc:     "reference/console#plans", Words: []string{"Plan", "Ready", "Gate", "claimed by"},
		Min: levelBasic, NavRow: true, Badge: "plans", BadgeKind: badgeQueue, BadgeTitle: "Plans awaiting your approval",
		Scope: "plans"},
	{ID: "tasks", Label: "Tasks", Icon: "list-checks", Href: "/console/tasks", Group: groupWork, Key: "t",
		Purpose: "The backlog: what waits on you first, then every project's tasks by state. Plan steps are a toggle away; filter by project, plan or text.",
		Doc:     "reference/console#tasks", Words: []string{"waits on you", "Gate", "Claim", "claim lapsed", "Lease", "Ready"},
		Min: levelBasic, NavRow: true, Badge: "tasks", BadgeKind: badgeQueue, Scope: "tasks",
		BadgeTitle: "Gates waiting on you, claims that lapsed, tasks in progress with no claim and proposed tasks awaiting your approval"},
	{ID: "sessions", Label: "Sessions", Icon: "terminal", Href: "/console/sessions", Group: groupWork, Key: "s",
		Purpose: "Every agent session: the ones running, and what each finished one found and left behind.",
		Doc:     "reference/console#sessions", Words: []string{"Session", "Finding", "Briefing", "kept"},
		Min: levelBasic, NavRow: true, Scope: "sessions"},
	// The repo locks (locks.go): every lock on a repository's refs, and the
	// declarations waiting for the owner. While one waits the screen is in
	// the sidebar at Basic too (withWaitingLocks).
	{ID: "locks", Label: "Repo locks", Icon: "git-branch", Href: "/console/locks", Group: groupWork, Key: "b",
		Purpose: "Locks that let agents on several machines take turns: on a repository's refs, or on one machine. An agent declares a lock once and holds it while it works; a hold lapses at the end of its lease.",
		Doc:     "reference/console#locks", Words: []string{"Repo locks", "Host lock", "Lease", "Landing queue"},
		Min: levelStandard, Feature: features.RepoLocks, NavRow: true, Badge: "locks", BadgeKind: badgeQueue,
		BadgeTitle: "Lock declarations waiting for you"},
	// The message board (board.go): every channel and message, read-only.
	// No badge: the board is the agents' channel and asks nothing of the
	// owner (what waits on the owner is a gate, counted on Tasks). Basic: an
	// owner who turns the board on at any level reads it.
	{ID: "board", Label: "Board", Icon: "message-square", Href: "/console/board", Group: groupWork, Key: "j",
		Purpose: "The messages agents' sessions send each other, to one session or a channel, drawn as conversations. You are its reader: what waits on you is a gate on a task, never a message.",
		Doc:     "reference/console#board", Words: []string{"Session", "Gate"},
		Min: levelBasic, Feature: features.MessageBoard, NavRow: true},
	{ID: "memories", Label: "Memories", Icon: "database", Href: "/console/memories", Group: groupKnowledge, Key: "m",
		Purpose: "What agents carry from one session to the next: constraints, decisions, runbooks and context.",
		Doc:     "reference/console#memories", Words: []string{"Memory", "Kind", "reached", "asked for", "Supersede", "Archive"},
		Min: levelBasic, NavRow: true, Scope: "memories"},
	{ID: "notes", Label: "Notes", Icon: "file-text", Href: "/console/notes", Group: groupKnowledge, Key: "e",
		Purpose: "Long-form work kept for later: research, meeting context, plans and other artifacts.",
		Doc:     "reference/console#notes", Words: []string{"Note", "Memory", "Plan"},
		Min: levelBasic, NavRow: true, Scope: "notes"},
	// The Knowledge sky (sky_page.go): the vitals and the star chart. Basic,
	// because the chart was on the first screen at every level; the vitals
	// are gated in the page (surfaces).
	{ID: skyScreenID, Label: "Knowledge sky", Icon: "sparkles", Href: skyPath, Group: groupKnowledge, Key: "q",
		Purpose: "Whether stored knowledge reaches your agents: every active memory as a star, placed by when it last reached one. The higher levels add how much reached them and what sessions kept, over a window you choose.",
		Doc:     "reference/console#knowledge-sky", Words: []string{"Memory", "Kind", "reached", "reach", "asked for", "kept"},
		Min: levelBasic, NavRow: true},
	{ID: "retrieval", Label: "Retrieval", Icon: "brain", Href: "/console/retrieval", Group: groupKnowledge, Key: "r",
		Purpose: "Which knowledge reached agent sessions, what that context cost, and which of it is going quiet.",
		Doc:     "reference/console#retrieval", Words: []string{"reached", "reach", "asked for", "Briefing", "Recall"},
		Min: levelAdvanced, NavRow: true},
	{ID: "gardener", Label: "Gardener", Icon: "sprout", Href: "/console/gardener", Group: groupKnowledge, Key: "g",
		Purpose: "Upkeep of what agents know: the gardener prepares changes, and none reaches your agents until it is applied.",
		Doc:     "reference/console#gardener", Words: []string{"Gardener", "Proposal", "Archive", "Supersede", "Reproject"},
		Min: levelBasic, NavRow: true, Badge: "proposals", BadgeKind: badgeTend, BadgeTitle: "Proposals waiting for your review"},
	// Basic, because an owner who turns write screening on at any level must
	// be able to reach what it holds.
	{ID: "held", Label: "Held writes", Icon: "pause", Href: "/console/held", Group: groupKnowledge, Key: "h",
		Purpose: "Agent writes kept out of briefings, recall and the gardener until you decide. Release one to let it land exactly as the agent wrote it; discard it to erase it.",
		Doc:     "reference/console#held", Words: []string{"Held writes", "Write screening", "Restricted local account"},
		Min: levelBasic, Feature: features.Screening, NavRow: true, Badge: "held", BadgeKind: badgeQueue,
		BadgeTitle: "Writes held for your review"},
	{ID: "labs", Label: "Labs", Icon: "flask-conical", Href: "/console/labs", Group: groupResearch, Key: "l",
		Purpose: "Lines of investigation, each with its outcomes and experiments in one place. A lab appears when its first trial is recorded.",
		Doc:     "reference/console#labs", Words: []string{"Lab", "Trial"},
		Min: levelStandard, Feature: features.Research, NavRow: true},
	{ID: "trials", Label: "Trials", Icon: "test-tube", Href: "/console/trials", Group: groupResearch, Key: "x",
		Purpose: "Experiments on record: what was expected, what happened, and the numbers. Newest first, grouped by lab.",
		Doc:     "reference/console#trials", Words: []string{"Trial", "Lab"},
		Min: levelStandard, Feature: features.Research, NavRow: true, Scope: "trials"},
	{ID: "system", Label: "System", Icon: "orbit", Href: "/console/system", Group: groupServer, Key: "y",
		Purpose: "Every part of Seamless on this server: whether it runs, and what it did in the last day. Open a part for the rest, and for how to turn on what is off.",
		Doc:     "reference/console#system", Words: []string{"Server", "Gardener", "Recall"},
		Min: levelStandard, NavRow: true},
	{ID: "privacy", Label: "Privacy", Icon: "shield", Href: "/console/privacy", Group: groupServer, Key: "v",
		Purpose: "What your agents can reach on this server, and what one could do if it were compromised. Then where each project's knowledge may go, and which fence or lock fits it.",
		Doc:     "reference/console#privacy", Words: []string{"Isolation", "Confidential", "Sealed", "locked project", "Restricted local account"},
		Min: levelStandard, NavRow: true},
	{ID: "settings", Label: "Settings", Icon: "settings", Href: "/console/settings", Key: ",",
		Purpose: "How much of the console you see, what is switched on, and how this installation is set up. The higher levels add what agents are briefed with and how the knowledge engine runs.",
		Doc:     "reference/console#settings", Words: []string{"Briefing", "Backup", "Gardener"},
		Min: levelBasic, NavRow: true, Class: "nav-settings"},
	// Real pages with no sidebar row.
	{ID: "search", Label: "Search", Icon: "search", Href: "/console/search",
		Purpose: "Everything the console can link to, in one query, with every filter and sort.",
		Doc:     "reference/console#search", Words: []string{"Recall", "Memory", "Note"},
		Min: levelBasic},
	{ID: "context", Label: "Context", Icon: "share-2", Href: "/console/context",
		Purpose: "How knowledge crosses project boundaries: global memory, shared parents, sibling families and splits.",
		Doc:     "reference/console#context", Words: []string{"Global", "Family", "Split", "Briefing"},
		Min: levelAdvanced},
}

// groupAccess is the sidebar section of the lock-only screens.
const groupAccess = "Access"

// lockScreens are the screens that exist only while peer_auth locks a project
// (Config.Approvals set): the access requests agents file at the lock, with
// the live leases and console unlocks, and the approver credentials that
// decide them. They are deliberately not in screens: a console with nothing
// locked has no such pages, so its sidebar, palette and docs matrix
// (LevelMatrix) never name them. withLockScreens places them, at every level,
// as the sidebar's first group: a waiting request is a blocked agent.
var lockScreens = []screen{
	{ID: "access", Label: "Access requests", Icon: "lock", Href: "/console/access", Group: groupAccess, Key: "a",
		Purpose: "Agents asking for a project they cannot reach: a locked one, or a confidential one they want to read. Approve one here, or in your own terminal with seam approve; nothing is granted until you do.",
		Doc:     "guides/peer-auth#requests", Words: []string{"locked project", "Approver", "Lease", "Confidential"},
		Min: levelBasic, NavRow: true, Badge: "access", BadgeKind: badgeQueue, BadgeTitle: "Access requests waiting for you"},
	{ID: "approvers", Label: "Approvers", Icon: "key-round", Href: "/console/approvers", Group: groupAccess, Key: "k",
		Purpose: "The passkeys and Touch ID keys that approve an agent's access to a locked project. A passkey also unlocks a project in this browser and changes a lock; a Touch ID key only approves agents' requests.",
		Doc:     "reference/console#approvers", Words: []string{"Approver", "locked project"},
		Min: levelBasic, NavRow: true},
}

// withLockScreens returns visible with the lock-only screens inserted ahead of
// the first group, so Access is the sidebar's first section, or visible
// itself when locked is false.
func withLockScreens(visible []screen, locked bool) []screen {
	if !locked {
		return visible
	}
	return slices.Concat(lockScreens, visible)
}

// withAccessScreens is withLockScreens when a project is locked; otherwise,
// with read grants on (isolation.requests) and no lock, it places only the
// Access requests screen, first as well -- there are no approver credentials
// to manage without peer_auth. Neither: visible itself.
func withAccessScreens(visible []screen, locked, grants bool) []screen {
	switch {
	case locked:
		return withLockScreens(visible, true)
	case grants:
		return slices.Concat(lockScreens[:1], visible)
	}
	return visible
}

// beforeTail inserts extra ahead of the pinned tail (the first nav row with
// no group: Settings).
func beforeTail(visible, extra []screen) []screen {
	at := len(visible)
	for i, sc := range visible {
		if sc.NavRow && sc.Group == "" {
			at = i
			break
		}
	}
	return slices.Concat(visible[:at:at], extra, visible[at:])
}

// offeredScreens is the sidebar's screen list for one request: the screens
// the feature state and level make visible, with the Held screen while
// restricted accounts' proposals wait there, Repo locks while a declaration
// waits for the owner, the Warrants screen, the
// Families screen (familiesNav says when), the Devices screen on a server
// that pairs devices, and the access screens while a project is locked or
// read grants are on. The sidebar is drawn from it (withChrome), and Home
// and the Knowledge sky offer a link only into a screen on it (linkOffer).
func (s *Service) offeredScreens(ctx context.Context, feats config.Features, lvl level) []screen {
	visible := s.withWaitingLocks(ctx, s.withProposalScreen(visibleScreens(feats, lvl), feats, lvl), feats, lvl)
	work := withWarrantsScreen(visible, s.warrantsOn(feats))
	families, shown := s.familiesNav(ctx, feats, lvl)
	server := withDevicesScreen(placeFamiliesScreen(work, families, shown), s.cfg.Devices != nil)
	return withAccessScreens(server, s.cfg.Approvals != nil, s.grantsOnWith(feats))
}

// withWaitingLocks offers Repo locks below its level, at its registry place,
// while a declaration waits for the owner: an agent is stopped until it is
// approved, so the owner reaches it at every level, and the badge that counts
// it is there for Home's head and the tab to agree with. At any other
// time, and at a level that shows the screen anyway, it is visible itself.
// A failed read costs the row, never the page.
func (s *Service) withWaitingLocks(ctx context.Context, visible []screen, feats config.Features, lvl level) []screen {
	locks, ok := screenByID("locks")
	if !ok || lvl >= locks.Min || !features.Enabled(feats, locks.Feature) {
		return visible
	}
	_, waiting, err := store.CountRepoLocks(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: lock declarations for the sidebar", "error", err)
		return visible
	}
	if waiting == 0 {
		return visible
	}
	out := make([]screen, 0, len(visible)+1)
	for _, sc := range screens {
		if sc.ID == locks.ID || slices.ContainsFunc(visible, func(v screen) bool { return v.ID == sc.ID }) {
			out = append(out, sc)
		}
	}
	return out
}

// linkOffer answers, for one request, whether a console link is offered: a
// link into a screen the sidebar hides at this level, or into a Settings
// section the Settings menu hides, is not (plan:console-ux-pass UX 12). Such
// a screen still opens by URL, under the level banner; a page simply does not
// send the owner there. A path no screen owns (an event page) is offered at
// every level.
type linkOffer struct {
	visible []screen
	lvl     level
}

// linkOfferFor is the request's linkOffer.
func (s *Service) linkOfferFor(ctx context.Context) linkOffer {
	return s.linkOfferAt(ctx, s.consoleLevel(ctx).Level)
}

// linkOfferAt is the linkOffer of a console at lvl. A JSON answer that names
// an address takes the highest level's: levels hide, and never change what a
// client reads.
func (s *Service) linkOfferAt(ctx context.Context, lvl level) linkOffer {
	return linkOffer{visible: s.offeredScreens(ctx, s.effectiveFeatures(ctx), lvl), lvl: lvl}
}

// knownScreens is every screen a console path can belong to: the registry,
// the lock-only screens, and the Devices, Warrants and Families screens.
func knownScreens() []screen {
	return slices.Concat(screens, lockScreens, []screen{devicesScreen, warrantsScreen, familiesScreen})
}

// offers reports whether href is a link this request offers. Anything but a
// console path is not.
func (o linkOffer) offers(href string) bool {
	u, err := url.Parse(href)
	if err != nil || !strings.HasPrefix(u.Path, "/console/") {
		return false
	}
	sc, ok := screenForPath(knownScreens(), u.Path)
	if !ok {
		return true
	}
	if !slices.ContainsFunc(o.visible, func(v screen) bool { return v.ID == sc.ID }) {
		return false
	}
	if sc.ID == "settings" {
		if sec, found := settingsSectionByID(u.Query().Get("s")); found && o.lvl < sec.Min {
			return false
		}
	}
	return true
}

// screenRegistry returns the ordered screens. The slice is a copy, so a caller
// cannot mutate the registry.
func screenRegistry() []screen { return slices.Clone(screens) }

// screenByID returns the registry entry for id; found is false for an unknown id.
func screenByID(id string) (screen, bool) {
	for _, sc := range screens {
		if sc.ID == id {
			return sc, true
		}
	}
	return screen{}, false
}

// screenLabel is the screen's name as the sidebar shows it, for a sentence
// that names the screen: "Held writes", not its nav id. An id without a
// screen reads as itself.
func screenLabel(id string) string {
	if sc, ok := screenByID(id); ok {
		return sc.Label
	}
	return titleWord(id)
}

// visibleAt reports whether the screen is offered at this level with this
// feature state: its feature is on (or it has none) AND the level reaches Min.
func (sc screen) visibleAt(feats config.Features, lvl level) bool {
	if sc.Feature != "" && !features.Enabled(feats, sc.Feature) {
		return false
	}
	return lvl >= sc.Min
}

// visibleScreens lists the screens offered at this level and feature state, in
// registry order.
func visibleScreens(feats config.Features, lvl level) []screen {
	out := make([]screen, 0, len(screens))
	for _, sc := range screens {
		if sc.visibleAt(feats, lvl) {
			out = append(out, sc)
		}
	}
	return out
}

// scopeScreen returns the screen that owns a search scope; found is false for
// "all" (every screen's) and for an unknown scope.
func scopeScreen(scope string) (screen, bool) {
	for _, sc := range screens {
		if sc.Scope != "" && sc.Scope == scope {
			return sc, true
		}
	}
	return screen{}, false
}

// navEntry is one rendered sidebar link: the screen plus this request's facts.
type navEntry struct {
	screen
	// Count is the badge number (meaningful only when Badge is set).
	Count int
	// Shown says the badge is drawn: a queue or a tend while it is non-zero,
	// a pulse at every value.
	Shown bool
	// LinkClass is the link's full class attribute value.
	LinkClass string
	// Current says this link is the page shown: the layout draws
	// aria-current="page" on it, beside the active class.
	Current bool
}

// waiting reports a queue with something in it: something an agent or a
// plan waits on the owner for. A tend never waits.
func (e navEntry) waiting() bool { return e.BadgeKind == badgeQueue && e.Count > 0 }

// navGroup is one sidebar section: a heading and its entries. The pinned tail
// (Settings) is the one group with no heading: the sidebar draws it below
// the scrolling sections, so it never scrolls away.
type navGroup struct {
	Label   string
	Pinned  bool
	Entries []navEntry
}

// navSections is the sidebar's sections, in order.
type navSections []navGroup

// Waiting counts the queues on the sidebar with something in them: non-zero,
// it marks the nav (data-waiting), which lights the phone bar's menu button.
// A queue the sidebar does not offer at this level or feature state is not
// on it, so it lights nothing.
func (ns navSections) Waiting() int {
	n := 0
	for _, g := range ns {
		for _, e := range g.Entries {
			if e.waiting() {
				n++
			}
		}
	}
	return n
}

// navGroups lays the visible screens with a nav row out as sidebar sections,
// in registry order, marking the active entry and filling each badge.
func navGroups(visible []screen, active string, counts navCounts) navSections {
	var out navSections
	for _, sc := range visible {
		if !sc.NavRow {
			continue
		}
		class := sc.Class
		if sc.ID == active {
			if class != "" {
				class += " "
			}
			class += "active"
		}
		entry := navEntry{screen: sc, LinkClass: class, Current: sc.ID == active}
		if sc.Badge != "" {
			entry.Count, _ = counts.count(sc.Badge)
			entry.Shown = sc.BadgeKind == badgePulse || entry.Count > 0
		}
		if len(out) == 0 || out[len(out)-1].Label != sc.Group {
			out = append(out, navGroup{Label: sc.Group, Pinned: sc.Group == ""})
		}
		last := &out[len(out)-1]
		last.Entries = append(last.Entries, entry)
	}
	return out
}

// count maps a registry Badge name to its navCounts field. found is false for a
// name no field answers -- a guard test holds every registry Badge to it, so the
// template never has to know the field list.
func (n navCounts) count(badge string) (int, bool) {
	switch badge {
	case "now":
		return n.Now, true
	case "tasks":
		return n.Tasks, true
	case "proposals":
		return n.Proposals, true
	case "plans":
		return n.Plans, true
	case "held":
		return n.Held, true
	case "access":
		return n.Access, true
	case "warrants":
		return n.Warrants, true
	case "locks":
		return n.Locks, true
	case "mishaps":
		return n.Mishaps, true
	default:
		return 0, false
	}
}

// surface is an in-page gate: an element woven into a screen a lower level
// shows, hidden below Min. Every {{if $.Level.AtLeast "..."}} in a template is
// one surface here -- register the phrase in the same change that adds the
// gate, exactly like features.Surfaces -- so the Experience cards and the docs
// matrix can say what each level adds without anyone transcribing it. A guard
// test holds each template's gates to its registered surfaces.
type surface struct {
	// Where names the page the surface lives on, as the owner reads it -- a
	// Settings surface names its section ("Settings › Features").
	Where string
	// Template is the file whose gate hides it (the guard's key).
	Template string
	// Label is the owner-facing phrase, read after Where: "Knowledge sky: the
	// vitals".
	Label string
	// Min is the lowest level that shows it.
	Min level
}

// surfaces is the in-page gate registry, grouped by page in sidebar order.
var surfaces = []surface{
	{Where: "Projects", Template: "projects.html", Label: "reach, the Reach sort and the Reach window", Min: levelStandard},
	{Where: "Projects", Template: "projects.html", Label: "the links to the Context screen", Min: levelAdvanced},
	{Where: "Sessions", Template: "sessions.html", Label: "the Kept filter", Min: levelStandard},
	{Where: "Sessions", Template: "sessions.html", Label: "the Sort menu", Min: levelStandard},
	{Where: "Sessions", Template: "session.html", Label: "a session's review signals", Min: levelStandard},
	{Where: "Memories", Template: "memories.html", Label: "the Reach and Asked for sorts", Min: levelStandard},
	{Where: "Memories", Template: "memories.html", Label: "the Never reached filter", Min: levelStandard},
	{Where: "Memories", Template: "memories.html", Label: "the asked-for score in the reader", Min: levelStandard},
	{Where: "Knowledge sky", Template: "sky.html", Label: "the observation window", Min: levelStandard},
	{Where: "Knowledge sky", Template: "sky.html", Label: "the vitals", Min: levelStandard},
	{Where: "Knowledge sky", Template: "sky.html", Label: "the memories that reached agents most", Min: levelStandard},
	{Where: "Gardener", Template: "gardener.html", Label: "the Type and Source filters", Min: levelStandard},
	{Where: "Gardener", Template: "gardener.html", Label: "the Hidden forever list", Min: levelStandard},
	{Where: "Gardener", Template: "gardener.html", Label: "Retarget on a proposal", Min: levelStandard},
	{Where: "Gardener", Template: "gardener.html", Label: "Hide forever on a proposal", Min: levelStandard},
	{Where: "Search", Template: "search.html", Label: "the Updated window", Min: levelStandard},
	{Where: "Search", Template: "search.html", Label: "the Sort control", Min: levelStandard},
	{Where: "Settings \u203a Features", Template: "settings_features.html", Label: "the source chip", Min: levelStandard},
	{Where: "Settings \u203a Features", Template: "settings_features.html", Label: "the agent tool names", Min: levelStandard},
	{Where: "Settings \u203a Workspaces", Template: "settings_workspaces.html", Label: "each repo route's host", Min: levelAdvanced},
	{Where: "Settings \u203a Workspaces", Template: "settings_workspaces.html", Label: "the repo routes with no project", Min: levelAdvanced},
	{Where: "Event pages", Template: "peek_event.html", Label: "the decoded payload fields", Min: levelAdvanced},
	{Where: "Event pages", Template: "peek_event.html", Label: "the raw payload", Min: levelAdvanced},
}

// surfacesAt lists the surfaces whose minimum level is exactly lvl.
func surfacesAt(lvl level) []surface {
	var out []surface
	for _, sf := range surfaces {
		if sf.Min == lvl {
			out = append(out, sf)
		}
	}
	return out
}
