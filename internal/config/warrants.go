package config

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/validate"
)

// Warrants configures warrants (the warrants optional feature, plan
// family-fences-board-warrants, design note WR1): structured requests an
// agent files, the owner signs, and an executor outside Seamless verifies
// offline and carries out. Seamless records, renders and stores proofs; it
// never executes an action and never holds an executor's credentials.
//
// Every principal here is a uid-verified one, so the block means something
// only under peer_auth: a requester or executor listed while peer_auth is
// disabled is refused at load, as a restricted account is. The block is
// file only (no env), and a config that carries it does not load in a release
// that predates it (KnownFields), which is why the shipped example leaves it
// commented out.
type Warrants struct {
	// Requesters are the principals that may file warrants, each with the
	// catalogs it may use and, optionally, the narrower list of actions.
	// Anyone else is refused (an access.refused event, surface
	// warrant_request).
	Requesters []WarrantRequester `yaml:"requesters"`
	// Executors are the programs outside Seamless that list, claim and
	// receipt warrants: each its own OS account, listed nowhere else, with
	// the name warrants address it by (their audience) and its catalogs.
	Executors []WarrantExecutor `yaml:"executors"`
	// Tiers names, per "catalog/action", whether a warrant needs a proof:
	// automatic (none), signed (any proof the catalog accepts), passkey or
	// sshsig (only that proof). Absent, an action is signed. An action can be
	// automatic only when its catalog's own tiers list automatic: the
	// executor's declaration bounds the owner's choice (doctor checks it
	// against the declared catalog).
	Tiers map[string]string `yaml:"tiers"`
	// SlowPrechecks names, per "catalog/action", about how long its executor
	// takes over the action's prechecks, for those that take longer than a
	// sign page holds its buttons for fresh ones. The page then says so,
	// listens longer, and does not read a missing answer as a fault. It
	// decides nothing: the hold is as long, and no check changes.
	SlowPrechecks map[string]Duration `yaml:"slow_prechecks"`
	// SSHSigners is an optional allowed_signers file: with it, an external
	// SSHSIG proof is checked against it (namespace seamless-warrant, flags
	// 0x05) before it is stored, as well as for its own form. Executors
	// verify independently either way.
	SSHSigners string `yaml:"ssh_signers"`
	// MaxBatch caps how many warrants one batch signature covers.
	MaxBatch int `yaml:"max_batch"`
	// PendingPerRequester caps the warrants one requester may have waiting
	// (requested, not yet signed, declined or withdrawn).
	PendingPerRequester int `yaml:"pending_per_requester"`
	// RequestsPerHour caps the warrants one requester may file in an hour.
	RequestsPerHour int `yaml:"requests_per_hour"`
	// DefaultTTL is how long an action warrant lasts when its request names
	// no expiry, capped by its catalog's max_ttl_s and by MaxWarrantTTL.
	DefaultTTL Duration `yaml:"default_ttl"`
	// ExpiringLead is how long before a warrant's expiry the warrant.expiring
	// event is recorded.
	ExpiringLead Duration `yaml:"expiring_lead"`
}

// WarrantRequester is one entry of warrants.requesters.
type WarrantRequester struct {
	// Account is the principal: a peer_auth.restricted account (as that list
	// names it), "owner" (the owner's own agents), or "<account>@<relay>", a
	// restricted account peer_auth.relays maps on that relay's computer.
	Account string `yaml:"account"`
	// Catalogs are the catalogs it may request from.
	Catalogs []string `yaml:"catalogs"`
	// Actions, when set, narrows it to these actions, each "catalog/action"
	// of one of its catalogs.
	Actions []string `yaml:"actions"`
}

// WarrantExecutor is one entry of warrants.executors.
type WarrantExecutor struct {
	// Account is the executor's own OS account (a user name or numeric uid)
	// on this machine: never the owner's, never a peer_auth.restricted
	// account, never a requester.
	Account string `yaml:"account"`
	// Name is the executor's name, the audience of every warrant addressed
	// to it: no other executor may act on one.
	Name string `yaml:"name"`
	// Catalogs are the catalogs it declares and serves; each belongs to one
	// executor.
	Catalogs []string `yaml:"catalogs"`
	// ClearedFor are the projects (or, with family fences, family labels)
	// whose conversations' requests it may see before a signature, and run
	// unsigned when their action is automatic. A requested warrant from a
	// conversation holding anything else waits for a signature, which is
	// the release.
	ClearedFor []string `yaml:"cleared_for"`
	// Control are the projects whose tasks the executor reads as metadata
	// only (plan family-fences-board-warrants, FF5b): for each task its id,
	// project, plan, status, kind, whether a gate is open, its dependencies'
	// statuses, its approval state and hash, and when it changed -- never a
	// title, body, note, memory, label or message, and no write at all. An
	// executor reaches no other project, so a broker that checks a task's
	// readiness before starting work reads it here. Project slugs only:
	// never the global scope, a family label or one slug twice. Only an
	// executor has it; a restricted account's control list is its own key
	// (peer_auth.restricted), and a requester has none.
	Control []string `yaml:"control"`
	// FileTasks, when set, lets the executor file tasks for requesters
	// (plan dispatcher-hub, S2): tasks_file warrant=<id> makes Seamless
	// create exactly the task a warrant it claimed asks for -- the warrant's
	// own project, title, body and plan params, byte for byte -- in an open
	// project this block lists. Absent, the executor files nothing and the
	// tool does not exist for it.
	FileTasks *WarrantFileTasks `yaml:"file_tasks"`
}

// WarrantFileTasks is an executor's file_tasks block: which of its actions
// file a task, where, under what standing warrant, and the label every filed
// task shows.
type WarrantFileTasks struct {
	// Actions are the "catalog/action" names whose claimed warrants this
	// executor may file as tasks, each in one of its own catalogs.
	Actions []string `yaml:"actions"`
	// Into are the projects a filing may land in: project slugs, never the
	// global scope. Each is judged again at every filing: it must then be a
	// registered open project, not locked, and in no fenced family.
	Into []string `yaml:"into"`
	// Proposed are the destinations, a subset of Into, where a filed task
	// lands proposed: held for the owner's approval on the console, not
	// ready and not claimable until then.
	Proposed []string `yaml:"proposed"`
	// Under, when set, is a "catalog/action" of kind scope: a filing is
	// refused unless a valid signed scope warrant of that action covers the
	// destination project.
	Under string `yaml:"under"`
	// Label is the owner's name for this channel, one line of at most
	// FileTasksLabelMax characters, shown on every task it files: "filed via
	// <label> for <session>".
	Label string `yaml:"label"`
	// MaxBodyBytes caps a filed task's body; 0 is DefaultFileTasksBody, and
	// it is at most MaxFileTasksBody.
	MaxBodyBytes int `yaml:"max_body_bytes"`
}

// file_tasks bounds.
const (
	// DefaultFileTasksBody is file_tasks.max_body_bytes when it is 0.
	DefaultFileTasksBody = 16384
	// MaxFileTasksBody is the most file_tasks.max_body_bytes may be.
	MaxFileTasksBody = 65536
	// FileTasksLabelMax is the longest file_tasks.label, in bytes.
	FileTasksLabelMax = 40
)

// fileTasksLabelRe is a file_tasks label: letters, digits, spaces and . _ ( )
// / -, starting with a letter or a digit. The metadata feed carries it, so it
// holds no character a frame refuses.
var fileTasksLabelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._()/-]*$`)

// ValidFileTasksLabel reports whether s is a file_tasks label.
func ValidFileTasksLabel(s string) bool {
	return len(s) <= FileTasksLabelMax && fileTasksLabelRe.MatchString(s) && strings.TrimSpace(s) == s
}

// BodyLimit is the most bytes a filed task's body may hold.
func (f *WarrantFileTasks) BodyLimit() int {
	if f == nil || f.MaxBodyBytes <= 0 {
		return DefaultFileTasksBody
	}
	return f.MaxBodyBytes
}

// Files reports whether catalog/action is one of the block's filing actions.
func (f *WarrantFileTasks) Files(catalog, action string) bool {
	return f != nil && slices.Contains(f.Actions, catalog+"/"+action)
}

// Lands reports whether project is one of the block's destinations.
func (f *WarrantFileTasks) Lands(project string) bool {
	return f != nil && project != "" && slices.Contains(f.Into, project)
}

// Proposes reports whether a task filed into project lands proposed.
func (f *WarrantFileTasks) Proposes(project string) bool {
	return f != nil && project != "" && slices.Contains(f.Proposed, project)
}

// FilesTasks reports whether any executor's entry has a file_tasks block: a
// server then registers tasks_file.
func (w Warrants) FilesTasks() bool {
	return slices.ContainsFunc(w.Executors, func(e WarrantExecutor) bool { return e.FileTasks != nil })
}

// The warrant tiers warrants.tiers takes.
const (
	// WarrantTierAutomatic needs no proof: the action runs once claimed.
	WarrantTierAutomatic = "automatic"
	// WarrantTierSigned needs a proof of any kind the catalog accepts.
	WarrantTierSigned = "signed"
	// WarrantTierPasskey needs a passkey assertion.
	WarrantTierPasskey = "passkey"
	// WarrantTierSSHSig needs an external SSHSIG signature.
	WarrantTierSSHSig = "sshsig"
)

// WarrantTiers lists the values warrants.tiers takes, in the order its error
// names them.
var WarrantTiers = []string{WarrantTierAutomatic, WarrantTierSigned, WarrantTierPasskey, WarrantTierSSHSig}

// WarrantOwnerRequester is the requester account that names the owner's own
// agents.
const WarrantOwnerRequester = "owner"

// Warrant defaults and bounds.
const (
	DefaultWarrantMaxBatch            = 20
	DefaultWarrantPendingPerRequester = 20
	DefaultWarrantRequestsPerHour     = 60
	DefaultWarrantTTL                 = 24 * time.Hour
	DefaultWarrantExpiringLead        = 6 * time.Hour
	// MaxWarrantTTL is the hard cap on any warrant's lifetime, whatever its
	// catalog or request says.
	MaxWarrantTTL = 7 * 24 * time.Hour
	// MinWarrantSlowPrecheck and MaxWarrantSlowPrecheck bound a
	// warrants.slow_prechecks entry.
	MinWarrantSlowPrecheck = 10 * time.Second
	MaxWarrantSlowPrecheck = 10 * time.Minute
	// MaxWarrantBatch is the most warrants.max_batch may be.
	MaxWarrantBatch = 100
)

// warrantNameRe is a catalog's or an executor's name: [a-z][a-z0-9-]{0,63}.
var warrantNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// warrantActionRe is a catalog action's name: [a-z][a-z0-9_]{0,63}.
var warrantActionRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// ValidWarrantName reports whether s is a catalog's or an executor's name.
func ValidWarrantName(s string) bool { return warrantNameRe.MatchString(s) }

// ValidWarrantAction reports whether s is a catalog action's name.
func ValidWarrantAction(s string) bool { return warrantActionRe.MatchString(s) }

// SplitWarrantAction splits "catalog/action" into its two names, both valid.
func SplitWarrantAction(s string) (catalog, action string, ok bool) {
	catalog, action, found := strings.Cut(s, "/")
	if !found || !ValidWarrantName(catalog) || !ValidWarrantAction(action) {
		return "", "", false
	}
	return catalog, action, true
}

// Configured reports whether the block names any principal or action: what
// doctor and serve key their warrant rows and policy on.
func (w Warrants) Configured() bool {
	return len(w.Requesters) > 0 || len(w.Executors) > 0 || len(w.Tiers) > 0 || len(w.SlowPrechecks) > 0
}

// SlowPrecheck is about how long the prechecks of catalog/action take, 0 for
// one the config does not name.
func (w Warrants) SlowPrecheck(catalog, action string) time.Duration {
	return time.Duration(w.SlowPrechecks[catalog+"/"+action])
}

// Tier is the owner's tier for catalog/action: the configured one, else
// signed.
func (w Warrants) Tier(catalog, action string) string {
	if t, ok := w.Tiers[catalog+"/"+action]; ok {
		return t
	}
	return WarrantTierSigned
}

// ExecutorFor returns the executor entry that serves catalog.
func (w Warrants) ExecutorFor(catalog string) (WarrantExecutor, bool) {
	for _, e := range w.Executors {
		if slices.Contains(e.Catalogs, catalog) {
			return e, true
		}
	}
	return WarrantExecutor{}, false
}

// ExecutorNamed returns the executor entry whose name is name.
func (w Warrants) ExecutorNamed(name string) (WarrantExecutor, bool) {
	for _, e := range w.Executors {
		if e.Name == name {
			return e, true
		}
	}
	return WarrantExecutor{}, false
}

// Allows reports whether this requester entry may request action from
// catalog.
func (r WarrantRequester) Allows(catalog, action string) bool {
	if !slices.Contains(r.Catalogs, catalog) {
		return false
	}
	if len(r.Actions) == 0 {
		return true
	}
	return slices.Contains(r.Actions, catalog+"/"+action)
}

// validateWarrants checks the block's shape and its relations to peer_auth:
// everything a load can judge. Resolving accounts to uids (one uid, one
// role) is access's, at serve and doctor.
func (c Config) validateWarrants() error {
	w := c.Warrants
	if err := w.validateLimits(); err != nil {
		return err
	}
	if !w.Configured() {
		return nil
	}
	if !c.PeerAuth.Enabled {
		return fmt.Errorf("config: warrants lists requesters, executors, tiers or slow_prechecks while peer_auth is disabled: every " +
			"requester and executor is a uid-verified principal on the peer_auth socket -- enable peer_auth, or remove them")
	}
	restricted := RestrictedNames(c.PeerAuth.Restricted)
	owner := strings.TrimSpace(c.PeerAuth.Owner)
	requesters := map[string]bool{}
	for _, r := range w.Requesters {
		if err := c.validateWarrantRequester(r, restricted); err != nil {
			return err
		}
		if requesters[r.Account] {
			return fmt.Errorf("config: warrants.requesters lists %q twice: name each account once", r.Account)
		}
		requesters[r.Account] = true
	}
	executors := map[string]bool{}
	names := map[string]bool{}
	catalogs := map[string]string{}
	for _, e := range w.Executors {
		if err := validateAccount("warrants.executors account", e.Account); err != nil {
			return err
		}
		switch {
		case strings.Contains(e.Account, "@"):
			return fmt.Errorf("config: warrants.executors account %q: an executor runs in an OS account on this machine "+
				"(relayed executors are not supported yet)", e.Account)
		case e.Account == WarrantOwnerRequester || e.Account == owner:
			return fmt.Errorf("config: warrants.executors account %q is the owner's: the owner's account is never an "+
				"executor -- give the executor an OS account of its own", e.Account)
		case slices.Contains(restricted, e.Account):
			return fmt.Errorf("config: warrants.executors account %q is a peer_auth.restricted account: an executor's "+
				"account is listed nowhere else", e.Account)
		case requesters[e.Account]:
			return fmt.Errorf("config: warrants.executors account %q is also a requester: an executor's account is "+
				"listed nowhere else", e.Account)
		case executors[e.Account]:
			return fmt.Errorf("config: warrants.executors lists account %q twice: one executor per account", e.Account)
		case !ValidWarrantName(e.Name):
			return fmt.Errorf("config: warrants.executors %q: name %q is not an executor's name ([a-z][a-z0-9-]{0,63})",
				e.Account, e.Name)
		case names[e.Name]:
			return fmt.Errorf("config: warrants.executors names %q twice: an executor's name is the audience of its "+
				"warrants, so each is one executor's", e.Name)
		case len(e.Catalogs) == 0:
			return fmt.Errorf("config: warrants.executors %q lists no catalogs: name the catalogs it declares", e.Name)
		}
		executors[e.Account], names[e.Name] = true, true
		for _, cat := range e.Catalogs {
			if !ValidWarrantName(cat) {
				return fmt.Errorf("config: warrants.executors %q: catalog %q is not a catalog's name ([a-z][a-z0-9-]{0,63})", e.Name, cat)
			}
			if prev, dup := catalogs[cat]; dup {
				return fmt.Errorf("config: warrants.executors: catalog %q is listed by %s and %s: a catalog belongs to one executor",
					cat, prev, e.Name)
			}
			catalogs[cat] = e.Name
		}
		for _, cf := range e.ClearedFor {
			if err := validClearedFor(cf); err != nil {
				return fmt.Errorf("config: warrants.executors %q cleared_for: %w", e.Name, err)
			}
		}
		if err := validExecutorControl(e); err != nil {
			return err
		}
		if err := validExecutorFileTasks(e); err != nil {
			return err
		}
	}
	for _, e := range w.Executors {
		if e.FileTasks == nil || e.FileTasks.Under == "" {
			continue
		}
		cat, _, _ := SplitWarrantAction(e.FileTasks.Under)
		if _, ok := catalogs[cat]; !ok {
			return fmt.Errorf("config: warrants.executors %q file_tasks.under %q: catalog %q is no executor's "+
				"(warrants.executors): under names a scope action of a configured catalog", e.Name, e.FileTasks.Under, cat)
		}
	}
	for _, r := range w.Requesters {
		for _, cat := range r.Catalogs {
			if _, ok := catalogs[cat]; !ok {
				return fmt.Errorf("config: warrants.requesters %q: catalog %q is no executor's (warrants.executors): "+
					"a requester asks for an executor's catalog", r.Account, cat)
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(w.Tiers)) {
		cat, _, ok := SplitWarrantAction(key)
		if !ok {
			return fmt.Errorf("config: warrants.tiers key %q: want catalog/action", key)
		}
		if !slices.Contains(WarrantTiers, w.Tiers[key]) {
			return fmt.Errorf("config: warrants.tiers %q is %q: valid values are %s", key, w.Tiers[key], strings.Join(WarrantTiers, ", "))
		}
		if _, ok := catalogs[cat]; !ok {
			return fmt.Errorf("config: warrants.tiers %q: catalog %q is no executor's (warrants.executors)", key, cat)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(w.SlowPrechecks)) {
		cat, _, ok := SplitWarrantAction(key)
		if !ok {
			return fmt.Errorf("config: warrants.slow_prechecks key %q: want catalog/action", key)
		}
		if d := time.Duration(w.SlowPrechecks[key]); d < MinWarrantSlowPrecheck || d > MaxWarrantSlowPrecheck || d%time.Second != 0 {
			return fmt.Errorf("config: warrants.slow_prechecks %q is %s: want a whole number of seconds, from %s to %s", key, d,
				MinWarrantSlowPrecheck, MaxWarrantSlowPrecheck)
		}
		if _, ok := catalogs[cat]; !ok {
			return fmt.Errorf("config: warrants.slow_prechecks %q: catalog %q is no executor's (warrants.executors)", key, cat)
		}
	}
	return nil
}

// validateWarrantRequester is one requester entry's shape: a principal the
// socket can name, catalogs, and actions inside them.
func (c Config) validateWarrantRequester(r WarrantRequester, restricted []string) error {
	acct := r.Account
	switch {
	case acct == WarrantOwnerRequester:
	case strings.Contains(acct, "@"):
		name, relay, _ := strings.Cut(acct, "@")
		entry, mapped := c.PeerAuth.Relays[relay]
		if !mapped {
			return fmt.Errorf("config: warrants.requesters %q: relay %q is not in peer_auth.relays", acct, relay)
		}
		if _, ok := entry.Restricted[name]; !ok {
			return fmt.Errorf("config: warrants.requesters %q: peer_auth.relays %q maps no restricted account %q", acct, relay, name)
		}
	case slices.Contains(restricted, acct):
	default:
		return fmt.Errorf("config: warrants.requesters %q is neither owner, a peer_auth.restricted account, nor "+
			"<account>@<relay> of a relay's restricted account: a requester is a principal the socket names", acct)
	}
	if len(r.Catalogs) == 0 {
		return fmt.Errorf("config: warrants.requesters %q lists no catalogs: name the catalogs it may request from", acct)
	}
	for _, cat := range r.Catalogs {
		if !ValidWarrantName(cat) {
			return fmt.Errorf("config: warrants.requesters %q: catalog %q is not a catalog's name", acct, cat)
		}
	}
	for _, a := range r.Actions {
		cat, _, ok := SplitWarrantAction(a)
		if !ok {
			return fmt.Errorf("config: warrants.requesters %q: action %q: want catalog/action", acct, a)
		}
		if !slices.Contains(r.Catalogs, cat) {
			return fmt.Errorf("config: warrants.requesters %q: action %q is in catalog %q, which it does not list", acct, a, cat)
		}
	}
	return nil
}

// validClearedFor accepts a project slug or a family label ("family:<name>").
func validClearedFor(s string) error {
	name, family := strings.CutPrefix(s, "family:")
	if name == "" || strings.TrimSpace(name) != name || len(name) > 128 || strings.ContainsAny(name, " \t\r\n/\\:") ||
		name == "." || name == ".." || strings.HasPrefix(name, "_") || (!family && name == "global") {
		return fmt.Errorf("%q is not a project slug or a family label (family:<name>)", s)
	}
	return nil
}

// validExecutorControl checks an executor's control list: project slugs,
// written as they are, none twice; never the global scope or a family label
// (a slug never holds ':').
func validExecutorControl(e WarrantExecutor) error {
	seen := make(map[string]bool, len(e.Control))
	for _, raw := range e.Control {
		slug, err := validate.Project(raw)
		switch {
		case err != nil:
			return fmt.Errorf("config: warrants.executors %q control: %q is not a project slug (control names projects, "+
				"never a family label): %w", e.Name, raw, err)
		case slug == "":
			return fmt.Errorf("config: warrants.executors %q control names the global scope: control reads the tasks "+
				"of the projects it names, and global is no project", e.Name)
		case slug != raw:
			return fmt.Errorf("config: warrants.executors %q control lists %q: write the slug without surrounding space", e.Name, raw)
		case seen[slug]:
			return fmt.Errorf("config: warrants.executors %q control lists project %q twice: name it once", e.Name, slug)
		}
		seen[slug] = true
	}
	return nil
}

// validExecutorFileTasks checks an executor's file_tasks block: actions of
// its own catalogs, destinations that are project slugs (never global, each
// once), proposed destinations among them, an under action written
// catalog/action, a one-line label and a body cap in range. Whether under's
// catalog is configured is the caller's (it knows every executor's).
func validExecutorFileTasks(e WarrantExecutor) error {
	f := e.FileTasks
	if f == nil {
		return nil
	}
	where := fmt.Sprintf("config: warrants.executors %q file_tasks", e.Name)
	if len(f.Actions) == 0 {
		return fmt.Errorf("%s lists no actions: name the catalog/action whose claimed warrants it files as tasks", where)
	}
	seen := map[string]bool{}
	for _, a := range f.Actions {
		cat, _, ok := SplitWarrantAction(a)
		switch {
		case !ok:
			return fmt.Errorf("%s.actions: %q: want catalog/action", where, a)
		case !slices.Contains(e.Catalogs, cat):
			return fmt.Errorf("%s.actions: %q is in catalog %q, which this executor does not list: it files only its own "+
				"actions", where, a, cat)
		case seen[a]:
			return fmt.Errorf("%s.actions lists %q twice: name it once", where, a)
		}
		seen[a] = true
	}
	if len(f.Into) == 0 {
		return fmt.Errorf("%s lists no destinations (into): name the open projects a filing may land in", where)
	}
	into := map[string]bool{}
	for _, raw := range f.Into {
		slug, err := validate.Project(raw)
		switch {
		case err != nil:
			return fmt.Errorf("%s.into: %q is not a project slug: %w", where, raw, err)
		case slug == "":
			return fmt.Errorf("%s.into names the global scope: a filed task lands in a project, never in global", where)
		case slug != raw:
			return fmt.Errorf("%s.into lists %q: write the slug without surrounding space", where, raw)
		case into[slug]:
			return fmt.Errorf("%s.into lists project %q twice: name it once", where, slug)
		}
		into[slug] = true
	}
	proposed := map[string]bool{}
	for _, p := range f.Proposed {
		switch {
		case !into[p]:
			return fmt.Errorf("%s.proposed lists %q, which into does not: a proposed destination is one of into's", where, p)
		case proposed[p]:
			return fmt.Errorf("%s.proposed lists %q twice: name it once", where, p)
		}
		proposed[p] = true
	}
	if f.Under != "" {
		if _, _, ok := SplitWarrantAction(f.Under); !ok {
			return fmt.Errorf("%s.under: %q: want catalog/action, a scope action", where, f.Under)
		}
	}
	switch {
	case f.Label == "":
		return fmt.Errorf("%s has no label: name the channel in your own words (at most %d characters), shown on every "+
			"task it files", where, FileTasksLabelMax)
	case !ValidFileTasksLabel(f.Label):
		return fmt.Errorf("%s.label %q: one line of at most %d characters -- letters, digits, spaces and . _ ( ) / -, "+
			"starting with a letter or a digit", where, f.Label, FileTasksLabelMax)
	case f.MaxBodyBytes < 0 || f.MaxBodyBytes > MaxFileTasksBody:
		return fmt.Errorf("%s.max_body_bytes %d must be in [1, %d] (0 or absent is %d)", where, f.MaxBodyBytes,
			MaxFileTasksBody, DefaultFileTasksBody)
	}
	return nil
}

// validateLimits checks the numbers, which have defaults and are checked
// whether or not anything else is configured.
func (w Warrants) validateLimits() error {
	switch {
	case w.MaxBatch < 1 || w.MaxBatch > MaxWarrantBatch:
		return fmt.Errorf("config: warrants.max_batch must be in [1, %d]", MaxWarrantBatch)
	case w.PendingPerRequester < 1 || w.PendingPerRequester > 10000:
		return fmt.Errorf("config: warrants.pending_per_requester must be in [1, 10000]")
	case w.RequestsPerHour < 1 || w.RequestsPerHour > 100000:
		return fmt.Errorf("config: warrants.requests_per_hour must be in [1, 100000]")
	}
	if d := time.Duration(w.DefaultTTL); d < time.Minute || d > MaxWarrantTTL || d%time.Second != 0 {
		return fmt.Errorf("config: warrants.default_ttl %s must be a whole number of seconds, from 1m to %s", d, MaxWarrantTTL)
	}
	if d := time.Duration(w.ExpiringLead); d < 0 || d > MaxWarrantTTL || d%time.Second != 0 {
		return fmt.Errorf("config: warrants.expiring_lead %s must be a whole number of seconds, at most %s", d, MaxWarrantTTL)
	}
	return nil
}
