package main

// The warrants optional feature's daemon side: the service serve builds
// under peer_auth, and doctor's rows for the warrants block. A config with
// no warrants block adds no doctor row, so a default doctor reads exactly as
// before.

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/warrants"
	"github.com/arctop/seamless/warrant"
)

// warrantSweepInterval is how often serve settles expired warrants and
// records warrant.expiring, while the feature is on.
const warrantSweepInterval = time.Minute

// newWarrants builds serve's warrants service: it reissues at the signed
// tier any automatic warrant whose action the owner's tier no longer runs
// unsigned (a changed warrants.tiers), then sweeps on a schedule while the
// feature is on.
func newWarrants(ctx context.Context, cfg config.Config, db *sql.DB, rec *events.Recorder, logger *slog.Logger) (*warrants.Service, error) {
	enabled := func(ctx context.Context) bool {
		return features.Enabled(liveFeatures(ctx, cfg, db, logger), features.Warrants)
	}
	svc, err := warrants.New(warrants.Config{DB: db, Events: rec, Warrants: cfg.Warrants, ConsoleURL: consoleBase(cfg),
		Enabled: enabled, Logger: logger})
	if err != nil {
		return nil, err
	}
	reissued, err := svc.Reconcile(ctx)
	if err != nil {
		logger.Warn("warrants: reconcile tiers", "error", err)
	}
	if len(reissued) > 0 {
		logger.Info("warrants: reissued at the signed tier", "count", len(reissued))
	}
	go svc.Run(ctx, warrantSweepInterval)
	return svc, nil
}

// logWarrantExecutors logs the executors the policy knows, beside the rest
// of the peer_auth policy.
func logWarrantExecutors(logger *slog.Logger, policy *access.Policy) {
	for _, e := range policy.Executors() {
		attrs := []any{"name", e.Name, "user", e.Account.Name, "uid", e.Account.UID, "control", e.Control}
		if e.FileTasks {
			attrs = append(attrs, "file_tasks_into", e.FileInto)
		}
		logger.Info("warrant executor", attrs...)
	}
}

// warrantCheckName and its siblings are doctor's row names for the warrants
// block.
const (
	warrantCheckName          = "warrants"
	warrantRequestersCheck    = "warrants.requesters"
	warrantExecutorsCheck     = "warrants.executors"
	warrantTiersCheck         = "warrants.tiers"
	warrantSlowPrechecksCheck = "warrants.slow_prechecks"
	warrantSSHSignersCheck    = "warrants.ssh_signers"
	warrantKeysExportCheck    = "warrants.keys_export"
	warrantCatalogsCheck      = "warrants.catalogs"
	warrantCatalogMissingNote = "not declared yet (the executor declares it with warrant_catalog)"
)

// warrantChecks are doctor's warrants rows, under peer_auth: whether the
// feature is on, each requester (its kind and uid), each executor (its
// account resolved, its catalogs and whether each is declared), each catalog
// (its version, its actions with the tiers they accept, and who may request
// from it), each tier against the declared catalog's bound, the ssh_signers
// file, and whether the executors' pinned keys are current. None without a
// warrants block.
func warrantChecks(ctx context.Context, cfg config.Config, db *sql.DB, policy *access.Policy) []check {
	w := cfg.Warrants
	if !w.Configured() && strings.TrimSpace(w.SSHSigners) == "" {
		return nil
	}
	var out []check
	if db != nil {
		if features.Enabled(liveFeatures(ctx, cfg, db, nil), features.Warrants) {
			out = append(out, check{statusOK, warrantCheckName, "on: the warrant tools answer the requesters and executors below"})
		} else {
			out = append(out, check{statusInfo, warrantCheckName, "configured, but the feature is off: turn it on under Settings -> Features " +
				"(features.warrants)"})
		}
	}
	if len(w.Requesters) == 0 {
		out = append(out, check{statusInfo, warrantRequestersCheck, "none: no one may request a warrant"})
	}
	for _, r := range w.Requesters {
		text := fmt.Sprintf("%s (%s) may request from [%s]", r.Account, requesterKind(policy, r.Account), strings.Join(r.Catalogs, ", "))
		if len(r.Actions) > 0 {
			text += fmt.Sprintf(", actions [%s] only", strings.Join(r.Actions, ", "))
		}
		out = append(out, check{statusOK, warrantRequestersCheck, text})
	}
	resolved := make(map[string]access.Executor)
	if policy != nil {
		for _, e := range policy.Executors() {
			resolved[e.Name] = e
		}
	}
	for _, e := range w.Executors {
		acct := e.Account
		if r, ok := resolved[e.Name]; ok {
			acct = fmt.Sprintf("%s (uid %d)", r.Account.Name, r.Account.UID)
		}
		var cats []string
		for _, c := range e.Catalogs {
			cats = append(cats, c+": "+catalogState(ctx, db, c))
		}
		cleared := "nothing (every request waits for a signature)"
		if len(e.ClearedFor) > 0 {
			cleared = "[" + strings.Join(e.ClearedFor, ", ") + "]"
		}
		control, status := executorControlState(ctx, db, e.Control)
		text := fmt.Sprintf("%s, account %s; catalogs %s; control %s; cleared for %s",
			e.Name, acct, strings.Join(cats, "; "), control, cleared)
		if e.FileTasks != nil {
			files, fstatus := executorFileTasksState(ctx, db, e.FileTasks)
			text += "; files tasks " + files
			if fstatus == statusWarn {
				status = statusWarn
			}
		}
		out = append(out, check{status, warrantExecutorsCheck, text})
	}
	for _, e := range w.Executors {
		for _, c := range e.Catalogs {
			out = append(out, catalogCheck(ctx, db, w, e.Name, c))
		}
	}
	for _, key := range sortedKeys(w.Tiers) {
		out = append(out, tierCheck(ctx, db, key, w.Tiers[key]))
	}
	for _, key := range sortedKeys(w.SlowPrechecks) {
		out = append(out, slowPrecheckCheck(ctx, db, key, time.Duration(w.SlowPrechecks[key])))
	}
	if path := strings.TrimSpace(w.SSHSigners); path != "" {
		signers, err := warrants.LoadSSHSigners(path)
		if err != nil {
			out = append(out, check{statusFail, warrantSSHSignersCheck, err.Error()})
		} else {
			n := 0
			for _, sg := range signers {
				if sg.AllowsNamespace(warrant.Namespace) {
					n++
				}
			}
			out = append(out, check{statusOK, warrantSSHSignersCheck, fmt.Sprintf("%s allows %d key(s) in namespace %s: an SSHSIG "+
				"proof is checked against them before it is stored", path, n, warrant.Namespace)})
		}
	}
	if db != nil {
		out = append(out, keysExportCheck(ctx, cfg, db))
	}
	return out
}

// requesterKind is a requester's kind for its doctor row, with its uid as
// the policy resolved it: the owner's own agents, a restricted account, or a
// relay's restricted account (its uid on that relay's computer).
func requesterKind(policy *access.Policy, account string) string {
	switch {
	case account == config.WarrantOwnerRequester:
		if policy == nil {
			return "the owner's own agents"
		}
		return fmt.Sprintf("the owner's own agents, uid %d", policy.Owner().UID)
	case strings.Contains(account, "@"):
		_, relay, _ := strings.Cut(account, "@")
		if policy != nil {
			for _, a := range policy.RelayRestrictedAccounts(relay) {
				if a.Name == account {
					return fmt.Sprintf("restricted account on relay %s, uid %d there", relay, a.UID)
				}
			}
		}
		return "restricted account on relay " + relay
	}
	if policy != nil {
		for _, a := range policy.RestrictedAccounts() {
			if a.Name == account || strconv.FormatUint(uint64(a.UID), 10) == account {
				return fmt.Sprintf("restricted account, uid %d", a.UID)
			}
		}
	}
	return "restricted account"
}

// catalogCheck is one catalog's doctor row: declared or not, its version and
// when, each action with its kind and the tiers its executor accepts, and the
// requesters that may file warrants against it. A catalog no requester lists
// is information, not a fault: nothing can be filed for it.
func catalogCheck(ctx context.Context, db *sql.DB, w config.Warrants, executor, name string) check {
	head := fmt.Sprintf("%s (executor %s)", name, executor)
	if db == nil {
		return check{statusInfo, warrantCatalogsCheck, head + ": not checked"}
	}
	var requesters []string
	for _, r := range w.Requesters {
		if slices.Contains(r.Catalogs, name) {
			requesters = append(requesters, r.Account)
		}
	}
	who := "requested by [" + strings.Join(requesters, ", ") + "]"
	status := statusOK
	if len(requesters) == 0 {
		who, status = "no requester lists it, so no warrant can be filed for it", statusInfo
	}
	row, ok, err := store.CurrentWarrantCatalog(ctx, db, name)
	switch {
	case err != nil:
		return check{statusFail, warrantCatalogsCheck, fmt.Sprintf("%s: unreadable: %v", head, err)}
	case !ok:
		return check{statusInfo, warrantCatalogsCheck, fmt.Sprintf("%s: %s, and no warrant can be filed for it until it is; %s",
			head, warrantCatalogMissingNote, who)}
	}
	cat, err := warrant.ParseCatalog(row.Canonical)
	if err != nil {
		return check{statusFail, warrantCatalogsCheck, fmt.Sprintf("%s: the stored version %s does not parse: %v", head, row.Hash[:12], err)}
	}
	actions := make([]string, 0, len(cat.Actions))
	for _, a := range cat.Actions {
		facts := []string{strings.Join(a.Tiers, ", ")}
		if a.Kind == warrant.KindScope {
			facts = append([]string{"scope"}, facts...)
		}
		if a.Batchable {
			facts = append(facts, "batchable")
		}
		actions = append(actions, fmt.Sprintf("%s (%s)", a.Name, strings.Join(facts, "; ")))
	}
	return check{status, warrantCatalogsCheck, fmt.Sprintf("%s: version %s, declared %s; actions %s; %s", head, row.Hash[:12],
		row.DeclaredAt.UTC().Format("2006-01-02 15:04 UTC"), strings.Join(actions, ", "), who)}
}

// executorControlState is an executor's control list for its doctor row
// (FF5b), and the row's status: a warning names a slug that is no project
// yet, which the executor reads as an empty project until one is created.
func executorControlState(ctx context.Context, db *sql.DB, control []string) (string, checkStatus) {
	if len(control) == 0 {
		return "none (it reads no project's tasks)", statusOK
	}
	text := "[" + strings.Join(control, ", ") + "] (task metadata only)"
	if db == nil {
		return text, statusOK
	}
	var missing []string
	for _, slug := range control {
		if _, found, err := store.ProjectBySlug(ctx, db, slug); err == nil && !found {
			missing = append(missing, slug)
		}
	}
	if len(missing) > 0 {
		return text + ", no project yet: " + strings.Join(missing, ", "), statusWarn
	}
	return text, statusOK
}

// executorFileTasksState is an executor's file_tasks block as its doctor row
// shows it: the label, the actions, the destinations (proposed ones marked),
// the standing warrant a filing needs and the body cap, and a warning for a
// destination that is not, as doctor reads it, a registered open project in
// no fenced family -- every filing into it is refused until it is.
func executorFileTasksState(ctx context.Context, db *sql.DB, f *config.WarrantFileTasks) (string, checkStatus) {
	into := make([]string, 0, len(f.Into))
	for _, slug := range f.Into {
		if f.Proposes(slug) {
			slug += " (proposed)"
		}
		into = append(into, slug)
	}
	text := fmt.Sprintf("via %q: actions [%s] into [%s]", f.Label, strings.Join(f.Actions, ", "), strings.Join(into, ", "))
	if f.Under != "" {
		text += ", under " + f.Under
	}
	text += fmt.Sprintf(", body at most %d bytes", f.BodyLimit())
	if db == nil {
		return text, statusOK
	}
	var bad []string
	for _, slug := range f.Into {
		_, found, err := store.ProjectBySlug(ctx, db, slug)
		if err != nil {
			continue
		}
		if !found {
			bad = append(bad, slug+" (no project yet)")
			continue
		}
		fence, err := store.FenceOf(ctx, db, slug)
		switch {
		case err != nil:
		case fence.Family != "":
			bad = append(bad, slug+" (a fenced family's member)")
		case fence.Outer != core.IsolationOpen:
			bad = append(bad, slug+" ("+string(fence.Outer)+")")
		}
	}
	if len(bad) > 0 {
		return text + "; every filing is refused into " + strings.Join(bad, ", ") + ": a filing lands only in a " +
			"registered open project outside every fenced family", statusWarn
	}
	return text, statusOK
}

// keysExportCheck says whether the executors' pinned keys are current: the
// passkeys enrolled under the relying party (and its origins) against what
// the last export pinned (warrants.KeysExportState). An executor never
// fetches keys, so a passkey added or removed since reaches it only when the
// owner exports again and re-pins.
func keysExportCheck(ctx context.Context, cfg config.Config, db *sql.DB) check {
	rpID, origins := cfg.RelyingParty()
	st, err := warrants.KeysExportState(ctx, db, rpID, origins)
	if err != nil {
		return check{statusWarn, warrantKeysExportCheck, "could not compare the pinned keys with the enrolled passkeys: " + err.Error()}
	}
	n := len(st.Current.Keys.Passkeys)
	how := "export them from the console's Approvers page (Export for executors) or with seamlessd approvers export --warrants, " +
		"as the daemon's account"
	switch {
	case st.Changed:
		return check{statusWarn, warrantKeysExportCheck, fmt.Sprintf("the passkeys under %s changed since the last export (%s): "+
			"an executor that pinned it still trusts what it lists and knows nothing newer; %s, and re-pin every executor",
			rpID, st.Last.At.UTC().Format("2006-01-02 15:04 UTC"), how)}
	case st.Exported:
		return check{statusOK, warrantKeysExportCheck, fmt.Sprintf("the last export (%s) pins the %d passkey(s) enrolled under %s",
			st.Last.At.UTC().Format("2006-01-02 15:04 UTC"), n, rpID)}
	case n == 0:
		return check{statusInfo, warrantKeysExportCheck, fmt.Sprintf("never exported, and no passkey is enrolled under %s: "+
			"an executor can only verify SSHSIG proofs", rpID)}
	}
	return check{statusInfo, warrantKeysExportCheck, fmt.Sprintf("never exported: %d passkey(s) are enrolled under %s, and no "+
		"executor can verify their signatures until it pins them; %s", n, rpID, how)}
}

// catalogState says whether catalog is declared, and its version.
func catalogState(ctx context.Context, db *sql.DB, catalog string) string {
	if db == nil {
		return "not checked"
	}
	row, ok, err := store.CurrentWarrantCatalog(ctx, db, catalog)
	switch {
	case err != nil:
		return "unreadable (" + err.Error() + ")"
	case !ok:
		return warrantCatalogMissingNote
	}
	return "declared, version " + row.Hash[:12]
}

// tierCheck judges one warrants.tiers entry against the declared catalog:
// the executor's declaration bounds the owner's choice.
func tierCheck(ctx context.Context, db *sql.DB, key, tier string) check {
	catalog, action, _ := config.SplitWarrantAction(key)
	if db == nil {
		return check{statusInfo, warrantTiersCheck, fmt.Sprintf("%s: %s (not checked against its catalog)", key, tier)}
	}
	row, ok, err := store.CurrentWarrantCatalog(ctx, db, catalog)
	if err != nil {
		return check{statusFail, warrantTiersCheck, fmt.Sprintf("%s: catalog unreadable: %v", key, err)}
	}
	if !ok {
		return check{statusInfo, warrantTiersCheck, fmt.Sprintf("%s: %s; its catalog is %s, so the bound is not checked yet", key, tier,
			warrantCatalogMissingNote)}
	}
	cat, err := warrant.ParseCatalog(row.Canonical)
	if err != nil {
		return check{statusFail, warrantTiersCheck, fmt.Sprintf("%s: stored catalog does not parse: %v", key, err)}
	}
	a, ok := cat.Action(action)
	if !ok {
		return check{statusWarn, warrantTiersCheck, fmt.Sprintf("%s: %s, but catalog %s declares no action %s", key, tier, catalog, action)}
	}
	var accepted []string
	for _, t := range []string{warrant.TierAutomatic, warrant.ProofPasskey, warrant.ProofSSHSIG} {
		if a.Accepts(t) {
			accepted = append(accepted, t)
		}
	}
	within := false
	switch tier {
	case config.WarrantTierSigned:
		within = a.Accepts(warrant.ProofPasskey) || a.Accepts(warrant.ProofSSHSIG)
	default:
		within = a.Accepts(tier)
	}
	if !within {
		consequence := "no proof could sign its warrants, so requests for it are refused"
		if tier == config.WarrantTierAutomatic {
			consequence = "its warrants wait for a signature instead"
		}
		return check{statusWarn, warrantTiersCheck, fmt.Sprintf("%s: %s is beyond what its catalog allows ([%s]): %s", key, tier,
			strings.Join(accepted, ", "), consequence)}
	}
	return check{statusOK, warrantTiersCheck, fmt.Sprintf("%s: %s, within its catalog's [%s]", key, tier, strings.Join(accepted, ", "))}
}

// slowPrecheckCheck judges one warrants.slow_prechecks entry: an action its
// catalog does not declare is never on a page, so the entry does nothing.
func slowPrecheckCheck(ctx context.Context, db *sql.DB, key string, about time.Duration) check {
	catalog, action, _ := config.SplitWarrantAction(key)
	text := fmt.Sprintf("%s: a check takes about %s", key, about)
	if db == nil {
		return check{statusInfo, warrantSlowPrechecksCheck, text + " (not checked against its catalog)"}
	}
	row, ok, err := store.CurrentWarrantCatalog(ctx, db, catalog)
	if err != nil {
		return check{statusFail, warrantSlowPrechecksCheck, fmt.Sprintf("%s: catalog unreadable: %v", key, err)}
	}
	if !ok {
		return check{statusInfo, warrantSlowPrechecksCheck, text + "; its catalog is " + warrantCatalogMissingNote}
	}
	cat, err := warrant.ParseCatalog(row.Canonical)
	if err != nil {
		return check{statusFail, warrantSlowPrechecksCheck, fmt.Sprintf("%s: stored catalog does not parse: %v", key, err)}
	}
	if _, ok := cat.Action(action); !ok {
		return check{statusWarn, warrantSlowPrechecksCheck, fmt.Sprintf("%s: catalog %s declares no action %s, so no page uses it", key, catalog, action)}
	}
	return check{statusOK, warrantSlowPrechecksCheck, text}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
