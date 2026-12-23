package access

import (
	"cmp"
	"context"
	"slices"
	"time"
)

// The clearance rule (isolation.requests, plan fenced-sessions; owner
// decisions in the fenced-sessions-design memory). The fence judges the
// conversation, not the connection's binding: what can leak is the agent's
// context, and that only grows.
//
//   - The conversation is the holder the transport vouches for: the agent's
//     kernel-verified process tree under peer_auth (a View in ctx), else the
//     client's own session (the agent client and the session id it issued),
//     found from the agent-process identity or named by the hook -- never the
//     connection's binding, never ambient inference. A client that sends no
//     identity is held by the one session it is bound to, as before.
//   - Its home is the project of its one ambient row: where its own record
//     lives. It does not limit reach.
//   - Its label is every fenced (confidential or sealed) project whose content
//     it may hold: a fenced home, every project its own sessions are in, every
//     grant target and every project it moved through. It only grows: expiry
//     and revocation end reads, never the label.
//   - A flow is an owner-approved permission for one project's content to be
//     written into another (an approval's carry, a grant's own, a move's own).
//
// The one rule: a write's destination must be cleared for everything the
// conversation holds. dest is cleared when every entry of the label is dest
// or has an approved flow into dest. Open projects and the global scope are
// cleared only while the label is empty: no approval ever clears a flow into
// either (the store drops any such row before the rule sees it), and only an
// open standing flow out of a fenced family reaches an open project, for the
// item kinds it names (fences.go). The rule lives in store.CanWrite (through
// WriteCleared and WriteClearedKind) and nowhere else.
//
// Like a lease or a grant, every input is data this layer judges, never data
// it trusts: JudgeConversation keeps a grant only when it names the holder ctx
// speaks for, and keeps nothing for a request no conversation is identified
// by. The label and the flows are the store's reading of P1's rows for exactly
// the holders it derived from the same ctx (store.ConversationClearance).

// Flow is one approved flow as the access layer judges it: content of From
// may be written into To. Via and Ref say what cleared it, as the store found
// it -- an approval's kind and id, or the conversation's own session for a
// fenced home's native flow -- for the provenance stamp a write by it carries
// (Grants.Stamps). The rule never reads them.
type Flow struct {
	From, To string
	Via, Ref string
}

// Conversation is the conversation a request speaks for as the store read it
// (store.ConversationClearance), for JudgeConversation.
type Conversation struct {
	// Key names the conversation without peer_auth: "<client>/<external id>",
	// the encoding Grant.Conversation carries. "" under peer_auth and for a
	// client without an external identity.
	Key string
	// Sessions are the sessions whose session-keyed grants are the
	// conversation's own, without peer_auth: every session of the
	// conversation (its ambient row, the explicit sessions that linked to it,
	// a move's children), since grants filed before migration 039 name the
	// session that asked; or the one session a client without an external
	// identity is bound to.
	Sessions []string
	// Home is the conversation's home: the project of its one ambient row (""
	// for the global scope, or when none was found).
	Home string
	// HomeKnown reports that Home is the project of the conversation's own
	// ambient row, found for the holder ctx speaks for: under peer_auth a row
	// stamped with a process of the verified chain, without it the ambient
	// row of the conversation the surface named. False when no such row was
	// found, and for a client with no external identity, whose Home is only
	// the project of the session it is bound to.
	HomeKnown bool
	// Label is every fenced project the conversation holds, as the store found
	// them fenced at the request. JudgeConversation normalizes it through
	// Topology (fences.go): a fenced family's member becomes its family's
	// label entry.
	Label []string
	// Flows are the approved flows into fenced projects. A flow into an open
	// project or the global scope clears nothing while the label holds
	// anything, so the store never passes one.
	Flows []Flow
	// Grants are the grant rows of the conversation's holders, live or ended.
	Grants []Grant
	// Topology is the fence topology at the request (store.FenceTopology):
	// fenced families' members and the open standing flows. The zero value
	// has no fenced family, and the rule reads exactly as it did before.
	Topology Topology
	// Processes are the process keys whose grants are the conversation's
	// own, for a judgment no request's View vouches for (JudgeRecorded,
	// store.SessionClearance). JudgeConversation ignores them: under
	// peer_auth the View's chain is the holder.
	Processes []string
	// Converse are the projects of the converse conversations whose messages
	// the conversation heard (store.BoardConversationReachConverse): each
	// confines it further than its label (Grants.ConverseHeard).
	Converse []string
}

// JudgeConversation judges the conversation c describes for the holder ctx
// speaks for, at now:
//
//   - under peer_auth (a View in ctx), only the owner's socket view with a
//     kernel-verified process chain holds anything, and a grant is kept only
//     when its process is a hop of that chain (a session's or a
//     conversation's grant never is). A TCP request holds nothing, and
//     nothing is refused it here. A mapped relay's socket view counts, its
//     hops' keys naming the relay;
//   - a restricted account whose entry is family-shaped (View.FamilyShaped,
//     FF1 section 4.1) is held by its socket view's chain as the owner is,
//     its label read from its tree's sessions (store.ConversationClearance).
//     The one grant it keeps is a tab grant (tabgrant.go): one that names the
//     account and a process of that chain, for a project its entry lists under
//     grantable now. Every other restricted account -- a bare, exclude or
//     only entry -- holds nothing, as before: B-D3's invariant keeps such a
//     reach to one unit;
//   - without peer_auth, a grant is kept only when it names the conversation
//     (Key), or -- naming neither a process nor a conversation -- one of its
//     Sessions. A request no conversation and no session identifies holds
//     nothing.
//
// A kept grant is live when it was not ended and expires after now. The
// label is normalized through c's topology (fences.go), and the label and
// flows are sorted and deduplicated.
func JudgeConversation(ctx context.Context, now time.Time, c Conversation) Grants {
	v, hasView := FromContext(ctx)
	var chain map[string]bool
	if hasView {
		if !v.ChainHolds() {
			return Grants{}
		}
		chain = make(map[string]bool, len(v.who.Chain))
		for _, t := range v.who.Chain {
			if k := t.Key(); k != "" {
				chain[k] = true
			}
		}
	} else if c.Key == "" && len(c.Sessions) == 0 {
		return Grants{}
	}
	restricted := hasView && v.who.Kind == KindRestricted
	return judge(now, c, func(r Grant) bool {
		if restricted {
			// A restricted account takes no grant but its own tab's: one that
			// names the account, a process of this chain and a project its
			// entry lists under grantable now.
			return v.holdsTabGrant(r, chain)
		}
		if r.Account != "" {
			// A tab grant is a restricted account's alone: never the owner's,
			// and never a conversation's or a session's.
			return false
		}
		if hasView {
			// "" is never a chain key: a session's or a conversation's grant
			// holds nothing under peer_auth.
			return chain[r.Process]
		}
		return r.Process == "" && c.holdsUnkeyed(r)
	})
}

// ChainHolds reports whether v's conversation is held by its kernel-verified
// process chain under the clearance rule: the owner's socket view with a
// chain, and a family-shaped restricted account's (FamilyShaped) socket view
// with one. Every other view holds nothing.
func (v View) ChainHolds() bool {
	if !v.who.Socket || !v.who.HasProcess {
		return false
	}
	switch v.who.Kind {
	case KindOwner:
		return true
	case KindRestricted:
		_, ok := v.FamilyShaped()
		return ok
	}
	return false
}

// JudgeRecorded judges the conversation c describes from its recorded rows
// alone, at now: a grant is kept when it names one of c's Processes, its
// conversation (Key), or -- naming neither a process nor a conversation --
// one of its Sessions. It reads no View: it is for judging a conversation
// that is not the request's own (store.SessionClearance, the board's
// recipient), whose holders the store resolved from its rows. A conversation
// no key, session or process identifies holds nothing.
func JudgeRecorded(now time.Time, c Conversation) Grants {
	if c.Key == "" && len(c.Sessions) == 0 && len(c.Processes) == 0 {
		return Grants{}
	}
	return judge(now, c, func(r Grant) bool {
		if r.Process != "" {
			return slices.Contains(c.Processes, r.Process)
		}
		return c.holdsUnkeyed(r)
	})
}

// holdsUnkeyed reports whether a grant that names no process is c's: it names
// c's conversation (Key), or -- naming no conversation either -- one of its
// Sessions.
func (c Conversation) holdsUnkeyed(r Grant) bool {
	if r.Conversation != "" {
		return c.Key != "" && r.Conversation == c.Key
	}
	return r.Session != "" && slices.Contains(c.Sessions, r.Session)
}

// judge builds the judged state of c at now from the grants keep accepts: a
// kept grant is live when it was not ended and expires after now, and every
// kept grant's From is in the confinement.
func judge(now time.Time, c Conversation, keep func(Grant) bool) Grants {
	g := Grants{judged: true, home: c.Home, homeKnown: c.HomeKnown}
	for _, r := range c.Grants {
		if r.Project == "" || r.From == "" || r.Project == r.From || !keep(r) {
			continue
		}
		if !slices.Contains(g.confined, r.From) {
			g.confined = append(g.confined, r.From)
		}
		if !r.Ended && r.Expires.After(now) {
			g.live = append(g.live, r)
		}
	}
	slices.Sort(g.confined)
	sortLive(g.live)
	return g.withConversation(c)
}

// withConversation completes a judged state with c's label, normalized
// through its topology, its flows and the topology itself.
func (g Grants) withConversation(c Conversation) Grants {
	g.topo = c.Topology.clone()
	g.label = g.topo.Normalize(c.Label)
	g.held = distinctSlugs(c.Label)
	g.converse = distinctSlugs(c.Converse)
	for _, f := range c.Flows {
		if f.From != "" && f.To != "" && f.From != f.To {
			g.flows = append(g.flows, f)
		}
	}
	// One flow per pair, the first the store listed: what cleared a pair is
	// the record a stamp names, and two records for one pair clear nothing
	// more than one.
	slices.SortStableFunc(g.flows, compareFlows)
	g.flows = slices.CompactFunc(g.flows, func(a, b Flow) bool { return compareFlows(a, b) == 0 })
	return g
}

func compareFlows(a, b Flow) int {
	return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
}

// sortLive orders live grants by target project, the latest-ending first.
func sortLive(live []Grant) {
	slices.SortFunc(live, func(a, b Grant) int {
		if c := cmp.Compare(a.Project, b.Project); c != 0 {
			return c
		}
		return b.Expires.Compare(a.Expires)
	})
}

// Judged reports that g is a conversation JudgeConversation judged: its
// writes meet the clearance rule. A legacy judged state (JudgeGrants) and the
// zero value report false.
func (g Grants) Judged() bool { return g.judged }

// Home is the conversation's home ("" for the global scope or none known).
func (g Grants) Home() string { return g.home }

// HomeKnown reports that Home is the project of the conversation's own
// ambient row (Conversation.HomeKnown): the conversation is identified, and
// the surface may speak for it from its home. False for the zero value, a
// legacy judged state, and a client with no external identity.
func (g Grants) HomeKnown() bool { return g.judged && g.homeKnown }

// Label returns the label entries the conversation holds, sorted: fenced
// projects, and family labels (FamilyLabel) for what it holds of a fenced
// family.
func (g Grants) Label() []string { return slices.Clone(g.label) }

// Held returns the fenced projects the label was drawn from, sorted: Label
// before a family's members became its label entry. It is what a restricted
// account's process tree is marked with (approval.Marks.Hold).
func (g Grants) Held() []string { return slices.Clone(g.held) }

// distinctSlugs is slugs sorted, without blanks and repeats.
func distinctSlugs(slugs []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(slices.DeleteFunc(slices.Clone(slugs),
		func(p string) bool { return p == "" }))))
}

// ConverseHeard returns the projects of the converse conversations the
// conversation heard, sorted: a restricted account's tab that talked, through
// its entry's converse list alone, with a session in one of them. Beside what
// the label confines, such a tab sends nothing on the board to any project
// but these (store.BoardEdge), asks for no conversation into another
// (approval), and requests and files no warrant (warrants).
func (g Grants) ConverseHeard() []string { return slices.Clone(g.converse) }

// ConverseConfines reports whether the conversation heard a converse
// conversation into a project other than project ("" for none): what
// ConverseHeard confines it to does not hold project.
func (g Grants) ConverseConfines(project string) bool {
	return len(g.converse) > 0 && (project == "" || !slices.Contains(g.converse, project) || len(g.converse) > 1)
}

// Topology returns the fence topology the conversation was judged by.
func (g Grants) Topology() Topology { return g.topo.clone() }

// Flows returns the approved flows into fenced projects, sorted.
func (g Grants) Flows() []Flow { return slices.Clone(g.flows) }

// Cleared reports whether dest ("" is the global scope) is cleared for
// everything g holds, for a write that names no item kind: ClearedKind with
// kind "", which no standing flow carries.
func (g Grants) Cleared(dest string) bool { return g.ClearedKind(dest, "") }

// ClearedKind reports whether dest ("" is the global scope) is cleared for
// everything g holds, for a write of kind (an item kind, FlowKinds; "" for
// none). For a conversation: every label entry is dest, or is cleared into
// dest by the family rule or an open standing flow carrying kind (fences.go),
// or has an approved flow into dest; with an empty label everything is
// cleared, and with a non-empty one never the global scope, and an open
// project only through a standing flow. For a legacy judged state
// (JudgeGrants): the confinement its grants leave, dest one of the projects
// they were approved from. The zero value clears everything.
func (g Grants) ClearedKind(dest, kind string) bool {
	if !g.judged {
		return len(g.confined) == 0 || (dest != "" && slices.Contains(g.confined, dest))
	}
	if len(g.label) == 0 {
		return true
	}
	if dest == "" {
		return false
	}
	for _, entry := range g.label {
		if !g.entryClearedInto(entry, dest, kind) {
			return false
		}
	}
	return true
}

// entryClearedInto reports whether one label entry is cleared into dest for
// a write of kind.
func (g Grants) entryClearedInto(entry, dest, kind string) bool {
	if entry == dest || g.topo.familyClears(entry, dest) || g.flowsInto(entry, dest) {
		return true
	}
	family, ok := FamilyOfLabel(entry)
	return ok && g.topo.standingFlowCovers(family, dest, kind)
}

func (g Grants) flowsInto(from, to string) bool {
	_, found := g.flowIndex(from, to)
	return found
}

// flowIndex finds the flow from -> to in g's sorted flows.
func (g Grants) flowIndex(from, to string) (int, bool) {
	return slices.BinarySearchFunc(g.flows, Flow{From: from, To: to}, compareFlows)
}

// ClearedProjects returns the fenced projects g's writes are cleared for,
// sorted: the label's projects, the members of the families it holds and the
// destinations of its flows that pass Cleared. A refusal names them as where
// the conversation may still write. For a legacy judged state it is the
// confinement's projects; it is nil while nothing is held (then every
// destination is cleared).
func (g Grants) ClearedProjects() []string {
	if !g.judged {
		return slices.Clone(g.confined)
	}
	if len(g.label) == 0 {
		return nil
	}
	var candidates []string
	for _, entry := range g.label {
		if family, ok := FamilyOfLabel(entry); ok {
			candidates = append(candidates, g.topo.FamilyMembers(family)...)
			continue
		}
		candidates = append(candidates, entry)
	}
	for _, f := range g.flows {
		candidates = append(candidates, f.To)
	}
	slices.Sort(candidates)
	var out []string
	for _, p := range slices.Compact(candidates) {
		if g.Cleared(p) {
			out = append(out, p)
		}
	}
	return out
}

// WithRead returns g as it would stand once a read grant of target, asked
// from from, is approved: target's label entries join the label (a fenced
// family's member joins as its family, fences.go), and their flow into from
// is cleared when from is fenced. It is for what a request's text promises; it
// judges nothing. A state that is not a judged conversation comes back
// unchanged.
func (g Grants) WithRead(target, from string, fromFenced bool) Grants {
	if !g.judged || target == "" {
		return g
	}
	out := g
	adds := []string{target}
	if fromFenced && from != "" {
		adds = append(adds, from)
	}
	out.label = append(slices.Clone(g.label), g.topo.Normalize(adds)...)
	slices.Sort(out.label)
	out.label = slices.Compact(out.label)
	out.flows = slices.Clone(g.flows)
	if fromFenced && from != "" && from != target {
		for _, entry := range g.topo.LabelEntries(target) {
			if entry != from {
				out.flows = append(out.flows, Flow{From: entry, To: from})
			}
		}
		slices.SortStableFunc(out.flows, compareFlows)
		out.flows = slices.CompactFunc(out.flows, func(a, b Flow) bool { return compareFlows(a, b) == 0 })
	}
	return out
}

// WriteCleared reports whether a write into dest ("" is the global scope) is
// cleared for everything the conversation ctx carries holds (Grants.Cleared):
// WriteClearedKind for a write that names no item kind.
func WriteCleared(ctx context.Context, dest string) bool { return WriteClearedKind(ctx, dest, "") }

// WriteClearedKind reports whether a write of kind (an item kind, FlowKinds;
// "" for none) into dest is cleared for everything the conversation ctx
// carries holds (Grants.ClearedKind). It is store.CanWriteKind's clearance
// step, which only refuses: with nothing in ctx -- isolation.requests off, or
// a request no conversation identifies -- everything is cleared, and the
// fence is exactly what it was.
func WriteClearedKind(ctx context.Context, dest, kind string) bool {
	g, ok := GrantsFrom(ctx)
	if !ok {
		return true
	}
	return g.ClearedKind(dest, kind)
}

// WriteGranted reports whether ctx holds a live read-and-write grant of dest
// approved from from, and from is the conversation's home: the one thing that
// opens a fenced caller's outbound fence (store.CanWrite, the mirror of
// ReadGranted in CanRead). It never answers for the global scope, a legacy
// judged state or a conversation whose home is elsewhere.
func WriteGranted(ctx context.Context, from, dest string) bool {
	if from == "" || dest == "" || from == dest {
		return false
	}
	g, _ := GrantsFrom(ctx)
	if !g.judged || g.home != from {
		return false
	}
	for _, l := range g.live {
		if l.Write && l.From == from && l.Project == dest {
			return true
		}
	}
	return false
}
