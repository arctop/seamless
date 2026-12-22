package approval

// The kind of a request for a fenced project, and the carry it states
// (isolation.requests, plan fenced-sessions; migration 039).
//
// The kind follows from the conversation's home and the target, never from
// the agent's choice (KindFor):
//
//   - an open home (or the global scope) and a confidential target: a move;
//   - a confidential home and a confidential target: a grant, read-only or,
//     when the owner chooses, read and write;
//   - any home and a sealed target: a move;
//   - a confidential compartment and a plain member of its own fenced family,
//     asked for read and write: a grant of read and write alone (a release).
//     The compartment reads the member already, so without write there is
//     nothing to ask.
//
// No grant ever involves a sealed project, and a sealed home asks for no
// confidential project.
//
// Every grant or move states the whole carry (store.Carry): the home, every
// fenced project the conversation holds once approved (its label,
// store.HolderLabel, plus the target), and every project it may write to once
// approved (the home, every project a live write grant from the home opens,
// and for a move only the target). Approving clears each flow the carry lists
// (store.Carry.Flows), so the facts the owner approves over name all of them.

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// KindFor is the kind of request a conversation homed in home ("" for the
// global scope) files for target: store.AccessKindMove or
// store.AccessKindGrant. ErrSealed is a confidential target asked from a
// sealed home; ErrNotConfidential a target that is neither confidential nor
// sealed (or no project at all); ErrIsHome the home itself. It is the kind an
// ask without write files; KindForWrite is an ask for read and write.
//
// Each side is judged by the level it presents to the other (store.Fence.
// Facing): inside one fenced family a plain member presents open and a
// compartment its own level, so a plain sibling needs no request at all, a
// confidential compartment asks for a grant and a sealed one for a move.
// Whether the home may take a grant at all is its own fence as the outside
// sees it (Outer): a plain member of a fenced family is a fenced home, whose
// label a grant's flow clears into, never an open one, which only a move
// takes out of the open.
func (g *Grants) KindFor(ctx context.Context, home, target string) (string, error) {
	return kindFor(ctx, g.svc, home, target, false)
}

// KindForWrite is KindFor for an ask of read and write. It differs for one
// pair: a confidential compartment's conversation asks for a grant of a plain
// member of its own fenced family, which presents open to it, since the
// compartment's fence keeps its writes in (store.CanWrite). Without write that
// pair is ErrReadsAlready.
func (g *Grants) KindForWrite(ctx context.Context, home, target string) (string, error) {
	return kindFor(ctx, g.svc, home, target, true)
}

// releases reports whether a write from home into target is a confidential
// compartment's into a plain member of its own fenced family: a release,
// since what is written there is read by the whole family.
func releases(home, target store.Fence) bool {
	return home.Compartment && target.Plain() && home.SameFamily(target) &&
		home.Facing(target) == core.IsolationConfidential
}

// releaseOf is the fenced family inside which grant request a would release a
// compartment's content, as the fences stand now: it asks for read and write
// of a plain member, from a confidential compartment of the same family. ""
// for every other request, a restricted account's tab request among them.
func releaseOf(ctx context.Context, db *sql.DB, a store.AccessApproval) (string, error) {
	if a.Kind != store.AccessKindGrant || a.Account != "" || a.RequestedAccess != store.GrantAccessWrite || a.Carry.IsZero() {
		return "", nil
	}
	_, _, hf, tf, err := facingPair(ctx, db, a.FromProject, a.Project)
	if err != nil || !releases(hf, tf) {
		return "", err
	}
	return hf.Family, nil
}

// facingPair is how home and target stand to each other across the fences:
// the level target presents to home, the level home presents to target, and
// both fences (store.FenceOf). The global scope is standalone and open.
func facingPair(ctx context.Context, db *sql.DB, home, target string) (ti, hi core.Isolation, hf, tf store.Fence, err error) {
	if tf, err = store.FenceOf(ctx, db, target); err != nil {
		return "", "", store.Fence{}, store.Fence{}, err
	}
	if hf, err = store.FenceOf(ctx, db, home); err != nil {
		return "", "", store.Fence{}, store.Fence{}, err
	}
	return tf.Facing(hf), hf.Facing(tf), hf, tf, nil
}

func kindFor(ctx context.Context, s *Service, home, target string, write bool) (string, error) {
	if home == target {
		return "", fmt.Errorf("%w: %s", ErrIsHome, target)
	}
	ti, hi, hf, tf, err := facingPair(ctx, s.cfg.DB, home, target)
	if err != nil {
		return "", err
	}
	switch {
	case ti == core.IsolationSealed:
		return store.AccessKindMove, nil
	case releases(hf, tf):
		if write {
			return store.AccessKindGrant, nil
		}
		return "", fmt.Errorf("%w: %s", ErrReadsAlready, target)
	case ti != core.IsolationConfidential:
		return "", fmt.Errorf("%w: %s", ErrNotConfidential, target)
	case hi == core.IsolationSealed:
		return "", ErrSealed
	case hf.Outer.FencesOutbound():
		return store.AccessKindGrant, nil
	}
	return store.AccessKindMove, nil
}

// carryFor is the carry a request of kind for target states, for the
// conversation who asks for, homed in home: what it holds once approved (its
// label and the target) and where it may write once approved -- for a move
// the target alone; for a grant the home, every project a live write grant
// from the home opens to it, and the target too when write is asked for.
//
// The label is the one the clearance judges (store.ConversationClearance),
// read for the holder ctx speaks for -- under peer_auth that adds the fenced
// projects of the process tree's other conversations, which the asker's own
// holders do not name -- together with every holder's own label
// (store.HolderLabel), so neither reading can understate what is held.
func (s *Service) carryFor(ctx context.Context, who asker, home, target, kind string, write bool, now time.Time) (store.Carry, error) {
	holders := who.held
	holds := []string{target}
	for chunk := range slices.Chunk(holders, holderChunk) {
		label, err := store.HolderLabel(ctx, s.cfg.DB, chunk, home)
		if err != nil {
			return store.Carry{}, err
		}
		for _, e := range label {
			holds = append(holds, e.Project)
		}
	}
	ref := store.ConversationRef{SessionID: who.sess.ID}
	if who.home.ExternalClient != "" && who.home.ExternalSessionID != "" {
		ref = store.ConversationRef{Client: who.home.ExternalClient, ExternalID: who.home.ExternalSessionID}
	}
	judged, err := store.ConversationClearance(ctx, s.cfg.DB, ref, now)
	if err != nil {
		return store.Carry{}, err
	}
	holds = append(holds, judged.Label()...)
	if kind == store.AccessKindMove {
		return store.CarryOf(home, holds, []string{target})
	}
	writeTo := []string{home}
	grants, err := heldGrants(ctx, s.cfg.DB, holders)
	if err != nil {
		return store.Carry{}, err
	}
	for _, g := range grants {
		if g.Access == store.GrantAccessWrite && g.FromProject == home && g.Project != target &&
			g.RevokedAt == nil && g.ExpiresAt.After(now) {
			writeTo = append(writeTo, g.Project)
		}
	}
	if write {
		writeTo = append(writeTo, target)
	}
	return store.CarryOf(home, holds, writeTo)
}

// holderChunk is how many holders one store lookup names (the store refuses
// more than a process chain's hops): a conversation may have linked more
// sessions than that.
const holderChunk = access.MaxChainHops

// heldGrants is every grant any of holders was ever approved, each once,
// read holderChunk holders at a time.
func heldGrants(ctx context.Context, db *sql.DB, holders []store.Holder) ([]store.AccessGrant, error) {
	var out []store.AccessGrant
	seen := map[string]bool{}
	for chunk := range slices.Chunk(holders, holderChunk) {
		rows, err := store.HolderAccessGrants(ctx, db, chunk)
		if err != nil {
			return nil, err
		}
		for _, g := range rows {
			if !seen[g.ID] {
				seen[g.ID] = true
				out = append(out, g)
			}
		}
	}
	return out, nil
}

// CarryFacts is a request's carry as its facts state it (Facts.Carry): the
// home ("" for the global scope), every fenced project the conversation
// holds once approved, and every project it may write to once approved.
type CarryFacts struct {
	Home    string   `json:"home"`
	Holds   []string `json:"holds"`
	WriteTo []string `json:"write_to"`
}

// carryFacts is c as the facts state it, the target a write destination
// exactly when write: a grant's facts state its default (read-only)
// approval, and the read-and-write line says what the other adds.
func carryFacts(c store.Carry, target string, write bool) *CarryFacts {
	out := &CarryFacts{Home: c.Home, Holds: slices.Clone(c.Holds), WriteTo: []string{}}
	for _, d := range c.WriteTo {
		if d != target {
			out.WriteTo = append(out.WriteTo, d)
		}
	}
	if write {
		out.WriteTo = append(out.WriteTo, target)
		slices.Sort(out.WriteTo)
	}
	return out
}

// GrantLine is the line every surface shows for a grant whose request states
// its carry: where the target's content may go once approved -- the home
// first, then every other project the conversation may write to.
func GrantLine(c CarryFacts, target string) string {
	return "content from " + target + " may be copied into " + JoinAnd(grantDestinations(c, target))
}

// ReadWriteLine is what approving a grant as read and write lets happen, as
// one line: the grant's line, then that the agent may change the target and
// that everything it holds may be copied into it.
func ReadWriteLine(c CarryFacts, target string) string {
	s := GrantLine(c, target) + ", and it may change " + target + "'s tasks, memories and notes"
	if held := without(c.Holds, target); len(held) > 0 {
		s += "; content from " + JoinAnd(held) + " may be copied into " + target
	}
	return s
}

// ReleaseLine is what approving a compartment's write into target, a plain
// member of its own fenced family, lets happen, as one line: the change, the
// content that may go out with it, and who reads it there. What the
// conversation holds of the family itself is left out: the family may read
// that in target already.
func ReleaseLine(c CarryFacts, target, family string) string {
	return "it may change " + target + "'s tasks, memories and notes; content from " +
		JoinAnd(without(c.Holds, target, access.FamilyLabel(family))) + " may be copied into " + target +
		", where every plain member and confidential compartment of family " + family + " reads it"
}

// grantDestinations are a grant's write destinations other than its target,
// the home first.
func grantDestinations(c CarryFacts, target string) []string {
	out := []string{c.Home}
	for _, d := range c.WriteTo {
		if d != c.Home && d != target {
			out = append(out, d)
		}
	}
	return out
}

// MoveLine is the line every surface shows for a move into target: where the
// agent worked and what it read, that it works in target from now on and what
// it saw may be written there, and that it can write nowhere it was before.
// A sealed target's line also names what the move carries in, which the seal
// otherwise keeps out. process says how long that lasts: until the agent
// process exits under peer_auth, until the conversation ends without it.
func MoveLine(c CarryFacts, target string, sealed, process bool) string {
	home := c.Home
	if home == "" {
		home = "the global scope"
	}
	read := without(c.Holds, target, c.Home)
	s := "This agent has worked in " + home
	if len(read) > 0 {
		s += " and read " + JoinAnd(read)
	}
	s += ". If you approve, it works in " + target + " from now on, and what it saw may be written into " + target + "."
	if sealed {
		s += " " + target + " is sealed, so nothing enters it otherwise: approving lets in what this agent carries from " +
			JoinAnd(append([]string{home}, read...)) + "."
	}
	until := "the conversation ends"
	if process {
		until = "the agent process exits"
	}
	if c.Home == "" {
		return s + " It can no longer write to the global scope until " + until + "."
	}
	return s + " It can no longer write to " + c.Home + " or the global scope until " + until + "."
}

// JoinAnd joins names as a sentence lists them: "a", "a and b", "a, b and c".
func JoinAnd(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// without is list less every one of drop, in order.
func without(list []string, drop ...string) []string {
	var out []string
	for _, v := range list {
		if !slices.Contains(drop, v) {
			out = append(out, v)
		}
	}
	return out
}

// kindFacts fills in what a grant's or a move's facts say beyond a lock's:
// its carry and the line saying what approving it lets happen (a grant's
// copy line, a move's line), the accesses the owner may choose between with
// what read and write adds, and whether its target is locked -- an approval
// then opens the lock too. targetIso is the target's isolation now. A grant
// that states no carry (an open project's read grant, or one filed before
// migration 039) keeps the copy line it always had. A compartment's write into
// a plain member of its own family (releaseOf) offers read and write alone: it
// reads the member already, so a read-only approval would open nothing.
func (s *Service) kindFacts(ctx context.Context, a store.AccessApproval, targetIso core.Isolation, f *Facts) error {
	warn := func(code, text string) { f.Warnings = append(f.Warnings, Warning{Code: code, Text: text}) }
	switch a.Kind {
	case store.AccessKindGrant:
		if a.Account != "" {
			// A tab request (tab.go): read and write inside the target, for
			// one agent tab of the account, and nothing else to choose.
			f.Account, f.Access = a.Account, accessReadWrite
			if !a.Carry.IsZero() {
				f.Carry = carryFacts(a.Carry, a.Project, true)
			}
			warn(WarnTab, TabLine(a.Account, a.Project))
			break
		}
		if a.Carry.IsZero() {
			warn(WarnCopyInto, CopyIntoLine(a.Project, a.FromProject))
			break
		}
		family, err := releaseOf(ctx, s.cfg.DB, a)
		if err != nil {
			return err
		}
		if family != "" {
			f.Access, f.ReleasesIn = accessReadWrite, family
			f.Carry = carryFacts(a.Carry, a.Project, true)
			warn(WarnCopyInto, ReleaseLine(*f.Carry, a.Project, family))
			break
		}
		f.Carry = carryFacts(a.Carry, a.Project, false)
		warn(WarnCopyInto, GrantLine(*f.Carry, a.Project))
		homeIso, err := store.IsolationOf(ctx, s.cfg.DB, a.FromProject)
		if err != nil {
			return err
		}
		if homeIso == core.IsolationConfidential && targetIso == core.IsolationConfidential {
			// Read and write, between confidential projects only: never from
			// an open project (that is a move) and never with a sealed one.
			f.AccessChoices = []string{accessReadOnly, accessReadWrite}
			f.AskedAccess = accessReadOnly
			if a.RequestedAccess == store.GrantAccessWrite {
				f.AskedAccess = accessReadWrite
			}
			f.ReadWrite = ReadWriteLine(*carryFacts(a.Carry, a.Project, true), a.Project)
		}
	case store.AccessKindMove:
		f.Carry = carryFacts(a.Carry, a.Project, true)
		warn(WarnMove, MoveLine(*f.Carry, a.Project, targetIso == core.IsolationSealed, a.ProcessKey != ""))
	}
	locked, err := s.lockedNow(ctx, a.Project)
	if err != nil {
		return err
	}
	f.Locked = locked
	return nil
}
