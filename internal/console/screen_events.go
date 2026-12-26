package console

// Which events change which screen (plan:console-next G6).
//
// A page that is open and in sight draws itself again when the event stream
// carries an event (layout.html's live script). Until this table every event
// did that on every screen: a starred memory made a tab on Sessions and one on
// Locks fetch their whole view again. Now a screen says which events change
// what it shows, and a page skips the rest. The sidebar's badges do not depend
// on it: they travel on the stream itself (sse.go's counts frame).
//
// The table is keyed by the screen's registry ID (screens.go), beside the
// registry and not in it, and a guard test holds the two together: every
// screen has an entry, and no entry names an unknown screen or an unknown
// event kind.
//
// Nothing goes stale by omission:
//   - only the kinds this file sorts (the groups below) can be skipped. An
//     event of any other kind draws every screen again, as before, so a kind
//     added later, or one too rare to be worth sorting, needs no entry;
//   - a screen whose entry is everyEvent skips nothing, as before;
//   - a page that belongs to no screen with an entry skips nothing either.
//
// To write an entry, list a group when any page of the screen draws
// something an event of the group can change: the rows themselves, a count, a
// name, a state borrowed from another kind of item (a task row names its
// holder's session; a board message's ask follows its task's gate). When in
// doubt, list it. A screen that shows every kind of event (a feed, a pulse),
// or that nobody has gone through yet, is everyEvent.
//
// How it reaches a page: the stream names each sorted event's group on its
// row (sse.go), and the page's main element names the groups its screen does
// not list (pageData.LiveQuiet), which navigation.js reads. The names are
// short on purpose: every page carries a few.

import (
	"net/url"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/core"
)

// eventGroup is one group of sorted kinds: the kinds, and the name the
// stream and the pages know the group by.
type eventGroup struct {
	Name  string
	Kinds []core.EventKind
}

// The sorted kinds, grouped by what they change. These are the frequent ones:
// what agents record as they work. The transport rows (tool.call,
// hook.prompt) are not here because the live script never draws a page for
// them at all.
var (
	// Sessions starting and ending: the session rows, who is live, and every
	// place that names a session as a holder, a sender or a writer.
	evSessions = eventGroup{"sessions", []core.EventKind{core.EventSessionStarted, core.EventSessionEnded}}
	// Tasks: every change of a task, a claim and a gate included.
	evTasks = eventGroup{"tasks", []core.EventKind{core.EventTaskTransition, core.EventTaskFiled, core.EventTaskApproved}}
	// Plans: a captured plan's life, and a planning subagent's note.
	evPlans = eventGroup{"plans", []core.EventKind{
		core.EventPlanCaptured, core.EventPlanPresented, core.EventPlanApproved, core.EventPlanShipped,
		core.EventSubagentCaptured,
	}}
	// Memory writes: a memory written, replaced, archived or moved.
	evMemories = eventGroup{"memories", []core.EventKind{
		core.EventMemoryWritten, core.EventMemorySuperseded, core.EventMemoryArchived, core.EventMemoryMoved,
	}}
	// Note writes.
	evNotes = eventGroup{"notes", []core.EventKind{core.EventNoteWritten}}
	// Reads: what agents read and were reminded of. They change the reach and
	// use numbers and nothing else.
	evReads = eventGroup{"reads", []core.EventKind{
		core.EventMemoryRead, core.EventNoteRead, core.EventRuleMatched, core.EventRecallMiss,
		core.EventMemoryFirstReuse,
	}}
	// An injection is a read too, and it is also a session's prompt: a
	// session's first one titles its row.
	evInjected = eventGroup{"prompts", []core.EventKind{core.EventInjected}}
	// Stars, on any kind of item.
	evStars = eventGroup{"stars", []core.EventKind{core.EventFavoriteChanged}}
	// The message board's traffic. A conversation's request, opening and end
	// are not sorted: they draw every screen.
	evBoard = eventGroup{"board", []core.EventKind{core.EventBoardPosted, core.EventBoardDelivered, core.EventBoardRefused}}
	// Repo locks: the holds, the queue and the aliases. A declaration waiting
	// for the owner draws every screen (eventGroupFor).
	evLocks = eventGroup{"locks", []core.EventKind{core.EventRepoLockChanged}}
	// Research trials.
	evTrials = eventGroup{"trials", []core.EventKind{core.EventTrialRecorded}}
	// The gardener's applied proposals: they archive, merge and move
	// memories and notes, and settle plans.
	evGardener = eventGroup{"gardener", []core.EventKind{core.EventGardenerAction}}
	// Mishaps agents report as a session ends.
	evMishaps = eventGroup{"mishaps", []core.EventKind{core.EventAgentMishap}}
	// A screened write: recorded for every write while write screening is on.
	evScreened = eventGroup{"screened", []core.EventKind{core.EventMemoryScreened}}
	// Refused access (a fence, a peer account, a bad credential) and a hook
	// stage that failed open: only the screens that show every event draw
	// them, so no entry below lists either.
	evRefusals   = eventGroup{"refused", []core.EventKind{core.EventAccessRefused}}
	evHookErrors = eventGroup{"hookerr", []core.EventKind{core.EventHookError}}
)

// eventGroups is every group, in the order the pages list them.
var eventGroups = []eventGroup{
	evSessions, evTasks, evPlans, evMemories, evNotes, evReads, evInjected, evStars, evBoard,
	evLocks, evTrials, evGardener, evMishaps, evScreened, evRefusals, evHookErrors,
}

// everyEvent is the entry of a screen that any event may change: it skips
// nothing, which is what every screen did before this table.
var everyEvent = []eventGroup{{Name: "*"}}

// watch is an entry: the groups a screen lists.
func watch(groups ...eventGroup) []eventGroup { return groups }

// screenEvents says, per screen, which of the sorted kinds change what its
// pages show. See the top of the file for how to write an entry.
var screenEvents = map[string][]eventGroup{
	// Home adds its own entry beside its screen (inbox.go).
	// The Knowledge sky: the memories, what reached an agent and their
	// stars, what the vitals measure them against (the sessions, and what
	// each left behind), and the gardener's changes.
	skyScreenID: watch(evMemories, evReads, evInjected, evStars, evSessions, evNotes, evTrials, evGardener),
	// Now is the fleet's pulse, transport rows included.
	"now": everyEvent,
	// Interactions keeps its own feed.
	"interactions": everyEvent,
	// The reports, the sessions that filed them, the memories that name
	// them, and the proposals made of them.
	"mishaps": watch(evMishaps, evSessions, evMemories, evGardener),
	// The Diary draws itself.
	"diary": everyEvent,
	// A project's row and its workspace count nearly everything.
	"projects": everyEvent,
	// Plans, their steps and notes, the sessions at work on them, their
	// stars and the project switcher's, the locks that hold a step, and the
	// gardener's settlements.
	"plans": watch(evPlans, evTasks, evNotes, evSessions, evStars, evLocks, evGardener),
	// Tasks, the plans they are steps of, their holders, their stars and the
	// project switcher's, and the locks that hold one. The list names a plan
	// by its slug; a task's own page shows its title and is in
	// screenItemEvents.
	"tasks": watch(evTasks, evPlans, evSessions, evStars, evLocks),
	// The list: the sessions, what each holds and left behind (a task, a
	// plan, a memory, a note, a trial), and the prompt that titles a row.
	// It shows no star. A session's own page is in screenItemEvents.
	"sessions": watch(evSessions, evTasks, evPlans, evMemories, evNotes, evTrials, evGardener, evInjected),
	// The locks, their holders and the tasks they are held for.
	"locks": watch(evLocks, evSessions, evTasks),
	// The messages, their senders, and the task whose gate an ask follows.
	"board": watch(evBoard, evSessions, evTasks),
	// Memories, how often each surfaced and to whom, their stars and the
	// project switcher's, the gardener's changes, the screening verdicts and
	// the mishap reports that name one.
	"memories": watch(evMemories, evReads, evInjected, evStars, evGardener, evScreened, evMishaps),
	// Notes, the plans some of them are (with their steps), their stars and
	// the project switcher's, the gardener's changes and the screening
	// verdicts.
	"notes": watch(evNotes, evPlans, evTasks, evStars, evGardener, evScreened),
	// Reach and use: the reads, the corpus they are measured against, the
	// sessions and what they kept, and the proposals.
	"retrieval": watch(evReads, evInjected, evMemories, evNotes, evSessions, evTrials, evGardener),
	// The Gardener draws itself.
	"gardener": everyEvent,
	"held":     everyEvent,
	"labs":     watch(evTrials),
	// Trials, their stars, and the session that recorded one.
	"trials": watch(evTrials, evStars, evSessions),
	// System lights every kind of event; Privacy and Settings draw themselves.
	"system":   everyEvent,
	"privacy":  everyEvent,
	"settings": everyEvent,
	"search":   everyEvent,
	"context":  everyEvent,
	// The screens outside the registry (knownScreens).
	"access":    everyEvent,
	"approvers": everyEvent,
	"devices":   everyEvent,
	"warrants":  everyEvent,
	"families":  everyEvent,
}

// screenItemEvents is the entry of the pages below a screen's own address
// (an item's page), for the screens where those show more than the screen
// does. A screen missing here uses its screenEvents entry there too.
var screenItemEvents = map[string][]eventGroup{
	// A session's page shows everything the session did, and its star.
	"sessions": everyEvent,
	// A task's page shows its plan by the title of the plan's narrative note
	// (itemPlanCard), beside all the list shows.
	"tasks": watch(evTasks, evPlans, evNotes, evSessions, evStars, evLocks),
}

// eventGroupOf names the group that sorts kind, "" when none does: such an
// event draws every screen.
func eventGroupOf(kind core.EventKind) string {
	for _, g := range eventGroups {
		if slices.Contains(g.Kinds, kind) {
			return g.Name
		}
	}
	return ""
}

// eventGroupFor is eventGroupOf for one event. A repo lock's declaration that
// starts or stops waiting for the owner has no group: it puts a row into the
// Basic sidebar or takes it out (withWaitingLocks), which every page draws
// and the counts frame cannot (it fills the rows a page has). It is rare,
// unlike the holds and the queue moves the same kind records.
func eventGroupFor(e core.Event) string {
	if e.Kind == core.EventRepoLockChanged {
		switch action, _ := e.Payload["action"].(string); action {
		case core.RepoLockActionRequested, core.RepoLockActionApproved, core.RepoLockActionDiscarded:
			return ""
		}
	}
	return eventGroupOf(e.Kind)
}

// isEveryEvent reports whether an entry is everyEvent.
func isEveryEvent(groups []eventGroup) bool {
	return len(groups) == 1 && groups[0].Name == everyEvent[0].Name
}

// screenWatches returns the entry for a page of the screen id: item says the
// page lies below the screen's own address. found is false for an id with no
// entry.
func screenWatches(id string, item bool) (groups []eventGroup, found bool) {
	if item {
		if groups, found = screenItemEvents[id]; found {
			return groups, true
		}
	}
	groups, found = screenEvents[id]
	return groups, found
}

// quietGroups names the groups a page of the screen id leaves alone: an
// event of one of them does not draw the page again. It is empty, never nil,
// for a screen that skips nothing: everyEvent, or no entry at all.
func quietGroups(id string, item bool) []string {
	quiet := []string{}
	watched, found := screenWatches(id, item)
	if !found || isEveryEvent(watched) {
		return quiet
	}
	for _, g := range eventGroups {
		if !slices.ContainsFunc(watched, func(w eventGroup) bool { return w.Name == g.Name }) {
			quiet = append(quiet, g.Name)
		}
	}
	return quiet
}

// LiveQuiet is quietGroups for the page being drawn, as the layout writes it
// on the page's main element (data-live-quiet, the names space-separated; no
// attribute when nothing is quiet): the screen is the one the page says it
// is (Screen, else the nav entry it highlights), and the page is an item's
// when its address lies below the screen's. A page at an address that is
// neither the screen's nor below it skips nothing.
//
// The value is on the main element and not in the live script because the
// script is part of the shell every page shares, byte for byte; what differs
// from page to page belongs to the page. A patch answer carries the main
// element too, so after an in-place load the list is the new view's.
func (pd pageData) LiveQuiet() string {
	id := pd.Screen
	if id == "" {
		id = pd.Active
	}
	var sc screen
	for _, known := range knownScreens() {
		if known.ID == id {
			sc = known
			break
		}
	}
	if sc.ID == "" {
		return ""
	}
	path := pd.ReturnPath
	if u, err := url.Parse(pd.ReturnPath); err == nil {
		path = u.Path
	}
	switch {
	case path == sc.Href:
		return strings.Join(quietGroups(id, false), " ")
	case sc.holdsItem(path):
		return strings.Join(quietGroups(id, true), " ")
	}
	return ""
}
