package core

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseMishap(t *testing.T) {
	cases := []struct {
		name, text string
		typ        MishapType
		rest       string
	}{
		{"typed", "shell-trap: a bare == in a zsh command died with = not found", MishapShellTrap,
			"a bare == in a zsh command died with = not found"},
		{"every type", "wrong-target: edited the installed config", MishapWrongTarget, "edited the installed config"},
		{"live state", "live-state: restarted the running daemon", MishapLiveState, "restarted the running daemon"},
		{"ignored warning", "ignored-warning: violated chroma-boot-race by booting first", MishapIgnoredWarning,
			"violated chroma-boot-race by booting first"},
		{"fabricated", "fabricated: passed a --force flag the tool does not have", MishapFabricated,
			"passed a --force flag the tool does not have"},
		{"stray file", "stray-file: left a scratch dump in the repository root", MishapStrayFile,
			"left a scratch dump in the repository root"},
		{"skipped step", "skipped-step: committed before the gate ran", MishapSkippedStep, "committed before the gate ran"},
		{"guard refusal", "guard-refusal: the commit hook refused a needed commit", MishapGuardRefusal,
			"the commit hook refused a needed commit"},
		{"other", "other: something else", MishapOther, "something else"},
		{"upper case", "Shell-Trap: quoting", MishapShellTrap, "quoting"},
		{"spaces for dashes", "wrong target: the main clone", MishapWrongTarget, "the main clone"},
		{"underscores for dashes", "ignored_warning: pushed", MishapIgnoredWarning, "pushed"},
		{"spaced words", "  live   state  :  touched the data dir  ", MishapLiveState, "touched the data dir"},
		{"leading space", "   fabricated: an id", MishapFabricated, "an id"},
		{"no space after colon", "other:tight", MishapOther, "tight"},
		{"empty rest", "shell-trap:", MishapShellTrap, ""},
		// The colon may sit at byte 31 (the 32nd), and no further.
		{"colon at the last place a prefix may end", "shell-trap" + strings.Repeat(" ", 21) + ": late", MishapShellTrap, "late"},
		{"colon one byte too far", "shell-trap" + strings.Repeat(" ", 22) + ": late", "",
			"shell-trap" + strings.Repeat(" ", 22) + ": late"},
		{"the bound counts after the leading space", "   shell-trap" + strings.Repeat(" ", 21) + ": late", MishapShellTrap, "late"},
		// A parenthetical naming who the report is about comes off with the prefix.
		{"attributed", "shell-trap (agent rg2): x", MishapShellTrap, "x"},
		{"a colon after the prefix stays in the text", "shell-trap: ran f(x): twice", MishapShellTrap, "ran f(x): twice"},

		// Untyped: never refused, the text as it was.
		{"old free text", "pkill -f matched the live daemon as well as the scratch one", "",
			"pkill -f matched the live daemon as well as the scratch one"},
		{"old linked report", "violated pkill-target-check: pkill -f matched the live daemon", "",
			"violated pkill-target-check: pkill -f matched the live daemon"},
		{"unknown word", "note: the build was slow", "", "note: the build was slow"},
		{"a path", "/Users/owner/repos/app:12 was edited in the wrong clone", "",
			"/Users/owner/repos/app:12 was edited in the wrong clone"},
		{"a lock line", "LOCK seamless main: held without a claim", "", "LOCK seamless main: held without a claim"},
		{"a url", "https://example.com/x was fetched twice", "", "https://example.com/x was fetched twice"},
		{"a type word past the prefix bound", "this sentence runs on for a while, shell-trap: no", "",
			"this sentence runs on for a while, shell-trap: no"},
		{"type word, no colon", "shell-trap a bare ==", "", "shell-trap a bare =="},
		{"colon first", ": shell-trap", "", ": shell-trap"},
		{"blank", "", "", ""},
		{"the filter word is no type", "untyped: a report", "", "untyped: a report"},
		{"near miss", "shell-traps: two of them", "", "shell-traps: two of them"},
		{"joined words", "shelltrap: x", "", "shelltrap: x"},
		{"a parenthesis in old free text", "pkill (the wrong one): matched the live daemon", "",
			"pkill (the wrong one): matched the live daemon"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			typ, rest := ParseMishap(c.text)
			require.Equal(t, c.typ, typ)
			require.Equal(t, c.rest, rest)
		})
	}
}

// An entry relayed for another agent names it in one parenthetical between
// its type and its colon; the attribution comes back beside the type. Any
// parenthetical the rule does not read leaves the whole entry untyped.
func TestParseMishapEntry_Attribution(t *testing.T) {
	// paren is a parenthetical of exactly n bytes, parentheses included.
	paren := func(n int) string { return "(" + strings.Repeat("a", n-2) + ")" }
	cases := []struct {
		name, text  string
		typ         MishapType
		who, rest   string
		untypedAsIs bool
	}{
		{name: "one agent", text: "shell-trap (agent rg2): x", typ: MishapShellTrap, who: "agent rg2", rest: "x"},
		{name: "a phrase", text: "other (agent a, reported earlier in the wave): x", typ: MishapOther,
			who: "agent a, reported earlier in the wave", rest: "x"},
		{name: "no attribution, a space before the colon", text: "Shell-Trap : x", typ: MishapShellTrap, rest: "x"},
		{name: "no space before the parenthesis", text: "shell-trap(agent): x", typ: MishapShellTrap, who: "agent", rest: "x"},
		{name: "spaces inside and around", text: "  stray-file (  agent   x ) :  left a dump  ", typ: MishapStrayFile,
			who: "agent x", rest: "left a dump"},
		{name: "a new type, spelled loosely", text: "Guard_Refusal (agent c): the hook said no", typ: MishapGuardRefusal,
			who: "agent c", rest: "the hook said no"},
		{name: "a line break inside", text: "skipped-step (agent\n  rg2): x", typ: MishapSkippedStep, who: "agent rg2", rest: "x"},
		{name: "parentheses nest", text: "skipped-step (agent b (the reviewer)): x", typ: MishapSkippedStep,
			who: "agent b (the reviewer)", rest: "x"},
		{name: "a colon inside the parenthetical", text: "shell-trap (task 01M: step 2): x", typ: MishapShellTrap,
			who: "task 01M: step 2", rest: "x"},
		{name: "an empty parenthetical", text: "fabricated (): x", typ: MishapFabricated, rest: "x"},
		{name: "the parenthetical at its bound", text: "other " + paren(96) + ": x", typ: MishapOther,
			who: strings.Repeat("a", 94), rest: "x"},
		// The parenthesis may open at byte 31 (the 32nd), as a colon may sit there.
		{name: "the parenthesis at the last place a prefix may end",
			text: "shell-trap" + strings.Repeat(" ", 21) + "(agent): late", typ: MishapShellTrap, who: "agent", rest: "late"},

		{name: "the parenthetical one byte over its bound", text: "other " + paren(97) + ": x", untypedAsIs: true},
		{name: "unclosed", text: "shell-trap (agent rg2: x", untypedAsIs: true},
		{name: "an unknown type", text: "note (agent rg2): x", untypedAsIs: true},
		{name: "no type before it", text: "(agent rg2): x", untypedAsIs: true},
		{name: "no colon after it", text: "shell-trap (agent rg2) x: y", untypedAsIs: true},
		{name: "two parentheticals", text: "shell-trap (agent a) (agent b): x", untypedAsIs: true},
		{name: "nothing after it", text: "live-state (agent a)", untypedAsIs: true},
		{name: "the parenthesis one byte too far", text: "shell-trap" + strings.Repeat(" ", 22) + "(agent): late", untypedAsIs: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			typ, who, rest := ParseMishapEntry(c.text)
			if c.untypedAsIs {
				require.Empty(t, typ)
				require.Empty(t, who)
				require.Equal(t, c.text, rest, "an untyped entry is the text as written")
				return
			}
			require.Equal(t, c.typ, typ)
			require.Equal(t, c.who, who)
			require.Equal(t, c.rest, rest)
			// ParseMishap reads the same type and text, without the attribution.
			ptyp, prest := ParseMishap(c.text)
			require.Equal(t, typ, ptyp)
			require.Equal(t, rest, prest)
		})
	}
}

// The vocabulary is the nine frozen slugs, in order, each with a meaning, and
// the untyped filter word is none of them.
func TestMishapTypes_Vocabulary(t *testing.T) {
	var slugs []string
	for _, typ := range MishapTypes {
		slugs = append(slugs, string(typ))
		require.True(t, typ.Valid(), typ)
		require.NotEmpty(t, typ.Meaning(), typ)
		require.True(t, strings.HasSuffix(typ.Meaning(), "."), "%s: a meaning is a sentence", typ)
		parsed, _ := ParseMishap(string(typ) + ": x")
		require.Equal(t, typ, parsed, "every type parses as its own prefix")
		parsed, who, rest := ParseMishapEntry(string(typ) + " (agent x): y")
		require.Equal(t, []string{string(typ), "agent x", "y"}, []string{string(parsed), who, rest},
			"every type takes an attribution")
	}
	require.Equal(t, []string{"shell-trap", "wrong-target", "live-state", "ignored-warning", "fabricated",
		"stray-file", "skipped-step", "guard-refusal", "other"}, slugs)
	require.False(t, MishapType(MishapUntyped).Valid())
	require.False(t, MishapType("").Valid())
	require.Empty(t, MishapType("note").Meaning())
}

// Every type but other has one hazard, the levels run low to critical, each
// level rates at least one type, and nothing else is rated.
func TestMishapHazard_RatesEveryTypeButOther(t *testing.T) {
	want := map[MishapType]MishapHazard{
		MishapShellTrap: HazardLow, MishapGuardRefusal: HazardLow,
		MishapStrayFile: HazardModerate, MishapSkippedStep: HazardModerate,
		MishapWrongTarget: HazardHigh, MishapIgnoredWarning: HazardHigh, MishapFabricated: HazardHigh,
		MishapLiveState: HazardCritical, MishapOther: "",
	}
	require.Len(t, want, len(MishapTypes))
	for _, typ := range MishapTypes {
		require.Equal(t, want[typ], typ.Hazard(), typ)
	}
	require.Equal(t, []MishapHazard{"low", "moderate", "high", "critical"}, MishapHazards)
	rated := 0
	for i, h := range MishapHazards {
		require.True(t, h.Valid(), h)
		require.Equal(t, i+1, h.Rank(), h)
		require.True(t, strings.HasSuffix(h.Meaning(), "."), "%s: a meaning is a sentence", h)
		require.NotEmpty(t, h.Types(), "%s rates a type", h)
		for _, typ := range h.Types() {
			require.Equal(t, h, typ.Hazard())
		}
		rated += len(h.Types())
	}
	require.Equal(t, len(MishapTypes)-1, rated, "every type but other is rated once")

	for _, h := range []MishapHazard{"", MishapUnrated, "severe"} {
		require.False(t, h.Valid(), h)
		require.Zero(t, h.Rank(), h)
		require.Empty(t, h.Meaning(), h)
		require.Empty(t, h.Types(), h)
	}
	require.Empty(t, MishapType(MishapUntyped).Hazard())
	require.Empty(t, MishapType("note").Hazard())
}

func TestMishapText(t *testing.T) {
	require.Equal(t, "a bare == died", MishapText("shell-trap: a bare == died", MishapShellTrap))
	require.Equal(t, "a bare == died", MishapText("Shell trap: a bare == died", MishapShellTrap))
	// An untyped report reads as it was written, prefix-shaped or not.
	require.Equal(t, "shell-trap: a bare == died", MishapText("shell-trap: a bare == died", ""))
	require.Equal(t, "free text: as written", MishapText("free text: as written", ""))
	// A recorded type the text does not open with leaves the text alone.
	require.Equal(t, "other: x", MishapText("other: x", MishapShellTrap))
	require.Equal(t, "no prefix at all", MishapText("no prefix at all", MishapFabricated))
	require.Equal(t, "untyped: x", MishapText("untyped: x", MishapUntyped))
	// The attribution comes off with the prefix; an untyped report keeps it.
	require.Equal(t, "a bare == died", MishapText("shell-trap (agent rg2): a bare == died", MishapShellTrap))
	require.Equal(t, "left a dump", MishapText("stray-file(agent x) : left a dump", MishapStrayFile))
	require.Equal(t, "shell-trap (agent rg2): a bare == died", MishapText("shell-trap (agent rg2): a bare == died", ""))
	require.Equal(t, "shell-trap (agent rg2 a bare", MishapText("shell-trap (agent rg2 a bare", MishapShellTrap))
}

// A reader whose vocabulary lacks a type (a release from before it) reads a
// report of that type as untyped, its text as written: the vocabulary, not
// the stored word, decides what a type is.
func TestMishapTypes_AReaderWithoutATypeReadsItUntyped(t *testing.T) {
	saved := MishapTypes
	t.Cleanup(func() { MishapTypes = saved })
	MishapTypes = []MishapType{MishapShellTrap, MishapWrongTarget, MishapLiveState, MishapIgnoredWarning, MishapFabricated, MishapOther}

	require.False(t, MishapStrayFile.Valid())
	typ, who, rest := ParseMishapEntry("stray-file (agent x): left a dump")
	require.Equal(t, []string{"", "", "stray-file (agent x): left a dump"}, []string{string(typ), who, rest})
	require.Equal(t, "stray-file (agent x): left a dump", MishapText("stray-file (agent x): left a dump", MishapStrayFile))
	require.Empty(t, MishapStrayFile.Hazard(), "a type the reader lacks is rated by no level")
	require.Equal(t, []MishapType{MishapShellTrap}, HazardLow.Types())
}
