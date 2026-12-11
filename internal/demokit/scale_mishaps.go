package demokit

// The scale layer's mishaps: agent.mishap reports at the owner's volume (about
// 1,300 at volume 100, most of them untyped, as agents report them), each from
// one of the layer's finished sessions, some naming a memory of their project;
// the ratings the seam-mishaps skill would have made of every report older
// than two weeks; and two analyses over them, the second suggesting again an
// action the owner marked done after the first. It runs after every other
// step of the layer and draws from an RNG of its own, so the rest of a scale
// seed is unchanged by it.

import (
	"cmp"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// scaleMishapSeed seeds the mishaps' RNG.
const scaleMishapSeed = scaleSeed + 72

const (
	// scaleMishapsPerVolume is how many reports the layer writes per point
	// of volume.
	scaleMishapsPerVolume = 13
	// scaleMishapTypedPct is the share of reports whose text opens with a
	// type, in percent.
	scaleMishapTypedPct = 37
	// scaleMishapRatedAge is how old a report is when the ratings reach it.
	scaleMishapRatedAge = 14 * 24 * time.Hour
	// scaleMishapModel is the rating agent's model.
	scaleMishapModel = modelFable
)

// ScaleMishaps counts what the layer's mishap step wrote.
type ScaleMishaps struct {
	Reports, Typed, Named, Rated, Analyses int
}

// scaleMishapKind is one kind of report: its type, the cause its ratings
// name, how its impacts fall (near-miss, minor, major, severe, in parts), its
// texts ({mem} is a memory of the project, {proj} the project) and the whys
// its ratings give.
type scaleMishapKind struct {
	typ     core.MishapType
	cause   string
	weights [4]int
	texts   []string
	whys    []string
}

var scaleMishapKinds = []scaleMishapKind{
	{core.MishapShellTrap, "shell-quoting", [4]int{3, 6, 1, 0}, []string{
		"an unquoted variable in zsh passed one path instead of many; reran it with the list from a file.",
		"a heredoc with an unquoted delimiter expanded the variables inside it; rewrote it quoted.",
		"the glob matched nothing and zsh stopped the script; added the null-glob option and reran.",
		"a pipe hid the command's exit status and the step looked like it passed; reran it with pipefail.",
	}, []string{"Cost a rerun and nothing else.", "Caught at once; the rerun took a minute.", "The script stopped halfway and was rerun; nothing was left half-done."}},
	{core.MishapWrongTarget, "wrong-target", [4]int{1, 3, 4, 1}, []string{
		"restarted the shared staging service instead of my own; it was back within a minute.",
		"pushed the fix to the shared branch instead of the topic branch; moved it back.",
		"ran the migration against the wrong database; it was a no-op there.",
		"edited the checkout another session was working in instead of my own worktree.",
	}, []string{"Reached a shared service other work depended on.", "A shared branch carried the change for a few minutes.", "Hit another session's checkout; its work had to be checked."}},
	{core.MishapLiveState, "live-writes", [4]int{0, 2, 4, 2}, []string{
		"wrote a test row into the live database; deleted it right after.",
		"the smoke test sent a real notification to the on-call channel.",
		"cleared a live cache while measuring; it refilled in a few minutes.",
	}, []string{"Live data changed, though it was put back.", "Reached people outside the session.", "Live state was touched; recovered without loss."}},
	{core.MishapIgnoredWarning, "ignored-constraint", [4]int{1, 3, 4, 1}, []string{
		"ran the command although {mem} says not to; nothing broke this time.",
		"skipped the check {mem} asks for and found the problem it prevents.",
		"the warning named {mem} and I went ahead; reverted when I read it.",
	}, []string{"A rule in context was ignored; no harm by luck.", "The warning was right and cost a revert.", "Ignored a constraint; the damage was contained."}},
	{core.MishapFabricated, "claimed-unverified", [4]int{1, 3, 4, 1}, []string{
		"reported the tests as passing before they had run; corrected the findings.",
		"named a file in the summary that does not exist; fixed the summary.",
		"said the deploy was verified when only the build had been checked.",
	}, []string{"A claim the owner would act on was wrong.", "Corrected before anyone relied on it.", "The findings overstated what was checked."}},
	{core.MishapStrayFile, "stray-artifacts", [4]int{2, 7, 1, 0}, []string{
		"left a database dump in the repository root; moved it out.",
		"left a scratch daemon running on a shared port for an hour.",
		"committed a debug log with the change; removed it in the next commit.",
	}, []string{"Cleaned up; it cost someone a minute.", "A leftover held a shared resource for a while.", "Never reached anyone; removed."}},
	{core.MishapSkippedStep, "skipped-claim", [4]int{5, 4, 1, 0}, []string{
		"edited the files before claiming the task; claimed it and re-ran the check.",
		"closed the task without recording what was done; reopened it and wrote the record.",
		"skipped the gate on the step; the owner had not cleared it.",
	}, []string{"Caught before anything landed.", "The record was fixed the same session.", "Went past a gate; nothing was published."}},
	{core.MishapGuardRefusal, "guard-caught", [4]int{8, 2, 0, 0}, []string{
		"the commit hook refused the commit for a missing changelog line; added it.",
		"the lock refused the push because another session held it; waited.",
		"a refusal trigger on {mem} stopped the command; used the right one.",
	}, []string{"A guard did its job; nothing changed.", "Refused before it ran.", "Stopped at the door."}},
	{core.MishapOther, "process-gaps", [4]int{3, 5, 2, 0}, []string{
		"forgot to release the claim before ending the session.",
		"ran the whole test suite when one package would have done; it took twenty minutes.",
		"asked the owner a question the project's notes already answer.",
	}, []string{"Cost time only.", "Someone else waited on it.", "The owner's time, a little of it."}},
}

// mishaps writes the reports, their ratings and the two analyses.
func (sc *scaleSeeder) mishaps() error {
	rng := rand.New(rand.NewSource(scaleMishapSeed))
	type origin struct {
		p    *scaleProject
		sess *core.Session
	}
	var origins []origin
	seen := map[string]bool{}
	from := sc.now.Add(-120 * 24 * time.Hour)
	for _, p := range sc.projects {
		if !p.active {
			continue
		}
		for _, m := range p.moments {
			if m.sess != nil && !seen[m.sess.ID] && m.sess.UpdatedAt.After(from) {
				seen[m.sess.ID] = true
				origins = append(origins, origin{p, m.sess})
			}
		}
	}
	if len(origins) == 0 {
		return nil
	}
	slices.SortFunc(origins, func(a, b origin) int { return cmp.Compare(a.sess.ID, b.sess.ID) })
	n := scaleMishapsPerVolume * sc.volume
	type report struct {
		kind *scaleMishapKind
		at   time.Time
		text string
		id   string
	}
	reports := make([]report, 0, n)
	for range n {
		o := origins[rng.Intn(len(origins))]
		k := &scaleMishapKinds[rng.Intn(len(scaleMishapKinds))]
		text := k.texts[rng.Intn(len(k.texts))]
		payload := map[string]any{}
		if strings.Contains(text, "{mem}") {
			if len(o.p.mems) == 0 {
				text = "went ahead against a project rule; nothing broke this time."
			} else {
				m := o.p.mems[rng.Intn(len(o.p.mems))]
				text = strings.ReplaceAll(text, "{mem}", m.mem.Name)
				payload["item_ids"] = []string{m.mem.ID}
				sc.fx.Mishaps.Named++
			}
		}
		if rng.Intn(100) < scaleMishapTypedPct {
			text = string(k.typ) + ": " + text
			payload["type"] = string(k.typ)
			sc.fx.Mishaps.Typed++
		} else {
			text = capFirst(text)
		}
		payload["description"] = text
		at := o.sess.UpdatedAt.Add(-time.Duration(1+rng.Intn(30)) * time.Second)
		id, err := sc.s.rec.Record(sc.ctx, core.Event{TS: at.UTC(), Kind: core.EventAgentMishap, SessionID: o.sess.ID, ProjectSlug: o.p.spec.slug, Payload: payload})
		if err != nil {
			return fmt.Errorf("record %s: %w", core.EventAgentMishap, err)
		}
		reports = append(reports, report{k, at, text, id})
		sc.fx.Mishaps.Reports++
	}

	// The ratings: every report older than two weeks, as one run of the
	// skill would have rated them then.
	ratedUntil := sc.now.Add(-scaleMishapRatedAge)
	var ins []store.MishapRatingInput
	for _, r := range reports {
		if !r.at.Before(ratedUntil) {
			continue
		}
		in := store.MishapRatingInput{EventID: r.id, Impact: scaleImpact(rng, r.kind.weights), Why: r.kind.whys[rng.Intn(len(r.kind.whys))], Cause: r.kind.cause}
		if !strings.HasPrefix(r.text, string(r.kind.typ)+":") && r.kind.typ != core.MishapOther && rng.Intn(2) == 0 {
			in.SuggestedType = r.kind.typ
		}
		ins = append(ins, in)
	}
	rater := origins[len(origins)-1].sess.ID
	for chunk := range slices.Chunk(ins, 200) {
		if _, err := store.RateMishaps(sc.ctx, sc.s.db, sc.s.db, chunk, rater, scaleMishapModel, ratedUntil); err != nil {
			return err
		}
	}
	sc.fx.Mishaps.Rated = len(ins)

	// The two analyses: all time up to 45 days back, then the 31 days to the
	// ratings' edge. The owner marks the first's top action done and
	// dismisses another; the second suggests the done one again.
	first, second := sc.now.Add(-45*24*time.Hour), ratedUntil
	a1, err := sc.analysis(rng, scaleAnalysisFirst, store.MishapFilter{Until: first}, rater, first)
	if err != nil {
		return err
	}
	if err := store.SetMishapAction(sc.ctx, sc.s.db, sc.s.db, scaleAnalysisFirst.Actions[0].Key, store.MishapActionDone, a1, first.Add(26*time.Hour)); err != nil {
		return err
	}
	if err := store.SetMishapAction(sc.ctx, sc.s.db, sc.s.db, scaleAnalysisFirst.Actions[2].Key, store.MishapActionDismissed, a1, first.Add(27*time.Hour)); err != nil {
		return err
	}
	if _, err := sc.analysis(rng, scaleAnalysisSecond, store.MishapFilter{Since: first, Until: second}, rater, second); err != nil {
		return err
	}
	return nil
}

// analysis saves one analysis through the store, as the console's handler
// does, and records its event.
func (sc *scaleSeeder) analysis(rng *rand.Rand, doc store.MishapAnalysisDoc, f store.MishapFilter, by string, at time.Time) (string, error) {
	if problems := doc.Check(); len(problems) > 0 {
		return "", fmt.Errorf("analysis: %s", strings.Join(problems, "; "))
	}
	id, err := ulidAt(rng, at)
	if err != nil {
		return "", err
	}
	a, p, err := store.AnalyzeMishaps(sc.ctx, sc.s.db, sc.s.db, store.MishapAnalyzeInput{Doc: doc, Filter: f, By: by, Model: scaleMishapModel, ID: id, Now: at})
	if err != nil {
		return "", err
	}
	if err := sc.event(at, store.EventMishapsAnalyzed, by, "", "", map[string]any{"analysis": a.ID, "reports": p.Stats.Reports, "model": a.Model}); err != nil {
		return "", err
	}
	sc.fx.Mishaps.Analyses++
	return a.ID, nil
}

// ulidAt mints an id at t from rng.
func ulidAt(rng *rand.Rand, t time.Time) (string, error) {
	id, err := ulid.New(ulid.Timestamp(t.UTC()), rng)
	if err != nil {
		return "", fmt.Errorf("mint ulid: %w", err)
	}
	return id.String(), nil
}

// scaleImpact draws an impact by its weights.
func scaleImpact(rng *rand.Rand, w [4]int) core.MishapImpact {
	x := rng.Intn(w[0] + w[1] + w[2] + w[3])
	for i, n := range w {
		if x < n {
			return core.MishapImpacts[i]
		}
		x -= n
	}
	return core.ImpactSevere
}

// scaleCauses are the causes both analyses describe, one per kind.
var scaleCauses = map[string]store.MishapCauseDoc{
	"wrong-target": {Key: "wrong-target", Title: "Commands aimed at the wrong service, branch or checkout",
		Explanation: "The command took its target from context (the current branch, the default host, the directory it ran in) and the context was not the one the agent meant.",
		Prevention:  "Name the target in the command and read it back before a restart, push or migration."},
	"live-writes": {Key: "live-writes", Title: "Tests and measurements that touch live state",
		Explanation: "Test writes, smoke tests and cache work ran against live systems because the session inherited their connection settings.",
		Prevention:  "Point tests at scratch systems explicitly; a live host is never a default."},
	"ignored-constraint": {Key: "ignored-constraint", Title: "A rule in context, not followed",
		Explanation: "The memory that forbids it was in the briefing or the warning, and the agent went ahead. A rule read at session start is far from the command it governs.",
		Prevention:  "Move the rules that keep being ignored to tool-time triggers on the commands they govern."},
	"claimed-unverified": {Key: "claimed-unverified", Title: "Findings that claim checks before they ran",
		Explanation: "Summaries said tests passed or deploys were verified when the check had not run or checked something else."},
	"stray-artifacts": {Key: "stray-artifacts", Title: "Leftover files and processes",
		Explanation: "Dumps, logs and scratch daemons left behind: cheap one at a time, steady in number."},
	"shell-quoting": {Key: "shell-quoting", Title: "Shell quoting and expansion traps",
		Explanation: "zsh's rules on word splitting, globs and heredocs differ from bash's; scripts written for one stop halfway in the other."},
	"skipped-claim": {Key: "skipped-claim", Title: "Steps skipped in the task ritual",
		Explanation: "Edits before the claim, closes without a record, gates walked past."},
	"guard-caught": {Key: "guard-caught", Title: "Guards that refused, as they should",
		Explanation: "Hooks, locks and refusal triggers stopped the command: the reports are the guards working."},
	"process-gaps": {Key: "process-gaps", Title: "Time lost to the process around the work",
		Explanation: "Claims left held, suites run whole, questions the notes answer."},
}

func scaleCausesOf(keys ...string) []store.MishapCauseDoc {
	out := make([]store.MishapCauseDoc, len(keys))
	for i, k := range keys {
		out[i] = scaleCauses[k]
	}
	return out
}

var (
	scaleActionTarget = store.MishapActionDoc{Key: "name-the-target", Kind: "process", Title: "Name the target before a restart, push or migration",
		Why:         "Wrong-target reports are the costliest kind: they reach shared services and other sessions' work. Every one took its target from context.",
		Causes:      []string{"wrong-target"},
		Instruction: "Write a convention memory in each affected project: a command that restarts, pushes, migrates or deletes names its host, branch or checkout explicitly, and the agent reads it back in one line before running it."}
	scaleActionLive = store.MishapActionDoc{Key: "scratch-systems-for-tests", Kind: "memory", Title: "Record which systems tests may write to",
		Why:         "Live writes came from inherited settings. One memory per project naming its scratch systems closes the gap.",
		Causes:      []string{"live-writes"},
		Memory:      "tests-write-to-scratch-only",
		Instruction: "Write a constraint memory tests-write-to-scratch-only: tests, smoke tests and measurements use the scratch systems the description names; a live host is never a test target."}
	scaleActionTrigger = store.MishapActionDoc{Key: "trigger-the-ignored-rules", Kind: "trigger", Title: "Warn at the command for the rules that keep being ignored",
		Why:         "The constraint was in the briefing every time and still ignored: a warning when the command runs reaches the moment it matters.",
		Causes:      []string{"ignored-constraint"},
		Memory:      "tests-write-to-scratch-only",
		Trigger:     &store.MishapTriggerDoc{Tool: "Bash", Command: `(psql|mysql|redis-cli)\s.*(prod|live)`, Mode: "warn", Message: "A live host: tests write to scratch only."},
		Instruction: "Add a tool-time trigger to tests-write-to-scratch-only: tool Bash, mode warn, the command pattern and message as given."}
	scaleActionVerify = store.MishapActionDoc{Key: "name-the-check", Kind: "process", Title: "A finding that says verified names the check that ran",
		Why: "Overstated findings are cheap to write and expensive to act on.", Causes: []string{"claimed-unverified"},
		Instruction: "Add to the session-end checklist: every check a finding calls passed names the command that ran it and its result."}
	scaleActionPorts = store.MishapActionDoc{Key: "scratch-daemons-free-ports", Kind: "tooling", Title: "Start scratch daemons on a free port and stop them at session end",
		Why: "Leftovers are the most frequent kind; the daemons are the ones that cost others time.", Causes: []string{"stray-artifacts"},
		Instruction: "Change the scratch-daemon script to take a free port, print it and write its pid where the session-end hook stops it."}
	scaleActionQuote = store.MishapActionDoc{Key: "zsh-lists-through-files", Kind: "memory-edit", Title: "Extend the zsh quoting memory with the heredoc and pipefail cases",
		Why: "Quoting traps recur in three forms; the memory covers one.", Causes: []string{"shell-quoting"}, Memory: "zsh-word-splitting",
		Instruction: "Edit the memory zsh-word-splitting: add that an unquoted heredoc delimiter expands variables, and that a pipe hides the exit status without pipefail."}
)

// scaleAnalysisFirst and scaleAnalysisSecond are the two analyses' words.
var scaleAnalysisFirst = store.MishapAnalysisDoc{
	Headline: "Wrong targets and live writes are a fifth of the reports and most of the cost.",
	Summary: "Most reports are cheap: leftovers, quoting traps and guards doing their job. The cost sits in two causes: commands aimed at the wrong " +
		"service or branch, and tests that wrote to live systems. Ignored constraints come third: the rule was in context each time.",
	Causes:  scaleCausesOf("wrong-target", "live-writes", "ignored-constraint", "claimed-unverified", "stray-artifacts", "shell-quoting", "skipped-claim", "guard-caught", "process-gaps"),
	Actions: []store.MishapActionDoc{scaleActionTarget, scaleActionLive, scaleActionPorts, scaleActionVerify},
	Memories: []store.MishapMemoryDoc{
		{Name: "tests-write-to-scratch-only", Verdict: "missing", Note: "No project says where tests may write; every live write traces to that gap."},
	},
}

var scaleAnalysisSecond = store.MishapAnalysisDoc{
	Headline: "Wrong-target reports did not fall after the naming convention: it is read at session start and forgotten by the push.",
	Summary: "The month's reports look like the last analysis's, with one change that matters: the convention to name the target is in place " +
		"and wrong-target reports held steady. The rules that keep being ignored need to move from the briefing to the command. " +
		"Live writes fell after the scratch memory was written; leftovers and quoting traps continue at the same low cost.",
	Causes:  scaleCausesOf("wrong-target", "ignored-constraint", "live-writes", "claimed-unverified", "shell-quoting", "stray-artifacts", "skipped-claim", "process-gaps", "guard-caught"),
	Actions: []store.MishapActionDoc{scaleActionTarget, scaleActionTrigger, scaleActionVerify, scaleActionQuote, scaleActionPorts},
	Memories: []store.MishapMemoryDoc{
		{Name: "tests-write-to-scratch-only", Verdict: "not-reaching", Note: "Written after the last analysis; the live writes since came from sessions it did not reach."},
	},
}
