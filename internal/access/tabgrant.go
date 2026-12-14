package access

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// Tab grants (plan dispatcher-hub, DA-T3): a family-shaped restricted entry's
// grantable list names compartments of its family, or standalone fenced
// projects, that one agent tab of the account -- one Claude Code or Codex
// session, one kernel-verified process tree -- may ask the owner for. The
// owner's approval (a passkey, or seam approve in a terminal of the owner's
// own: never the in-session Touch ID dialog, whose key lives in the owner's
// account) is a grant keyed on the tab's agent process, read and write inside
// the project, until the tab's session ends or the grant's end
// (peer_auth.max_lease at most), whichever comes first. Nothing extends it: a
// refresh is a new request and a new approval.
//
// A grant is data this layer judges, never data it trusts -- the rule leases
// and grants follow. The transport loads the grant rows for the connection's
// chain and hands them to WithTabGrants, which keeps one only when all of
// these hold: the view is that account's family-shaped socket view with a
// kernel-verified chain (ChainHolds), the grant names that account and a
// process of the chain, its project is on the entry's grantable list as the
// config reads now, and it has not ended. A kept grant adds its project to the
// reach (WithReachStates) while the project is a compartment of the entry's
// family or a standalone fenced project, not sealed and not excluded -- locked
// or not: the grant is the lock's lease for that tab, one approval with one
// end. JudgeConversation keeps the same grants in the conversation's state.
//
// What the tab may do with it is the clearance rule's (clearance.go): the
// grant's project joins the tab's label from its approval on, and the label
// only grows. While the grant lives, the tab writes only inside that project
// (the approval clears each label entry into it). Once it ends, the project
// leaves the reach and the tab writes nowhere -- not into the project, not into
// its family: it is spent, and the next visit is a fresh tab's.

// WithTabGrants returns v with the live tab grants in grants that apply to it
// at now attached, and its reach drawn again with them when WithReachStates
// already drew it. Every other view comes back unchanged. The grants are
// judged once, at now: a request that began before a grant ended finishes
// under it, and the transport builds a View per request.
func (v View) WithTabGrants(now time.Time, grants []Grant) View {
	if v.who.Kind != KindRestricted {
		return v
	}
	chain := v.chainKeys()
	var kept map[string]Grant
	for _, g := range grants {
		if g.Ended || !g.Expires.After(now) || !v.holdsTabGrant(g, chain) {
			continue
		}
		if prev, dup := kept[g.Project]; dup && !g.Expires.After(prev.Expires) {
			continue
		}
		if kept == nil {
			kept = map[string]Grant{}
		}
		kept[g.Project] = g
	}
	v.tabGrants = kept
	if v.statesSet {
		return v.WithReachStates(v.states)
	}
	return v
}

// chainKeys is the set of v's kernel-verified chain's keys, nil when no chain
// holds v's conversation (ChainHolds).
func (v View) chainKeys() map[string]bool {
	if !v.ChainHolds() {
		return nil
	}
	out := make(map[string]bool, len(v.who.Chain))
	for _, t := range v.who.Chain {
		if k := t.Key(); k != "" {
			out[k] = true
		}
	}
	return out
}

// holdsTabGrant reports whether tab grant g is v's own: v is a family-shaped
// restricted account's socket view with a chain (chain, its keys), g names
// that account and one of the chain's processes, and g's project is on the
// entry's grantable list now. A grant that names no account is never a tab's.
func (v View) holdsTabGrant(g Grant, chain map[string]bool) bool {
	if v.who.Kind != KindRestricted || g.Account == "" || g.Account != v.Account() || g.Project == "" {
		return false
	}
	if g.Process == "" || !chain[g.Process] {
		return false
	}
	return v.Grantable(g.Project)
}

// tabGranted is the set of projects v's live tab grants name.
func (v View) tabGranted() map[string]bool {
	if len(v.tabGrants) == 0 {
		return nil
	}
	out := make(map[string]bool, len(v.tabGrants))
	for p := range v.tabGrants {
		out[p] = true
	}
	return out
}

// tabReaches reports whether a live tab grant of slug adds it to the reach r
// draws from s (fenced, the projects s presents fenced): slug is on r's
// grantable list, not excluded, presents fenced, is not sealed, and is a
// compartment of r's family or no fenced family's member at all.
func (r reachRule) tabReaches(s ReachStates, fenced map[string]bool, slug string) bool {
	if slug == "" || !slices.Contains(r.grantable, slug) || r.exclude[slug] || !fenced[slug] || slices.Contains(s.Sealed, slug) {
		return false
	}
	if p, member := s.Topology.Members[slug]; member {
		return p.Family == r.family && p.Compartment
	}
	return true
}

// TabGrant returns the live tab grant v holds on project (WithTabGrants), if
// any: the end the warnings count down to.
func (v View) TabGrant(project string) (Grant, bool) {
	g, ok := v.tabGrants[project]
	return g, ok
}

// TabGrants returns every live tab grant v holds, by project.
func (v View) TabGrants() []Grant {
	out := make([]Grant, 0, len(v.tabGrants))
	for _, g := range v.tabGrants {
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b Grant) int {
		switch {
		case a.Project < b.Project:
			return -1
		case a.Project > b.Project:
			return 1
		}
		return 0
	})
	return out
}

// Grantable reports whether v is a family-shaped restricted account whose
// entry lists project under grantable: one of its agent tabs may ask the
// owner for it. Every other view, and the global scope, answers false.
func (v View) Grantable(project string) bool {
	if project == "" {
		return false
	}
	rule, known := v.rule()
	return known && rule.familyShaped() && slices.Contains(rule.grantable, project)
}

// GrantableProjects returns the projects v's entry lists under grantable,
// sorted; nil for every view that may ask for none.
func (v View) GrantableProjects() []string {
	rule, known := v.rule()
	if !known || !rule.familyShaped() {
		return nil
	}
	return slices.Clone(rule.grantable)
}

// TabAsks reports whether v may file a tab grant request at all: a
// family-shaped restricted account's socket view with a kernel-verified chain
// (ChainHolds) whose entry lists anything under grantable.
func (v View) TabAsks() bool {
	return v.ChainHolds() && len(v.GrantableProjects()) > 0
}

// Grantable is View.Grantable for the View in ctx.
func Grantable(ctx context.Context, project string) bool {
	v, _ := FromContext(ctx)
	return v.Grantable(project)
}

// TabAsks is View.TabAsks for the View in ctx.
func TabAsks(ctx context.Context) bool {
	v, _ := FromContext(ctx)
	return v.TabAsks()
}

// HasGrantable reports whether any family-shaped restricted entry, on this
// machine or on a relay's computer, lists a project under grantable: only
// then do the transport load tab grants and the MCP server offer
// access_request to a restricted account.
func (p *Policy) HasGrantable() bool {
	if p == nil {
		return false
	}
	for _, r := range p.rules {
		if r.familyShaped() && len(r.grantable) > 0 {
			return true
		}
	}
	for _, rp := range p.relays {
		for _, r := range rp.rules {
			if r.familyShaped() && len(r.grantable) > 0 {
				return true
			}
		}
	}
	return false
}

// NoTouchIDForTabs is what every surface says of a tab request's approval
// paths: the owner's own proof only.
const NoTouchIDForTabs = "the in-session Touch ID dialog is not offered for it: the approver key lives in the " +
	"owner's account, not this one"

// TabSpentLine is what a tab is told about the end of its grant: the label
// only grows, so a tab that worked in the project writes nowhere once the
// grant ends.
func TabSpentLine(project string) string {
	return "while it lasts this agent writes only inside " + project + "; once it ends this agent can write nowhere " +
		"(it holds " + project + "'s content), so start a fresh agent for other work"
}

// tabRefusal is a restricted account's refusal of a grantable project it holds
// no live tab grant on: the rule, and how it asks the owner. It names nothing
// beyond the project its own entry lists.
func tabRefusal(account, project string) error {
	return &RefusalError{msg: fmt.Sprintf("project %s is not reachable from account %s without the owner's grant: "+
		"this account may ask the owner for it, for this agent alone -- call access_request with project=%s and a "+
		"reason, and the owner approves it with a passkey or with `seam approve` "+OwnTerminal+" "+NotBang+"; "+
		NoTouchIDForTabs+". "+TabSpentLine(project), project, account, project)}
}

// TabNotGrantable is the refusal of a tab request for a project the asking
// account's entry does not list under grantable, or that no grant can open
// now: nothing is filed, and the words read the same for a project that does
// not exist, as every shaped entry's refusal does.
func TabNotGrantable(account, project string) error {
	return &RefusalError{msg: fmt.Sprintf("account %s files no access request for project %s: the owner gives this "+
		"account only the projects project_list shows, and lets its agents ask only for the projects its entry names "+
		"-- keep to those", account, project)}
}

// TabSealedRefusal is the refusal of a tab request for a sealed project:
// nothing is filed, and no grant ever opens one.
func TabSealedRefusal(account, project string) error {
	return &RefusalError{msg: fmt.Sprintf("account %s files no access request for project %s: it is sealed, and a "+
		"sealed project is reached only by its own sessions -- no grant ever opens one", account, project)}
}
