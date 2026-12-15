package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// A restricted entry's shape (peer_auth.restricted's exclude and only; plan
// agent-accounts-and-releases, step B) against the projects table, for serve
// and doctor. A relay's restricted accounts (peer_auth.relays' restricted;
// plan networked-relay) take the same shapes and are checked by the same
// rules, each entry named by its relay. The decisions are memory
// restricted-account-reach-decisions:
//
//   - an exclude slug that names no project disables that entry alone (B-D7):
//     a typo there leaves the project it meant reachable, so the account is
//     refused at the door while every other caller is served -- refusing to
//     start would also stop the daemon's own update restarts;
//   - an only slug that names no project, is locked, or is confidential or
//     sealed beside other projects is a warning: only fails closed, so the
//     account just reaches less than its entry says;
//   - an exclude slug whose project is not open now is information: it is
//     excluded in every state.
//
// projectProblems stays the locks' alone, so the restore validator that shares
// it (backups.go) is unchanged.

// reachFinding is one entry's finding: its status (statusFail disables the
// entry), the account, the relay whose entry it is ("" for an entry of
// peer_auth.restricted), and the sentence.
type reachFinding struct {
	status  checkStatus
	account access.Account
	relay   string
	text    string
}

// restrictedCheckName and relayRestrictedCheckName are doctor's row names for
// a restricted entry on this machine and for one on a relay's computer.
const (
	restrictedCheckName      = "peer_auth.restricted"
	relayRestrictedCheckName = "peer_auth.relays.restricted"
)

// reachCheckName is doctor's row name for an entry of relay ("" for this
// machine's).
func reachCheckName(relay string) string {
	if relay == "" {
		return restrictedCheckName
	}
	return relayRestrictedCheckName
}

// reachEntryKey names an entry the way its config key reads, for a finding:
// "peer_auth.restricted <account>", or "peer_auth.relays.<relay>.restricted
// <account there>".
func reachEntryKey(e access.RestrictedEntry) string {
	if e.Relay == "" {
		return "peer_auth.restricted " + e.Account.Name
	}
	return fmt.Sprintf("peer_auth.relays.%s.restricted %s", e.Relay, e.NameThere())
}

// reachEntryUID names an entry's uid for a finding: "uid N", and for a relay's
// account the computer it is a uid on.
func reachEntryUID(e access.RestrictedEntry) string {
	if e.Relay == "" {
		return fmt.Sprintf("uid %d", e.Account.UID)
	}
	return fmt.Sprintf("uid %d on %s", e.Account.UID, e.Relay)
}

// allRestrictedEntries is every restricted entry the policy holds: this
// machine's, by uid, then each mapped relay's, by the relay's name and the
// uid there.
func allRestrictedEntries(policy *access.Policy) []access.RestrictedEntry {
	out := policy.RestrictedEntries()
	for _, relay := range policy.Relays() {
		out = append(out, policy.RelayRestrictedEntries(relay)...)
	}
	return out
}

// restrictedReachFindings checks every restricted entry's exclude and only
// slugs, a relay's entries included, against the projects table and policy's
// locks.
func restrictedReachFindings(ctx context.Context, db *sql.DB, policy *access.Policy) ([]reachFinding, error) {
	var out []reachFinding
	locked := map[string]bool{}
	for _, slug := range policy.OwnerLocked() {
		locked[slug] = true
	}
	for _, e := range allRestrictedEntries(policy) {
		a, key := e.Account, reachEntryKey(e)
		add := func(status checkStatus, text string) { out = append(out, reachFinding{status, a, e.Relay, text}) }
		for _, slug := range e.Exclude {
			p, found, err := store.ProjectBySlug(ctx, db, slug)
			if err != nil {
				return nil, err
			}
			switch {
			case !found:
				add(statusFail, fmt.Sprintf("%s excludes project %q, which "+
					"does not exist: if that is a typo, the project it meant is NOT excluded, so serve refuses this account "+
					"(%s) until the entry is corrected; every other caller is served", key, slug, reachEntryUID(e)))
			case p.Isolation != core.IsolationOpen && p.Isolation != "":
				add(statusInfo, fmt.Sprintf("%s excludes project %q, which "+
					"is %s now: it stays excluded whatever its isolation becomes", key, slug, isolationWord(p.Isolation)))
			}
		}
		if e.Family != "" {
			ff, err := familyShapeFindings(ctx, db, e, locked)
			if err != nil {
				return nil, err
			}
			for _, f := range ff {
				add(f.status, f.text)
			}
		}
		for _, slug := range e.Only {
			_, found, err := store.ProjectBySlug(ctx, db, slug)
			if err != nil {
				return nil, err
			}
			switch {
			case !found:
				add(statusWarn, fmt.Sprintf("%s names project %q under only, "+
					"which does not exist: the account reaches nothing there until the owner creates it", key, slug))
			case locked[slug]:
				add(statusWarn, fmt.Sprintf("%s names project %q under only, "+
					"which is locked: a lock closes a project to every restricted account, so this one does not reach it", key, slug))
			case len(e.Only) > 1:
				// The level the project presents decides, as it decides the
				// reach: a fenced family's plain member presents its family's
				// level whatever its own isolation says.
				f, err := store.FenceOf(ctx, db, slug)
				if err != nil {
					return nil, err
				}
				switch {
				case !f.Outer.FencesOutbound():
				case f.Family != "":
					add(statusWarn, fmt.Sprintf("%s names project %q under only "+
						"beside other projects, and it is a member of fenced family %s, presenting %s: a fenced project is "+
						"reached only as an entry's one project, so this account does not reach it -- give it an entry of its "+
						"own (only: [%s]) on another account, or a family-shaped entry (family: %s)", key, slug, f.Family,
						isolationWord(f.Outer), slug, f.Family))
				default:
					add(statusWarn, fmt.Sprintf("%s names project %q under only "+
						"beside other projects, and it is %s: a confidential or sealed project is reached only as an entry's one "+
						"project, so this account does not reach it -- give it an entry of its own (only: [%s]) on another account, "+
						"or open it", key, slug, isolationWord(f.Outer), slug))
				}
			}
		}
	}
	return out, nil
}

// familyShapeFinding is one finding of a family-shaped entry's lists.
type familyShapeFinding struct {
	status checkStatus
	text   string
}

// familyShapeFindings checks a family-shaped entry's family and lists against
// the fence topology now (FF1 section 4.2, B-D7 extended): an unknown family,
// a compartments slug that is not a compartment of it, a control slug that is
// neither one nor a standalone fenced project, an open or open_read slug that
// does not present open, a grantable slug that no grant can open (missing,
// sealed, or neither a compartment of the family nor a standalone fenced
// project), a converse slug no conversation can be asked into (missing,
// open, or the family's own plain member), and a locked slug each only warn,
// because each fails closed -- the account reaches less than its entry says.
// A locked grantable slug is no finding: the owner's grant to one tab is the
// lock's lease for that tab (DA-T3); nor is a locked or sealed converse slug,
// which a conversation crosses into by the owner's own opening.
func familyShapeFindings(ctx context.Context, db *sql.DB, e access.RestrictedEntry, locked map[string]bool) ([]familyShapeFinding, error) {
	key := reachEntryKey(e)
	var out []familyShapeFinding
	warn := func(format string, args ...any) {
		out = append(out, familyShapeFinding{statusWarn, key + " " + fmt.Sprintf(format, args...)})
	}
	if _, found, err := store.FencedFamilyByName(ctx, db, e.Family); err != nil {
		return nil, err
	} else if !found {
		warn("names family %q, which is not a fenced family: the account reaches nothing of it until the owner fences it", e.Family)
	}
	fenceOf := func(slug string) (store.Fence, bool, error) {
		if _, found, err := store.ProjectBySlug(ctx, db, slug); err != nil || !found {
			return store.Fence{}, false, err
		}
		f, err := store.FenceOf(ctx, db, slug)
		return f, err == nil, err
	}
	for _, list := range []struct {
		key   string
		slugs []string
	}{{"compartments", e.Compartments}, {"control", e.Control}, {"open", e.Open}, {"open_read", e.OpenRead},
		{"grantable", e.Grantable}, {"converse", e.Converse}} {
		for _, slug := range list.slugs {
			f, found, err := fenceOf(slug)
			if err != nil {
				return nil, err
			}
			switch {
			case !found:
				warn("names project %q under %s, which does not exist: the account reaches nothing there until the owner creates it",
					slug, list.key)
			case list.key == "grantable":
				if why := grantableWhyNot(f, e.Family); why != "" {
					warn("names project %q under grantable, which %s now: no grant opens it to the account's agents", slug, why)
				}
			case list.key == "converse":
				if why := converseWhyNot(f, e.Family); why != "" {
					warn("names project %q under converse, which %s now: no conversation can be asked into it", slug, why)
				}
			case locked[slug]:
				warn("names project %q under %s, which is locked: a lock closes a project to every restricted account", slug, list.key)
			case list.key == "compartments" && (f.Family != e.Family || !f.Compartment):
				warn("names project %q under compartments, which is not a compartment of family %s now: the account does not "+
					"reach it", slug, e.Family)
			case list.key == "control" && !(f.Family == e.Family && f.Compartment) && !(f.Family == "" && f.Outer.FencesOutbound()):
				warn("names project %q under control, which is neither a compartment of family %s nor a standalone confidential or "+
					"sealed project now: the account does not control it", slug, e.Family)
			case list.key == "open" && f.Outer.FencesOutbound():
				warn("names project %q under open, which is %s now: the account reaches an open list's projects only while they "+
					"are open", slug, isolationWord(f.Outer))
			case list.key == "open_read" && f.Outer.FencesOutbound():
				warn("names project %q under open_read, which is %s now: the account reads an open_read list's projects only "+
					"while they are open", slug, isolationWord(f.Outer))
			}
		}
	}
	return out, nil
}

// grantableWhyNot is why no tab grant can open a project whose fence is f to a
// family-shaped entry of family: "" when one can -- a compartment of that
// family, or a standalone confidential project, whose own isolation is not
// sealed (approval.Grants.RequestTab's rule).
func grantableWhyNot(f store.Fence, family string) string {
	switch {
	case f.Inner == core.IsolationSealed:
		return "is sealed (a sealed project is reached only by its own sessions)"
	case f.Compartment && f.Family == family:
		return ""
	case f.Family == "" && f.Outer.FencesOutbound():
		return ""
	case f.Family == family:
		return "is a plain member of family " + family
	case f.Family != "":
		return "is a member of another family"
	}
	return "is " + isolationWord(f.Outer)
}

// converseWhyNot is why no conversation can be asked into a project whose
// fence is f by a family-shaped entry of family through converse: "" when one
// can -- a confidential or sealed project, sealed included, that is not the
// family's plain member (the account's own unit, where board_post already
// carries text).
func converseWhyNot(f store.Fence, family string) string {
	switch {
	case f.Family == family && !f.Compartment:
		return "is a plain member of family " + family + ", the account's own unit"
	case !f.Inner.FencesOutbound() && !f.Outer.FencesOutbound():
		return "is open (converse reaches a confidential or sealed project)"
	}
	return ""
}

// converseStates is doctor's statement of a family-shaped entry's converse
// list, each project with its level now, or why no conversation can be asked
// into it. Without a database it is the list alone.
func converseStates(ctx context.Context, db *sql.DB, e access.RestrictedEntry) (string, error) {
	if db == nil {
		return "[" + strings.Join(e.Converse, ", ") + "]", nil
	}
	parts := make([]string, 0, len(e.Converse))
	for _, slug := range e.Converse {
		state := ""
		if _, found, err := store.ProjectBySlug(ctx, db, slug); err != nil {
			return "", err
		} else if !found {
			state = "missing"
		} else {
			f, err := store.FenceOf(ctx, db, slug)
			if err != nil {
				return "", err
			}
			if why := converseWhyNot(f, e.Family); why != "" {
				state = "never: " + strings.TrimPrefix(why, "is ")
			} else {
				state = isolationWord(f.Inner)
			}
		}
		parts = append(parts, slug+" ("+state+")")
	}
	return "[" + strings.Join(parts, ", ") + "]", nil
}

// grantableStates is doctor's statement of a family-shaped entry's grantable
// list, each project with its state now: a compartment or a standalone
// confidential project (and locked, where the grant also opens the lock), or
// why no grant opens it. Without a database it is the list alone.
func grantableStates(ctx context.Context, db *sql.DB, policy *access.Policy, e access.RestrictedEntry) (string, error) {
	if db == nil {
		return "[" + strings.Join(e.Grantable, ", ") + "]", nil
	}
	locked := map[string]bool{}
	for _, slug := range policy.OwnerLocked() {
		locked[slug] = true
	}
	parts := make([]string, 0, len(e.Grantable))
	for _, slug := range e.Grantable {
		state := ""
		if _, found, err := store.ProjectBySlug(ctx, db, slug); err != nil {
			return "", err
		} else if !found {
			state = "missing"
		} else {
			f, err := store.FenceOf(ctx, db, slug)
			if err != nil {
				return "", err
			}
			why := grantableWhyNot(f, e.Family)
			switch {
			case why != "":
				state = "never granted: " + strings.TrimPrefix(why, "is ")
			case f.Compartment:
				state = "compartment"
			default:
				state = "standalone " + isolationWord(f.Outer)
			}
			if why == "" && locked[slug] {
				state += ", locked: the grant opens the lock too"
			}
		}
		parts = append(parts, slug+" ("+state+")")
	}
	return "[" + strings.Join(parts, ", ") + "]", nil
}

// applyRestrictedReach is serve's half: every finding is logged, and the
// entries an exclude typo disabled -- this machine's, and each relay's -- are
// refused from here on.
func applyRestrictedReach(ctx context.Context, db *sql.DB, policy *access.Policy, logger *slog.Logger) (*access.Policy, error) {
	findings, err := restrictedReachFindings(ctx, db, policy)
	if err != nil {
		return nil, err
	}
	var disabled []uint32
	relayDisabled := map[string][]uint32{}
	for _, f := range findings {
		switch f.status {
		case statusFail:
			logger.Error("peer_auth: " + f.text)
			if f.relay == "" {
				disabled = append(disabled, f.account.UID)
			} else {
				relayDisabled[f.relay] = append(relayDisabled[f.relay], f.account.UID)
			}
		case statusWarn:
			logger.Warn("peer_auth: " + f.text)
		default:
			logger.Info("peer_auth: " + f.text)
		}
	}
	if len(disabled) > 0 {
		policy = policy.WithDisabled(disabled)
	}
	for relay, uids := range relayDisabled {
		policy = policy.WithRelayDisabled(relay, uids)
	}
	return policy, nil
}

// restrictedRowTail is what every restricted account's doctor row ends with.
const restrictedRowTail = "its writes are labeled with its name, and its constraints, conventions, protocols and stages " +
	"wait for the owner's promotion"

// restrictedRow is doctor's row for one restricted entry of this machine
// (decision B-D8). A plain entry's row is the one doctor printed before
// shapes existed, word for word; a shaped entry's names its shape and, when
// the database is at hand, what it reaches now (shapedReachRow).
func restrictedRow(ctx context.Context, db *sql.DB, policy *access.Policy, e access.RestrictedEntry, familyFences bool) (check, error) {
	a := e.Account
	if !e.Shaped() {
		return check{statusOK, restrictedCheckName, fmt.Sprintf("%s (uid %d): restricted -- the socket only; "+
			"reads and writes every open project that is not locked, reads global; "+restrictedRowTail, a.Name, a.UID)}, nil
	}
	if e.Family != "" {
		return familyReachRow(ctx, db, policy, e, familyFences)
	}
	return shapedReachRow(ctx, db, policy, e)
}

// relayRestrictedRows is doctor's rows for the relays' restricted entries
// that shape their reach: one row each, as restrictedRow's shaped row. A
// plain entry there has no row of its own: the relay's mapping row names it
// (relayRestrictedWords), word for word as before shapes existed.
func relayRestrictedRows(ctx context.Context, db *sql.DB, policy *access.Policy, familyFences bool) ([]check, error) {
	var out []check
	for _, relay := range policy.Relays() {
		for _, e := range policy.RelayRestrictedEntries(relay) {
			if !e.Shaped() {
				continue
			}
			row, err := restrictedRow(ctx, db, policy, e, familyFences)
			if err != nil {
				return out, err
			}
			out = append(out, row)
		}
	}
	return out, nil
}

// shapedReachRow is doctor's row for one shaped restricted entry, on this
// machine or on a relay's computer: the account, its shape and, when the
// database is at hand, what it reaches now.
func shapedReachRow(ctx context.Context, db *sql.DB, policy *access.Policy, e access.RestrictedEntry) (check, error) {
	a := e.Account
	who, via := fmt.Sprintf("%s (uid %d)", a.Name, a.UID), "the socket only"
	if e.Relay != "" {
		who, via = fmt.Sprintf("%s (uid %d there)", a.Name, a.UID), "through relay "+e.Relay+" only"
	}
	var rule string
	switch {
	case len(e.Exclude) > 0:
		rule = fmt.Sprintf("exclude [%s] -- %s; reads and writes every open project that is not locked "+
			"but those, reads global", strings.Join(e.Exclude, ", "), via)
	case len(e.Only) == 1:
		rule = fmt.Sprintf("only [%s] -- %s; reads and writes that project while it is open, confidential "+
			"or sealed and not locked, and reads global unless it is sealed", e.Only[0], via)
	default:
		rule = fmt.Sprintf("only [%s] -- %s; reads and writes those of them that are open and not locked, "+
			"reads global", strings.Join(e.Only, ", "), via)
	}
	now := ""
	if db != nil {
		states, err := store.ReachProjects(ctx, db)
		if err != nil {
			return check{}, err
		}
		var reach []string
		if e.Relay == "" {
			reach = policy.ReachOf(a.UID, states.Open, states.Fenced)
		} else {
			reach = policy.RelayReachOf(e.Relay, a.UID, states.Open, states.Fenced)
		}
		described := make([]string, 0, len(reach))
		for _, slug := range reach {
			// The level the project presents (a fenced family's member, its
			// family's): with no fenced family, its own isolation.
			f, err := store.FenceOf(ctx, db, slug)
			if err != nil {
				return check{}, err
			}
			described = append(described, fmt.Sprintf("%s (%s)", slug, isolationWord(f.Outer)))
		}
		switch {
		case len(e.Exclude) > 0 && len(reach) == 1:
			now = " (now 1 project)"
		case len(e.Exclude) > 0:
			now = fmt.Sprintf(" (now %d projects)", len(reach))
		case len(described) == 0:
			now = " (now none)"
		default:
			now = " (now " + strings.Join(described, ", ") + ")"
		}
	}
	return check{statusOK, reachCheckName(e.Relay), fmt.Sprintf("%s: restricted, %s%s; %s", who, rule, now, restrictedRowTail)}, nil
}

// familyReachRow is doctor's row for one family-shaped restricted entry, on
// this machine or on a relay's computer (FF1 section 4.2, B-D8 extended): the
// family and its level, the plain members it reaches now, the compartments it
// works in (content), the projects it controls (task metadata), its open list,
// its open_read list with each project's state now (only when it has one, so
// every other entry's row is as before), its exclusions, whether it may
// confirm the family's pure tightenings, and, only when it sets board_direct
// (so every other entry's row is as before), that its sessions and other
// accounts' name each other on the board. It FAILs while family_fences is
// off: the entry then reaches nothing.
func familyReachRow(ctx context.Context, db *sql.DB, policy *access.Policy, e access.RestrictedEntry, familyFences bool) (check, error) {
	a := e.Account
	who, via := fmt.Sprintf("%s (uid %d)", a.Name, a.UID), "the socket only"
	if e.Relay != "" {
		who, via = fmt.Sprintf("%s (uid %d there)", a.Name, a.UID), "through relay "+e.Relay+" only"
	}
	list := func(slugs []string) string {
		if len(slugs) == 0 {
			return "none"
		}
		return "[" + strings.Join(slugs, ", ") + "]"
	}
	level := ""
	var plain, compartments, open, controls []string
	var readOnly []string // the open_read list, each with its state now
	if db != nil {
		fam, found, err := store.FencedFamilyByName(ctx, db, e.Family)
		if err != nil {
			return check{}, err
		}
		level = " (not fenced)"
		if found {
			level = " (" + isolationWord(fam.Isolation) + ")"
		}
		states, err := store.ReachProjects(ctx, db)
		if err != nil {
			return check{}, err
		}
		var reach []string
		reach, controls = policy.EntryReach(e, states.States(true))
		for _, slug := range reach {
			p, member := states.Topology.PathOf(slug)
			switch {
			case member && p.Compartment:
				compartments = append(compartments, slug)
			case member:
				plain = append(plain, slug)
			default:
				open = append(open, slug)
			}
		}
		if len(e.OpenRead) > 0 {
			if readOnly, err = openReadStates(ctx, db, policy, e.OpenRead, policy.EntryReadOnly(e, states.States(true))); err != nil {
				return check{}, err
			}
		}
	}
	text := fmt.Sprintf("%s: restricted, family %s%s -- %s; reads and writes its plain members that are not locked", who,
		e.Family, level, via)
	if db != nil {
		text += fmt.Sprintf(" (now %s)", list(plain))
	}
	text += fmt.Sprintf("; compartments (content) %s", list(e.Compartments))
	if db != nil && len(e.Compartments) > 0 {
		text += fmt.Sprintf(" (now %s)", list(compartments))
	}
	text += fmt.Sprintf("; control (task metadata only) %s", list(e.Control))
	if db != nil && len(e.Control) > 0 {
		text += fmt.Sprintf(" (now %s)", list(controls))
	}
	text += fmt.Sprintf("; open %s", list(e.Open))
	if db != nil && len(e.Open) > 0 {
		text += fmt.Sprintf(" (now %s)", list(open))
	}
	if len(e.OpenRead) > 0 {
		text += fmt.Sprintf("; open (read only) %s", list(e.OpenRead))
		if db != nil {
			text += fmt.Sprintf(" (now %s)", strings.Join(readOnly, ", "))
		}
		text += ": reads them, never writes them, and starts no session in them"
	}
	if len(e.Grantable) > 0 {
		states, err := grantableStates(ctx, db, policy, e)
		if err != nil {
			return check{}, err
		}
		text += fmt.Sprintf("; grantable %s -- each reached, read and write, only by the owner's grant to the one agent "+
			"tab that asks (a passkey or seam approve), until that tab's session ends or the grant's end", states)
	}
	if len(e.Converse) > 0 {
		states, err := converseStates(ctx, db, e)
		if err != nil {
			return check{}, err
		}
		text += fmt.Sprintf("; converse %s -- a board conversation with a session of your own account there, opened by "+
			"you each time (a passkey or seam approve), at most 2h, with no release, and nothing else of the project; "+
			"the tab that talked stays confined to it", states)
	}
	text += fmt.Sprintf("; excludes %s; reads global", list(e.Exclude))
	text += "; each agent tree writes only where everything it read is cleared"
	if e.Tighten {
		text += "; may confirm the family's pure tightenings (family_change), never a release"
	}
	if e.BoardDirect {
		text += "; board_direct: its sessions and any account's address each other by name on the message board " +
			"while both work in plain members of family " + e.Family + ", each message still judged by the board's edge"
	}
	text += "; " + restrictedRowTail
	if !familyFences {
		return check{statusFail, reachCheckName(e.Relay), text + " -- family_fences is off, so this entry reaches nothing: " +
			"turn it on in the console (Settings > Features) or remove the entry"}, nil
	}
	return check{statusOK, reachCheckName(e.Relay), text}, nil
}

// openReadStates describes each slug of an open_read list as doctor's family
// row states it: the project and the level it presents now ("does not exist"
// for a slug no project has, "locked" for one the policy locks), with ", not
// reached" when reached -- what the entry reads only now
// (Policy.EntryReadOnly) -- does not hold it.
func openReadStates(ctx context.Context, db *sql.DB, policy *access.Policy, slugs, reached []string) ([]string, error) {
	locked := policy.OwnerLocked()
	out := make([]string, 0, len(slugs))
	for _, slug := range slugs {
		var state string
		_, found, err := store.ProjectBySlug(ctx, db, slug)
		switch {
		case err != nil:
			return nil, err
		case !found:
			state = "does not exist"
		case slices.Contains(locked, slug):
			state = "locked"
		default:
			f, err := store.FenceOf(ctx, db, slug)
			if err != nil {
				return nil, err
			}
			state = isolationWord(f.Outer)
		}
		if !slices.Contains(reached, slug) {
			state += ", not reached"
		}
		out = append(out, fmt.Sprintf("%s (%s)", slug, state))
	}
	return out, nil
}
