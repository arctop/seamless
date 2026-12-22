package mcp

// The warrant tools (the warrants optional feature, features.Warrants; plan
// family-fences-board-warrants, design note WR1): a requester files a
// structured request to run one action of an executor's catalog, and an
// executor outside Seamless lists what is addressed to it, claims a warrant
// once, and reports a receipt.
//
//	warrant_request   a requester files (or changes) a warrant
//	warrant_withdraw  a requester withdraws one it filed, before the owner acts
//	warrant_list      a requester's own warrants; an executor's addressed to it
//	warrant_claim     an executor's single, final claim, naming the hash it verified
//	warrant_receipt   an executor's receipt (or its prechecks on a requested one)
//	warrant_catalog   an executor declares or replaces its catalog
//
// They are registered only with a warrants service (Config.Warrants, set
// while peer_auth is on: every requester and executor is an account the
// socket names), and listed and callable only while the feature is on
// (exposedTools). An executor's connection is offered these tools and no
// other. They are not in Catalog() or ToolCount: a default install's tool
// surface, doctor lines and docs reference are exactly what they were;
// WarrantTools and ToolCountFor say what a peer_auth daemon registers.
//
// Who may call which is the warrants service's judgment (internal/warrants),
// from the kernel-named principal and the bound session, never from an
// argument; an unlisted principal is refused there and recorded as
// access.refused. A warrant tool's own tool.call event keeps no arguments and
// no result (withholdCallText): params, target values, justifications,
// canonical bytes and proofs live in the warrant record alone, and the
// warrant.* events carry only allowlisted names.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/warrants"
	"github.com/arctop/seamless/warrant"
)

// The warrant tools' names.
const (
	WarrantRequestTool  = "warrant_request"
	WarrantWithdrawTool = "warrant_withdraw"
	WarrantListTool     = "warrant_list"
	WarrantClaimTool    = "warrant_claim"
	WarrantReceiptTool  = "warrant_receipt"
	WarrantCatalogTool  = "warrant_catalog"
)

// WarrantTools names the tools a server registers with a warrants service
// (Config.Warrants), in registration order. Catalog does not list them, and
// ToolCount does not count them.
func WarrantTools() []string {
	return []string{WarrantRequestTool, WarrantWithdrawTool, WarrantListTool, WarrantClaimTool, WarrantReceiptTool,
		WarrantCatalogTool}
}

// ToolCountFor is the number of tools a server registers whose
// Config.OfferAccessRequest is offerAccessRequest and whose Config.Warrants
// is set or not: what doctor asserts on a peer_auth daemon.
func ToolCountFor(offerAccessRequest, warrants bool) int {
	n := ToolCountWith(offerAccessRequest)
	if warrants {
		n += len(WarrantTools())
	}
	return n
}

// isWarrantTool reports whether name is a warrant tool.
func isWarrantTool(name string) bool { return slices.Contains(WarrantTools(), name) }

// warrantsOn reports whether the warrant tools answer this request: a
// warrants service, and the feature on (live).
func (s *Server) warrantsOn(ctx context.Context) bool {
	return s.cfg.Warrants != nil && features.Enabled(s.effectiveFeatures(ctx), features.Warrants)
}

// warrantFilter is exposedTools' part for the warrant tools: an executor
// sees the warrant tools alone -- with a control list, also the task reads
// that answer it (executorTaskReads, FF5b), and with file_tasks, tasks_file
// (tools_tasks_file.go) -- and those only while the feature is on; everyone
// else sees the warrant tools only while it is on, and never tasks_file.
func (s *Server) warrantFilter(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
	executor := access.ExecutorOf(ctx) != ""
	if !executor && s.cfg.Warrants == nil {
		return tools
	}
	on := s.warrantsOn(ctx)
	control := executor && on && access.ExecutorControl(ctx)
	files := executor && on && access.ExecutorFiles(ctx)
	out := make([]mcp.Tool, 0, len(tools))
	for _, t := range tools {
		w := isWarrantTool(t.Name)
		filing := t.Name == TasksFileTool
		switch {
		case w && !on:
			continue
		case filing && !files:
			continue
		case executor && !w && !filing && !(control && slices.Contains(executorTaskReads, t.Name)):
			continue
		}
		out = append(out, t)
	}
	return out
}

func warrantRequestTool() mcp.Tool {
	return mcp.NewTool(WarrantRequestTool, hintAdd(),
		mcp.WithDescription("Request a warrant: ask the owner to let an executor outside Seamless run one action of its "+
			"catalog, with exactly these params, target and objects. You are identified by your account and this session, "+
			"never by an argument; only mission is self-reported, and it is shown labeled so. Seamless runs nothing: the "+
			"owner signs (or declines) on the console, or the owner's configuration lets the action run unsigned (the "+
			"automatic tier), and the executor verifies, claims and runs it, then reports. You are told once, at your next "+
			"prompt or Seamless tool call, when it is signed, declined, executed, refused, expired or superseded. Pass "+
			"replaces=<id> to change a warrant still waiting for the owner (a new warrant supersedes it): a scope warrant "+
			"may be changed by any requester listed for its action, except a renewal the owner filed on the console. Pass renews=<id> to renew a signed (or expired) scope "+
			"warrant, optionally with attach=<note id>, a digest the owner reads first: catalog, action, scope, params, "+
			"target and objects default to the renewed warrant's, a scope wider than it is flagged to the owner (widens), "+
			"and once signed the renewal supersedes it. Refused, each in its own words: a caller warrants.requesters does "+
			"not list for this catalog and action; an undeclared catalog or action; params, target or objects that do not "+
			"fit the action; and a requester over its limits."),
		mcp.WithString("catalog", mcp.Description("the executor's catalog name, e.g. example-code-host (required unless renews names the warrant to renew)")),
		mcp.WithString("action", mcp.Description("the action's name in that catalog, e.g. merge_change (required unless renews names the warrant to renew)")),
		mcp.WithObject("params", mcp.Description("the action's parameters, as its catalog's schema declares them (a JSON-object string is also accepted)")),
		mcp.WithObject("target", mcp.Description("what the action acts on: exactly the keys the action declares, string values (a JSON-object string is also accepted)")),
		mcp.WithObject("objects", mcp.Description(`content the action is bound to: exactly the keys the action declares, values "sha1:<hex>" or "sha256:<hex>" (a JSON-object string is also accepted)`)),
		mcp.WithString("justification", mcp.Description(fmt.Sprintf("why, for the owner (at most %d characters); shown with the warrant and kept in it", warrant.MaxJustificationRunes))),
		mcp.WithString("mission", mcp.Description(fmt.Sprintf("optional: your task in a few words (at most %d characters), shown as self-reported", warrant.MaxMissionRunes))),
		mcp.WithInteger("expires_in_s", mcp.Min(1), mcp.Description("optional, action warrants only: seconds until it expires unclaimed; default warrants.default_ttl, capped by the action's max_ttl_s and 7 days. A scope warrant lives its renewal_period_s plus the catalog's renewal_grace_s")),
		mcp.WithObject("scope", mcp.Description("a scope action's grant, and only a scope action's: accounts, projects, plans (string arrays), "+
			"session_budget, renewal_period_s (integers, the period at least 1), urgent (boolean)")),
		mcp.WithString("replaces", mcp.Description("optional: the id of a warrant still waiting for the owner that this one changes (same catalog and action)")),
		mcp.WithString("renews", mcp.Description("optional: the id of the signed or expired scope warrant this one renews (the newest signed warrant of its chain)")),
		mcp.WithString("attach", mcp.Description("optional, with renews: a note id the owner reads with the renewal (a digest); its body's SHA-256 goes into the warrant")),
	)
}

func warrantWithdrawTool() mcp.Tool {
	return mcp.NewTool(WarrantWithdrawTool, hintSet(),
		mcp.WithDescription("Withdraw a warrant you requested, while it still waits for the owner, from the session that "+
			"filed it or one whose project may read that session's project. Once the owner signs or "+
			"declines it, it no longer changes."),
		mcp.WithString("id", mcp.Required(), mcp.Description("the warrant's id")),
	)
}

func warrantListTool() mcp.Tool {
	return mcp.NewTool(WarrantListTool, hintRead(),
		mcp.WithDescription("List warrants: a requester's own that its session's project may read (one filed in a fenced "+
			"project is listed to sessions working there, not to the account's sessions elsewhere), or, for an executor, "+
			"those addressed to it (the ones it may "+
			"claim and those it claimed, plus requested ones its cleared_for covers, for prechecks). Each carries its "+
			"canonical bytes (base64url) and its proof record, which an executor verifies before claiming. A requested one that carries "+
			"recheck_asked_at (executors only) has its page open in front of the owner, who waits for fresh prechecks: post "+
			"them now, changed or not. With id, one "+
			"warrant with its receipt, prechecks and transitions. A requester also sees the scope warrants of the actions "+
			"it is listed for. With chain, the validity read of a scope warrant's renewal chain instead: its newest signed "+
			"warrant with canonical bytes and proof, valid_until, and status valid, expired, revoked or none -- verify the "+
			"proof yourself, and stop on revoked, which needs no proof. With chain and pending=true, it also answers request: "+
			"what became of the chain's newest request that was never signed and is newer than its newest signed warrant "+
			"(requested, declined, withdrawn, expired, superseded, or none), and request_id unless none."),
		mcp.WithString("id", mcp.Description("optional: one warrant's id")),
		mcp.WithString("chain", mcp.Description("optional: a renewal chain's id (its first warrant's): answer its validity read instead of a list")),
		mcp.WithBoolean("pending", mcp.Description("optional, with chain: add request and request_id, the state and id of the chain's newest unsigned request")),
		mcp.WithString("state", mcp.Description("optional: only warrants in this state"), mcp.Enum(store.WarrantStates...)),
		mcp.WithInteger("limit", mcp.Min(1), mcp.Max(store.MaxWarrantList), mcp.Description(fmt.Sprintf("optional: at most this many, newest first (default %d)", store.DefaultWarrantList))),
	)
}

func warrantClaimTool() mcp.Tool {
	return mcp.NewTool(WarrantClaimTool, hintAdd(),
		mcp.WithDescription("Claim a warrant addressed to you (executors only): the single, final claim, after verifying it "+
			"offline. Name the hash you verified; a claim of other bytes, a second claim, an expired warrant or one that is "+
			"not signed (or automatic) is refused, and a refused claim means: do not act. There is no lease and no reclaim."),
		mcp.WithString("id", mcp.Required(), mcp.Description("the warrant's id")),
		mcp.WithString("hash", mcp.Required(), mcp.Description("the SHA-256 of the canonical bytes you verified, 64 lowercase hex digits")),
	)
}

func warrantReceiptTool() mcp.Tool {
	return mcp.NewTool(WarrantReceiptTool, hintAdd(),
		mcp.WithDescription("Report a warrant's outcome (executors only), once, after your claim: executed, or refused with "+
			"its reason code (a verification code, precondition:<id>, object_mismatch). With precheck=true, post flags on a "+
			"requested warrant your cleared_for lets you see instead, for the owner to read before signing."),
		mcp.WithString("id", mcp.Required(), mcp.Description("the warrant's id")),
		mcp.WithString("outcome", mcp.Description("executed or refused (required unless precheck)"), mcp.Enum(store.WarrantOutcomeExecuted, store.WarrantOutcomeRefused)),
		mcp.WithString("reason", mcp.Description("a code: required with refused, e.g. precondition:head_unchanged")),
		mcp.WithString("detail", mcp.Description(fmt.Sprintf("optional: a line for the owner (at most %d characters)", warrants.MaxReceiptDetail))),
		mcp.WithObject("refs", mcp.Description("optional: string references to what the action produced (a JSON-object string is also accepted)")),
		mcp.WithBoolean("precheck", mcp.Description("post prechecks on a requested warrant instead of a receipt")),
		mcp.WithArray("flags", mcp.WithStringItems(), mcp.Description("the precheck's flag codes (a comma-separated string is also accepted)")),
	)
}

func warrantCatalogTool() mcp.Tool {
	return mcp.NewTool(WarrantCatalogTool, hintOverwrite(),
		mcp.WithDescription("Declare or replace your catalog (executors only): the seamless.warrant-catalog/1 document, as JSON "+
			"text. It must name you as its executor and be one of the catalogs warrants.executors lists for you. A new "+
			"version supersedes every warrant made under an older one that the owner has not signed; the same document "+
			"again changes nothing."),
		mcp.WithString("catalog", mcp.Required(), mcp.Description("the catalog document, JSON text")),
	)
}

// registerWarrantTools registers the six tools, with the warrants service.
func (s *Server) registerWarrantTools() {
	s.addTool(warrantRequestTool(), s.handleWarrantRequest)
	s.addTool(warrantWithdrawTool(), s.handleWarrantWithdraw)
	s.addTool(warrantListTool(), s.handleWarrantList)
	s.addTool(warrantClaimTool(), s.handleWarrantClaim)
	s.addTool(warrantReceiptTool(), s.handleWarrantReceipt)
	s.addTool(warrantCatalogTool(), s.handleWarrantCatalog)
}

// requesterSession is the session a requester's call is bound to, "" when
// none can be told (the service then refuses in its own words).
func (s *Server) requesterSession(ctx context.Context, req mcp.CallToolRequest) (string, error) {
	sessionID, _, err := s.resolveActor(ctx, req)
	if errors.Is(err, errAmbiguousActor) {
		return "", err
	}
	if err != nil {
		return "", err
	}
	return sessionID, nil
}

func (s *Server) handleWarrantRequest(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	const tool = WarrantRequestTool
	withholdCallText(ctx)
	ctx = access.WithLockRequester(ctx, nil)
	sessionID, err := s.requesterSession(ctx, req)
	if err != nil {
		return errResult(tool, err)
	}
	r := warrants.Request{
		SessionID: sessionID, Catalog: argString(req, "catalog"), Action: argString(req, "action"),
		Params: argObject(req, "params"), Justification: argRaw(req, "justification"), Mission: argString(req, "mission"),
		Replaces: argString(req, "replaces"), Renews: argString(req, "renews"), Attach: argString(req, "attach"),
	}
	if r.Renews == "" && (r.Catalog == "" || r.Action == "") {
		return errResult(tool, errors.New("catalog and action are required (unless renews names the scope warrant to renew)"))
	}
	if r.Target, err = stringMap(argObject(req, "target"), "target"); err != nil {
		return errResult(tool, err)
	}
	if r.Objects, err = stringMap(argObject(req, "objects"), "objects"); err != nil {
		return errResult(tool, err)
	}
	if n := argInt(req, "expires_in_s", 0); n > 0 {
		r.ExpiresIn = time.Duration(n) * time.Second
	}
	if m := argObject(req, "scope"); m != nil {
		if r.Scope, err = scopeArg(m); err != nil {
			return errResult(tool, err)
		}
	}
	res, err := s.cfg.Warrants.Request(ctx, r)
	if err != nil {
		return errResult(tool, err)
	}
	stashAttribution(ctx, sessionID, "")
	return jsonResult(res)
}

func (s *Server) handleWarrantWithdraw(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	const tool = WarrantWithdrawTool
	withholdCallText(ctx)
	ctx = access.WithLockRequester(ctx, nil)
	// The session the call acts as is where the warrant is read from
	// (warrants.follows): with none, as from no project, so only a warrant of
	// a project every session reads is withdrawn.
	sessionID, _, _ := s.resolveActor(ctx, req) //nolint:errcheck // no session resolved reads from no project: the narrowest answer
	w, err := s.cfg.Warrants.Withdraw(ctx, sessionID, argString(req, "id"))
	if err != nil {
		return errResult(tool, err)
	}
	return jsonResult(map[string]any{"id": w.ID, "state": w.State})
}

func (s *Server) handleWarrantList(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	const tool = WarrantListTool
	withholdCallText(ctx)
	ctx = access.WithLockRequester(ctx, nil)
	var sessionID string
	if access.ExecutorOf(ctx) == "" {
		// The session scopes the fence (warrants.follows, the validity
		// read): with none, the list is read as from no project.
		sessionID, _, _ = s.resolveActor(ctx, req) //nolint:errcheck // no session resolved reads from no project: the narrowest answer
	}
	pending := argBool(req, "pending", false)
	if chain := argString(req, "chain"); chain != "" {
		v, err := s.cfg.Warrants.Validity(ctx, warrants.ValidityRequest{SessionID: sessionID, Chain: chain, Pending: pending})
		if err != nil {
			return errResult(tool, err)
		}
		return jsonResult(validityJSON(v))
	}
	if pending {
		return errResult(tool, errors.New("pending goes with chain: it adds the chain's unsigned request to its validity read"))
	}
	views, err := s.cfg.Warrants.List(ctx, warrants.ListRequest{SessionID: sessionID, ID: argString(req, "id"),
		State: argString(req, "state"), Limit: argInt(req, "limit", 0)})
	if err != nil {
		return errResult(tool, err)
	}
	out := make([]map[string]any, 0, len(views))
	for _, v := range views {
		out = append(out, warrantJSON(v, argString(req, "id") != ""))
	}
	return jsonResult(map[string]any{"warrants": out, "count": len(out)})
}

func (s *Server) handleWarrantClaim(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	const tool = WarrantClaimTool
	withholdCallText(ctx)
	w, err := s.cfg.Warrants.Claim(ctx, argString(req, "id"), argString(req, "hash"))
	if err != nil {
		return errResult(tool, err)
	}
	return jsonResult(map[string]any{"id": w.ID, "state": w.State, "hash": w.Hash, "claimed_at": w.ClaimedAt,
		"expires_at": w.ExpiresAt, "next": "record the nonce, check the preconditions, act, then send warrant_receipt"})
}

func (s *Server) handleWarrantReceipt(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	const tool = WarrantReceiptTool
	withholdCallText(ctx)
	r := warrants.Receipt{ID: argString(req, "id"), Outcome: argString(req, "outcome"), Reason: argString(req, "reason"),
		Detail: argRaw(req, "detail"), Precheck: argBool(req, "precheck", false), Flags: argStrings(req, "flags")}
	if !r.Precheck && r.Outcome == "" {
		return errResult(tool, errors.New("outcome is required: executed or refused (or precheck=true with flags)"))
	}
	refs, err := stringMap(argObject(req, "refs"), "refs")
	if err != nil {
		return errResult(tool, err)
	}
	r.Refs = refs
	w, err := s.cfg.Warrants.Receipt(ctx, r)
	if err != nil {
		return errResult(tool, err)
	}
	if r.Precheck {
		return jsonResult(map[string]any{"id": w.ID, "state": w.State, "prechecked": true})
	}
	return jsonResult(map[string]any{"id": w.ID, "state": w.State})
}

func (s *Server) handleWarrantCatalog(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	const tool = WarrantCatalogTool
	withholdCallText(ctx)
	res, err := s.cfg.Warrants.DeclareCatalog(ctx, []byte(argRaw(req, "catalog")))
	if err != nil {
		return errResult(tool, err)
	}
	return jsonResult(res)
}

// stringMap reads an object argument whose values must all be strings.
func stringMap(m map[string]any, name string) (map[string]string, error) {
	if m == nil {
		return nil, nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("invalid %s.%s: expected a string, got %s", name, k, jsonTypeName(v))
		}
		out[k] = s
	}
	return out, nil
}

// scopeArg reads a scope warrant's grant.
func scopeArg(m map[string]any) (*warrant.Scope, error) {
	sc := &warrant.Scope{}
	for k, v := range m {
		switch k {
		case "accounts", "projects", "plans":
			list, ok := v.([]any)
			if !ok {
				return nil, fmt.Errorf("invalid scope.%s: expected an array of strings, got %s", k, jsonTypeName(v))
			}
			ss := make([]string, 0, len(list))
			for _, e := range list {
				s, ok := e.(string)
				if !ok {
					return nil, fmt.Errorf("invalid scope.%s: expected an array of strings", k)
				}
				ss = append(ss, s)
			}
			switch k {
			case "accounts":
				sc.Accounts = ss
			case "projects":
				sc.Projects = ss
			default:
				sc.Plans = ss
			}
		case "session_budget", "renewal_period_s":
			f, ok := v.(float64)
			if !ok || f != float64(int64(f)) || f < 0 || f > warrant.MaxSafeInteger {
				return nil, fmt.Errorf("invalid scope.%s: expected a non-negative integer", k)
			}
			if k == "session_budget" {
				sc.SessionBudget = int64(f)
			} else {
				sc.RenewalPeriodS = int64(f)
			}
		case "urgent":
			b, ok := v.(bool)
			if !ok {
				return nil, errors.New("invalid scope.urgent: expected a boolean")
			}
			sc.Urgent = b
		default:
			return nil, fmt.Errorf("invalid scope: unknown field %q (valid: accounts, projects, plans, session_budget, renewal_period_s, urgent)", k)
		}
	}
	return sc, nil
}

// warrantJSON is one warrant as warrant_list answers it. The canonical
// bytes are base64url (what an executor verifies, byte for byte); the proof
// record is the JSON an executor passes to its verifier; detail adds the
// receipt's refs, the prechecks and the transitions.
func warrantJSON(v warrants.View, detail bool) map[string]any {
	w := v.Warrant
	m := map[string]any{
		"id": w.ID, "hash": w.Hash, "kind": w.Kind, "catalog": w.Catalog, "action": w.Action, "executor": w.Executor,
		"tier": w.Tier, "state": w.State, "project": w.Project, "requester": w.RequesterAccount,
		"created_at": w.CreatedAt, "expires_at": w.ExpiresAt, "updated_at": w.UpdatedAt,
		"canonical": base64.RawURLEncoding.EncodeToString(w.Canonical),
	}
	if w.Mission != "" {
		m["mission"] = w.Mission
	}
	if w.ReissueOf != "" {
		m["replaces"] = w.ReissueOf
	}
	if w.Chain != "" {
		m["chain"] = w.Chain
	}
	if w.Renews != "" {
		m["renews"] = w.Renews
	}
	if w.Batch != "" {
		m["batch"] = w.Batch
	}
	if w.ClaimedBy != "" {
		m["claimed_by"], m["claimed_at"] = w.ClaimedBy, w.ClaimedAt
	}
	if v.NoReceipt {
		m["no_receipt"] = true
	}
	if v.RecheckAskedAt != nil {
		m["recheck_asked_at"] = *v.RecheckAskedAt
	}
	if w.State == store.WarrantRequested && w.Tier == store.WarrantTierAutomatic && w.Cleared {
		m["claimable_unsigned"] = true
	}
	if len(v.Proofs) > 0 {
		p := v.Proofs[len(v.Proofs)-1]
		m["proof"] = json.RawMessage(p.Proof)
		m["proof_kind"], m["proof_checked"] = p.Kind, p.Checked
	}
	if v.Receipt != nil {
		r := map[string]any{"outcome": v.Receipt.Outcome, "at": v.Receipt.At}
		if v.Receipt.Reason != "" {
			r["reason"] = v.Receipt.Reason
		}
		if v.Receipt.Detail != "" {
			r["detail"] = v.Receipt.Detail
		}
		if detail && v.Receipt.Refs != "" && v.Receipt.Refs != "{}" {
			r["refs"] = json.RawMessage(v.Receipt.Refs)
		}
		m["receipt"] = r
	}
	if detail {
		if len(v.Prechecks) > 0 {
			pcs := make([]map[string]any, 0, len(v.Prechecks))
			for _, p := range v.Prechecks {
				pcs = append(pcs, map[string]any{"executor": p.Executor, "flags": json.RawMessage(p.Flags), "at": p.At})
			}
			m["prechecks"] = pcs
		}
		ts := make([]map[string]any, 0, len(v.Transitions))
		for _, t := range v.Transitions {
			e := map[string]any{"from": t.From, "to": t.To, "at": t.At, "by": t.By.Kind}
			if t.Reason != "" {
				e["reason"] = t.Reason
			}
			ts = append(ts, e)
		}
		m["transitions"] = ts
	}
	return m
}

// validityJSON is the validity read as warrant_list chain=<id> answers it:
// the chain, its status and valid_until, and -- for valid and expired -- the
// newest signed warrant's id, hash, canonical bytes (base64url) and proof
// record, which the caller verifies itself; for revoked, the revoked
// warrant's id alone. Asked with pending, it adds request, and request_id
// unless request is none; without it, nothing else.
func validityJSON(v warrants.Validity) map[string]any {
	m := map[string]any{"chain": v.Chain, "status": v.Status}
	if v.Request != "" {
		m["request"] = v.Request
		if v.RequestID != "" {
			m["request_id"] = v.RequestID
		}
	}
	if v.ValidUntil != nil {
		m["valid_until"] = *v.ValidUntil
	}
	if w := v.Warrant; w != nil {
		wm := map[string]any{"id": w.ID, "state": w.State}
		if v.Status != warrants.ValidityRevoked {
			wm["hash"], wm["canonical"] = w.Hash, base64.RawURLEncoding.EncodeToString(w.Canonical)
			wm["expires_at"] = w.ExpiresAt
			if w.Renews != "" {
				wm["renews"] = w.Renews
			}
			if v.Proof != nil {
				wm["proof"], wm["proof_kind"] = json.RawMessage(v.Proof.Proof), v.Proof.Kind
			}
		}
		m["warrant"] = wm
	}
	return m
}
