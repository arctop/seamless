package access

import (
	"maps"
	"slices"
	"strings"
)

// Family fences (plan family-fences-board-warrants, FF1 section 1.4 and 2.4):
// a family of projects isolated as one unit, whose members are plain (sharing
// freely) or compartments (keeping their own fence against their siblings).
// The clearance rule does not change; a family adds one label level.
//
//   - A label entry is a project slug ("example-vault") or a family label,
//     "family:<name>". A slug never holds ':' (validate.Name), so the two
//     never collide, and access_flows.from_project holds either.
//   - The label is normalized through the topology as it stands at the
//     request: a plain member P of family F becomes family:F; a compartment
//     C of F becomes C and family:F (a compartment reads its family); a
//     standalone fenced project stays itself. History rows keep naming
//     projects; only their reading changes.
//   - A label entry L is cleared into dest when L is dest; when dest is a
//     member (plain or compartment) of F and L is family:F or a project that
//     is now a plain member of F; when the conversation holds an approved
//     flow L -> dest; or when an open standing flow family:F -> dest covers
//     the write's kind (L = family:F). Standing flows are the one way family
//     content reaches an open project.
//
// With no fenced family the topology is empty: every label entry normalizes
// to itself and the rule reads exactly as before.

// FamilyLabelPrefix opens a family's label entry.
const FamilyLabelPrefix = "family:"

// FamilyLabel is the label entry of the fenced family name.
func FamilyLabel(name string) string { return FamilyLabelPrefix + name }

// FamilyOfLabel returns the family a label entry names, and whether it names
// one at all (a project slug does not).
func FamilyOfLabel(entry string) (string, bool) {
	name, ok := strings.CutPrefix(entry, FamilyLabelPrefix)
	if !ok || name == "" {
		return "", false
	}
	return name, true
}

// The item kinds a standing flow may carry (R4): tasks and notes filed into
// the destination, board messages to its sessions, and warrants to an
// executor. Task and note are the item kinds of the same names
// (core.ItemKindTask, core.ItemKindNote): a write's kind is its item's.
// Memories and trials are never carried: a memory would enter every briefing
// at the destination.
const (
	FlowKindTask    = "task"
	FlowKindNote    = "note"
	FlowKindBoard   = "board"
	FlowKindWarrant = "warrant"
)

// FlowKinds is the canonical standing-flow kind set.
var FlowKinds = []string{FlowKindTask, FlowKindNote, FlowKindBoard, FlowKindWarrant}

// FencePath is where one fenced family's member sits, as the store read it:
// its family, and whether it is a compartment (its own isolation is
// confidential or sealed) rather than a plain member.
type FencePath struct {
	Family      string
	Compartment bool
}

// StandingFlow is one open standing flow: content of the family may be
// written into To, for the item kinds listed.
type StandingFlow struct {
	ID     string
	Family string
	To     string
	Kinds  []string
}

// Covers reports whether f carries kind ("" never: a write that names no kind
// takes no standing flow).
func (f StandingFlow) Covers(kind string) bool {
	return kind != "" && slices.Contains(f.Kinds, kind)
}

// Topology is the fence topology as the store read it at the request
// (store.FenceTopology): every fenced family's members, and the open standing
// flows. The zero Topology has no fenced family.
type Topology struct {
	// Members maps each member of a fenced family to its path. A project
	// that is not listed is standalone.
	Members map[string]FencePath
	// Flows are the open standing flows.
	Flows []StandingFlow
}

// Empty reports that t has no fenced family and no standing flow.
func (t Topology) Empty() bool { return len(t.Members) == 0 && len(t.Flows) == 0 }

// PathOf returns project's path, and whether it is a fenced family's member.
func (t Topology) PathOf(project string) (FencePath, bool) {
	p, ok := t.Members[project]
	return p, ok
}

// LabelEntries returns the label entries a fenced project contributes, as
// the topology stands: family:F for a plain member of F; the compartment and
// family:F for a compartment of F; the project itself otherwise. The caller
// passes only fenced projects (the store's label holds no open one).
func (t Topology) LabelEntries(project string) []string {
	if project == "" {
		return nil
	}
	p, ok := t.Members[project]
	switch {
	case !ok:
		return []string{project}
	case p.Compartment:
		return []string{project, FamilyLabel(p.Family)}
	}
	return []string{FamilyLabel(p.Family)}
}

// Normalize returns the label entries of every project in label, sorted and
// distinct; "" is dropped.
func (t Topology) Normalize(label []string) []string {
	var out []string
	for _, p := range label {
		out = append(out, t.LabelEntries(p)...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// FamilyMembers returns family's members, sorted.
func (t Topology) FamilyMembers(family string) []string {
	var out []string
	for slug, p := range t.Members {
		if p.Family == family {
			out = append(out, slug)
		}
	}
	slices.Sort(out)
	return out
}

// standingFlowCovers reports whether an open standing flow of family into
// dest carries kind.
func (t Topology) standingFlowCovers(family, dest, kind string) bool {
	for _, f := range t.Flows {
		if f.Family == family && f.To == dest && f.Covers(kind) {
			return true
		}
	}
	return false
}

// standingFlowInto returns the id of family's open standing flow into dest,
// and whether there is one (at most one is open per pair).
func (t Topology) standingFlowInto(family, dest string) (string, bool) {
	for _, f := range t.Flows {
		if f.Family == family && f.To == dest {
			return f.ID, true
		}
	}
	return "", false
}

// familyClears reports whether the label entry entry is cleared into dest by
// the family rule: dest is a member of F, and entry is family:F or a project
// that is now a plain member of F.
func (t Topology) familyClears(entry, dest string) bool {
	d, ok := t.Members[dest]
	if !ok {
		return false
	}
	if name, isFamily := FamilyOfLabel(entry); isFamily {
		return name == d.Family
	}
	e, ok := t.Members[entry]
	return ok && !e.Compartment && e.Family == d.Family
}

// clone returns a deep copy of t, so a judged state never shares its maps
// with the caller.
func (t Topology) clone() Topology {
	out := Topology{Members: maps.Clone(t.Members)}
	for _, f := range t.Flows {
		f.Kinds = slices.Clone(f.Kinds)
		out.Flows = append(out.Flows, f)
	}
	return out
}
