package store

import (
	"github.com/arctop/seamless/jcs"
)

// The canonical form of a family change's effects (RFC 8785, the jcs
// package): the bytes the preview hash is the SHA-256 of, the passkey's
// challenge when one signs, and the family_changes.effects column. It is built
// as an explicit tree, never from encoding/json's output, which would
// silently repair invalid UTF-8 and let two different inputs reach one hash
// (jcs refuses such a string instead). Its member names and omissions are the
// JSON tags of the Go types, so a stored row decodes back into
// FamilyChangeEffects and hashes to its preview_hash again.

// familyEffectsCanonical returns e's canonical form.
func familyEffectsCanonical(e FamilyChangeEffects) ([]byte, error) {
	return jcs.Encode(e.tree())
}

func (e FamilyChangeEffects) tree() map[string]any {
	m := map[string]any{"v": e.V, "change": e.Change.tree(), "release": e.Release}
	if len(e.Fences) > 0 {
		fences := make([]any, len(e.Fences))
		for i, f := range e.Fences {
			fences[i] = map[string]any{"project": f.Project, "before": f.Before.tree(), "after": f.After.tree()}
		}
		m["fences"] = fences
	}
	if len(e.Reach) > 0 {
		reach := make([]any, len(e.Reach))
		for i, r := range e.Reach {
			rm := map[string]any{"from": r.From, "to": r.To}
			setString(rm, "read", r.Read)
			setString(rm, "write", r.Write)
			reach[i] = rm
		}
		m["reach"] = reach
	}
	if e.MovesOpenFamily {
		m["moves_open_family"] = true
	}
	if len(e.LeavesFamilies) > 0 {
		leaves := make([]any, len(e.LeavesFamilies))
		for i, l := range e.LeavesFamilies {
			leaves[i] = map[string]any{"project": l.Project, "family": l.Family}
		}
		m["leaves_families"] = leaves
	}
	for key, links := range map[string][]ParentLink{"detaches_parents": e.DetachesParents, "blocked_by": e.BlockedBy} {
		if len(links) == 0 {
			continue
		}
		out := make([]any, len(links))
		for i, l := range links {
			out[i] = map[string]any{"child": l.Child, "parent": l.Parent}
		}
		m[key] = out
	}
	if len(e.EndsFlows) > 0 {
		m["ends_flows"] = append([]string(nil), e.EndsFlows...)
	}
	return m
}

func (c FamilyChange) tree() map[string]any {
	m := map[string]any{"kind": c.Kind, "family": c.Family}
	setString(m, "project", c.Project)
	setString(m, "level", string(c.Level))
	setString(m, "own", string(c.Own))
	if len(c.Members) > 0 {
		m["members"] = append([]string(nil), c.Members...)
	}
	if len(c.Kinds) > 0 {
		m["kinds"] = append([]string(nil), c.Kinds...)
	}
	setString(m, "flow", c.Flow)
	return m
}

func (f Fence) tree() map[string]any {
	m := map[string]any{"project": f.Project, "inner": string(f.Inner), "outer": string(f.Outer)}
	setString(m, "family", f.Family)
	if f.Compartment {
		m["compartment"] = true
	}
	return m
}

// setString sets m[key] to v unless v is empty, as an omitempty tag does.
func setString(m map[string]any, key, v string) {
	if v != "" {
		m[key] = v
	}
}
