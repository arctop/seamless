package console

// Home's getting-started path (plan:console-next S9): five lines, from "it is
// running" to "what one session learned reached the next one". Each line ticks
// from a fact the store holds, by itself, through the live refresh every
// screen has; a line whose fact is not there says what it waits for. Nothing
// here guesses, and no model is asked.
//
// The path has three shapes, and one flag ends all of them (the welcome flag of
// the console_level row, so it is the installation's and not a browser's):
//
//   - open: above Home's queue on an install whose agents are new to it. The
//     first line with no tick is unfolded; the others are one line each.
//   - done: all five ticked within the last firstRunSeen, so the owner who
//     watches sees the last one tick. The level and feature choice is unfolded
//     under it.
//   - folded: one line saying what works, on an install that already had data
//     (all five ticked for longer than that, the first session older than
//     firstRunFor, or the console_level row the upgrade seeded). The same
//     choice is under its fold.
//
// Hide, Done, or a level picked once the path is no longer open sets the flag.
// Once it is set nothing below is read again. A level picked while the path is
// open changes the level alone (storeLevel).
//
// The level and the optional features are offered at the path's end (owner
// directive of 2026-10-31: every optional feature is offered where a new owner
// makes choices), one line a feature from the registry, so a new feature
// appears by itself. They ride on the level's own form, so a tick is never lost
// to a press on another form.

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// The path's shapes (firstRun.State).
const (
	firstRunOpen   = "open"
	firstRunDone   = "done"
	firstRunFolded = "folded"
)

const (
	// firstRunFor is how long after its first session an install is still
	// new: later, an unfinished path folds to the one line too.
	firstRunFor = 7 * 24 * time.Hour
	// firstRunSeen is how long a finished path stands with its ticks before
	// it folds.
	firstRunSeen = time.Hour
	// firstRunPrompt is what the owner hands the agent to teach it one thing.
	// It holds in any repository, so it can be pasted as it stands.
	firstRunPrompt = "Save this to Seamless as a constraint: run the tests before every commit."
	// firstRunHidden answers hiding a path that was still under way.
	firstRunHidden = "Getting started is hidden. Its five lines are in Help, under Quickstart."
)

// HookSetup is an agent client on this computer that has no current Seamless
// hooks, so none of its sessions reaches the daemon, and the command that sets
// them up. The daemon answers it from doctor's own checks (Config.HookSetup).
type HookSetup struct {
	Client, Command string
}

// firstRun is the path as Home draws it (home_shared.html, "home-first-run").
type firstRun struct {
	State string
	// Steps are the five lines, Ticked how many are done. Empty when folded.
	Steps  []firstRunStep
	Ticked int
	// Line is the folded path's one line.
	Line   string
	Choice firstRunChoice
}

// firstRunStep is one line.
type firstRunStep struct {
	ID, Title string
	// State is "done", "now" (the one that is open) or "todo".
	State string
	// Did is what happened, with At its moment and Link the way to see it.
	Did, Link, Href string
	At              time.Time
	// Waits is the fact the line waits for. How, Copies and Note are what to
	// do about it, drawn in the open line alone.
	Waits, How string
	Copies     []firstRunCopy
	Note       string
	// Hooks are the clients whose sessions cannot reach this daemon yet.
	Hooks []HookSetup
}

// firstRunCopy is something to paste, whole.
type firstRunCopy struct {
	Label, Text string
}

// firstRunChoice is the level and the optional features, offered at the end.
type firstRunChoice struct {
	// Seeded marks an install the upgrade set to Advanced.
	Seeded   bool
	Cards    []levelCard
	Features []firstRunFeature
	// On counts the features that are on; ID names the list by which of them
	// are offered, so a change of that draws a new list.
	On int
	ID string
}

// firstRunFeature is one optional feature's line.
type firstRunFeature struct {
	Key, Field, Label, Line string
	On                      bool
	// Needs says why the box is not there: ticked, it would turn on nothing.
	Needs string
}

// firstRunFor builds the path for this request, nil once the flag is set. A
// read that fails costs the path, never the page.
func (s *Service) firstRunFor(ctx context.Context, facts store.HealthFacts, lvl levelState, now time.Time) *firstRun {
	if lvl.Welcomed {
		return nil
	}
	state, got, err := s.firstRunFacts(ctx, facts, lvl, now)
	if err != nil {
		s.logger.Warn("console: getting started", "error", err)
		return nil
	}
	fr := &firstRun{State: state, Choice: s.firstRunChoiceFor(s.effectiveFeatures(ctx), lvl)}
	if state == firstRunFolded {
		fr.Line = s.firstRunLine(ctx, facts, now)
		return fr
	}
	fr.Steps = s.firstRunSteps(facts, got)
	for _, st := range fr.Steps {
		if st.State == "done" {
			fr.Ticked++
		}
	}
	return fr
}

// firstRunIsOpen reports whether the path is still under way: a level picked
// now does not end it.
func (s *Service) firstRunIsOpen(ctx context.Context) bool {
	lvl := s.consoleLevel(ctx)
	if lvl.Welcomed {
		return false
	}
	facts, err := store.GetHealthFacts(ctx, s.db(ctx))
	if err == nil {
		var state string
		if state, _, err = s.firstRunFacts(ctx, facts, lvl, time.Now()); err == nil {
			return state == firstRunOpen
		}
	}
	s.logger.Warn("console: getting started", "error", err)
	return false
}

// storeLevel stores a level the owner picked, wherever they picked it. It ends
// the path like Hide does, except while the path is still under way: the
// level is not what that is about, and the lines go on.
func (s *Service) storeLevel(ctx context.Context, l level) error {
	if s.firstRunIsOpen(ctx) {
		return store.ChooseConsoleLevel(ctx, s.writeDB(), l.String())
	}
	return store.SetConsoleLevel(ctx, s.writeDB(), l.String(), store.ConsoleLevelChosen)
}

// firstRunGot is the facts the path reads beside the health strip's.
type firstRunGot struct {
	session  *store.FirstSession
	memory   *store.FirstMemory
	returned *store.MemoryReturn
}

// firstRunFacts reads the facts and says which shape they make. Each is asked
// for only when the one before it is there, and none of the last two on an
// install that is past its first days.
func (s *Service) firstRunFacts(ctx context.Context, facts store.HealthFacts, lvl levelState, now time.Time) (state string, got firstRunGot, err error) {
	if lvl.Source == store.ConsoleLevelSeeded {
		return firstRunFolded, got, nil
	}
	db := s.db(ctx)
	if got.session, err = store.FirstAgentSession(ctx, db); err != nil {
		return "", got, err
	}
	switch {
	case got.session == nil && len(facts.Clients) > 0: // sessions from before the log
		return firstRunFolded, got, nil
	case got.session != nil && now.Sub(got.session.At) > firstRunFor:
		return firstRunFolded, got, nil
	}
	if got.memory, err = store.FirstAgentMemory(ctx, db); err != nil || got.memory == nil {
		return firstRunOpen, got, err
	}
	if got.returned, err = store.FirstMemoryReturn(ctx, db, got.memory.At); err != nil {
		return "", got, err
	}
	switch {
	case got.session == nil || got.returned == nil || !firstRunGiven(facts, got):
		return firstRunOpen, got, nil
	case now.Sub(got.returned.At) > firstRunSeen:
		return firstRunFolded, got, nil
	}
	return firstRunDone, got, nil
}

// firstRunGiven reports whether the third line has its fact: a briefing was
// delivered, or the first session came in through the hook while there was
// nothing to put in one (such a start records no briefing).
func firstRunGiven(facts store.HealthFacts, got firstRunGot) bool {
	if facts.LastBriefing != nil {
		return true
	}
	return got.session != nil && got.session.Hooked && (got.memory == nil || got.memory.At.After(got.session.At))
}

// firstRunSteps words the five lines. The quickstart tells the same five in
// the same words (TestFirstRun_TheQuickstartTellsTheSameFiveLines).
func (s *Service) firstRunSteps(facts store.HealthFacts, got firstRunGot) []firstRunStep {
	running := firstRunStep{ID: "running", Title: "Seamless is running.", State: "done", Did: firstRunVersion(s.cfg.Version)}
	if dir := viewPath(strings.TrimSpace(s.cfg.DataDir)).Short; dir != "" {
		running.Did = strings.TrimSpace(running.Did + " Your data stays in " + dir + ".")
	}

	start := firstRunStep{ID: "start", Title: "Start an agent in a repository.",
		Waits:  "Waiting for the first session.",
		How:    "Open a terminal in one of your git repositories and run one of these. An agent that was already open has to be started again, once.",
		Copies: []firstRunCopy{{"Claude Code", "claude"}, {"Codex", "codex"}},
		Note:   "Codex asks once whether to trust the hooks: open /hooks and accept Seamless's.",
	}
	if a := got.session; a != nil {
		_, _, name := agentDisplay(a.Client)
		start.State, start.Did, start.At = "done", name+" connected", a.At
		if a.Project != "" {
			start.Did += " in " + a.Project
		}
		start.Link, start.Href = "Open the session", "/console/sessions/"+a.ID
	} else if s.cfg.HookSetup != nil {
		start.Hooks = s.cfg.HookSetup()
	}

	given := firstRunStep{ID: "given", Title: "See what it was given.",
		Waits: "Waiting for a session that starts with a briefing.",
		How:   "Every session starts with a briefing: its repository's rules and recent work. A session that was open before Seamless was set up gets none: start a new one."}
	if b := facts.LastBriefing; b != nil {
		given.State, given.Did, given.At = "done", "Briefing delivered", b.At
		if b.Tokens > 0 {
			given.Did = "A briefing of " + strconv.Itoa(b.Tokens) + " tokens"
		}
		given.Link, given.Href = "Read the briefing", "/console/events/"+b.EventID
	} else if firstRunGiven(facts, got) {
		given.State, given.Did = "done", "Nothing yet: Seamless knew nothing here. The next two lines change that."
	}

	teach := firstRunStep{ID: "teach", Title: "Teach it one thing.",
		Waits:  "Waiting for the first memory an agent saves.",
		How:    "Say this to your agent, or say it with a rule of your own:",
		Copies: []firstRunCopy{{"", firstRunPrompt}}}
	if m := got.memory; m != nil {
		teach.State, teach.Did, teach.At = "done", "Saved as "+m.Name, m.At
		teach.Link, teach.Href = "Open the memory", "/console/memories/"+m.ID
	}

	back := firstRunStep{ID: "back", Title: "Watch it come back.",
		Waits: "Waiting for a memory to reach a second session.",
		How:   "Quit the agent and start it again in the same repository. The new session is given the rule before your first prompt."}
	if r := got.returned; r != nil {
		back.State, back.Did, back.At = "done", r.Memory+" reached "+r.Session, r.At
		back.Link, back.Href = "See it arrive", "/console/events/"+r.EventID
		if r.Briefing {
			back.Link = "See it in the briefing"
		}
	}

	steps := []firstRunStep{running, start, given, teach, back}
	now := false
	for i := range steps {
		switch {
		case steps[i].State == "done":
		case now:
			steps[i].State = "todo"
		default:
			steps[i].State, now = "now", true
		}
	}
	return steps
}

// firstRunVersion words the build's version: its number, and that it is a
// development build when it is one. "" says nothing.
func firstRunVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if i := strings.IndexAny(v, "+-"); i > 0 {
		if strings.HasPrefix(v[i:], "-") {
			return "Version " + v[:i] + ", a development build."
		}
		v = v[:i]
	}
	return "Version " + v + "."
}

// firstRunLine is the folded path's line: who works here, and what they got of
// it in the last day (the vitals line's own numbers).
func (s *Service) firstRunLine(ctx context.Context, facts store.HealthFacts, now time.Time) string {
	out := "No agent has connected yet."
	if len(facts.Clients) > 0 {
		names := make([]string, 0, len(facts.Clients))
		for _, c := range facts.Clients {
			_, _, name := agentDisplay(c.Client)
			names = append(names, name)
		}
		out = "Connected: " + joinWithAnd(names) + "."
	}
	v := s.vitalsLineFor(ctx, now)
	if v == nil {
		return out + " No memories yet."
	}
	reached := "none"
	if v.Reached > 0 {
		reached = strconv.Itoa(v.Reached)
	}
	return out + " " + plural(v.Memories, "memory", "memories") + ", " + reached + " reached an agent in the last 24 hours."
}

// firstRunChoiceFor builds the choice for the level in force: the three level
// buttons, and one line for each optional feature there is.
func (s *Service) firstRunChoiceFor(feats config.Features, lvl levelState) firstRunChoice {
	out := firstRunChoice{Seeded: lvl.Source == store.ConsoleLevelSeeded, Cards: levelCards(feats, lvl.Level)}
	var id strings.Builder
	for _, f := range features.Registry() {
		row := firstRunFeature{Key: string(f.Key), Field: featureField(f.Key), Label: f.Label, Line: f.Line, On: f.Enabled(feats)}
		if f.Key == features.ToolRules && !row.On {
			// The switch cannot add the hook (toolRulesPrompt).
			row.Line += " It needs a hook too: Settings, Features has the prompt that adds it."
		}
		switch {
		case row.On:
			out.On++
			id.WriteByte('1')
		case !s.featureWired(f):
			row.Needs = "Not available here."
			if f.NeedsPeerAuth {
				row.Needs = needsOwnAccount + "."
			}
			id.WriteByte('x')
		default:
			id.WriteByte('0')
		}
		out.Features = append(out.Features, row)
	}
	out.ID = "first-run-features-" + id.String()
	return out
}

// featureWired reports whether turning f on would do anything in this
// process: a box that could turn on nothing would be a fake control.
func (s *Service) featureWired(f features.Feature) bool {
	switch f.Key {
	case features.Screening:
		return s.cfg.Screening != nil
	case features.Warrants:
		return s.cfg.Warrants != nil
	}
	return f.Available(s.cfg.PeerAuth)
}
