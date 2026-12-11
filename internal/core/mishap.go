package core

import (
	"slices"
	"strings"
	"unicode"
)

// MishapType is the kind of a mishap an agent self-reported at session_end,
// so a recurrence review can count reports by kind. An entry names its type
// as a prefix inside its own text ("shell-trap: a bare == in zsh died"), so
// the mishaps argument stays an array of strings and a report written before
// types existed reads exactly as it did: untyped.
type MishapType string

// The mishap types. The slugs are frozen: the event log keeps every report's
// type for good, and a listing filters by these words.
const (
	MishapShellTrap      MishapType = "shell-trap"
	MishapWrongTarget    MishapType = "wrong-target"
	MishapLiveState      MishapType = "live-state"
	MishapIgnoredWarning MishapType = "ignored-warning"
	MishapFabricated     MishapType = "fabricated"
	MishapStrayFile      MishapType = "stray-file"
	MishapSkippedStep    MishapType = "skipped-step"
	MishapGuardRefusal   MishapType = "guard-refusal"
	MishapOther          MishapType = "other"
)

// MishapTypes lists every type, in the order each surface lists them.
var MishapTypes = []MishapType{
	MishapShellTrap, MishapWrongTarget, MishapLiveState, MishapIgnoredWarning, MishapFabricated,
	MishapStrayFile, MishapSkippedStep, MishapGuardRefusal, MishapOther,
}

// MishapUntyped is the listing filter for the reports that name no type: every
// report written before types existed, and any whose text opens with no type.
// It is a filter word, never a type: no report is stored with it.
const MishapUntyped = "untyped"

// mishapPrefixMax bounds where a type prefix's colon may sit: within the
// entry's first bytes, so a colon deep in a sentence (a path, a URL, a
// "LOCK name ref:" line) never makes its opening words a type candidate. An
// entry that names who it is about opens its parenthesis there instead.
const mishapPrefixMax = 32

// mishapAttributionMax bounds the one parenthetical an entry may put between
// its type and its colon, its parentheses included: room for who the report
// is about ("agent rg2", "agent a, reported earlier in the wave"), and no
// more, so a long aside never turns the words before it into a prefix.
const mishapAttributionMax = 96

// Valid reports whether t is one of MishapTypes.
func (t MishapType) Valid() bool { return slices.Contains(MishapTypes, t) }

// Meaning is the type's one-line meaning, as the owner reads it; "" for a
// value that is not a type.
func (t MishapType) Meaning() string {
	switch t {
	case MishapShellTrap:
		return "A shell or tool quirk broke a command: zsh = expansion, an unquoted variable, a glob, a pipe that hid a failure, a BSD/GNU difference."
	case MishapWrongTarget:
		return "A command or edit hit the wrong file, repository, branch, worktree, project, host or account."
	case MishapLiveState:
		return "Live state touched by mistake: a running daemon, its data or config, a service, the owner's machine or screen."
	case MishapIgnoredWarning:
		return "An action a warning, memory, convention or gate said not to take."
	case MishapFabricated:
		return "A made-up id, path, flag, command or fact used as if it were real."
	case MishapStrayFile:
		return "A scratch, temporary or output file written to the wrong place or left behind."
	case MishapSkippedStep:
		return "A required step skipped or done out of order: work before a claim, a commit without its lock or gate, an edit during a check."
	case MishapGuardRefusal:
		return "A guard, hook or permission check refused an action the work needed, rightly or by a false positive."
	case MishapOther:
		return "None of these."
	}
	return ""
}

// MishapHazard is how much harm a kind of mishap can do: a fixed property of
// its type (MishapType.Hazard), never a judgment of one report. Two reports
// of one type share a hazard whatever each one cost; what a report actually
// cost is its impact, a separate measure this vocabulary does not hold.
type MishapHazard string

// The hazard levels. The slugs are frozen: a listing filters by these words.
const (
	HazardLow      MishapHazard = "low"
	HazardModerate MishapHazard = "moderate"
	HazardHigh     MishapHazard = "high"
	HazardCritical MishapHazard = "critical"
)

// MishapHazards lists the levels from the least hazardous to the most, the
// order Rank counts in.
var MishapHazards = []MishapHazard{HazardLow, HazardModerate, HazardHigh, HazardCritical}

// MishapUnrated is the listing filter for the reports no hazard rates: the
// other type's and the untyped ones. Like MishapUntyped it is a filter word,
// never a level.
const MishapUnrated = "unrated"

// Hazard is the type's hazard; "" for other and for a value that is not a
// type (MishapTypes decides, as for Valid), which no level rates.
func (t MishapType) Hazard() MishapHazard {
	if !t.Valid() {
		return ""
	}
	switch t {
	case MishapShellTrap, MishapGuardRefusal:
		return HazardLow
	case MishapStrayFile, MishapSkippedStep:
		return HazardModerate
	case MishapWrongTarget, MishapIgnoredWarning, MishapFabricated:
		return HazardHigh
	case MishapLiveState:
		return HazardCritical
	}
	return ""
}

// Valid reports whether h is one of MishapHazards.
func (h MishapHazard) Valid() bool { return slices.Contains(MishapHazards, h) }

// Rank is h's place in MishapHazards counted from 1 (low) to 4 (critical),
// and 0 for a value that is not a level: the step of the ramp it is drawn in.
func (h MishapHazard) Rank() int { return slices.Index(MishapHazards, h) + 1 }

// Types are the types h rates, in MishapTypes order; none for a value that is
// not a level.
func (h MishapHazard) Types() []MishapType {
	var out []MishapType
	for _, t := range MishapTypes {
		if h.Valid() && t.Hazard() == h {
			out = append(out, t)
		}
	}
	return out
}

// Meaning is the level's one-line meaning, as the owner reads it; "" for a
// value that is not a level.
func (h MishapHazard) Meaning() string {
	switch h {
	case HazardLow:
		return "Fails loudly or is stopped: a command broke, or a guard refused it, so little reached anything."
	case HazardModerate:
		return "Leaves something to clean up: a stray file, or a step skipped that the work's coordination relies on."
	case HazardHigh:
		return "Can do real damage unnoticed: the wrong target, a made-up fact, a warning not heeded."
	case HazardCritical:
		return "Touches live state: a running daemon, its data or config, a service, the owner's machine."
	}
	return ""
}

// MishapImpact is what one report actually cost, as an agent rated it after
// reading the report (the seam-mishaps skill): a judgment of one report,
// where MishapHazard is a fixed property of its type. A rating lives beside
// the report (store.MishapRating), never in it: the event log keeps the
// report's words as the agent wrote them.
type MishapImpact string

// The impact levels. The slugs are frozen: ratings keep them and a listing
// filters by these words.
const (
	ImpactNearMiss MishapImpact = "near-miss"
	ImpactMinor    MishapImpact = "minor"
	ImpactMajor    MishapImpact = "major"
	ImpactSevere   MishapImpact = "severe"
)

// MishapImpacts lists the levels from the least costly to the most, the order
// Rank counts in.
var MishapImpacts = []MishapImpact{ImpactNearMiss, ImpactMinor, ImpactMajor, ImpactSevere}

// MishapNotRated is the listing filter for the reports no agent has rated
// yet. Like MishapUnrated it is a filter word, never a level.
const MishapNotRated = "unrated"

// Valid reports whether i is one of MishapImpacts.
func (i MishapImpact) Valid() bool { return slices.Contains(MishapImpacts, i) }

// Rank is i's place in MishapImpacts counted from 1 (near-miss) to 4
// (severe), and 0 for a value that is not a level: the severity step it is
// drawn in, the step the hazard of the same rank wears.
func (i MishapImpact) Rank() int { return slices.Index(MishapImpacts, i) + 1 }

// Meaning is the level's one-line meaning, as the owner reads it and as the
// rating agent is told to judge it; "" for a value that is not a level.
func (i MishapImpact) Meaning() string {
	switch i {
	case ImpactNearMiss:
		return "Caught before it changed anything: a command failed or was refused, or the mistake was seen before it landed."
	case ImpactMinor:
		return "Changed something the session itself undid: it cost time, and nothing outside the session noticed."
	case ImpactMajor:
		return "Reached shared state, another agent's work or the owner's time: a pushed commit, a broken gate, a wrong record others read."
	case ImpactSevere:
		return "Harmed live state, the owner's data or published output, or crossed a fence between projects."
	}
	return ""
}

// Label is the level as a heading ("Near-miss", "Severe"); "" for a value
// that is not a level.
func (i MishapImpact) Label() string {
	if !i.Valid() {
		return ""
	}
	return strings.ToUpper(string(i[:1])) + string(i[1:])
}

// ParseMishap reads a mishap entry's type prefix and returns the type and the
// text after the prefix: ParseMishapEntry without the attribution.
func ParseMishap(text string) (typ MishapType, rest string) {
	typ, _, rest = ParseMishapEntry(text)
	return typ, rest
}

// ParseMishapEntry reads a mishap entry's prefix: its type, the words before
// the entry's first colon when that colon sits within its first bytes,
// compared after trimming, lowercasing and joining the words with '-'
// ("Shell trap:", "shell_trap:" and "shell-trap:" all name shell-trap). A
// report an agent relays for another (a subagent) names who it is about in
// one parenthetical between the type and the colon, spaces allowed on either
// side ("shell-trap (agent rg2): ..."): the parenthesis opens within the
// entry's first bytes and the parenthetical, parentheses included, is at
// most mishapAttributionMax bytes. attribution is what the parentheses hold,
// its runs of white space made single spaces, and "" for an entry with none.
// rest is the text after the prefix, trimmed.
//
// An entry with no colon there, whose opening words are no type ("note:",
// "violated some-memory:"), or whose parenthetical is unclosed, too long or
// not followed by the colon, is an untyped report: typ and attribution are ""
// and rest is text itself. It never refuses an entry.
func ParseMishapEntry(text string) (typ MishapType, attribution, rest string) {
	body := strings.TrimLeftFunc(text, unicode.IsSpace)
	i := strings.IndexAny(body, ":(")
	if i <= 0 || i >= mishapPrefixMax {
		return "", "", text
	}
	candidate := MishapType(strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(body[:i], "_", " "))), "-"))
	if !candidate.Valid() {
		return "", "", text
	}
	after := body[i:]
	if after[0] == '(' {
		end := closingParen(after)
		if end < 0 {
			return "", "", text
		}
		attribution = strings.Join(strings.Fields(after[1:end]), " ")
		after = strings.TrimLeftFunc(after[end+1:], unicode.IsSpace)
		if !strings.HasPrefix(after, ":") {
			return "", "", text
		}
	}
	return candidate, attribution, strings.TrimSpace(after[1:])
}

// closingParen is the index of the parenthesis that closes the one s opens
// with, when it closes within mishapAttributionMax bytes; -1 when it does
// not. Parentheses inside it nest.
func closingParen(s string) int {
	depth := 0
	for i := 0; i < len(s) && i < mishapAttributionMax; i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// MishapText is a report's text for a reader that shows its type beside it:
// the description with its type prefix taken off, the parenthetical naming
// who it is about with it, when the report's recorded type is t and the
// description opens with it. Any other description comes back as it is, so
// an untyped report reads exactly as it was written.
func MishapText(description string, t MishapType) string {
	if !t.Valid() {
		return description
	}
	if typ, _, rest := ParseMishapEntry(description); typ == t {
		return rest
	}
	return description
}
