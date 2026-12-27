package console

import (
	"fmt"
	"html/template"
	"regexp"
	"strings"
)

// The console's words (plan:console-next, S10): one name for each idea a
// label says, what it means in one sentence, and the names it replaced. This
// file is the canon, the general form of kindGlossary (kinds.go), and it has
// three readers:
//
//   - a label that says a canon word draws it with {{term "<word>"}}: the
//     word, and its sentence one click, tap or keyboard focus away (the kit's
//     hint, so no script of its own);
//   - the docs glossary's "Words the console uses" section is generated from
//     Words() by cmd/docsgen (the console-words generator), so the console
//     and the docs cannot drift;
//   - words_test.go refuses a retired word in a template's shown text, in a
//     Go string of this package and in docs-src/.
//
// Labels only: JSON keys, CSS classes, Go names, routes, event kinds, MCP
// tool names and the CLI's words do not change. To retire a word, add it to
// the entry that replaces it and reword what the test then names.

// Word is one entry of the canon, as the docs generator reads it.
type Word struct {
	// Say is the word a label says ("reached").
	Say string
	// Means is the one sentence the hint and the glossary show.
	Means string
	// Examples are labels as the console draws them ("reached 84 times").
	Examples []string
	// Retired are the words labels said before, as the glossary lists them.
	Retired []string
}

// canonWord is a Word with the patterns that find its retired names.
type canonWord struct {
	Say      string
	Means    string
	Examples []string
	Retired  []retiredWord
}

// retiredWord is a name a label no longer says.
type retiredWord struct {
	// Word is the name as the glossary lists it.
	Word string
	// Pattern is the RE2 that finds it in shown text, matched without regard
	// to case unless it sets its own flags. Empty means Word between word
	// boundaries.
	Pattern string
	// Unless is an RE2 over the same text whose matches are set aside first:
	// the same letters with another meaning ("an injection marker" is a
	// screen of write screening, not a memory reaching an agent).
	Unless string
	// Docs refuses the name in docs-src/ too. A name that is also plain
	// English there, or a mechanism's own word (a hook injects a block; the
	// config key is utility_mode), is refused in the console's labels alone.
	Docs bool
}

// canon is the console's vocabulary, in the order the glossary lists it.
var canon = []canonWord{
	{
		Say: "reached",
		Means: "A memory reached an agent when Seamless put it in front of the agent: in the briefing at a " +
			"session's start, beside a prompt it matched, or in a recall answer.",
		Examples: []string{"reached 84×", "never reached an agent", "last reached 13m ago"},
		Retired: []retiredWord{
			{Word: "surfaced", Pattern: `\bsurfac(ed|ing)\b`, Docs: true},
			{Word: "injected", Pattern: `\binject(ed|s|ing)?\b|\binjections?\b|\binj\b`,
				Unless: `\binjection (marker|attempt|screen)s?\b|\bprompt injections?\b|\binjected instructions?\b`},
			{Word: "delivered", Pattern: `\b(last|never|was|were|been) delivered\b|\bdelivered (to|into) (an? )?(agent|session)`},
			{Word: "placements", Pattern: `\bplacements\b|\bcontext placement\b`},
			{Word: "reused", Pattern: `\breus(e|ed|es|ing)\b`},
			{Word: "in use", Pattern: `\bmemor(y|ies) in use\b|\bknowledge in use\b`},
		},
	},
	{
		Say:      "reach",
		Means:    "The share of active memories that reached an agent in the window the page shows.",
		Examples: []string{"Memory reach 31%", "31% reach"},
		Retired: []retiredWord{
			{Word: "context reach", Docs: true},
			{Word: "knowledge reach", Docs: true},
			{Word: "shared context", Docs: true},
		},
	},
	{
		Say: "asked for",
		Means: "An agent's own words brought the memory up: a recall found it, a prompt matched it, or the " +
			"agent read it. A briefing hands memories over unasked.",
		Examples: []string{"asked for 12 times", "reached, never asked for"},
		Retired: []retiredWord{
			{Word: "pulled", Pattern: `\bpull(ed|s|ing)?\b`},
			{Word: "uses", Pattern: `\b\d+ uses?\b|\buses\b\s*$|^\s*uses\b`, Unless: `\buses \d`},
			{Word: "utility", Pattern: `\butility\b`},
			{Word: "demand", Pattern: `\bdemand(ed)?\b`},
		},
	},
	{
		Say: "kept",
		Means: "A session kept knowledge when it left something durable behind: a finding, a memory, a " +
			"note or a trial.",
		Examples: []string{"51 of 58 sessions kept knowledge", "kept nothing"},
		Retired: []retiredWord{
			{Word: "knowledge continuity", Pattern: `\bcontinuity\b`, Docs: true},
			{Word: "retained", Pattern: `\bretain(ed|s|ing)?\b`},
		},
	},
	{
		Say: "live",
		Means: "An agent session that works now: Seamless heard from it within the idle window (45 minutes, " +
			"unless you set another), or it has claimed a task or a lock whose lease still runs.",
		Examples: []string{"7 agents live"},
		Retired: []retiredWord{
			{Word: "active session", Pattern: `\bactive (agents?|sessions?)\b|\b(agents?|sessions?) (are |is |was |were )?active\b`},
			{Word: "heartbeating", Pattern: `\bheartbeat(s|ing)?\b`},
		},
	},
	{
		Say: "idle",
		Means: "A session that is still open but not live: nothing was heard from it within the idle window, " +
			"and it has no claim. It closes as expired by itself.",
		Examples: []string{"3 idle"},
		Retired:  []retiredWord{{Word: "awaiting expiry"}},
	},
	{
		Say: "claimed by",
		Means: "The agent session that has the task. Nobody else can take it until the session releases " +
			"the claim, finishes the task, ends, or lets the claim lapse.",
		Examples: []string{"claimed by cc/7c31a9e2"},
		Retired: []retiredWord{
			{Word: "held by", Pattern: `\bheld by\b`, Unless: `\bheld by (write )?screening\b`},
			{Word: "holds this task", Pattern: `\bholds? (this|the|a|its) (task|step|claim)\b|\bholds? a live claim\b`},
		},
	},
	{
		Say: "claim lapsed",
		Means: "The claim's lease ran out with the task unfinished, so nobody is on it: any agent can " +
			"claim it again.",
		Examples: []string{"claim lapsed, was cc/7c31a9e2"},
		Retired: []retiredWord{
			{Word: "went stale", Pattern: `\bclaims? (that )?(went|goes|go|has gone|have gone) stale\b`},
			{Word: "stale claim", Pattern: `\bstale claims?\b`},
			{Word: "lapsed claim", Pattern: `\blapsed claims?\b`},
		},
	},
	{
		Say: "waits on you",
		Means: "A gate: the task waits on a person to do something outside Seamless, and no agent can " +
			"move it until the gate is marked as handled. Home lists what waits on you.",
		Examples: []string{"3 gates wait on you", "waits on the owner: sign the release"},
		Retired: []retiredWord{
			{Word: "open gates", Pattern: `\bopen gates?\b`},
			{Word: "a gate is open", Pattern: `\bgates? (is|are|was|were) open\b`},
		},
	},
	{
		Say: "Held writes",
		Means: "Writes that write screening kept out of what agents read, until you release or discard " +
			"each one. A held write is not a locked project, so it carries no padlock.",
		Examples: []string{"Held writes", "2 writes held for your review"},
		Retired: []retiredWord{
			{Word: "Held (the screen's bare name)", Unless: `(?-i)\bHeld writes\b`, Docs: true,
				Pattern: `(?-i)\b(the|on|Open|open|in|to) Held\b|\bHeld (screen|page|queue|keeps|shows|lists)\b`},
		},
	},
	{
		Say: "Repo locks",
		Means: "Locks on a repository's refs that agents take in turn, so one session lands at a time. " +
			"A repo lock is not a locked project.",
		Examples: []string{"Repo locks"},
		Retired: []retiredWord{
			{Word: "Locks (the screen's bare name)", Unless: `(?-i)\bRepo locks\b`, Docs: true,
				Pattern: `(?-i)\b(the|on|Open|open) Locks\b|\bLocks (screen|page)\b`},
		},
	},
	{
		Say: "locked project",
		Means: "A project closed to every agent until you approve its access. It is the only thing a " +
			"padlock marks.",
		Examples: []string{"a locked project"},
	},
}

// Words is the canon as data, for the docs generator: every entry, in the
// order the glossary lists them.
func Words() []Word {
	out := make([]Word, 0, len(canon))
	for _, c := range canon {
		w := Word{Say: c.Say, Means: c.Means, Examples: c.Examples}
		for _, r := range c.Retired {
			w.Retired = append(w.Retired, r.Word)
		}
		out = append(out, w)
	}
	return out
}

// re is the pattern that finds a retired word in shown text.
func (r retiredWord) re() (*regexp.Regexp, error) {
	p := r.Pattern
	if p == "" {
		p = `\b` + regexp.QuoteMeta(r.Word) + `\b`
	}
	return regexp.Compile(`(?i)` + p)
}

// unless is the pattern whose matches are set aside before re runs, or nil.
func (r retiredWord) unless() (*regexp.Regexp, error) {
	if r.Unless == "" {
		return nil, nil
	}
	return regexp.Compile(`(?i)` + r.Unless)
}

// canonMeans is a canon word's sentence, and whether the canon has the word.
func canonMeans(say string) (string, bool) {
	for _, c := range canon {
		if strings.EqualFold(c.Say, say) {
			return c.Means, true
		}
	}
	return "", false
}

// term draws a canon word with its sentence one click away: {{term "reached"}}
// is the word as the kit's hint button (hintMarkup's parts and shell.js's
// behavior, so a click, a tap and keyboard focus all open it and no script is
// added), and {{term "reach" "Memory reach"}} shows other words over the same
// sentence. A word the canon does not have is a template mistake and fails
// the render.
func term(say string, shown ...string) (template.HTML, error) {
	means, ok := canonMeans(say)
	if !ok {
		return "", fmt.Errorf("term: %q is not a word of the canon (words.go)", say)
	}
	label := say
	if len(shown) > 0 && strings.TrimSpace(shown[0]) != "" {
		label = shown[0]
	}
	id := hintID(say, means)
	return template.HTML(`<span class="hint term"><button type="button" class="hint-btn" aria-describedby="` + id + `">` +
		template.HTMLEscapeString(label) + `</button><span class="hint-pop" id="` + id + `" role="tooltip">` +
		template.HTMLEscapeString(means) + `</span></span>`), nil
}
