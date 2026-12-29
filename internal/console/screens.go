package console

// The screen registry: the ONE list of console screens every navigation surface
// derives from -- the sidebar and the phone drawer (layout.html ranges over it),
// the g-chords and the ? sheet (shell.js reads the rendered links), the
// palette's Jump to (search.js, likewise), the level banner, and the docs
// matrix. A new screen is an entry here with a minimum level and its id in
// one place's line (places.go), which says where the sidebar lists it;
// nothing else hand-maintains a list of screens.
//
// Levels REMOVE; they never rename or rearrange what remains. The places'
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
	"github.com/arctop/seamless/internal/ownerneeds"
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
	// Items is where items of the screen live beside Href: Home's, whose own
	// address every console path begins with, and the trials of Labs.
	Items string
	// Took are the addresses of screens this one took in: they lead here, and
	// their items are its items.
	Took []string
	// Key is the g-chord (g then Key) that opens the screen. Every letter is
	// taken, so a screen may have none (Search).
	Key string
	// Also are the screen's own views with a letter and a search scope of
	// their own: the screens it took in keep what they had.
	Also []screenView
	// Min is the lowest level whose sidebar shows the screen. A screen is
	// reachable by URL at every level regardless.
	Min level
	// Feature is the optional feature owning the screen ("" = core). A screen
	// is visible iff its feature is on AND the level is at least Min.
	Feature features.Key
	// Badge names the navCounts field the entry's count shows ("" = none:
	// an inventory total is no badge), BadgeKind says what that number is
	// (every badge has one), and BadgeTitle is the count's tooltip. A screen's
	// badge is a tend: the queue and the pulse are places' (places.go).
	Badge      string
	BadgeKind  badgeKind
	BadgeTitle string
	// NavRow is false for a real page with no sidebar entry (Search): the
	// palette and the docs matrix still know it.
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

// screenView is one view of a screen: its g-chord (g then Key), the name and
// the address it opens, and the search scope it answers for.
type screenView struct{ Key, Label, Href, Scope string }

// libraryScreenID is the Library's list (library_list.go), which took in the
// Memories and the Notes screens.
const libraryScreenID = "library"

// badgeKind is what a sidebar number means (plan:console-ux-pass UX 13,
// plan:console-next H1). A number that never asks for anything trains the
// eye to ignore the ones that do, so the sidebar shows three kinds and no
// totals, and only the first asks.
type badgeKind string

const (
	// badgeQueue is what an agent or a plan waits on the owner for: drawn as
	// a pill while it is non-zero and not at all at zero. Home's row has the
	// one queue there is, and it counts everything Home's head counts
	// (ownerneeds.Kinds). It lights the collapsed rail's dot on the row and
	// the phone bar's menu button (navPlaces.Waiting).
	badgeQueue badgeKind = "queue"
	// badgeTend is housekeeping the owner tends when there is time (the
	// gardener's proposals, the mishaps to review): its own size on its own
	// row, drawn quietly while it is non-zero and not at all at zero. It is
	// never an attention mark and never part of Home's count
	// (needTendBadges).
	badgeTend badgeKind = "tend"
	// badgePulse is a live reading (the agents live now, on Agents' row):
	// drawn quietly at every value, dimmed at zero, and never an attention
	// mark.
	badgePulse badgeKind = "pulse"
)

// screens is the registry. The order the owner sees is the places'.
var screens = []screen{
	// Home (inbox.go): the console's first screen, everything that waits on
	// the owner, decided in place. The same screen at every level. Its number
	// is its place's badge (places.go).
	{ID: homeScreenID, Label: "Home", Icon: "inbox", Href: homePath, Items: homeItemsPath, Key: "o",
		Purpose: "One card is open: the decision that matters most right now, with why it is first and the keys that decide it. Around it, the next four, what moved since you caught up, who runs now and what to hand out next.",
		Doc:     "reference/console#home", Words: []string{"waits on you", "Gate", "Held write", "Claim", "claim lapsed"},
		Min: levelBasic, NavRow: true},
	{ID: "now", Label: "Now", Icon: "radar", Href: "/console/now", Key: "n",
		Purpose: "Every live agent in every project, a card each: how it stands, what it is doing, its claims and its last interactions. Under them: the loose ends nobody is carrying, the work ready to pick up next, and what was just produced.",
		Doc:     "reference/console#now", Words: []string{"Session", "live", "claimed by", "claim lapsed", "Ready"},
		Min: levelStandard, NavRow: true},
	{ID: "interactions", Label: "Interactions", Icon: "activity", Href: "/console/interactions", Key: "i",
		Purpose: "A live stream of prompts, tool calls, context reaching agents, session changes and plan activity. The newest arrives at the top.",
		Doc:     "reference/console#interactions", Words: []string{"Session", "reached", "asked for"},
		Min: levelAdvanced, NavRow: true},
	// The Mishaps screen (mishaps.go): Basic, like Home's mishap line,
	// with the size of what there is to tend: the reports since the
	// owner last marked them reviewed -- the line's own count
	// (unreviewedMishaps). No agent waits on a review.
	{ID: "mishaps", Label: "Mishaps", Icon: "triangle-alert", Href: mishapsPath, Key: "f",
		Purpose: "What agents reported going wrong, what each report cost, and what to change so it stops. Hazard rates a kind of mishap by its type; impact is what one report actually cost.",
		Doc:     "reference/console#mishaps", Words: []string{"Session"},
		Min: levelBasic, NavRow: true, Badge: "mishaps", BadgeKind: badgeTend,
		BadgeTitle: "Mishaps reported since you last marked them reviewed"},
	// The Diary (diary.go): one entry per day of work. Basic, and a place of
	// its own, because "what happened today" is the first question an owner
	// who turns it on asks.
	{ID: "diary", Label: "Diary", Icon: "book-open", Href: "/console/diary", Key: "d",
		Purpose: "A page for each day of work: what was worked on, which agents did it, and what it took. Short question-and-answer sessions are folded away, and everything named opens beside the page.",
		Doc:     "reference/console#diary", Words: []string{"Session", "Agent time", "Model tokens"},
		Min: levelBasic, Feature: features.Diary, NavRow: true},
	// Projects, Plans and Tasks are Basic: following plans and tasks is the
	// owner's main job, and a new installation starts at Basic.
	{ID: "projects", Label: "Projects", Icon: "table-2", Href: "/console/projects", Key: "w",
		Purpose: "Where the work is: the live agents, plans and tasks of each project, and what needs you. Then what each project knows.",
		Doc:     "reference/console#projects", Words: []string{"Project", "Family", "Isolation", "Global"},
		Min: levelBasic, NavRow: true, Scope: "projects"},
	{ID: "plans", Label: "Plans", Icon: "map", Href: "/console/plans", Key: "p",
		Purpose: "Every project's plans, one line each, grouped by the state the plan is in; a line opens in place to the plan's steps. What waits on you comes first, and Loose tasks and Shipped are the board's other two lenses.",
		Doc:     "reference/console#plans", Words: []string{"Plan", "Ready", "Gate", "claimed by"},
		Min: levelBasic, NavRow: true, Scope: "plans"},
	{ID: "tasks", Label: "Tasks", Icon: "list-checks", Href: "/console/tasks", Key: "t",
		Purpose: "The backlog outside a plan: what waits on you first, then every project's tasks by state. A plan's steps are read in Plans, and a search here finds a step too and leads to its plan.",
		Doc:     "reference/console#tasks", Words: []string{"waits on you", "Gate", "Claim", "claim lapsed", "Lease", "Ready"},
		Min: levelBasic, NavRow: true, Scope: "tasks"},
	{ID: "sessions", Label: "Sessions", Icon: "terminal", Href: "/console/sessions", Key: "s",
		Purpose: "Every agent session, named by what it did. A session's page says what it was asked, what it did, what it was given, what it cost, and whether it went wrong.",
		Doc:     "reference/console#sessions", Words: []string{"Session", "live", "idle", "Finding", "Briefing", "kept"},
		Min: levelBasic, NavRow: true, Scope: "sessions"},
	// The repo locks (locks.go): every lock on a repository's refs, and the
	// declarations waiting for the owner, each an item of Home at every level.
	{ID: "locks", Label: "Repo locks", Icon: "git-branch", Href: "/console/locks", Key: "b",
		Purpose: "Locks that let agents on several machines take turns: on a repository's refs, or on one machine. An agent declares a lock once and holds it while it works; a hold lapses at the end of its lease.",
		Doc:     "reference/console#locks", Words: []string{"Repo locks", "Host lock", "Lease", "Landing queue"},
		Min: levelStandard, Feature: features.RepoLocks, NavRow: true},
	// The message board (board.go): every channel and message, read-only.
	// No badge: the board is the agents' channel and asks nothing of the
	// owner (what waits on the owner is a gate, an item of Home). Basic: an
	// owner who turns the board on at any level reads it.
	{ID: "board", Label: "Board", Icon: "message-square", Href: "/console/board", Key: "j",
		Purpose: "The messages agents' sessions send each other, to one session or a channel, drawn as conversations. You are its reader: what waits on you is a gate on a task, never a message.",
		Doc:     "reference/console#board", Words: []string{"Session", "live", "Gate"},
		Min: levelBasic, Feature: features.MessageBoard, NavRow: true},
	// The one list of what agents keep. It took in the Memories and the Notes
	// screens: their addresses lead to it with the type set, their pages are
	// its pages, and their letters open it at each type.
	{ID: libraryScreenID, Label: "Memories and notes", Icon: "database", Href: libraryPath,
		Took: []string{memoriesListPath, notesListPath},
		Also: []screenView{
			{Key: "m", Label: "Memories", Href: libraryPath + "?type=" + libTypeMemories, Scope: "memories"},
			{Key: "e", Label: "Notes", Href: libraryPath + "?type=" + libTypeNotes, Scope: "notes"},
		},
		Purpose: "What agents keep: memories, which they carry from one session to the next, and notes, the longer write-ups. Select rows to archive, star, move or merge them together.",
		Doc:     "reference/console#memories-and-notes", Words: []string{"Memory", "Note", "Kind", "reached", "asked for", "Supersede", "Archive"},
		Min: levelBasic, NavRow: true},
	// The Knowledge sky (sky_page.go): the vitals and the star chart. Basic,
	// because the chart was on the first screen at every level; the vitals
	// are gated in the page (surfaces).
	{ID: skyScreenID, Label: "Knowledge sky", Icon: "sparkles", Href: skyPath, Key: "q",
		Purpose: "Whether stored knowledge reaches your agents: every active memory as a star, placed by when it last reached one. The higher levels add how much reached them and what sessions kept, over a window you choose.",
		Doc:     "reference/console#knowledge-sky", Words: []string{"Memory", "Kind", "reached", "reach", "asked for", "kept"},
		Min: levelBasic, NavRow: true},
	{ID: "gardener", Label: "Review", Icon: "sprout", Href: "/console/gardener", Key: "g",
		Purpose: "What is wrong with the stored knowledge, cause by cause, then the gardener's proposals grouped by why each was raised. Decide a group at once or read one's evidence first: nothing changes until applied, and Undo takes it back.",
		Doc:     "reference/console#gardener", Words: []string{"Gardener", "Proposal", "Archive", "Supersede", "Reproject"},
		Min: levelBasic, NavRow: true, Badge: "proposals", BadgeKind: badgeTend, BadgeTitle: "Proposals waiting for your review"},
	// Basic, because an owner who turns write screening on at any level must
	// be able to reach what it holds.
	{ID: "held", Label: "Held writes", Icon: "pause", Href: "/console/held", Key: "h",
		Purpose: "Agent writes kept out of briefings, recall and the gardener until you decide. Release one to let it land exactly as the agent wrote it; discard it to erase it.",
		Doc:     "reference/console#held", Words: []string{"Held writes", "Write screening", "Restricted local account"},
		Min: levelBasic, Feature: features.Screening, NavRow: true},
	// Labs (labs.go): each lab with its trials, and one of either in the
	// reader. The Trials screen is part of it since plan:console-next S8, and
	// a trial's page keeps its address.
	{ID: "labs", Label: "Labs", Icon: "flask-conical", Href: labsPath, Items: trialsPath, Key: "l",
		Purpose: "Experiments on record, lab by lab: what was expected, what happened, and the numbers. A lab is one line of investigation, and appears when its first trial is recorded.",
		Doc:     "reference/console#labs", Words: []string{"Lab", "Trial"},
		Min: levelStandard, Feature: features.Research, NavRow: true, Scope: "trials"},
	// Settings (settings_frame.go): its sections are a registry of their own
	// (settings_sections.go), and System, Privacy, Families, Devices and
	// Approvers are among them.
	{ID: "settings", Label: "Settings", Icon: "settings", Href: "/console/settings", Key: ",",
		Purpose: "How much of the console you see, what is switched on, and how this installation is set up. The higher levels add the server's parts, privacy, what agents are briefed with and the knowledge engine.",
		Doc:     "reference/console#settings", Words: []string{"Briefing", "Backup", "Gardener"},
		Min: levelBasic, NavRow: true},
	// A page of the Library with no sidebar row: the field at the sidebar's
	// head opens it.
	{ID: "search", Label: "Search", Icon: "search", Href: "/console/search",
		Purpose: "Everything the console can link to, in one query, with every filter and sort.",
		Doc:     "reference/console#search", Words: []string{"Recall", "Memory", "Note"},
		Min: levelBasic},
}

// mergedScreens are screens that are part of another now: no list of screens
// has them, and the things that still go by their id find their name and level
// here (screenByID). A project's Context tab is the Context screen for one
// project; the research feature still names Trials among its screens.
var mergedScreens = []screen{
	{ID: "context", Label: "Context", Icon: "share-2", Href: contextPath, Min: levelAdvanced},
	{ID: "trials", Label: "Trials", Icon: "test-tube", Href: trialsPath, Key: "x", Min: levelStandard, Feature: features.Research},
}

// lockScreens are the screens that exist only while agents may have to ask the
// owner for a project: the access requests agents file, with the live leases
// and console unlocks (the credentials that decide them are Settings'
// Approvers section). They are deliberately not in screens: a console with
// nothing locked has no such page, so its sidebar, palette and docs matrix
// (LevelMatrix) never name it. offered says when it exists (read grants
// bring the access requests without a lock), and then it shows at every level.
var lockScreens = []screen{
	{ID: "access", Label: "Access requests", Icon: "lock", Href: "/console/access", Key: "a",
		Purpose: "Agents asking for a project they cannot reach: a locked one, or a confidential one they want to read. Approve one here, or in your own terminal with seam approve; nothing is granted until you do.",
		Doc:     "guides/peer-auth#requests", Words: []string{"locked project", "Approver", "Lease", "Confidential"},
		Min: levelBasic, NavRow: true},
}

// linkOffer answers, for one request, whether a console link is offered: a
// link into a screen the sidebar hides at this level, or into a Settings
// section the Settings menu hides, is not (plan:console-ux-pass UX 12). Such
// a screen still opens by URL, under the level banner; a page simply does not
// send the owner there. A path no screen owns (an event page) is offered at
// every level.
type linkOffer struct {
	visible  []screen
	sections []settingsSection
	lvl      level
}

// linkOfferFor is the request's linkOffer.
func (s *Service) linkOfferFor(ctx context.Context) linkOffer {
	return s.linkOfferAt(ctx, s.consoleLevel(ctx).Level)
}

// linkOfferAt is the linkOffer of a console at lvl. A JSON answer that names
// an address takes the highest level's: levels hide, and never change what a
// client reads.
func (s *Service) linkOfferAt(ctx context.Context, lvl level) linkOffer {
	feats := s.effectiveFeatures(ctx)
	return linkOffer{visible: s.offeredScreens(ctx, feats, lvl), sections: s.offeredSections(ctx, feats, lvl), lvl: lvl}
}

// offers reports whether href is a link this request offers. Anything but a
// console path is not.
func (o linkOffer) offers(href string) bool {
	u, err := url.Parse(href)
	if err != nil || !strings.HasPrefix(u.Path, "/console/") {
		return false
	}
	// Retrieval's charts, by the address it had or by Review's, are a fold
	// Review offers at Advanced (ledger.go): below that no page sends the
	// owner there.
	if u.Path == retrievalPath || (u.Path == "/console/gardener" && u.Query().Has("charts")) {
		return o.lvl >= levelAdvanced
	}
	if sec, ok := settingsSectionAt(u); ok {
		return slices.ContainsFunc(o.sections, func(v settingsSection) bool { return v.ID == sec.ID })
	}
	sc, ok := screenForPath(knownScreens(), u.Path)
	return !ok || slices.ContainsFunc(o.visible, func(v screen) bool { return v.ID == sc.ID })
}

// screenRegistry returns the ordered screens. The slice is a copy, so a caller
// cannot mutate the registry.
func screenRegistry() []screen { return slices.Clone(screens) }

// screenByID returns the registry entry for id, one that is part of another
// screen now included; found is false for an unknown id.
func screenByID(id string) (screen, bool) {
	for _, sc := range slices.Concat(screens, mergedScreens) {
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

// scopeScreen returns the screen that owns a search scope, under the name of
// its view where the scope is one's (screen.Also); found is false for "all"
// (every screen's) and for an unknown scope.
func scopeScreen(scope string) (screen, bool) {
	for _, sc := range screens {
		if sc.Scope != "" && sc.Scope == scope {
			return sc, true
		}
		for _, v := range sc.Also {
			if v.Scope == scope {
				sc.Label = v.Label
				return sc, true
			}
		}
	}
	return screen{}, false
}

// count maps a registry Badge name to its navCounts field. found is false for a
// name no field answers -- a guard test holds every registry Badge to it, so the
// template never has to know the field list.
func (n navCounts) count(badge string) (int, bool) {
	switch badge {
	case "needs":
		return n.Needs.Total(ownerneeds.Kinds...), true
	case "now":
		return n.Now, true
	case "proposals":
		return n.Proposals, true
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
	{Where: "Projects", Template: "projects.html", Label: "the links to how knowledge crosses projects", Min: levelAdvanced},
	{Where: "Sessions", Template: "sessions.html", Label: "the Kept filter", Min: levelStandard},
	{Where: "Sessions", Template: "sessions.html", Label: "the Sort menu", Min: levelStandard},
	{Where: "Sessions", Template: "session.html", Label: "a session's review signals", Min: levelStandard},
	{Where: "Memories and notes", Template: "library_shared.html", Label: "the Reach and Asked for sorts", Min: levelStandard},
	{Where: "Memories and notes", Template: "library_shared.html", Label: "the Never reached filter", Min: levelStandard},
	{Where: "Memories and notes", Template: "library_item.html", Label: "the asked-for score on a memory's page", Min: levelStandard},
	{Where: "Knowledge sky", Template: "sky.html", Label: "the observation window", Min: levelStandard},
	{Where: "Knowledge sky", Template: "sky.html", Label: "the vitals", Min: levelStandard},
	{Where: "Knowledge sky", Template: "sky.html", Label: "the memories that reached agents most", Min: levelStandard},
	{Where: "Review", Template: "gardener.html", Label: "the Hidden forever list", Min: levelStandard},
	{Where: "Review", Template: "gardener.html", Label: "Retarget on a proposal", Min: levelStandard},
	{Where: "Review", Template: "gardener.html", Label: "Hide forever on a proposal", Min: levelStandard},
	{Where: "Review", Template: "gardener.html", Label: "Retrieval's charts, a fold under the ledger", Min: levelAdvanced},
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
