package access

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/config"
)

// Restricted local accounts (peer_auth.restricted, 2026-11-07).
//
// A restricted account is a second OS account on the machine whose agents work
// beside the owner's. The kernel names it on the Unix socket, as it names the
// owner; it never holds the bearer key, so a TCP request is never one. Its
// reach is read from the projects table for every request: every project that
// is open (the isolation state) and not locked, reading and writing, plus the
// global scope read-only. A confidential, isolation-sealed or locked project is
// outside it, and so is a project that does not exist yet: the account cannot
// create one (the owner creates and maps projects), which is what lets its
// refusal read the same for a project it may not reach and a slug nobody
// registered. Such a project is not listed for it either.
//
// The config may shape an account's reach (plan agent-accounts-and-releases,
// step B, 2026-11-14; memory restricted-account-reach-decisions), and the
// shape is applied to the same per-request states (WithReach):
//
//   - exclude X: the plain reach without X, whatever X's state;
//   - only O, two or more projects: the projects of O that are open and not
//     locked;
//   - only {d}: d alone, while it is registered, open, confidential or sealed,
//     and not locked.
//
// So a reach that holds a confidential or sealed project holds nothing else:
// the account can carry nothing out of it, which is why clearance
// (clearance.go) never has to judge a restricted account. (A family-shaped
// entry is the exception, and its conversations are held to the clearance
// rule instead; its open_read projects are read and never written:
// WithReachStates, ReadOnly.) A shaped account
// reads texts that point at project_list instead of saying "open" (ReachShaped),
// and its refusals still read the same for every project outside its reach.
//
// A restricted account on a relay's computer (peer_auth.relays' restricted,
// plan networked-relay) is the same principal: the relay's kernel names its
// uid on the relay's socket, the mapping names the account, and its label --
// on every write, and as its session namespace -- is "<name>@<relay>"
// (RelayAccountLabel), the account and the host, so no two computers'
// accounts share one. Its entry there may shape its reach with the same
// exclude and only, under the same rule and the same invariant; its rule is
// found by the relay and the uid together (View.rule), since a uid there is
// another computer's and may equal one of this machine's.
//
// It files no access requests (View.Locked is the owner's alone), gets no read
// grants (JudgeGrants keeps owner grants only) and holds no leases
// (WithLeases), so nothing it does can open a project for it -- with one
// exception: a family-shaped entry's grantable list names projects one agent
// tab of the account may ask the owner for, and the owner's grant opens that
// project to that tab alone, for a limited time (tabgrant.go). Its writes are
// labeled with its account name (Account), and a constraint, convention or
// stage it writes waits for the owner's promotion (the MCP write tools hold it
// as a proposal).

// reachRule is a shaped restricted entry: the projects it excludes, or the
// projects it names (only, sorted), or the fenced family it draws its reach
// from with the lists that go with one (family-shaped, FF1 section 4.2). The
// zero rule is the plain reach.
type reachRule struct {
	exclude map[string]bool
	only    []string
	// family is the fenced family a family-shaped entry reaches; "" for every
	// other rule. compartments, control and open are its lists, sorted,
	// tighten whether it may confirm the family's pure tightenings, and
	// boardDirect whether its sessions and other accounts' name each other on
	// the board inside the family's plain members (AccountBoardDirectFamily).
	family       string
	compartments []string
	control      []string
	open         []string
	// openRead is a family-shaped entry's open_read list, sorted: open
	// projects it reads and never writes (WithReachStates).
	openRead []string
	// grantable are the projects one agent tab may ask the owner for
	// (tabgrant.go), sorted.
	grantable []string
	// converse are the projects one agent tab may ask the owner for a board
	// conversation with, and nothing else (ConversationAsks, ConverseOnly):
	// they are in no other list, and add nothing to the reach.
	converse    []string
	tighten     bool
	boardDirect bool
}

// shapeFields is an entry's shape as the config holds it, for newReachRule.
type shapeFields struct {
	exclude, only                                              []string
	family                                                     string
	compartments, control, open, openRead, grantable, converse []string
	tighten, boardDirect                                       bool
}

func restrictedShape(e config.RestrictedAccount) shapeFields {
	return shapeFields{exclude: e.Exclude, only: e.Only, family: e.Family, compartments: e.Compartments,
		control: e.Control, open: e.Open, openRead: e.OpenRead, grantable: e.Grantable, converse: e.Converse,
		tighten: e.Tighten, boardDirect: e.BoardDirect}
}

func relayShape(e config.RelayRestricted) shapeFields {
	return shapeFields{exclude: e.Exclude, only: e.Only, family: e.Family, compartments: e.Compartments,
		control: e.Control, open: e.Open, openRead: e.OpenRead, grantable: e.Grantable, converse: e.Converse,
		tighten: e.Tighten, boardDirect: e.BoardDirect}
}

func newReachRule(f shapeFields) reachRule {
	r := reachRule{family: strings.TrimSpace(f.family), tighten: f.tighten, boardDirect: f.boardDirect}
	if len(f.exclude) > 0 {
		r.exclude = make(map[string]bool, len(f.exclude))
		for _, slug := range f.exclude {
			r.exclude[strings.TrimSpace(slug)] = true
		}
	}
	r.only = sortedSlugs(f.only)
	if r.family != "" {
		r.compartments, r.control, r.open = sortedSlugs(f.compartments), sortedSlugs(f.control), sortedSlugs(f.open)
		r.openRead = sortedSlugs(f.openRead)
		r.grantable = sortedSlugs(f.grantable)
		r.converse = sortedSlugs(f.converse)
	}
	return r
}

// sortedSlugs returns slugs trimmed, distinct and sorted; nil for none.
func sortedSlugs(slugs []string) []string {
	var out []string
	for _, slug := range slugs {
		if s := strings.TrimSpace(slug); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

// familyShaped reports a family-shaped rule.
func (r reachRule) familyShaped() bool { return r.family != "" }

// shaped reports whether the rule is an exclude, only or family-shaped rule.
func (r reachRule) shaped() bool { return len(r.exclude) > 0 || len(r.only) > 0 || r.familyShaped() }

// rule is the reach rule of the restricted account v speaks for, and whether
// the policy holds that account at all. An account on this machine is found by
// its uid; one on a relay's computer by the relay's enrolled name and its uid
// there, in that relay's own entry: its uid is that computer's, and may equal
// one this machine's config shapes, or another relay's. known is false for a
// view the policy never built -- no policy, or a relay's account its relay's
// entry does not list -- which WithReach then gives no project.
func (v View) rule() (rule reachRule, known bool) {
	if v.policy == nil || v.who.Kind != KindRestricted {
		return reachRule{}, false
	}
	if v.who.Relay == "" {
		return v.policy.rules[v.who.UID], true
	}
	r, mapped := v.policy.relays[v.relayName]
	if _, listed := r.restricted[v.who.UID]; !mapped || !listed {
		return reachRule{}, false
	}
	return r.rules[v.who.UID], true
}

// WithOpenProjects is WithReach with no fenced project: the reach of a view
// whose transport loaded only the open projects.
func (v View) WithOpenProjects(open []string) View { return v.WithReach(open, nil) }

// ReachStates is what a restricted account's reach is drawn from for one
// request, as the transport loaded it (store.ReachProjects): the registered
// projects that present open to the outside (Open) and those that present
// confidential or sealed (Fenced), each sorted -- a fenced family's member
// presents its family's level, so a plain member is in Fenced -- the fence
// topology at the request, and whether the family_fences feature is on. A
// project in neither list is never reached.
type ReachStates struct {
	Open     []string
	Fenced   []string
	Topology Topology
	// Sealed are the registered projects whose own isolation is sealed: a tab
	// grant never reaches one (tabgrant.go). Nil reads as none sealed.
	Sealed []string
	// FamilyFences reports the family_fences feature on: a family-shaped entry
	// reaches nothing while it is off (fail closed).
	FamilyFences bool
}

// WithReach is WithReachStates with no fence topology and family_fences off:
// the reach of a view whose transport loaded only the projects' states. A
// family-shaped entry reaches nothing through it.
func (v View) WithReach(open, fenced []string) View {
	return v.WithReachStates(ReachStates{Open: open, Fenced: fenced})
}

// WithReachStates returns a restricted account's view with its reach for this
// request, drawn from s. The policy, not the caller, decides what of them the
// account may reach (the rules in this file's comment); a locked project is
// never reached. Every other view comes back unchanged. A restricted view
// never given its projects reaches none of them.
//
// A family-shaped entry (FF1 section 4.2, decision B-D6 extended to family
// membership) reaches, while family_fences is on: the family's plain members;
// the compartments its entry lists that are compartments of that family now;
// and the open projects its open list names -- each registered, not locked
// and not excluded. Its control list's slugs that are compartments of the
// family or standalone fenced projects now, and not locked or excluded, are
// controlled (Controls): never Visible, never Writable. Everything it reaches
// needs the view's kernel-verified process chain, the holder of the clearance
// that keeps one part's content out of another (clearance.go): what a request
// without one read would count against no later write, and what its process
// read before would not count against this one, so it reaches nothing. A
// grantable project its view holds a live tab grant on
// (WithTabGrants) is reached too, read and write, while it is a compartment of
// the family or a standalone fenced project, not sealed and not excluded --
// locked or not: the grant is the lock's lease for that tab (tabgrant.go).
func (v View) WithReachStates(s ReachStates) View {
	if v.who.Kind != KindRestricted {
		return v
	}
	v.states, v.statesSet = s, true
	keep := func(slug string) bool { return slug != "" && v.policy != nil && !v.policy.ownerLocked[slug] }
	rule, known := v.rule()
	if !known {
		// No entry to read a rule from: nothing is reached.
		v.reach, v.readOnly, v.controls = map[string]bool{}, nil, nil
		return v
	}
	v.reach, v.readOnly, v.controls = rule.reachIn(s, keep, v.who.HasProcess, v.tabGranted())
	return v
}

// reachIn is the reach, the projects reached for reading only and the
// controlled projects rule draws from s, keep deciding which slugs a
// restricted account may hold at all (not locked), chained whether the
// request carries a verified process chain, and granted the grantable
// projects the request's live tab grants name (tabgrant.go).
//
// A family-shaped entry's open_read list (plan dispatcher-hub, DA-T1) is
// reached like its open list -- each project while it is registered, open,
// not locked and not excluded, and only with the chain -- but for reading
// only: it lands in readOnly, never in reach, so it is Visible and never
// Writable, and no session of the account is placed there (SessionScope).
// Every write path judges Writable before anything else, a standing flow
// included (store.CanWriteKind), so nothing the account writes can reach it.
// A slug its open list names too (a code-built entry the config and New
// refuse) fails closed: it is read only.
func (r reachRule) reachIn(s ReachStates, keep func(string) bool, chained bool, granted map[string]bool) (reach, readOnly, controls map[string]bool) {
	reach = map[string]bool{}
	switch {
	case r.familyShaped():
		if !s.FamilyFences {
			return reach, nil, nil
		}
		ok := func(slug string) bool { return keep(slug) && !r.exclude[slug] }
		registered := map[string]bool{}
		for _, slug := range s.Open {
			registered[slug] = true
		}
		fenced := map[string]bool{}
		for _, slug := range s.Fenced {
			registered[slug], fenced[slug] = true, true
		}
		for slug, p := range s.Topology.Members {
			if p.Family != r.family || !registered[slug] || !ok(slug) {
				continue
			}
			switch {
			case !p.Compartment || slices.Contains(r.compartments, slug):
				if chained {
					reach[slug] = true
				}
			case slices.Contains(r.control, slug):
				controls = setAdd(controls, slug)
			}
		}
		if chained {
			for _, slug := range r.open {
				if ok(slug) && slices.Contains(s.Open, slug) {
					reach[slug] = true
				}
			}
			for _, slug := range r.openRead {
				if ok(slug) && slices.Contains(s.Open, slug) {
					delete(reach, slug)
					readOnly = setAdd(readOnly, slug)
				}
			}
			for slug := range granted {
				if r.tabReaches(s, fenced, slug) {
					reach[slug] = true
				}
			}
		}
		for _, slug := range r.control {
			if _, member := s.Topology.Members[slug]; !member && fenced[slug] && ok(slug) {
				controls = setAdd(controls, slug)
			}
		}
	case len(r.only) == 1:
		if d := r.only[0]; keep(d) && (slices.Contains(s.Open, d) || slices.Contains(s.Fenced, d)) {
			reach[d] = true
		}
	case len(r.only) > 1:
		for _, slug := range s.Open {
			if keep(slug) && slices.Contains(r.only, slug) {
				reach[slug] = true
			}
		}
	default:
		for _, slug := range s.Open {
			if keep(slug) && !r.exclude[slug] {
				reach[slug] = true
			}
		}
	}
	return reach, readOnly, controls
}

func setAdd(m map[string]bool, k string) map[string]bool {
	if m == nil {
		m = map[string]bool{}
	}
	m[k] = true
	return m
}

// Controls reports whether v is a restricted account whose entry's control
// list holds project and its reach this request (WithReachStates) kept it:
// the control view's reach, task metadata only (store.CanReadMeta). A
// controlled project is never Visible and never Writable, so every content
// read and write of it is refused as for any project outside the reach. A
// warrant executor's view controls the projects its entry's control list
// names that are not locked (FF5b; executor.go).
func (v View) Controls(project string) bool {
	switch v.who.Kind {
	case KindRestricted:
		return project != "" && v.controls[project] && !v.reach[project]
	case KindExecutor:
		return v.executorControls(project)
	}
	return false
}

// ReadOnly reports whether v is a restricted account whose entry's open_read
// list holds project and its reach this request (WithReachStates) kept it
// for reading: the account reads it (Visible) and never writes it (Writable),
// places no session there (SessionScope), and its refusals there say so
// (Refusal). Every other view, and every other project, answers false.
func (v View) ReadOnly(project string) bool {
	return v.who.Kind == KindRestricted && project != "" && v.readOnly[project] && !v.reach[project]
}

// ReadOnly is View.ReadOnly for the View in ctx; no View reads anything only.
func ReadOnly(ctx context.Context, project string) bool {
	v, _ := FromContext(ctx)
	return v.ReadOnly(project)
}

// Controls is View.Controls for the View in ctx; no View controls nothing.
func Controls(ctx context.Context, project string) bool {
	v, _ := FromContext(ctx)
	return v.Controls(project)
}

// Controlled returns the projects v controls this request (Controls), sorted;
// nil for every other view.
func (v View) Controlled() []string {
	if (v.who.Kind != KindRestricted && v.who.Kind != KindExecutor) || len(v.controls) == 0 {
		return nil
	}
	var out []string
	for p := range v.controls {
		if v.Controls(p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// FamilyShaped returns the fenced family v's entry draws its reach from, for
// a restricted account whose entry is family-shaped, and whether it is: such
// an account's conversations are held to the clearance rule
// (JudgeConversation), whatever isolation.requests says.
func (v View) FamilyShaped() (string, bool) {
	rule, known := v.rule()
	if !known || !rule.familyShaped() {
		return "", false
	}
	return rule.family, true
}

// FamilyShaped is View.FamilyShaped for the View in ctx.
func FamilyShaped(ctx context.Context) bool {
	v, _ := FromContext(ctx)
	_, ok := v.FamilyShaped()
	return ok
}

// ShapedFamily is View.FamilyShaped for the View in ctx: the fenced family a
// family-shaped restricted account draws its reach from, and whether it is
// one. A proposal through the control view leaves that family
// (store.CanPropose).
func ShapedFamily(ctx context.Context) (string, bool) {
	v, _ := FromContext(ctx)
	return v.FamilyShaped()
}

// ControlListed reports whether any family-shaped restricted entry the
// policy behind v holds -- on this machine or on a relay's computer -- names
// project in its control list: some account's control view may read its
// tasks' metadata, their gates' words included (owner answer F6). It judges
// no topology and no lock, so it may name a project no control view reaches
// right now; a view with no policy (peer_auth off) names none.
func (v View) ControlListed(project string) bool {
	if v.policy == nil || project == "" {
		return false
	}
	listed := func(rules map[uint32]reachRule) bool {
		for _, r := range rules {
			if r.familyShaped() && slices.Contains(r.control, project) {
				return true
			}
		}
		return false
	}
	if listed(v.policy.rules) {
		return true
	}
	for _, rp := range v.policy.relays {
		if listed(rp.rules) {
			return true
		}
	}
	return false
}

// ControlListed is View.ControlListed for the View in ctx.
func ControlListed(ctx context.Context, project string) bool {
	v, _ := FromContext(ctx)
	return v.ControlListed(project)
}

// TightenFamily returns the fenced family v may confirm pure tightenings of
// -- a family-shaped entry with tighten: true -- and whether it may (owner
// answer F7). A release is never its to confirm.
func (v View) TightenFamily() (string, bool) {
	rule, known := v.rule()
	if !known || !rule.familyShaped() || !rule.tighten {
		return "", false
	}
	return rule.family, true
}

// TightenFamily is View.TightenFamily for the View in ctx.
func TightenFamily(ctx context.Context) (string, bool) {
	v, _ := FromContext(ctx)
	return v.TightenFamily()
}

// AccountBoardDirectFamily returns the fenced family whose plain members the
// restricted account labeled account (core.Session.Account: its name on this
// machine, or "<name>@<relay>" on a relay's computer) addresses other
// accounts' sessions in by name on the message board, and they its -- a
// family-shaped entry with board_direct: true (plan dispatcher-hub, DA-T5) --
// under the policy of the View in ctx, and whether it does. It names no
// project: whether two sessions' homes are plain members of that family, and
// both accounts' own rules reach both, is the store's (store.BoardDirectUnit),
// judged at each post, at a reply in its thread and at delivery. It is false
// for the owner (""), for an account the policy does not list, for one serve
// disabled, and with no policy (peer_auth off).
func AccountBoardDirectFamily(ctx context.Context, account string) (string, bool) {
	v, _ := FromContext(ctx)
	if v.policy == nil || account == "" {
		return "", false
	}
	return v.policy.boardDirectFamilyOf(account)
}

func (p *Policy) boardDirectFamilyOf(account string) (string, bool) {
	r, ok := p.ruleOfAccount(account)
	if !ok || !r.familyShaped() || !r.boardDirect {
		return "", false
	}
	return r.family, true
}

// ruleOfAccount is the reach rule of the restricted account labeled account
// (core.Session.Account), found by its label on this machine or on a relay's
// computer, and whether the policy holds it and serve has not disabled it.
func (p *Policy) ruleOfAccount(account string) (reachRule, bool) {
	of := func(accts map[uint32]Account, rules map[uint32]reachRule, disabled map[uint32]bool) (reachRule, bool, bool) {
		for uid, a := range accts {
			if a.Name != account {
				continue
			}
			if disabled[uid] {
				return reachRule{}, false, true
			}
			return rules[uid], true, true
		}
		return reachRule{}, false, false
	}
	if r, ok, listed := of(p.restricted, p.rules, p.disabled); listed {
		return r, ok
	}
	for _, rp := range p.relays {
		if r, ok, listed := of(rp.restricted, rp.rules, rp.disabled); listed {
			return r, ok
		}
	}
	return reachRule{}, false
}

// AccountReachesPlainMembers reports whether the account labeled account
// (core.Session.Account) reaches each of projects, plain members of the fenced
// family family, by its own entry's rule under the policy of the View in ctx
// (plan dispatcher-hub, DA-T7a B2): the owner's account ("") always does; a
// restricted account does when its entry is family-shaped with that family
// and excludes none of them, and none of them is locked -- the plain members
// its reach draws from that family (WithReachStates), judged without a
// request of its own. Whether each project is a plain member of family now is
// the caller's to have judged (store.BoardDirectUnit). It is false for an
// account the policy does not list, for one serve disabled, for any other
// rule, and for a restricted account with no policy.
//
// board_direct judges both sessions' accounts by it, so a session's text never
// reaches an account whose own rule does not reach the project it was written
// in, nor comes from a project that account's rule does not reach -- whichever
// side's entry set board_direct.
func AccountReachesPlainMembers(ctx context.Context, account, family string, projects ...string) bool {
	if account == "" {
		return true
	}
	v, _ := FromContext(ctx)
	if v.policy == nil || family == "" {
		return false
	}
	r, ok := v.policy.ruleOfAccount(account)
	if !ok || !r.familyShaped() || r.family != family {
		return false
	}
	for _, slug := range projects {
		if slug == "" || r.exclude[slug] || v.policy.ownerLocked[slug] {
			return false
		}
	}
	return true
}

// BoardDirectOn reports whether the policy of the View in ctx lists any
// restricted entry, on this machine or on a relay's computer, that is
// family-shaped with board_direct: true. Only then does the board look past
// a recipient the caller's own sessions do not hold (plan dispatcher-hub,
// DA-T5), so every other install addresses exactly as before.
func BoardDirectOn(ctx context.Context) bool {
	v, _ := FromContext(ctx)
	return v.policy != nil && v.policy.HasBoardDirect()
}

// ReachShaped reports whether v is a restricted account whose entry shapes its
// reach (exclude, only or family): its texts then name the projects
// project_list shows, never "open projects" (decision B-D9). A plain entry's
// texts are today's, word for word.
func (v View) ReachShaped() bool {
	rule, _ := v.rule()
	return rule.shaped()
}

// ReachShaped is View.ReachShaped for the View in ctx.
func ReachShaped(ctx context.Context) bool {
	v, _ := FromContext(ctx)
	return v.ReachShaped()
}

// Account returns the restricted account this view speaks for -- the name every
// write it makes is labeled with -- and "" for every other view: the owner's
// own writes carry no label, exactly as before.
func (v View) Account() string {
	if v.who.Kind != KindRestricted {
		return ""
	}
	return v.who.User
}

// AccountOf is View.Account for the View in ctx: the restricted account a
// request speaks for, or "" (the owner, background work, peer_auth off).
func AccountOf(ctx context.Context) string {
	v, _ := FromContext(ctx)
	return v.Account()
}

// SessionAccountOK reports whether the request in ctx may act in a session
// labeled with account (core.Session.Account): resume it, bind to it, write its
// findings, claim work under its name. A session belongs to the principal that
// started it, so a restricted account acts only in its own sessions and every
// other caller only in sessions no restricted account started. With peer_auth
// off no session carries an account and every call passes.
func SessionAccountOK(ctx context.Context, account string) bool {
	return AccountOf(ctx) == account
}

// SessionAccountRefusal is the error a surface returns when SessionAccountOK
// says no. It names the session the caller named and nothing about its owner.
func SessionAccountRefusal(session string) error {
	return &RefusalError{msg: fmt.Sprintf("session %s is not reachable from this connection: a session belongs to the "+
		"account that started it -- start your own with session_start", session)}
}

// A restricted account's sessions live in a namespace of their own (SEAL A2).
// Session names are unique across the instance, so a name another principal
// holds -- in a project the account may not reach as much as in one it does --
// would otherwise answer differently from a free one: an oracle for which
// names exist where it cannot look. Every session such an account starts is
// stored under "<account>:<name>" (its name and the agent's external session
// id both), and every name it gives is read inside that namespace, so nothing
// it names can reach a session it did not start. The owner names one by that
// qualified name; console and CLI show it. The owner's names are stored and
// read exactly as given, so with peer_auth off -- and for every owner surface
// -- nothing changes.
//
// An OS account name never contains ":" (config.validateAccount refuses it, and
// a passwd entry cannot hold one), so the first ":" always ends the account.
const sessionNamespaceSep = ":"

// QualifiedSessionName returns name inside account's session namespace:
// "<account>:<name>", or name itself when it already carries that prefix, when
// it is empty, or when account is "" (the owner, background work, peer_auth
// off). Applying it twice changes nothing, so a restricted account may name
// its own session either way: by the name it gave, or by the qualified name
// the session reports.
func QualifiedSessionName(account, name string) string {
	if account == "" || name == "" {
		return name
	}
	prefix := account + sessionNamespaceSep
	if strings.HasPrefix(name, prefix) {
		return name
	}
	return prefix + name
}

// QualifySessionName is QualifiedSessionName for the caller in ctx: a
// restricted account's name, or agent session id, inside its namespace; every
// other caller's unchanged.
func QualifySessionName(ctx context.Context, name string) string {
	return QualifiedSessionName(AccountOf(ctx), name)
}

// SessionNamespace returns the prefix the caller in ctx's sessions carry --
// "<account>:" for a restricted account -- and "" for every other caller.
func SessionNamespace(ctx context.Context) string {
	if account := AccountOf(ctx); account != "" {
		return account + sessionNamespaceSep
	}
	return ""
}

// ReservedSessionName reports the restricted account whose namespace name lies
// in, when the caller in ctx is not that account: a name beginning
// "<account>:" for an account peer_auth.restricted lists. A session the owner
// started under such a name would sit in the account's namespace, where the
// account's own name would collide with it, so the owner may name one there
// (to be refused it, SessionAccountRefusal) but never start one. A restricted
// caller's names are always qualified with its own account first, so they are
// never reserved. With peer_auth off, or no restricted account listed, no name
// is.
func ReservedSessionName(ctx context.Context, name string) (account string, reserved bool) {
	v, ok := FromContext(ctx)
	if !ok || v.policy == nil || v.who.Kind == KindRestricted {
		return "", false
	}
	for _, acct := range v.policy.restricted {
		if acct.Name != "" && strings.HasPrefix(name, acct.Name+sessionNamespaceSep) {
			return acct.Name, true
		}
	}
	// A restricted account on a relay's computer (peer_auth.relays'
	// restricted) holds the namespace of its label, "<name>@<relay>:".
	for _, r := range v.policy.relays {
		for _, acct := range r.restricted {
			if strings.HasPrefix(name, acct.Name+sessionNamespaceSep) {
				return acct.Name, true
			}
		}
	}
	return "", false
}

// ReservedSessionNameRefusal is the error for a session name another
// account's namespace holds (ReservedSessionName).
func ReservedSessionNameRefusal(name, account string) error {
	return &RefusalError{msg: fmt.Sprintf("session name %s is in restricted account %s's namespace: names beginning %s%s "+
		"are its sessions -- choose another name", name, account, account, sessionNamespaceSep)}
}

// RestrictedNoRequests is the answer to a restricted account that asks for
// access (access_request, or seam access request from its shell): nothing
// is filed, and nothing it could file would open a project.
func RestrictedNoRequests(account string) string {
	return fmt.Sprintf("account %s files no access requests: a restricted account reaches the open projects that "+
		"are not locked, and reads the global scope; the owner's approval never opens anything else to it, so "+
		"there is nothing to request -- keep to the projects project_list shows", account)
}

// RestrictedNoRequestsFor is RestrictedNoRequests for the caller in ctx, in
// the shaped wording when its entry shapes its reach (ReachShaped).
func RestrictedNoRequestsFor(ctx context.Context, account string) string {
	if ReachShaped(ctx) {
		return fmt.Sprintf("account %s files no access requests: the owner gives this account only the projects "+
			"project_list shows, and the owner's approval never opens anything else to it, so there is nothing to "+
			"request -- keep to those projects", account)
	}
	return RestrictedNoRequests(account)
}

// restrictedReadOnlyRefusal is a restricted account's refusal of a write, or a
// session, into a project its entry gives it to read only (View.ReadOnly).
// The account reads that project, so naming it tells it nothing new; the
// words name the read-only reach, point at project_list, and say neither
// "open" nor "request" (decision B-D9's neutral set).
func restrictedReadOnlyRefusal(account, project string) error {
	return &RefusalError{msg: fmt.Sprintf("account %s reads project %s and does not write it: the owner gives this "+
		"account that project to read only, so no write, session or message of this account's goes there -- read "+
		"it with project=%s from a session in a project this account writes (project_list shows them, a read-only "+
		"one marked read_only)", account, project, project)}
}

// restrictedRefusal is a restricted account's refusal. It reads the same for a
// confidential, sealed or locked project and for a slug nobody registered, so a
// refusal never tells the account which projects exist beyond its reach. A
// shaped account's (ReachShaped) reads the same for an excluded project too,
// and names no isolation state at all.
func restrictedRefusal(account, project string, shaped bool) error {
	if shaped {
		if project == "" {
			return &RefusalError{msg: fmt.Sprintf("account %s does not write the global scope: it writes only into the "+
				"projects project_list shows -- name one with project=<slug>", account)}
		}
		return &RefusalError{msg: fmt.Sprintf("project %s is not reachable from account %s: the owner gives this "+
			"account only the projects project_list shows; it cannot create a project either -- the owner creates "+
			"and maps them", project, account)}
	}
	if project == "" {
		return &RefusalError{msg: fmt.Sprintf("the global scope is read-only for account %s: a restricted account reads "+
			"it and writes only into open projects -- name one with project=<slug>", account)}
	}
	return &RefusalError{msg: fmt.Sprintf("project %s is not reachable from account %s: a restricted account reaches "+
		"open projects that are not locked, and reads the global scope; it cannot create a project either -- the "+
		"owner creates and maps them", project, account)}
}

// RestrictedClearanceRefusal is a family-shaped restricted account's refusal
// of a write the clearance rule refuses (WriteClearedKind): its conversation
// holds content the destination is not cleared for. It names the projects the
// account may still write to (writable: the conversation's cleared projects it
// reaches, sorted) and nothing it holds, points at project_list, never says
// "open", and suggests no request -- a restricted account files none
// (decision B-D9, FF1 section 4.2).
func RestrictedClearanceRefusal(account, target string, writable []string) error {
	where := "project " + target
	if target == "" {
		where = "the global scope"
	}
	if len(writable) == 0 {
		return &RefusalError{msg: fmt.Sprintf("account %s: this agent read content that no project it reaches is cleared "+
			"for, so a write into %s is refused -- keep that work where it was read, and start a fresh agent for the "+
			"projects project_list shows", account, where)}
	}
	return &RefusalError{msg: fmt.Sprintf("account %s: this agent read content that %s is not cleared for, so it writes "+
		"only into %s: a write into %s is refused -- keep to those, or start a fresh agent for the other projects "+
		"project_list shows", account, where, strings.Join(writable, ", "), where)}
}

// HasRestricted reports whether the policy lists any restricted account, on
// this machine or on a relay's computer (peer_auth.relays' restricted): only
// then does a socket request need the open projects looked up, and only then
// does the owner's console offer the proposals restricted accounts file.
func (p *Policy) HasRestricted() bool {
	if len(p.restricted) > 0 {
		return true
	}
	for _, r := range p.relays {
		if len(r.restricted) > 0 {
			return true
		}
	}
	return false
}

// HasTighten reports whether any restricted entry, on this machine or on a
// relay's computer, is family-shaped with tighten: true: only then does the
// MCP server register family_change.
func (p *Policy) HasTighten() bool {
	for _, r := range p.rules {
		if r.familyShaped() && r.tighten {
			return true
		}
	}
	for _, rp := range p.relays {
		for _, r := range rp.rules {
			if r.familyShaped() && r.tighten {
				return true
			}
		}
	}
	return false
}

// HasBoardDirect reports whether any restricted entry, on this machine or on a
// relay's computer, is family-shaped with board_direct: true.
func (p *Policy) HasBoardDirect() bool {
	for _, r := range p.rules {
		if r.familyShaped() && r.boardDirect {
			return true
		}
	}
	for _, rp := range p.relays {
		for _, r := range rp.rules {
			if r.familyShaped() && r.boardDirect {
				return true
			}
		}
	}
	return false
}

// RestrictedEntry is one restricted account as the policy holds it, for doctor
// and the startup log: the account, its entry's shape, and whether serve
// refuses it (WithDisabled, WithRelayDisabled). Relay is "" for an account on
// this machine (peer_auth.restricted) and, for one on a relay's computer
// (peer_auth.relays' restricted), the relay's enrolled name; Account.Name is
// then its label (RelayAccountLabel) and Account.UID its uid there.
type RestrictedEntry struct {
	Account Account
	Relay   string
	Exclude []string // sorted
	Only    []string // sorted
	// Family is a family-shaped entry's fenced family ("" for every other
	// entry); Compartments, Control, Open, OpenRead, Grantable and Converse
	// its lists, sorted, Tighten whether it may confirm the family's pure
	// tightenings,
	// and BoardDirect whether its sessions and other accounts' address each
	// other by name on the board inside the family's plain members.
	Family       string
	Compartments []string
	Control      []string
	Open         []string
	OpenRead     []string
	Grantable    []string
	Converse     []string
	Tighten      bool
	BoardDirect  bool
	Disabled     bool
}

// NameThere is the account's name on its own computer: Account.Name for an
// account on this machine, and the name before "@<relay>" for a relay's.
func (e RestrictedEntry) NameThere() string {
	if e.Relay == "" {
		return e.Account.Name
	}
	return strings.TrimSuffix(e.Account.Name, "@"+e.Relay)
}

// Shaped reports whether the entry narrows, names or draws its reach.
func (e RestrictedEntry) Shaped() bool {
	return len(e.Exclude) > 0 || len(e.Only) > 0 || e.Family != ""
}

// RestrictedEntries returns peer_auth.restricted's accounts, by uid, each with
// its shape.
func (p *Policy) RestrictedEntries() []RestrictedEntry {
	accts := p.RestrictedAccounts()
	out := make([]RestrictedEntry, 0, len(accts))
	for _, a := range accts {
		out = append(out, restrictedEntry(a, "", p.rules[a.UID], p.disabled[a.UID]))
	}
	return out
}

func restrictedEntry(a Account, relay string, rule reachRule, disabled bool) RestrictedEntry {
	e := RestrictedEntry{Account: a, Relay: relay, Only: slices.Clone(rule.only), Family: rule.family,
		Compartments: slices.Clone(rule.compartments), Control: slices.Clone(rule.control), Open: slices.Clone(rule.open),
		OpenRead: slices.Clone(rule.openRead), Grantable: slices.Clone(rule.grantable), Converse: slices.Clone(rule.converse),
		Tighten: rule.tighten, BoardDirect: rule.boardDirect, Disabled: disabled}
	if len(rule.exclude) > 0 {
		e.Exclude = slices.Sorted(maps.Keys(rule.exclude))
	}
	return e
}

// Relays returns the enrolled names of the relays peer_auth.relays maps,
// sorted.
func (p *Policy) Relays() []string { return slices.Sorted(maps.Keys(p.relays)) }

// RelayRestrictedEntries returns the restricted accounts peer_auth.relays
// maps on the relay enrolled as name, by uid there, each with its shape.
func (p *Policy) RelayRestrictedEntries(name string) []RestrictedEntry {
	r := p.relays[name]
	accts := p.RelayRestrictedAccounts(name)
	out := make([]RestrictedEntry, 0, len(accts))
	for _, a := range accts {
		out = append(out, restrictedEntry(a, name, r.rules[a.UID], r.disabled[a.UID]))
	}
	return out
}

// ReachOf is the reach a restricted account on this machine would have, as
// WithReach draws it from open and fenced: the projects, sorted. Doctor
// reports it; a request's own reach is its View's (Allowed).
func (p *Policy) ReachOf(uid uint32, open, fenced []string) []string {
	acct, ok := p.restricted[uid]
	if !ok {
		return nil
	}
	v := View{policy: p, acct: acct, who: Principal{Kind: KindRestricted, UID: uid, HasUID: true, User: acct.Name, Socket: true}}
	reach, _ := v.WithReach(open, fenced).Allowed()
	return reach
}

// RelayReachOf is ReachOf for a restricted account on the computer of the
// relay enrolled as name: the reach its entry there would give uid, sorted;
// nil for a relay or a uid the policy does not hold.
func (p *Policy) RelayReachOf(name string, uid uint32, open, fenced []string) []string {
	acct, ok := p.relays[name].restricted[uid]
	if !ok {
		return nil
	}
	// The device id only marks the view as a relay's: the rule is found by
	// the enrolled name.
	v := View{policy: p, acct: acct, relayName: name, who: Principal{Kind: KindRestricted, UID: uid, HasUID: true,
		User: acct.Name, Socket: true, Relay: name}}
	reach, _ := v.WithReach(open, fenced).Allowed()
	return reach
}

// EntryReach is the reach and the controlled projects entry would have under
// s, as WithReachStates draws them for a request that carries a verified
// process chain, each sorted: doctor's statement of what a family-shaped
// entry reaches now. nil for an entry the policy does not hold.
func (p *Policy) EntryReach(e RestrictedEntry, s ReachStates) (reach, controls []string) {
	r, _, c, _ := p.entryReach(e, s)
	return slices.Sorted(maps.Keys(r)), slices.Sorted(maps.Keys(c))
}

// EntryReadOnly is the projects entry would read and never write under s
// (its open_read list's, View.ReadOnly), as WithReachStates draws them for a
// request that carries a verified process chain, sorted: doctor's statement
// of what a family-shaped entry reads only now. nil for an entry the policy
// does not hold, and for one that reads nothing only.
func (p *Policy) EntryReadOnly(e RestrictedEntry, s ReachStates) []string {
	_, ro, _, _ := p.entryReach(e, s)
	if len(ro) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(ro))
}

// entryReach is reachIn for entry under s with a verified chain, and whether
// the policy holds the entry.
func (p *Policy) entryReach(e RestrictedEntry, s ReachStates) (reach, readOnly, controls map[string]bool, known bool) {
	var rule reachRule
	if e.Relay == "" {
		_, known = p.restricted[e.Account.UID]
		rule = p.rules[e.Account.UID]
	} else {
		r, mapped := p.relays[e.Relay]
		_, listed := r.restricted[e.Account.UID]
		known, rule = mapped && listed, r.rules[e.Account.UID]
	}
	if !known {
		return nil, nil, nil, false
	}
	reach, readOnly, controls = rule.reachIn(s, func(slug string) bool { return slug != "" && !p.ownerLocked[slug] }, true, nil)
	return reach, readOnly, controls, true
}

// WithDisabled returns a copy of p that refuses the restricted accounts uids
// names at the door (PeerView), as serve does for an entry whose exclude names
// a project that does not exist (decision B-D7): a typo there would leave the
// project it meant reachable, so that one account fails closed while every
// other caller is served. serve calls it once, before any request.
func (p *Policy) WithDisabled(uids []uint32) *Policy {
	out := *p
	out.disabled = make(map[uint32]bool, len(p.disabled)+len(uids))
	maps.Copy(out.disabled, p.disabled)
	for _, uid := range uids {
		if _, ok := p.restricted[uid]; ok {
			out.disabled[uid] = true
		}
	}
	return &out
}

// RestrictedDisabled reports whether serve refuses the restricted account uid
// at the door (WithDisabled).
func (p *Policy) RestrictedDisabled(uid uint32) bool { return p.disabled[uid] }

// WithRelayDisabled is WithDisabled for the restricted accounts uids names on
// the computer of the relay enrolled as name: a copy of p that refuses them
// (RelayChainViewNamed), as serve does for an entry there whose exclude names
// a project that does not exist. A uid that relay's entry does not list is
// ignored, and no other relay's account of the same uid is touched.
func (p *Policy) WithRelayDisabled(name string, uids []uint32) *Policy {
	out := *p
	r, mapped := p.relays[name]
	if !mapped {
		return &out
	}
	disabled := make(map[uint32]bool, len(r.disabled)+len(uids))
	maps.Copy(disabled, r.disabled)
	for _, uid := range uids {
		if _, ok := r.restricted[uid]; ok {
			disabled[uid] = true
		}
	}
	r.disabled = disabled
	out.relays = maps.Clone(p.relays)
	out.relays[name] = r
	return &out
}

// RelayRestrictedDisabled reports whether serve refuses the restricted
// account uid on the computer of the relay enrolled as name
// (WithRelayDisabled).
func (p *Policy) RelayRestrictedDisabled(name string, uid uint32) bool {
	return p.relays[name].disabled[uid]
}

// RestrictedAccounts returns the restricted accounts, by uid, for doctor and
// the startup log.
func (p *Policy) RestrictedAccounts() []Account {
	uids := make([]uint32, 0, len(p.restricted))
	for uid := range p.restricted {
		uids = append(uids, uid)
	}
	slices.Sort(uids)
	out := make([]Account, 0, len(uids))
	for _, uid := range uids {
		out = append(out, p.restricted[uid])
	}
	return out
}
