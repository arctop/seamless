package config

import (
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/arctop/seamless/internal/validate"
)

// RestrictedAccount is one entry of peer_auth.restricted: an OS account (a
// user name or a numeric uid) and, optionally, the shape of its reach (plan
// agent-accounts-and-releases, step B; memory restricted-account-reach-decisions).
//
// In the file an entry is either a plain name or uid, which reaches what every
// restricted account reached before shapes existed -- every open project that
// is not locked, reading and writing, and the global scope read-only -- or a
// mapping:
//
//	restricted:
//	  - _example_helper                            # plain
//	  - account: _example_agent
//	    exclude: [example-pipeline, example-vault] # every open, unlocked project but these
//	  - account: _example_desk
//	    only: [example-desk]                       # only these projects
//
// `only` names any number of open projects, or exactly one confidential or
// sealed project on its own, which the account then reads and writes: a reach
// that holds a fenced project holds nothing else (internal/access, WithReach).
// `exclude` and `only` never appear together. The reach itself is judged per
// request against the projects table; the config only names it.
//
// A family-shaped entry (plan family-fences-board-warrants, FF1 section 4.2)
// reaches a fenced family instead, and its conversations are held to the
// clearance rule (internal/access, clearance.go):
//
//	restricted:
//	  - account: _example_agent
//	    family: example-co                # the family's plain members
//	    compartments: [example-vault]     # content work in these compartments
//	    exclude: [example-web]            # taken out of every list
//	    open: [example-tracker]           # open projects outside the family
//	  - account: _example_dispatch
//	    family: example-co
//	    control: [example-ledger]         # metadata only (the control view)
//	    open_read: [example-tracker]      # open projects it reads, never writes
//	    grantable: [example-vault]        # compartments one agent tab may ask the owner for
//	    converse: [example-safe]          # projects it may ask the owner for a conversation with, and nothing else
//	    tighten: true                     # may confirm the family's pure tightenings
//	    board_direct: true                # may name sessions of other accounts on the board
//
// compartments, control, open, open_read, grantable, converse, tighten and
// board_direct need family; only never combines with family or open_read; no
// slug is in both compartments and control, no open_read slug is in
// compartments, control, open or grantable, no grantable slug is in
// compartments or open (a grantable project is reached only by the owner's
// grant to one tab; it may also be under control), and no converse slug is in
// any other list (a converse project is one the account reaches no other way).
//
// The mapping form was added after v0.8.5, the family keys after v0.11.9,
// open_read, grantable and board_direct after v0.12.7, and converse after
// v0.13.0: a release before any of them refuses the entry at load.
type RestrictedAccount struct {
	// Account is the OS user name or numeric uid.
	Account string
	// Exclude names open projects the account never reaches, in any state.
	Exclude []string
	// Only names the projects the account reaches, and nothing else.
	Only []string
	// Family is the fenced family whose plain members the account reaches
	// ("" for an entry that names none).
	Family string
	// Compartments are compartments of Family the account works in, content
	// and all.
	Compartments []string
	// Control are compartments of Family, or standalone fenced projects,
	// whose task metadata the account reads (the control view): never their
	// content.
	Control []string
	// Open are open projects outside Family the account reaches.
	Open []string
	// OpenRead are open projects outside Family the account reads and never
	// writes: no write of its own goes there, through a standing flow or any
	// other way, and none of its sessions is placed there.
	OpenRead []string
	// Grantable are compartments of Family, or standalone fenced projects,
	// that one agent tab of the account may ask the owner for (plan
	// dispatcher-hub, DA-T3): each is reached, read and write, only by the
	// owner's grant to the tab that asked, until its session ends or the
	// grant's end, whichever comes first.
	Grantable []string
	// Converse are projects one agent tab of the account may ask the owner
	// for a board conversation with, and nothing else: no grant, no control
	// view or control message, no task metadata, notes or recall. Any
	// confidential or sealed project but the account's own unit; each
	// conversation is opened by the owner's own proof, with a session of the
	// owner's own account, lasts at most two hours, offers no release, and is
	// recorded in that project alone (approval, store board_conversations.go).
	Converse []string
	// Tighten lets the account preview and confirm pure tightenings of
	// Family (a fence, a tighter level, plain to compartment, the end of a
	// standing flow); releases stay the owner's.
	Tighten bool
	// BoardDirect lets the account's sessions name on the message board a
	// live session of any account, and lets any account's sessions name
	// its, while both work in plain members of Family (plan dispatcher-hub,
	// DA-T5). Every message is still judged by the board's edge.
	BoardDirect bool
}

// BareRestricted returns plain entries for accounts: the form with no shape,
// as peer_auth.restricted: [a, b] reads.
func BareRestricted(accounts ...string) []RestrictedAccount {
	out := make([]RestrictedAccount, len(accounts))
	for i, a := range accounts {
		out[i] = RestrictedAccount{Account: a}
	}
	return out
}

// RestrictedNames returns the accounts entries name, in order.
func RestrictedNames(entries []RestrictedAccount) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Account
	}
	return out
}

// Shaped reports whether the entry narrows its reach (exclude), names it
// (only) or draws it from a fenced family (family). A plain entry is not
// shaped.
func (r RestrictedAccount) Shaped() bool { return r.reachShape().shaped() }

// reachShape is the entry's shape, as validateReachShape checks it.
func (r RestrictedAccount) reachShape() reachShape {
	return reachShape{exclude: r.Exclude, only: r.Only, family: r.Family, compartments: r.Compartments,
		control: r.Control, open: r.Open, openRead: r.OpenRead, grantable: r.Grantable, converse: r.Converse,
		tighten: r.Tighten, boardDirect: r.BoardDirect}
}

// UnmarshalYAML reads a plain name or uid, or a mapping. The mapping's keys
// are checked here, one by one (readShapedEntry): a value decoded through
// yaml.Node.Decode does not inherit the outer decoder's KnownFields, so
// without this a mistyped `exlude:` would load as a plain entry and widen the
// account to the full reach (design note 01M7C9TQH76XF1D59P3N18EHP9, section
// 5.2).
func (r *RestrictedAccount) UnmarshalYAML(node *yaml.Node) error {
	const what = "peer_auth.restricted entry"
	n := resolveAlias(node)
	switch n.Kind {
	case yaml.ScalarNode:
		var name string
		if err := n.Decode(&name); err != nil {
			return err
		}
		*r = RestrictedAccount{Account: name}
		return nil
	case yaml.MappingNode:
	default:
		return fmt.Errorf("config: %s (line %d) is neither an account (a name or uid) nor a mapping "+
			"with account and exclude or only", what, n.Line)
	}
	e, err := readShapedEntry(n, what, "account")
	if err != nil {
		return err
	}
	out := RestrictedAccount{Exclude: e.exclude, Only: e.only, Family: e.family, Compartments: e.compartments,
		Control: e.control, Open: e.open, OpenRead: e.openRead, Grantable: e.grantable, Converse: e.converse,
		Tighten: e.tighten, BoardDirect: e.boardDirect}
	switch {
	case e.id == nil:
		return fmt.Errorf("config: %s (line %d) has no account: name the OS user or uid", what, n.Line)
	case e.id.Kind != yaml.ScalarNode:
		return fmt.Errorf("config: %s (line %d): account is an OS user name or uid", what, e.id.Line)
	}
	if err := e.id.Decode(&out.Account); err != nil {
		return err
	}
	if e.exclude != nil && e.only != nil {
		return fmt.Errorf("config: %s %s (line %d) sets both exclude and only: use one -- only names "+
			"everything the account reaches, exclude what it never does", what, out.Account, n.Line)
	}
	*r = out
	return nil
}

// shapedEntry is one mapping entry as readShapedEntry read it: the value of
// its identifying key (nil when the entry has none), its exclude and only
// lists, and its family keys (each list nil when the entry has no such key,
// never empty).
type shapedEntry struct {
	id           *yaml.Node
	exclude      []string
	only         []string
	family       string
	compartments []string
	control      []string
	open         []string
	openRead     []string
	grantable    []string
	converse     []string
	tighten      bool
	boardDirect  bool
}

// readShapedEntry reads a mapping entry that shapes a restricted account's
// reach: idKey (account under peer_auth.restricted, uid under a relay's
// restricted), exclude and only. Every key is checked here. A custom
// UnmarshalYAML receives the raw node, so the decoder's own checks never see
// it: neither KnownFields, nor the refusal of a key that appears twice. Both
// would widen an account without a word -- a mistyped `exlude:` dropped, or
// the first of two `exclude:` lists replaced by the second -- so an unknown
// key and a repeated key are each refused with its name and line. what names
// the entry in the refusals.
func readShapedEntry(n *yaml.Node, what, idKey string) (shapedEntry, error) {
	var out shapedEntry
	seen := map[string]int{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, val := n.Content[i], resolveAlias(n.Content[i+1])
		switch key.Value {
		case idKey, "exclude", "only", "family", "compartments", "control", "open", "open_read", "grantable", "converse",
			"tighten", "board_direct":
		default:
			return shapedEntry{}, fmt.Errorf("config: %s (line %d) has unknown key %q: an entry maps %s, and at "+
				"most one of exclude and only, or family with compartments, control, open, open_read, grantable, "+
				"converse, exclude, tighten and board_direct",
				what, key.Line, key.Value, idKey)
		}
		if first, twice := seen[key.Value]; twice {
			return shapedEntry{}, fmt.Errorf("config: %s (line %d) sets %s twice (first on line %d): an entry holds "+
				"each key once", what, key.Line, key.Value, first)
		}
		seen[key.Value] = key.Line
		switch key.Value {
		case idKey:
			out.id = val
			continue
		case "family":
			if val.Kind != yaml.ScalarNode || val.Tag == "!!null" {
				return shapedEntry{}, fmt.Errorf("config: %s (line %d): family is a fenced family's name", what, val.Line)
			}
			if err := val.Decode(&out.family); err != nil {
				return shapedEntry{}, fmt.Errorf("config: %s (line %d): family is a fenced family's name: %w", what, val.Line, err)
			}
			if out.family == "" {
				return shapedEntry{}, fmt.Errorf("config: %s (line %d): family is empty -- name the fenced family, or "+
					"remove the key", what, val.Line)
			}
			continue
		case "tighten", "board_direct":
			dst := &out.tighten
			if key.Value == "board_direct" {
				dst = &out.boardDirect
			}
			if val.Kind != yaml.ScalarNode || val.Tag != "!!bool" {
				return shapedEntry{}, fmt.Errorf("config: %s (line %d): %s is true or false", what, val.Line, key.Value)
			}
			if err := val.Decode(dst); err != nil {
				return shapedEntry{}, fmt.Errorf("config: %s (line %d): %s is true or false: %w", what, val.Line, key.Value, err)
			}
			continue
		}
		if val.Kind != yaml.SequenceNode {
			return shapedEntry{}, fmt.Errorf("config: %s (line %d): %s is a list of project slugs", what, val.Line, key.Value)
		}
		var slugs []string
		if err := val.Decode(&slugs); err != nil {
			return shapedEntry{}, fmt.Errorf("config: %s (line %d): %s is a list of project slugs: %w", what, val.Line, key.Value, err)
		}
		if len(slugs) == 0 {
			return shapedEntry{}, fmt.Errorf("config: %s (line %d): %s is empty -- name its projects, or remove the key",
				what, val.Line, key.Value)
		}
		switch key.Value {
		case "exclude":
			out.exclude = slugs
		case "only":
			out.only = slugs
		case "compartments":
			out.compartments = slugs
		case "control":
			out.control = slugs
		case "open":
			out.open = slugs
		case "open_read":
			out.openRead = slugs
		case "grantable":
			out.grantable = slugs
		case "converse":
			out.converse = slugs
		}
	}
	return out, nil
}

// validateRestrictedShape is one entry's shape (validateReachShape), named as
// peer_auth.restricted names the entry.
func validateRestrictedShape(e RestrictedAccount) error {
	return validateReachShape("peer_auth.restricted "+e.Account, e.reachShape())
}

// reachShape is one restricted entry's shape, whichever block it is in: its
// exclude or only list, or its family and the lists that go with one.
type reachShape struct {
	exclude, only                                              []string
	family                                                     string
	compartments, control, open, openRead, grantable, converse []string
	tighten, boardDirect                                       bool
}

// shaped reports whether the shape narrows, names or draws the reach.
func (s reachShape) shaped() bool {
	return len(s.exclude) > 0 || len(s.only) > 0 || s.family != ""
}

// validateReachShape is one restricted entry's shape: real project slugs,
// never the global scope, none twice in one list, and the combinations FF1
// section 4.2 allows -- never exclude and only together, never only with
// family or open_read, compartments, control, open, open_read, grantable,
// converse, tighten and board_direct only with a family, no slug in both
// compartments and control, no open_read slug in compartments, control, open
// or grantable (a project the account only reads is never one it writes or
// controls), no grantable slug in compartments or open (DA-T3: a grantable
// project is reached only by the owner's grant to one tab, never standing),
// and no converse slug in any other list (a converse project is one the
// account reaches no other way, so a conversation into it is held to
// converse's conditions alone; one under control or grantable is asked for
// with a conversation's ordinary ones). The family
// is a fenced family's name. It is the shape alone; whether each project and
// the family exist, and what they are, is serve's and doctor's to check.
// where names the entry in the refusals.
func validateReachShape(where string, s reachShape) error {
	if len(s.exclude) > 0 && len(s.only) > 0 {
		return fmt.Errorf("config: %s sets both exclude and only: use one", where)
	}
	if len(s.only) > 0 && len(s.openRead) > 0 {
		return fmt.Errorf("config: %s sets both only and open_read: only names everything the account reaches, and "+
			"open_read belongs to a family-shaped entry -- use one", where)
	}
	if s.family != "" {
		if len(s.only) > 0 {
			return fmt.Errorf("config: %s sets both family and only: only names everything the account reaches, "+
				"family draws the reach from a fenced family -- use one", where)
		}
		if err := validate.Name(s.family); err != nil {
			return fmt.Errorf("config: %s family %q is not a family's name: %w", where, s.family, err)
		}
		if s.family != strings.TrimSpace(s.family) {
			return fmt.Errorf("config: %s family %q: write the name without surrounding space", where, s.family)
		}
	} else {
		for _, key := range []struct {
			name string
			set  bool
		}{{"compartments", len(s.compartments) > 0}, {"control", len(s.control) > 0}, {"open", len(s.open) > 0},
			{"open_read", len(s.openRead) > 0}, {"grantable", len(s.grantable) > 0}, {"converse", len(s.converse) > 0},
			{"tighten", s.tighten}, {"board_direct", s.boardDirect}} {
			if key.set {
				return fmt.Errorf("config: %s sets %s without family: %s belongs to a family-shaped entry -- name its "+
					"fenced family with family", where, key.name, key.name)
			}
		}
	}
	lists := []struct {
		key   string
		slugs []string
	}{{"exclude", s.exclude}, {"only", s.only}, {"compartments", s.compartments}, {"control", s.control}, {"open", s.open},
		{"open_read", s.openRead}, {"grantable", s.grantable}, {"converse", s.converse}}
	for _, list := range lists {
		seen := map[string]bool{}
		for _, raw := range list.slugs {
			slug, err := validate.Project(raw)
			if err != nil {
				return fmt.Errorf("config: %s %s: %w", where, list.key, err)
			}
			if slug == "" {
				return fmt.Errorf("config: %s %s names the global scope: it is read-only for every "+
					"restricted account, and never a project to name here", where, list.key)
			}
			if slug != raw {
				return fmt.Errorf("config: %s %s lists %q: write the slug without surrounding space", where, list.key, raw)
			}
			if seen[slug] {
				return fmt.Errorf("config: %s %s lists project %q twice: name it once", where, list.key, slug)
			}
			seen[slug] = true
		}
	}
	for _, slug := range s.compartments {
		if slices.Contains(s.control, slug) {
			return fmt.Errorf("config: %s lists project %q under both compartments and control: compartments works "+
				"in a compartment's content, control reads only its task metadata -- name it under one", where, slug)
		}
	}
	for _, slug := range s.openRead {
		for _, other := range []struct {
			key   string
			slugs []string
		}{{"open", s.open}, {"compartments", s.compartments}, {"control", s.control}, {"grantable", s.grantable}} {
			if slices.Contains(other.slugs, slug) {
				return fmt.Errorf("config: %s lists project %q under both open_read and %s: open_read is read only, and "+
					"never a project the account writes or controls -- name it under one", where, slug, other.key)
			}
		}
	}
	for _, slug := range s.grantable {
		for _, other := range []struct {
			key   string
			slugs []string
		}{{"compartments", s.compartments}, {"open", s.open}} {
			if slices.Contains(other.slugs, slug) {
				return fmt.Errorf("config: %s lists project %q under both grantable and %s: a grantable project is "+
					"reached only by the owner's grant to one agent tab, never standing -- name it under one", where, slug, other.key)
			}
		}
	}
	for _, slug := range s.converse {
		for _, other := range []struct {
			key   string
			slugs []string
		}{{"exclude", s.exclude}, {"compartments", s.compartments}, {"control", s.control}, {"open", s.open},
			{"open_read", s.openRead}, {"grantable", s.grantable}} {
			if slices.Contains(other.slugs, slug) {
				return fmt.Errorf("config: %s lists project %q under both converse and %s: converse names a project the "+
					"account reaches in no other way, for a conversation the owner opens each time and nothing else "+
					"(a control or grantable project is already asked for one) -- name it under one", where, slug, other.key)
			}
		}
	}
	return nil
}

// RelayRestricted is one restricted account on a relay's computer, an entry
// of peer_auth.relays.<relay>.restricted (plan networked-relay): its uid
// there and, optionally, the shape of its reach, as RestrictedAccount is for
// an account on this machine.
//
// In the file the map's value is either the uid, which reaches what such an
// account reached before shapes existed -- every open project that is not
// locked, reading and writing, and the global scope read-only -- or a
// mapping:
//
//	relays:
//	  example-laptop:
//	    owner_uid: 501
//	    restricted:
//	      _example_helper: 502                 # plain
//	      _example_agent:
//	        uid: 503
//	        exclude: [example-pipeline]        # every open, unlocked project but these
//	      _example_desk:
//	        uid: 504
//	        only: [example-desk]               # only these projects
//
// exclude and only mean what they mean under peer_auth.restricted, with the
// same rule (internal/access, WithReach): only names any number of open
// projects, or exactly one confidential or sealed project on its own, and the
// two never appear together. So do family, compartments, control, open,
// open_read, grantable, converse, tighten and board_direct (a family-shaped
// entry, RestrictedAccount).
//
// The mapping form was added after v0.10.2, the family keys after v0.11.9,
// open_read, grantable and board_direct after v0.12.7, and converse after
// v0.13.0: a release before any of them refuses the entry at load.
type RelayRestricted struct {
	// UID is the account's numeric uid on the relay's computer.
	UID uint32
	// Exclude names open projects the account never reaches, in any state.
	Exclude []string
	// Only names the projects the account reaches, and nothing else.
	Only []string
	// Family, Compartments, Control, Open, OpenRead, Grantable, Converse,
	// Tighten and BoardDirect are a family-shaped entry's, as
	// RestrictedAccount's.
	Family       string
	Compartments []string
	Control      []string
	Open         []string
	OpenRead     []string
	Grantable    []string
	Converse     []string
	Tighten      bool
	BoardDirect  bool
}

// BareRelayRestricted returns plain entries for a relay's accounts, by name:
// the form with no shape, as restricted: {a: 502} reads.
func BareRelayRestricted(uids map[string]uint32) map[string]RelayRestricted {
	out := make(map[string]RelayRestricted, len(uids))
	for name, uid := range uids {
		out[name] = RelayRestricted{UID: uid}
	}
	return out
}

// Shaped reports whether the entry narrows its reach (exclude), names it
// (only) or draws it from a fenced family (family). A plain entry is not
// shaped.
func (r RelayRestricted) Shaped() bool { return r.reachShape().shaped() }

// reachShape is the entry's shape, as validateReachShape checks it.
func (r RelayRestricted) reachShape() reachShape {
	return reachShape{exclude: r.Exclude, only: r.Only, family: r.Family, compartments: r.Compartments,
		control: r.Control, open: r.Open, openRead: r.OpenRead, grantable: r.Grantable, converse: r.Converse,
		tighten: r.Tighten, boardDirect: r.BoardDirect}
}

// UnmarshalYAML reads a uid, or a mapping with uid and at most one of exclude
// and only. A scalar is decoded exactly as the map's uint32 value was before
// shapes existed, so every value that loaded then loads the same now, and
// every one that was refused still is. The mapping's keys are checked one by
// one (readShapedEntry).
func (r *RelayRestricted) UnmarshalYAML(node *yaml.Node) error {
	const what = "peer_auth.relays restricted entry"
	n := resolveAlias(node)
	switch n.Kind {
	case yaml.ScalarNode:
		var uid uint32
		if err := n.Decode(&uid); err != nil {
			return err
		}
		*r = RelayRestricted{UID: uid}
		return nil
	case yaml.MappingNode:
	default:
		return fmt.Errorf("config: %s (line %d) is neither a uid nor a mapping with uid and exclude or only", what, n.Line)
	}
	e, err := readShapedEntry(n, what, "uid")
	if err != nil {
		return err
	}
	out := RelayRestricted{Exclude: e.exclude, Only: e.only, Family: e.family, Compartments: e.compartments,
		Control: e.control, Open: e.open, OpenRead: e.openRead, Grantable: e.grantable, Converse: e.converse,
		Tighten: e.tighten, BoardDirect: e.boardDirect}
	switch {
	case e.id == nil:
		return fmt.Errorf("config: %s (line %d) has no uid: name the account's uid on that computer (id -u <name> there)", what, n.Line)
	case e.id.Kind != yaml.ScalarNode:
		return fmt.Errorf("config: %s (line %d): uid is the account's numeric uid on that computer", what, e.id.Line)
	}
	if err := e.id.Decode(&out.UID); err != nil {
		return err
	}
	if e.exclude != nil && e.only != nil {
		return fmt.Errorf("config: %s for uid %d (line %d) sets both exclude and only: use one -- only names "+
			"everything the account reaches, exclude what it never does", what, out.UID, n.Line)
	}
	*r = out
	return nil
}
