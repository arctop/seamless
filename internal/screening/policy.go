package screening

import (
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/core"
)

// Hold reasons that are not screen verdicts: who wrote, and what the write
// retires. They sit in the same reasons list as the verdict codes.
const (
	// ReasonTaintedSession: a session marked as having read outside text wrote
	// (or deleted) a briefing-injected kind.
	ReasonTaintedSession Code = "session.tainted"
	// ReasonConstraintSupersede: the write supersedes a constraint.
	ReasonConstraintSupersede Code = "constraint.supersede"
	// ReasonConstraintDelete: the write deletes or archives a constraint.
	ReasonConstraintDelete Code = "constraint.delete"
	// ReasonConstraintDemote: the write turns a constraint into another kind,
	// which drops it from the binding section of every briefing.
	ReasonConstraintDemote Code = "constraint.demote"
	// ReasonLockdown: lockdown is on, and the write touches a
	// briefing-injected kind (writes it, replaces it, supersedes or deletes
	// it). Every such write waits for the owner until lockdown lifts.
	ReasonLockdown Code = "lockdown"
	// ReasonRestrictedAccount: a restricted local account (peer_auth.restricted)
	// wrote, replaced, superseded or deleted a briefing-injected kind. The hold
	// is that account's proposal: it waits for the owner's promotion (the
	// release) whether or not write screening is on, and its Detail["account"]
	// names the account that proposed it (DetailAccount).
	ReasonRestrictedAccount Code = "account.restricted"
	// ReasonRefuseTrigger: with tool-time rules on, the write leaves a memory
	// carrying a refuse trigger with content other than what it replaces: it
	// adds a refuse trigger, or changes a memory that keeps one, a gardener
	// apply's rekind or move among them. A refuse takes effect only on content
	// the owner confirmed, so the change would lapse the confirmation and
	// leave the rule warning; held, the owner's release confirms the new
	// content, and the rule refuses from then on.
	ReasonRefuseTrigger Code = "trigger.refuse"
)

// DetailAccount is the held write's Detail key naming the restricted account
// whose proposal it is (ReasonRestrictedAccount).
const DetailAccount = "account"

// DetailRefuseBase is a held gardener apply's Detail key, set when it was
// held for a refuse trigger (ReasonRefuseTrigger): the core.MemoryDigest of
// the memory it was judged against. Its release confirms the memory the
// apply leaves only while the memory still reads that way
// (gardener.WithConfirmation): a memory that changed after the hold is not
// what the owner released. Unset when the memory was in drift quarantine,
// whose content only the owner's Accept confirms.
const DetailRefuseBase = "refuse_base"

// Reasons lists the non-verdict hold reasons.
var Reasons = []Code{ReasonTaintedSession, ReasonConstraintSupersede, ReasonConstraintDelete, ReasonConstraintDemote, ReasonLockdown,
	ReasonRestrictedAccount, ReasonRefuseTrigger}

// IsProposal reports whether a held write's reasons make it a restricted
// account's proposal (ReasonRestrictedAccount): the owner promotes it rather
// than releasing a screened write.
func IsProposal(reasons []string) bool {
	return slices.Contains(reasons, string(ReasonRestrictedAccount))
}

// BriefingKinds are the memory kinds that bind or steer every session:
// constraints and conventions (each its own briefing section), stages (pinned
// while a gate is live), and protocols -- the coordination contracts agents
// follow, which today ride the briefing's memory index like any other kind but
// carry the same weight. A session marked as having read outside text cannot
// write them without the owner's release.
var BriefingKinds = []core.MemoryKind{core.KindConstraint, core.KindConvention, core.KindProtocol, core.KindStage}

// IsBriefingKind reports whether k is a briefing-injected kind.
func IsBriefingKind(k core.MemoryKind) bool { return slices.Contains(BriefingKinds, k) }

// MemoryText is what the screens read of a memory: everything an agent is
// shown -- the description every index line carries, the body, and the tags.
// The name is a validated slug and cannot carry any of it.
func MemoryText(m core.Memory) string {
	return m.Description + "\n" + m.Body + "\n" + strings.Join(m.Tags, " ")
}

// NoteText is what the screens read of a note.
func NoteText(n core.Note) string {
	return n.Title + "\n" + n.Description + "\n" + n.SourceURL + "\n" + n.Body + "\n" + strings.Join(n.Tags, " ")
}

// Verdict is one write's screening outcome.
type Verdict struct {
	// Introduced are the verdict codes the write adds over what it replaces.
	Introduced []Code
	// Reasons are the codes that hold it: the introduced verdicts that hold,
	// plus any non-verdict reason. Empty means the write lands.
	Reasons []Code
}

// Held reports whether the write is held.
func (v Verdict) Held() bool { return len(v.Reasons) > 0 }

// Strings renders codes for storage and events.
func Strings(codes []Code) []string {
	out := make([]string, len(codes))
	for i, c := range codes {
		out[i] = string(c)
	}
	return out
}

// Judge screens a write's new text against the text it replaces (base is ""
// for a create) and folds in the non-verdict reasons the caller determined.
func Judge(newText, baseText string, rules Rules, extra ...Code) Verdict {
	found := Scan(newText, rules)
	var base Findings
	if baseText != "" {
		base = Scan(baseText, rules)
	}
	intro := found.Introduced(base)
	reasons := HoldCodes(intro)
	for _, r := range extra {
		if r != "" && !slices.Contains(reasons, r) {
			reasons = append(reasons, r)
		}
	}
	return Verdict{Introduced: intro, Reasons: reasons}
}

// MemoryReasons are the non-verdict reasons a memory write holds for: a
// tainted session writing a briefing-injected kind (the kind it writes, or
// the kind it replaces), and a constraint turned into another kind.
func MemoryReasons(tainted bool, newKind, oldKind core.MemoryKind) []Code {
	var out []Code
	if tainted && (IsBriefingKind(newKind) || IsBriefingKind(oldKind)) {
		out = append(out, ReasonTaintedSession)
	}
	if oldKind == core.KindConstraint && newKind != core.KindConstraint {
		out = append(out, ReasonConstraintDemote)
	}
	return out
}

// LeavesRefuseTrigger reports whether a write that lands mem over replaced
// (zero for a create) leaves a memory carrying a refuse trigger with content
// an owner confirmation of replaced would not cover: mem carries one, and its
// core.MemoryDigest -- what a confirmation is stamped with -- differs from
// replaced's. A write that removes every refuse trigger leaves none, so it
// is not held for this; one that changes only what the digest leaves out
// (tags, a star) keeps any confirmation, so neither is it.
func LeavesRefuseTrigger(mem, replaced core.Memory) bool {
	if !core.HasRefuseTrigger(mem.Triggers) {
		return false
	}
	if replaced.ID == "" {
		return true
	}
	return !core.MemoryDigestMatches(replaced, core.MemoryDigest(mem))
}
