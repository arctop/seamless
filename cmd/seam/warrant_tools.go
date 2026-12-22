package main

// seam warrant request|list|show|withdraw|wait -- a requester's side of the
// warrants feature -- and seam warrant claim|receipt|catalog, an executor's:
// each wraps one warrant tool (internal/mcp tools_warrants.go). The daemon
// decides who may call which, from the account this command runs as and its
// session, never from a flag. A server without the warrants feature on does
// not list the tools, and these commands say so in those words.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
)

// errWarrantsNotServed is a server whose tools/list holds no warrant tools.
var errWarrantsNotServed = errors.New("this server does not offer the warrant tools: the warrants feature is off there, " +
	"or it runs without peer_auth, which the feature needs -- or the server predates warrants")

// warrantsServed returns errWarrantsNotServed when the server lists no
// warrant_list, nil when it does or when the list cannot be read (the call's
// own error stands).
func warrantsServed(ctx context.Context, cli *mcpclient.Client) error {
	tools, err := cli.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		return nil
	}
	for _, t := range tools.Tools {
		if t.Name == "warrant_list" {
			return nil
		}
	}
	return errWarrantsNotServed
}

// callWarrantTool calls a warrant tool, saying so when the server does not
// offer them. With asJSON it prints the answer as-is and returns nil out.
func callWarrantTool(ctx context.Context, e *env, name string, args map[string]any, asJSON bool) (map[string]any, error) {
	cli, _, err := e.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = cli.Close() }()
	if asJSON {
		if err := printToolJSON(ctx, e, cli, name, args); err != nil {
			if off := warrantsServed(ctx, cli); off != nil {
				return nil, off
			}
			return nil, err
		}
		return nil, nil
	}
	out, err := callTool(ctx, cli, name, args)
	if err != nil {
		if off := warrantsServed(ctx, cli); off != nil {
			return nil, off
		}
		return nil, err
	}
	return out, nil
}

// wtPairs is a repeatable key=value flag.
type wtPairs struct{ m map[string]string }

func (p *wtPairs) String() string {
	if p == nil || len(p.m) == 0 {
		return ""
	}
	var parts []string
	for k, v := range p.m {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, ",")
}

func (p *wtPairs) Set(s string) error {
	k, v, ok := strings.Cut(s, "=")
	if !ok || strings.TrimSpace(k) == "" {
		return errors.New("want KEY=VALUE")
	}
	if p.m == nil {
		p.m = map[string]string{}
	}
	p.m[strings.TrimSpace(k)] = v
	return nil
}

// wtList is a repeatable string flag.
type wtList struct{ v []string }

func (l *wtList) String() string { return strings.Join(l.v, ",") }
func (l *wtList) Set(s string) error {
	l.v = append(l.v, s)
	return nil
}

// ---- request ----------------------------------------------------------------

var warrantRequestCmd = spec("warrant request", groupWarrants, "request a warrant: ask the owner to let an executor run one catalog action",
	noArgs(), bindWarrantRequest, runWarrantRequest).withLong(`Calls warrant_request. Name the executor's catalog and the action, with the
action's params (a JSON object), its target and objects (repeat --target and
--object KEY=VALUE, exactly the keys the action declares) and a justification
for the owner. The daemon identifies you by the account this runs as and your
session (--session when several agents are active); only --mission is
self-reported. It answers the warrant's id, hash, tier and the owner's page.

--replaces changes a warrant still waiting for the owner: the new one
supersedes it. --renews renews a signed (or expired) scope warrant, the newest
of its chain, with --attach naming a digest note the owner reads first: the
catalog, action, scope, params, target and objects default to the renewed
warrant's, and a wider scope is flagged to the owner. Wait for the owner with
seam warrant wait <id>.`)

type warrantRequestOpts struct {
	catalog, action, params, justification, mission, replaces, scope, session *string
	renews, attach                                                            *string
	expires                                                                   *time.Duration
	target, objects                                                           *wtPairs
	asJSON                                                                    *bool
}

func bindWarrantRequest(fs *flag.FlagSet) *warrantRequestOpts {
	o := &warrantRequestOpts{target: &wtPairs{}, objects: &wtPairs{}}
	o.catalog = fs.String("catalog", "", "the executor's catalog `NAME` (required)")
	o.action = fs.String("action", "", "the action's `NAME` in that catalog (required)")
	o.params = fs.String("params", "", "the action's params as a JSON `OBJECT`")
	fs.Var(o.target, "target", "a target `KEY=VALUE` (repeatable)")
	fs.Var(o.objects, "object", "an object `KEY=sha1:HEX` or KEY=sha256:HEX (repeatable)")
	o.justification = fs.String("justification", "", "why, for the owner (`TEXT`)")
	o.mission = fs.String("mission", "", "your task in a few words (`TEXT`, self-reported)")
	o.expires = fs.Duration("expires", 0, "expire unclaimed after `DURATION` (default: the server's warrants.default_ttl)")
	o.scope = fs.String("scope", "", "a scope action's grant as a JSON `OBJECT`")
	o.replaces = fs.String("replaces", "", "the `ID` of a waiting warrant this one changes")
	o.renews = fs.String("renews", "", "the `ID` of the signed scope warrant this one renews")
	o.attach = fs.String("attach", "", "with --renews: a digest note's `ID` the owner reads with the renewal")
	o.session = actorSessionFlag(fs)
	o.asJSON = jsonFlag(fs, jsonUsage)
	return o
}

func runWarrantRequest(ctx context.Context, e *env, o *warrantRequestOpts, _ []string) error {
	if *o.renews == "" && (strings.TrimSpace(*o.catalog) == "" || strings.TrimSpace(*o.action) == "") {
		return errors.New("--catalog and --action are required (unless --renews names the scope warrant to renew)")
	}
	args := map[string]any{}
	for k, v := range map[string]string{"catalog": *o.catalog, "action": *o.action, "renews": *o.renews, "attach": *o.attach} {
		if strings.TrimSpace(v) != "" {
			args[k] = v
		}
	}
	for flagName, raw := range map[string]string{"params": *o.params, "scope": *o.scope} {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil || m == nil {
			return fmt.Errorf("--%s: want a JSON object", flagName)
		}
		args[flagName] = m
	}
	if len(o.target.m) > 0 {
		args["target"] = o.target.m
	}
	if len(o.objects.m) > 0 {
		args["objects"] = o.objects.m
	}
	for k, v := range map[string]string{"justification": *o.justification, "mission": *o.mission, "replaces": *o.replaces,
		"session": *o.session} {
		if v != "" {
			args[k] = v
		}
	}
	if *o.expires > 0 {
		args["expires_in_s"] = int(o.expires.Seconds())
	}
	out, err := callWarrantTool(ctx, e, "warrant_request", args, *o.asJSON)
	if err != nil || out == nil {
		return err
	}
	fmt.Fprintf(e.stdout, "warrant %s requested: %s tier, %s, expires %s\n", str(out["id"]), str(out["tier"]), str(out["state"]),
		str(out["expires_at"]))
	fmt.Fprintf(e.stdout, "  hash %s\n  the owner's page: %s\n  wait: %s\n", str(out["hash"]), str(out["url"]), str(out["wait"]))
	if r := str(out["renews"]); r != "" {
		fmt.Fprintf(e.stdout, "  renews %s (chain %s); the renewal page: %s\n", r, str(out["chain"]), str(out["renewal_url"]))
	}
	if w, ok := out["widens"].([]any); ok && len(w) > 0 {
		parts := make([]string, 0, len(w))
		for _, f := range w {
			parts = append(parts, str(f))
		}
		fmt.Fprintf(e.stdout, "  widens the renewed scope in: %s (the owner's page flags it)\n", strings.Join(parts, ", "))
	}
	return nil
}

// ---- list / show ------------------------------------------------------------

var warrantListCmd = spec("warrant list", groupWarrants, "list your warrants (a requester's own; an executor's addressed to it)",
	noArgs(), bindWarrantList, runWarrantList).withLong(`Calls warrant_list. A requester sees the warrants it requested, and the scope
warrants of the actions it is listed for; an executor the ones addressed to it
that it may claim or claimed, and the requested ones its cleared_for covers.

--chain is the validity read of a scope warrant's renewal chain instead: its
status (valid, expired, revoked or none), valid_until, and the newest signed
warrant, whose canonical bytes and proof --json prints for verifying. With
--pending it also says what became of the chain's newest request that was
never signed and is newer than its newest signed warrant: requested,
declined, withdrawn, expired, superseded or none (request, and request_id
unless none, in --json).`)

type warrantListOpts struct {
	state, chain *string
	limit        *int
	pending      *bool
	asJSON       *bool
}

func bindWarrantList(fs *flag.FlagSet) *warrantListOpts {
	return &warrantListOpts{
		state:   fs.String("state", "", "only warrants in `STATE` (requested, signed, claimed, executed, refused, ...)"),
		chain:   fs.String("chain", "", "the validity read of renewal chain `ID` instead of a list"),
		limit:   fs.Int("limit", 0, "at most `N`, newest first"),
		pending: fs.Bool("pending", false, "with --chain: also what became of the chain's newest unsigned request"),
		asJSON:  jsonFlag(fs, jsonUsage),
	}
}

func runWarrantList(ctx context.Context, e *env, o *warrantListOpts, _ []string) error {
	if *o.pending && *o.chain == "" {
		return fmt.Errorf("--pending goes with --chain: it adds the chain's unsigned request to its validity read")
	}
	if *o.chain != "" {
		args := map[string]any{"chain": *o.chain}
		if *o.pending {
			args["pending"] = true
		}
		out, err := callWarrantTool(ctx, e, "warrant_list", args, *o.asJSON)
		if err != nil || out == nil {
			return err
		}
		fmt.Fprintf(e.stdout, "chain %s: %s", str(out["chain"]), str(out["status"]))
		if until := str(out["valid_until"]); until != "" {
			fmt.Fprintf(e.stdout, ", valid until %s", until)
		}
		if w, ok := out["warrant"].(map[string]any); ok {
			fmt.Fprintf(e.stdout, " (warrant %s)", str(w["id"]))
		}
		fmt.Fprintln(e.stdout)
		if req := str(out["request"]); req != "" {
			fmt.Fprintf(e.stdout, "  newest unsigned request: %s", req)
			if id := str(out["request_id"]); id != "" {
				fmt.Fprintf(e.stdout, " (warrant %s)", id)
			}
			fmt.Fprintln(e.stdout)
		}
		return nil
	}
	args := map[string]any{}
	if *o.state != "" {
		args["state"] = *o.state
	}
	if *o.limit > 0 {
		args["limit"] = *o.limit
	}
	out, err := callWarrantTool(ctx, e, "warrant_list", args, *o.asJSON)
	if err != nil || out == nil {
		return err
	}
	rows, _ := out["warrants"].([]any)
	if len(rows) == 0 {
		fmt.Fprintln(e.stdout, "no warrants")
		return nil
	}
	for _, r := range rows {
		m, _ := r.(map[string]any)
		asked := ""
		if at := str(m["recheck_asked_at"]); at != "" {
			asked = "  re-check asked " + at
		}
		fmt.Fprintf(e.stdout, "%s  %-10s %-9s %s/%s  expires %s%s\n", str(m["id"]), str(m["state"]), str(m["tier"]), str(m["catalog"]),
			str(m["action"]), str(m["expires_at"]), asked)
	}
	return nil
}

var warrantShowCmd = spec("warrant show", groupWarrants, "show one warrant; write its canonical bytes and proof for seam warrant verify",
	exactly(1, "id"), bindWarrantShow, runWarrantShow).withLong(`Calls warrant_list id=<id>. --canonical and --proof write the warrant's
canonical bytes and its proof record to files, the inputs seam warrant verify
takes.`)

type warrantShowOpts struct {
	canonical, proof *string
	asJSON           *bool
}

func bindWarrantShow(fs *flag.FlagSet) *warrantShowOpts {
	return &warrantShowOpts{
		canonical: fs.String("canonical", "", "write the canonical bytes to `FILE`"),
		proof:     fs.String("proof", "", "write the proof record to `FILE` (a signed warrant's)"),
		asJSON:    jsonFlag(fs, jsonUsage),
	}
}

func runWarrantShow(ctx context.Context, e *env, o *warrantShowOpts, pos []string) error {
	asJSON := *o.asJSON && *o.canonical == "" && *o.proof == ""
	out, err := callWarrantTool(ctx, e, "warrant_list", map[string]any{"id": pos[0]}, asJSON)
	if err != nil || out == nil {
		return err
	}
	rows, _ := out["warrants"].([]any)
	if len(rows) != 1 {
		return fmt.Errorf("warrant %s: the server answered %d warrants", pos[0], len(rows))
	}
	m, _ := rows[0].(map[string]any)
	if *o.canonical != "" {
		b, err := base64.RawURLEncoding.DecodeString(str(m["canonical"]))
		if err != nil {
			return fmt.Errorf("warrant %s: canonical bytes: %w", pos[0], err)
		}
		if err := os.WriteFile(*o.canonical, b, 0o600); err != nil {
			return err
		}
	}
	if *o.proof != "" {
		p, ok := m["proof"]
		if !ok {
			return fmt.Errorf("warrant %s has no proof (it is %s at the %s tier)", pos[0], str(m["state"]), str(m["tier"]))
		}
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(*o.proof, b, 0o600); err != nil {
			return err
		}
	}
	if *o.asJSON {
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		return writeRaw(e.stdout, b)
	}
	fmt.Fprintf(e.stdout, "warrant %s: %s, %s tier, %s/%s for %s\n", str(m["id"]), str(m["state"]), str(m["tier"]), str(m["catalog"]),
		str(m["action"]), str(m["executor"]))
	fmt.Fprintf(e.stdout, "  hash %s\n  requester %s, created %s, expires %s\n", str(m["hash"]), str(m["requester"]),
		str(m["created_at"]), str(m["expires_at"]))
	if r, ok := m["receipt"].(map[string]any); ok {
		fmt.Fprintf(e.stdout, "  receipt: %s %s %s\n", str(r["outcome"]), str(r["reason"]), str(r["detail"]))
	}
	if ts, ok := m["transitions"].([]any); ok {
		for _, t := range ts {
			tm, _ := t.(map[string]any)
			fmt.Fprintf(e.stdout, "  %s  %s -> %s (%s) %s\n", str(tm["at"]), str(tm["from"]), str(tm["to"]), str(tm["by"]), str(tm["reason"]))
		}
	}
	return nil
}

// ---- withdraw / wait --------------------------------------------------------

var warrantWithdrawCmd = spec("warrant withdraw", groupWarrants, "withdraw a warrant you requested, before the owner acts",
	exactly(1, "id"), bindWarrantSession, runWarrantWithdraw)

type warrantSessionOpts struct{ session *string }

func bindWarrantSession(fs *flag.FlagSet) *warrantSessionOpts {
	return &warrantSessionOpts{session: actorSessionFlag(fs)}
}

func runWarrantWithdraw(ctx context.Context, e *env, o *warrantSessionOpts, pos []string) error {
	args := map[string]any{"id": pos[0]}
	if *o.session != "" {
		args["session"] = *o.session
	}
	out, err := callWarrantTool(ctx, e, "warrant_withdraw", args, false)
	if err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "warrant %s %s\n", str(out["id"]), str(out["state"]))
	return nil
}

var warrantWaitCmd = spec("warrant wait", groupWarrants, "wait until a warrant leaves its current state",
	exactly(1, "id"), bindWarrantWait, runWarrantWait).withLong(`Asks warrant_list for the warrant every --interval and exits 0 when its state
changes, printing the new one: signed, declined, executed, refused, expired,
superseded and so on. Exits 1 at --timeout with the warrant unchanged.`)

type warrantWaitOpts struct {
	timeout, interval *time.Duration
}

// wwIntervalFloor is the least --interval: each ask is a tool call the
// daemon logs.
const wwIntervalFloor = 2 * time.Second

func bindWarrantWait(fs *flag.FlagSet) *warrantWaitOpts {
	return &warrantWaitOpts{
		timeout:  fs.Duration("timeout", time.Hour, "give up after `DURATION`"),
		interval: fs.Duration("interval", 10*time.Second, "ask every `DURATION` (at least 2s)"),
	}
}

func runWarrantWait(ctx context.Context, e *env, o *warrantWaitOpts, pos []string) error {
	interval := max(*o.interval, wwIntervalFloor)
	ctx, cancel := context.WithTimeout(ctx, *o.timeout)
	defer cancel()
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	state := func() (string, error) {
		out, err := callTool(ctx, cli, "warrant_list", map[string]any{"id": pos[0]})
		if err != nil {
			if off := warrantsServed(ctx, cli); off != nil {
				return "", off
			}
			return "", err
		}
		rows, _ := out["warrants"].([]any)
		if len(rows) != 1 {
			return "", fmt.Errorf("warrant %s: the server answered %d warrants", pos[0], len(rows))
		}
		m, _ := rows[0].(map[string]any)
		return str(m["state"]), nil
	}
	first, err := state()
	if err != nil {
		return err
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("warrant %s is still %s after %s", pos[0], first, *o.timeout)
		case <-t.C:
		}
		now, err := state()
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("warrant %s is still %s after %s", pos[0], first, *o.timeout)
			}
			return err
		}
		if now != first {
			fmt.Fprintf(e.stdout, "warrant %s: %s -> %s\n", pos[0], first, now)
			return nil
		}
	}
}

// ---- executors --------------------------------------------------------------

var warrantClaimCmd = spec("warrant claim", groupWarrants, "claim a warrant addressed to you, once, by the hash you verified (executors)",
	exactly(1, "id"), bindWarrantClaim, runWarrantClaim).withLong(`Calls warrant_claim: the single, final claim, after seam warrant verify
passed. --hash is the hash verify printed. A refused claim exits 1: do not act.`)

type warrantClaimOpts struct {
	hash   *string
	asJSON *bool
}

func bindWarrantClaim(fs *flag.FlagSet) *warrantClaimOpts {
	return &warrantClaimOpts{hash: fs.String("hash", "", "the verified `HASH` (64 lowercase hex digits; required)"),
		asJSON: jsonFlag(fs, jsonUsage)}
}

func runWarrantClaim(ctx context.Context, e *env, o *warrantClaimOpts, pos []string) error {
	if strings.TrimSpace(*o.hash) == "" {
		return errors.New("--hash is required: the hash seam warrant verify printed")
	}
	out, err := callWarrantTool(ctx, e, "warrant_claim", map[string]any{"id": pos[0], "hash": *o.hash}, *o.asJSON)
	if err != nil || out == nil {
		return err
	}
	fmt.Fprintf(e.stdout, "warrant %s claimed; %s\n", str(out["id"]), str(out["next"]))
	return nil
}

var warrantReceiptCmd = spec("warrant receipt", groupWarrants, "report a claimed warrant's outcome, or precheck flags (executors)",
	exactly(1, "id"), bindWarrantReceipt, runWarrantReceipt).withLong(`Calls warrant_receipt. --outcome executed, or refused with --reason (a code
such as precondition:head_unchanged). --precheck with --flag posts flags on a
requested warrant instead.`)

type warrantReceiptOpts struct {
	outcome, reason, detail *string
	refs                    *wtPairs
	precheck                *bool
	flags                   *wtList
}

func bindWarrantReceipt(fs *flag.FlagSet) *warrantReceiptOpts {
	o := &warrantReceiptOpts{refs: &wtPairs{}, flags: &wtList{}}
	o.outcome = fs.String("outcome", "", "executed or refused")
	o.reason = fs.String("reason", "", "the reason `CODE` (required with refused)")
	o.detail = fs.String("detail", "", "a line for the owner (`TEXT`)")
	fs.Var(o.refs, "ref", "a reference `KEY=VALUE` to what the action produced (repeatable)")
	o.precheck = fs.Bool("precheck", false, "post flags on a requested warrant instead of a receipt")
	fs.Var(o.flags, "flag", "a precheck flag `CODE` (repeatable)")
	return o
}

func runWarrantReceipt(ctx context.Context, e *env, o *warrantReceiptOpts, pos []string) error {
	args := map[string]any{"id": pos[0]}
	for k, v := range map[string]string{"outcome": *o.outcome, "reason": *o.reason, "detail": *o.detail} {
		if v != "" {
			args[k] = v
		}
	}
	if len(o.refs.m) > 0 {
		args["refs"] = o.refs.m
	}
	if *o.precheck {
		args["precheck"] = true
	}
	if len(o.flags.v) > 0 {
		args["flags"] = o.flags.v
	}
	out, err := callWarrantTool(ctx, e, "warrant_receipt", args, false)
	if err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "warrant %s: %s\n", str(out["id"]), str(out["state"]))
	return nil
}

var warrantCatalogCmd = spec("warrant catalog", groupWarrants, "declare or replace your catalog from a file (executors)",
	exactly(1, "file"), bindNoOpts, runWarrantCatalog).withLong(`Calls warrant_catalog with the seamless.warrant-catalog/1 document in the
file. A new version supersedes the unsigned warrants made under an older one.`)

func runWarrantCatalog(ctx context.Context, e *env, _ *noOpts, pos []string) error {
	b, err := os.ReadFile(pos[0])
	if err != nil {
		return err
	}
	out, err := callWarrantTool(ctx, e, "warrant_catalog", map[string]any{"catalog": string(b)}, false)
	if err != nil {
		return err
	}
	verb := "unchanged"
	if changed, _ := out["changed"].(bool); changed {
		verb = "declared"
	}
	superseded, _ := out["superseded"].([]any)
	fmt.Fprintf(e.stdout, "catalog %s %s (version %s); %d unsigned warrants superseded\n", str(out["name"]), verb, str(out["hash"]),
		len(superseded))
	return nil
}
