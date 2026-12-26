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
	// Items is where the screen's items live when that is not below Href:
	// Home's, whose own address every console path begins with.
	Items string
	// Key is the g-chord (g then Key) that opens the screen. Every letter is
	// taken, so a screen may have none (Context, Search).
	Key string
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
		Purpose: "Everything that waits on you, one item a row: read what it asks, then decide it here. Loose ends and housekeeping follow, and what you decided last.",
		Doc:     "reference/console#home", Words: []string{"waits on you", "Gate", "Held write", "Claim", "claim lapsed"},
		Min: levelBasic, NavRow: true},
	{ID: "now", Label: "Now", Icon: "radar", Href: "/console/now", Key: "n",
		Purpose: "Every live agent across every project, with the claims it holds. Around them: what they just produced, the loose ends nobody is carrying, and the work ready to pick up next.",
		Doc:     "reference/console#now", Words: []string{"Session", "claimed by", "claim lapsed", "Ready"},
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
		Purpose: "Every project's plans, one card each, grouped by the state the plan is in. What needs you comes first, then what is in progress, stalled, ready and shipped.",
		Doc:     "reference/console#plans", Words: []string{"Plan", "Ready", "Gate", "claimed by"},
		Min: levelBasic, NavRow: true, Scope: "plans"},
	{ID: "tasks", Label: "Tasks", Icon: "list-checks", Href: "/console/tasks", Key: "t",
		Purpose: "The backlog: what waits on you first, then every project's tasks by state. Plan steps are a toggle away; filter by project, plan or text.",
		Doc:     "reference/console#tasks", Words: []string{"waits on you", "Gate", "Claim", "claim lapsed", "Lease", "Ready"},
		Min: levelBasic, NavRow: true, Scope: "tasks"},
	{ID: "sessions", Label: "Sessions", Icon: "terminal", Href: "/console/sessions", Key: "s",
		Purpose: "Every agent session: the ones running, and what each finished one found and left behind.",
		Doc:     "reference/console#sessions", Words: []string{"Session", "Finding", "Briefing", "kept"},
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
		Doc:     "reference/console#board", Words: []string{"Session", "Gate"},
		Min: levelBasic, Feature: features.MessageBoard, NavRow: true},
	{ID: "memories", Label: "Memories", Icon: "database", Href: "/console/memories", Key: "m",
		Purpose: "What agents carry from one session to the next: constraints, decisions, runbooks and context.",
		Doc:     "reference/console#memories", Words: []string{"Memory", "Kind", "reached", "asked for", "Supersede", "Archive"},
		Min: levelBasic, NavRow: true, Scope: "memories"},
	{ID: "notes", Label: "Notes", Icon: "file-text", Href: "/console/notes", Key: "e",
		Purpose: "Long-form work kept for later: research, meeting context, plans and other artifacts.",
		Doc:     "reference/console#notes", Words: []string{"Note", "Memory", "Plan"},
		Min: levelBasic, NavRow: true, Scope: "notes"},
	// The Knowledge sky (sky_page.go): the vitals and the star chart. Basic,
	// because the chart was on the first screen at every level; the vitals
	// are gated in the page (surfaces).
	{ID: skyScreenID, Label: "Knowledge sky", Icon: "sparkles", Href: skyPath, Key: "q",
		Purpose: "Whether stored knowledge reaches your agents: every active memory as a star, placed by when it last reached one. The higher levels add how much reached them and what sessions kept, over a window you choose.",
		Doc:     "reference/console#knowledge-sky", Words: []string{"Memory", "Kind", "reached", "reach", "asked for", "kept"},
		Min: levelBasic, NavRow: true},
	{ID: "retrieval", Label: "Retrieval", Icon: "brain", Href: "/console/retrieval", Key: "r",
		Purpose: "Which knowledge reached agent sessions, what that context cost, and which of it is going quiet.",
		Doc:     "reference/console#retrieval", Words: []string{"reached", "reach", "asked for", "Briefing", "Recall"},
		Min: levelAdvanced, NavRow: true},
	{ID: "gardener", Label: "Gardener", Icon: "sprout", Href: "/console/gardener", Key: "g",
		Purpose: "Upkeep of what agents know: the gardener prepares changes, and none reaches your agents until it is applied.",
		Doc:     "reference/console#gardener", Words: []string{"Gardener", "Proposal", "Archive", "Supersede", "Reproject"},
		Min: levelBasic, NavRow: true, Badge: "proposals", BadgeKind: badgeTend, BadgeTitle: "Proposals waiting for your review"},
	// Basic, because an owner who turns write screening on at any level must
	// be able to reach what it holds.
	{ID: "held", Label: "Held writes", Icon: "pause", Href: "/console/held", Key: "h",
		Purpose: "Agent writes kept out of briefings, recall and the gardener until you decide. Release one to let it land exactly as the agent wrote it; discard it to erase it.",
		Doc:     "reference/console#held", Words: []string{"Held writes", "Write screening", "Restricted local account"},
		Min: levelBasic, Feature: features.Screening, NavRow: true},
	{ID: "labs", Label: "Labs", Icon: "flask-conical", Href: "/console/labs", Key: "l",
		Purpose: "Lines of investigation, each with its outcomes and experiments in one place. A lab appears when its first trial is recorded.",
		Doc:     "reference/console#labs", Words: []string{"Lab", "Trial"},
		Min: levelStandard, Feature: features.Research, NavRow: true},
	{ID: "trials", Label: "Trials", Icon: "test-tube", Href: "/console/trials", Key: "x",
		Purpose: "Experiments on record: what was expected, what happened, and the numbers. Newest first, grouped by lab.",
		Doc:     "reference/console#trials", Words: []string{"Trial", "Lab"},
		Min: levelStandard, Feature: features.Research, NavRow: true, Scope: "trials"},
	{ID: "system", Label: "System", Icon: "orbit", Href: "/console/system", Key: "y",
		Purpose: "Every part of Seamless on this server: whether it runs, and what it did in the last day. Open a part for the rest, and for how to turn on what is off.",
		Doc:     "reference/console#system", Words: []string{"Server", "Gardener", "Recall"},
		Min: levelStandard, NavRow: true},
	{ID: "privacy", Label: "Privacy", Icon: "shield", Href: "/console/privacy", Key: "v",
		Purpose: "What your agents can reach on this server, and what one could do if it were compromised. Then where each project's knowledge may go, and which fence or lock fits it.",
		Doc:     "reference/console#privacy", Words: []string{"Isolation", "Confidential", "Sealed", "locked project", "Restricted local account"},
		Min: levelStandard, NavRow: true},
	{ID: "settings", Label: "Settings", Icon: "settings", Href: "/console/settings", Key: ",",
		Purpose: "How much of the console you see, what is switched on, and how this installation is set up. The higher levels add what agents are briefed with and how the knowledge engine runs.",
		Doc:     "reference/console#settings", Words: []string{"Briefing", "Backup", "Gardener"},
		Min: levelBasic, NavRow: true},
	// A page of the Library with no sidebar row: the field at the sidebar's
	// head opens it.
	{ID: "search", Label: "Search", Icon: "search", Href: "/console/search",
		Purpose: "Everything the console can link to, in one query, with every filter and sort.",
		Doc:     "reference/console#search", Words: []string{"Recall", "Memory", "Note"},
		Min: levelBasic},
	{ID: "context", Label: "Context", Icon: "share-2", Href: "/console/context",
		Purpose: "How knowledge crosses project boundaries: global memory, shared parents, sibling families and splits.",
		Doc:     "reference/console#context", Words: []string{"Global", "Family", "Split", "Briefing"},
		Min: levelAdvanced, NavRow: true},
}

// lockScreens are the screens that exist only while peer_auth locks a project
// (Config.Approvals set): the access requests agents file at the lock, with
// the live leases and console unlocks, and the approver credentials that
// decide them. They are deliberately not in screens: a console with nothing
// locked has no such pages, so its sidebar, palette and docs matrix
// (LevelMatrix) never name them. offered says when each exists (read grants
// bring the access requests without a lock), and then it shows at every level.
var lockScreens = []screen{
	{ID: "access", Label: "Access requests", Icon: "lock", Href: "/console/access", Key: "a",
		Purpose: "Agents asking for a project they cannot reach: a locked one, or a confidential one they want to read. Approve one here, or in your own terminal with seam approve; nothing is granted until you do.",
		Doc:     "guides/peer-auth#requests", Words: []string{"locked project", "Approver", "Lease", "Confidential"},
		Min: levelBasic, NavRow: true},
	{ID: "approvers", Label: "Approvers", Icon: "key-round", Href: "/console/approvers", Key: "k",
		Purpose: "The passkeys and Touch ID keys that approve an agent's access to a locked project. A passkey also unlocks a project in this browser and changes a lock; a Touch ID key only approves agents' requests.",
		Doc:     "reference/console#approvers", Words: []string{"Approver", "locked project"},
		Min: levelBasic, NavRow: true},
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
