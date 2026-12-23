package store

// The conversation's clearance (isolation.requests, plan fenced-sessions P2):
// the loader behind the one rule. It reads P1's rows -- grants, the label,
// flows and moves -- for the holder a request speaks for and hands them to
// access.JudgeConversation, whose state store.CanWrite asks (WriteCleared,
// WriteGranted) and store.CanRead reads (ReadGranted).
//
// Who the holder is, and never anyone else:
//
//   - under peer_auth (a View in ctx): the owner's socket connection's
//     kernel-verified process chain, as read grants and leases key today. A
//     TCP request holds nothing. The conversation the surface names supplies
//     only the home and the projects of the tree's own sessions, and only
//     when its ambient row is stamped with a process of that chain (the stamp
//     is the hook's claim; the chain is the kernel's), and what a board
//     conversation delivered to it (held labels and flows) is read for that
//     conversation and its sessions too, so a resume in a new process keeps
//     it;
//   - a restricted account whose entry is family-shaped (FF1 section 4.1):
//     its socket connection's chain too, its label the projects of every
//     session of the conversations whose ambient rows the account's agents
//     on that chain stamped -- every hop of it, so an agent the tree starts
//     inherits what its ancestors hold (restrictedTreeProjects), with what a
//     board conversation delivered to those conversations. It takes no
//     grants and no moves, so its sessions (and what they heard) are the
//     label's one source, and it has no home here. Every other restricted
//     account holds nothing;
//   - without peer_auth: the conversation the surface names (the agent client
//     and the session id it issued, ConversationRef), plus every session of
//     that conversation as a session holder, since a grant filed before
//     migration 039 (and every advisory grant the previous release filed)
//     names the session that asked;
//   - a client that sends no external identity: the one session it is bound
//     to, as before.
//
// The surface finds the conversation (the MCP edge from the agent-process
// identity, the hooks from the request body); nothing here infers one.

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// ConversationRef names the conversation a request speaks for, as its surface
// identified it.
type ConversationRef struct {
	// Client and ExternalID are the conversation: the agent client and the
	// session id it issued (sessions.external_client and claude_session_id, a
	// restricted account's id already qualified), both or neither.
	Client, ExternalID string
	// SessionID is the session a client with no external identity is bound
	// to: its holder when Client and ExternalID are empty, as before
	// migration 039. Ignored under peer_auth.
	SessionID string
}

func (r ConversationRef) conversation() bool { return r.Client != "" && r.ExternalID != "" }

// conversationKey is the one encoding of a conversation that
// access.Conversation.Key and access.Grant.Conversation share.
func conversationKey(client, externalID string) string { return client + "/" + externalID }

// clearanceHolders is a conversation resolved for its clearance.
type clearanceHolders struct {
	// holders are every holder whose rows are the conversation's.
	holders []Holder
	// heard are the holders whose board-conversation rows (held_labels,
	// held_flows) are the conversation's besides holders: under peer_auth,
	// its Claude Code conversation and its own sessions, which a delivery
	// records on beside the process (DA-T7b C4), so a session resumed in a
	// new process keeps what it heard.
	heard []Holder
	// key and sessions are what access.JudgeConversation matches grant rows
	// against without peer_auth.
	key      string
	sessions []string
	// own are the conversation's own sessions (ambient row, links, a move's
	// children), for the native-home flows.
	own []core.Session
	// tree are the projects of every session of the agent process tree,
	// under peer_auth (a process holder's sessions are not keyed to it).
	tree []string
	home string
	// homeKnown: home is the project of the conversation's own ambient row
	// (access.Conversation.HomeKnown).
	homeKnown bool
}

// ConversationClearance judges the conversation ref names, for the holder ctx
// speaks for, at now (access.JudgeConversation): its grants, its label, the
// flows approved into fenced projects, and its home. A request that names no
// conversation and no session -- or a View that holds nothing -- judges to the
// zero access.Grants, which refuses nothing.
//
// The flows are P1's (HolderFlows: recorded by approvals, implied by grants
// and moves), kept only into fenced projects, plus one rule of P0's
// (RecordDestinationOf, 217c1414): a conversation native to a fenced project
// keeps its record in that home whatever its own sessions reach, so the
// fenced project of each of its own sessions flows into a fenced home. The
// home is the one place its record goes, and the clearance agrees.
//
// Every read goes through the read pool (readHandle): with access requests on,
// a hook judges its conversation's clearance (Bash's pre-tool-use within its
// 500 ms), as the MCP edge does per request, and must not wait for a write on
// the writer.
func ConversationClearance(ctx context.Context, db *sql.DB, ref ConversationRef, now time.Time) (access.Grants, error) {
	const op = "store.ConversationClearance"
	db = readHandle(db)
	c, ok, err := clearanceHoldersOf(ctx, db, ref)
	if err != nil {
		return access.Grants{}, fmt.Errorf("%s: %w", op, err)
	}
	if !ok {
		return access.Grants{}, nil
	}
	conv, err := c.read(ctx, db, now)
	if err != nil {
		return access.Grants{}, fmt.Errorf("%s: %w", op, err)
	}
	return access.JudgeConversation(ctx, now, conv), nil
}

// clearanceHoldersOf resolves who ref's conversation is for the holder ctx
// speaks for. ok is false when nothing identifies one.
func clearanceHoldersOf(ctx context.Context, db *sql.DB, ref ConversationRef) (clearanceHolders, bool, error) {
	var c clearanceHolders
	if v, hasView := access.FromContext(ctx); hasView {
		p := v.Principal()
		if !v.ChainHolds() {
			return clearanceHolders{}, false, nil
		}
		if p.Kind == access.KindRestricted {
			return restrictedClearanceHolders(ctx, db, p)
		}
		for _, k := range p.ChainKeys() {
			h, err := HolderOfProcess(k)
			if err != nil {
				return clearanceHolders{}, false, err
			}
			c.holders = append(c.holders, h)
		}
		if len(c.holders) == 0 {
			return clearanceHolders{}, false, nil
		}
		if !ref.conversation() {
			return c, true, nil
		}
		amb, found, err := AmbientSessionByExternalIdentity(ctx, db, ref.Client, ref.ExternalID)
		if err != nil {
			return clearanceHolders{}, false, err
		}
		if !found || !access.SessionAccountOK(ctx, amb.Account) {
			return c, true, nil
		}
		procs, err := SessionAgentProcesses(ctx, db, []string{amb.ID})
		if err != nil {
			return clearanceHolders{}, false, err
		}
		stamp := procs[amb.ID].AgentProcess
		if stamp == "" || !slices.ContainsFunc(p.Chain, func(t access.ProcessToken) bool { return t.AgentID() == stamp }) {
			// Another tree's conversation, or none of ours: it names no home.
			return c, true, nil
		}
		c.home, c.homeKnown = amb.ProjectSlug, true
		if c.own, err = conversationSessions(ctx, db, amb, ref); err != nil {
			return clearanceHolders{}, false, err
		}
		if c.tree, err = treeSessionProjects(ctx, db, amb.Host, stamp); err != nil {
			return clearanceHolders{}, false, err
		}
		if c.heard, err = heardHolders(ref.Client, ref.ExternalID, c.own); err != nil {
			return clearanceHolders{}, false, err
		}
		return c, true, nil
	}

	if ref.conversation() {
		h, err := HolderOfConversation(ref.Client, ref.ExternalID)
		if err != nil {
			return clearanceHolders{}, false, err
		}
		c.holders, c.key = []Holder{h}, conversationKey(ref.Client, ref.ExternalID)
		amb, found, err := AmbientSessionByExternalIdentity(ctx, db, ref.Client, ref.ExternalID)
		if err != nil {
			return clearanceHolders{}, false, err
		}
		if found && access.SessionAccountOK(ctx, amb.Account) {
			c.home, c.homeKnown = amb.ProjectSlug, true
		}
		if c.own, err = conversationSessions(ctx, db, amb, ref); err != nil {
			return clearanceHolders{}, false, err
		}
		for _, s := range c.own {
			sh, err := HolderOfSession(s.ID)
			if err != nil {
				return clearanceHolders{}, false, err
			}
			c.holders = append(c.holders, sh)
			c.sessions = append(c.sessions, s.ID)
		}
		return c, true, nil
	}

	if ref.SessionID == "" {
		return clearanceHolders{}, false, nil
	}
	h, err := HolderOfSession(ref.SessionID)
	if err != nil {
		return clearanceHolders{}, false, err
	}
	c.holders, c.sessions = []Holder{h}, []string{ref.SessionID}
	sess, found, err := SessionByID(ctx, db, ref.SessionID)
	if err != nil {
		return clearanceHolders{}, false, err
	}
	if found {
		c.home, c.own = sess.ProjectSlug, []core.Session{sess}
	}
	return c, true, nil
}

// restrictedClearanceHolders is clearanceHoldersOf for a family-shaped
// restricted account (access.View.ChainHolds): its chain's processes are its
// holders, and its tree's sessions its label (restrictedTreeProjects). It
// names no home and no own sessions: the account's record is not the
// clearance's to place, and no approval ever cleared a flow for it. What a
// board conversation delivered to its tree is read also from the Claude Code
// conversations whose ambient rows the chain's agents stamped, and their
// sessions (restrictedHeardHolders), so a resumed session keeps it.
func restrictedClearanceHolders(ctx context.Context, db *sql.DB, p access.Principal) (clearanceHolders, bool, error) {
	var c clearanceHolders
	stamps := make([]string, 0, len(p.Chain))
	keys := make([]string, 0, len(p.Chain))
	for _, t := range p.Chain {
		h, err := HolderOfProcess(t.Key())
		if err != nil {
			return clearanceHolders{}, false, err
		}
		c.holders = append(c.holders, h)
		stamps = append(stamps, t.AgentID())
		keys = append(keys, t.Key())
	}
	if len(c.holders) == 0 {
		return clearanceHolders{}, false, nil
	}
	tree, err := restrictedTreeProjects(ctx, db, p.User, stamps, keys)
	if err != nil {
		return clearanceHolders{}, false, err
	}
	c.tree = tree
	if c.heard, err = restrictedHeardHolders(ctx, db, p.User, stamps); err != nil {
		return clearanceHolders{}, false, err
	}
	return c, true, nil
}

// heardHolders are the holders a board conversation's delivery records on
// beside the process (mcp boardHeard): the Claude Code conversation client
// and externalID name, and each of its own sessions.
func heardHolders(client, externalID string, own []core.Session) ([]Holder, error) {
	var out []Holder
	if client != "" && externalID != "" {
		h, err := HolderOfConversation(client, externalID)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	for _, s := range own {
		h, err := HolderOfSession(s.ID)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out, nil
}

// restrictedHeardHolders are heardHolders for the conversations whose ambient
// rows the restricted account labeled account stamped with one of stamps --
// its chain's agent processes, every hop, as restrictedTreeProjects reads
// them -- and every session of each.
func restrictedHeardHolders(ctx context.Context, db *sql.DB, account string, stamps []string) ([]Holder, error) {
	if account == "" || len(stamps) == 0 {
		return nil, nil
	}
	stamps = slices.Compact(slices.Sorted(slices.Values(stamps)))
	args := make([]any, 0, len(stamps)+1)
	args = append(args, account)
	for _, st := range stamps {
		args = append(args, st)
	}
	type conv struct{ client, id string }
	own := map[conv][]core.Session{}
	var order []conv
	err := eachRow(ctx, db, `SELECT s.id, s.external_client, s.claude_session_id FROM sessions s
		WHERE (s.external_client, s.claude_session_id) IN (
			SELECT a.external_client, a.claude_session_id FROM sessions a
			WHERE a.ambient = 1 AND a.account = ? AND a.agent_process IN (`+placeholders(len(stamps))+`)
			AND a.claude_session_id <> '')
		ORDER BY s.external_client, s.claude_session_id, s.id LIMIT `+fmt.Sprint(flowMaxRows), args,
		func(rows *sql.Rows) error {
			var (
				id string
				k  conv
			)
			if err := rows.Scan(&id, &k.client, &k.id); err != nil {
				return err
			}
			if _, ok := own[k]; !ok {
				order = append(order, k)
			}
			own[k] = append(own[k], core.Session{ID: id})
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("conversations of the restricted agent's tree: %w", err)
	}
	var out []Holder
	for _, k := range order {
		hs, err := heardHolders(k.client, k.id, own[k])
		if err != nil {
			return nil, err
		}
		out = append(out, hs...)
	}
	return out, nil
}

// restrictedTreeProjects returns the projects of every session of the
// conversations whose ambient rows the restricted account labeled account
// (core.Session.Account) stamped with one of stamps -- the agent processes of
// its kernel-verified chain, every hop -- and of every session of that
// account that no conversation holds and whose tree_process is one of keys,
// the same hops' whole keys (migration 073: a hookless job's session_start),
// and every project one of those hops is marked with (MarkTree, migration
// 080): what the daemon recorded against the tree before it answered a
// fenced family member's text, which no later hook or call takes back.
// A hop that is no agent stamped no row and started no session, so asking for
// every hop asks for every hop that did. The account, not the host, scopes
// the rows: a restricted account's label names one computer's account (a
// relay's carries the relay), so its rows are that computer's, and no other
// principal's row is read.
func restrictedTreeProjects(ctx context.Context, db *sql.DB, account string, stamps, keys []string) ([]string, error) {
	if account == "" || len(stamps) == 0 || len(keys) == 0 {
		return nil, nil
	}
	stamps = slices.Compact(slices.Sorted(slices.Values(stamps)))
	keys = slices.Compact(slices.Sorted(slices.Values(keys)))
	args := make([]any, 0, len(stamps)+2*len(keys)+3)
	args = append(args, account)
	for _, st := range stamps {
		args = append(args, st)
	}
	for range 2 { // the sessions of the tree, then its marks
		args = append(args, account)
		for _, k := range keys {
			args = append(args, k)
		}
	}
	var out []string
	err := eachRow(ctx, db, restrictedTreeQuery(len(stamps), len(keys)), args, func(rows *sql.Rows) error {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return err
		}
		out = append(out, slug)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("sessions of the restricted agent's tree: %w", err)
	}
	return out, nil
}

// restrictedTreeQuery is restrictedTreeProjects' query for so many stamps and
// keys. It runs on every call, so its marks are read by process alone
// (TestTreeMarksIndexes).
func restrictedTreeQuery(stamps, keys int) string {
	return `SELECT DISTINCT s.project_slug FROM sessions s
		WHERE (s.external_client, s.claude_session_id) IN (
			SELECT a.external_client, a.claude_session_id FROM sessions a
			WHERE a.ambient = 1 AND a.account = ? AND a.agent_process IN (` + placeholders(stamps) + `)
			AND a.claude_session_id <> '')
		OR (s.account = ? AND s.tree_process IN (` + placeholders(keys) + `))
		UNION SELECT m.project FROM tree_marks m
		WHERE m.account = ? AND m.process IN (` + placeholders(keys) + `) AND m.project <> ''
		ORDER BY 1`
}

// conversationSessions returns the conversation's own sessions: its ambient
// row (amb, when one was found) and every explicit session sharing its identity,
// in any status -- the links session_start made, and a move's pre-move row
// once the move flipped it.
func conversationSessions(ctx context.Context, db *sql.DB, amb core.Session, ref ConversationRef) ([]core.Session, error) {
	links, err := LinkedSessionsByExternalIdentity(ctx, db, ref.Client, ref.ExternalID)
	if err != nil {
		return nil, err
	}
	if amb.ID == "" {
		return links, nil
	}
	return append([]core.Session{amb}, links...), nil
}

// treeSessionProjects returns the projects of every session of the
// conversations whose ambient rows on host are stamped with the agent process
// stamp: under peer_auth the label stays with the process tree, so a
// conversation /clear ended still counts.
func treeSessionProjects(ctx context.Context, db *sql.DB, host, stamp string) ([]string, error) {
	var out []string
	err := eachRow(ctx, db, `SELECT DISTINCT s.project_slug FROM sessions s
		WHERE (s.external_client, s.claude_session_id) IN (
			SELECT a.external_client, a.claude_session_id FROM sessions a
			WHERE a.ambient = 1 AND a.host = ? AND a.agent_process = ? AND a.claude_session_id <> '')
		ORDER BY s.project_slug`, []any{host, stamp}, func(rows *sql.Rows) error {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return err
		}
		out = append(out, slug)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("sessions of the agent's tree: %w", err)
	}
	return out, nil
}

// read loads the conversation's rows for c's holders, in lookups of at most
// holderMaxLookup holders each (a conversation may have linked more sessions
// than a process chain has hops), and builds what access.JudgeConversation
// judges, with the fence topology at the request (FenceTopology): the judge
// normalizes the label through it, and the rule reads it for family and
// standing-flow clearance. A recorded flow's From may be a family label
// (access.FamilyLabel), as an approval of a family's content records it. A
// board conversation's release clears only while that conversation is live
// at now (HolderHeldFlows).
func (c clearanceHolders) read(ctx context.Context, db *sql.DB, now time.Time) (access.Conversation, error) {
	conv := access.Conversation{Key: c.key, Sessions: c.sessions, Home: c.home, HomeKnown: c.homeKnown}
	topo, err := fenceTopologyTx(ctx, db)
	if err != nil {
		return access.Conversation{}, err
	}
	conv.Topology = topo
	label := map[string]bool{}
	flows := map[FlowPair]flowRecord{}
	seen := map[string]bool{}
	var heard []string
	var heardVia []HeldLabel
	for chunk := range slices.Chunk(c.holders, holderMaxLookup) {
		entries, err := HolderLabel(ctx, db, chunk, c.home)
		if err != nil {
			return access.Conversation{}, err
		}
		for _, e := range entries {
			label[e.Project] = true
		}
		hf, err := HolderFlows(ctx, db, chunk)
		if err != nil {
			return access.Conversation{}, err
		}
		for _, f := range hf {
			keepFlowRecord(flows, FlowPair{From: f.From, To: f.To},
				flowRecord{via: stampVia(f.ApprovalKind), ref: f.ApprovalID, at: f.At})
		}
		grants, err := HolderAccessGrants(ctx, db, chunk)
		if err != nil {
			return access.Conversation{}, err
		}
		for _, g := range grants {
			if !seen[g.ID] {
				seen[g.ID] = true
				conv.Grants = append(conv.Grants, clearanceGrant(g))
			}
		}
	}
	// What the holders heard in board conversations (plan dispatcher-hub,
	// DA-T4): a delivery adds the sender's label as a read would, and a
	// conversation the owner released adds its flows, stamped with it. Read for
	// the conversation's own holders too (c.heard, DA-T7b C4).
	for chunk := range slices.Chunk(append(slices.Clone(c.holders), c.heard...), holderMaxLookup) {
		held, err := HolderHeldLabels(ctx, db, chunk)
		if err != nil {
			return access.Conversation{}, err
		}
		for _, h := range held {
			heard = append(heard, h.Entry)
			if h.Via == HeldViaConversation && h.Ref != "" {
				heardVia = append(heardVia, h)
			}
		}
		released, err := HolderHeldFlows(ctx, db, chunk, now)
		if err != nil {
			return access.Conversation{}, err
		}
		for _, f := range released {
			keepFlowRecord(flows, FlowPair{From: f.From, To: f.To},
				flowRecord{via: core.StampViaConversation, ref: f.Ref, at: f.CreatedAt})
		}
	}
	// A tree's mark names a project or, for what its process heard, a label
	// entry: both are read as a heard entry is.
	if err := heardLabel(ctx, db, topo, append(heard, c.tree...), label); err != nil {
		return access.Conversation{}, err
	}
	if conv.Converse, err = converseProjectsOf(ctx, db, heardVia); err != nil {
		return access.Conversation{}, err
	}
	// The native home (RecordDestinationOf): a fenced home keeps its record
	// whatever the conversation's own sessions reach. No approval cleared such
	// a flow, so a stamp names the conversation's own session there. A flow
	// runs from each label entry the session's project contributes that the
	// home's own entries do not already hold (a fenced family's member
	// contributes its family's label, access.Topology.LabelEntries).
	if c.home != "" && label[c.home] {
		homeEntries := topo.LabelEntries(c.home)
		for _, s := range c.own {
			if s.ProjectSlug == c.home || !label[s.ProjectSlug] {
				continue
			}
			for _, entry := range topo.LabelEntries(s.ProjectSlug) {
				if !slices.Contains(homeEntries, entry) {
					keepFlowRecord(flows, FlowPair{From: entry, To: c.home},
						flowRecord{via: core.StampViaSession, ref: s.ID, at: s.CreatedAt, native: true})
				}
			}
		}
	}
	// Only a flow into a fenced project can clear anything.
	var dests []string
	for f := range flows {
		if !label[f.To] {
			dests = append(dests, f.To)
		}
	}
	slices.Sort(dests)
	fencedTo := maps.Clone(label)
	if len(dests) > 0 {
		fenced, err := IsolatedSlugs(ctx, db, slices.Compact(dests))
		if err != nil {
			return access.Conversation{}, err
		}
		for _, f := range fenced {
			fencedTo[f.Slug] = true
		}
	}
	for f, rec := range flows {
		if f.From != "" && f.To != "" && f.From != f.To && fencedTo[f.To] {
			conv.Flows = append(conv.Flows, access.Flow{From: f.From, To: f.To, Via: rec.via, Ref: rec.ref})
		}
	}
	slices.SortFunc(conv.Flows, func(a, b access.Flow) int {
		return strings.Compare(a.From+"\x00"+a.To, b.From+"\x00"+b.To)
	})
	conv.Label = slices.Sorted(maps.Keys(label))
	return conv, nil
}

// converseProjectsOf returns the projects of the converse conversations a
// holder heard as their requester (held, the rows its deliveries recorded),
// sorted: what access.Grants.ConverseHeard confines a tab to. A row recorded
// for the counterpart's session confines nothing: the counterpart works in
// the project already.
func converseProjectsOf(ctx context.Context, db *sql.DB, held []HeldLabel) ([]string, error) {
	requesters := map[string]map[string]bool{}
	for _, h := range held {
		if requesters[h.Ref] == nil {
			requesters[h.Ref] = map[string]bool{}
		}
		requesters[h.Ref][h.SessionID] = true
	}
	ids := slices.Sorted(maps.Keys(requesters))
	var out []string
	for chunk := range slices.Chunk(ids, holderMaxLookup) {
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		err := eachRowArgs(ctx, db, `SELECT id, project, requester_session FROM board_conversations WHERE reach = '`+
			BoardConversationReachConverse+`' AND id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)`,
			args, func(rows *sql.Rows) error {
				var id, project, requester string
				if err := rows.Scan(&id, &project, &requester); err != nil {
					return err
				}
				if requesters[id][requester] {
					out = append(out, project)
				}
				return nil
			})
		if err != nil {
			return nil, fmt.Errorf("converse projects: %w", err)
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(out))), nil
}

// heardLabel adds to label the entries of heard -- label entries a board
// conversation delivered (HolderHeldLabels), the projects of an agent tree's
// sessions and what the tree is marked with -- that fence anything now: a
// family's label while that family has a member in topo, a project while it
// is fenced (IsolatedSlugs), as HolderLabel keeps a project. An entry that
// fences nothing any more clears every destination, as a project that is no
// longer fenced does.
func heardLabel(ctx context.Context, db *sql.DB, topo access.Topology, heard []string, label map[string]bool) error {
	var projects []string
	for _, e := range slices.Compact(slices.Sorted(slices.Values(heard))) {
		if family, ok := access.FamilyOfLabel(e); ok {
			if len(topo.FamilyMembers(family)) > 0 {
				label[e] = true
			}
			continue
		}
		projects = append(projects, e)
	}
	if len(projects) == 0 {
		return nil
	}
	fenced, err := IsolatedSlugs(ctx, db, projects)
	if err != nil {
		return err
	}
	for _, f := range fenced {
		label[f.Slug] = true
	}
	return nil
}

// flowRecord is what cleared one flow, for the stamp a write by it carries:
// an approval's kind and id, or the conversation's own session (native).
type flowRecord struct {
	via, ref string
	at       time.Time
	native   bool
}

// keepFlowRecord records rec for pair unless a record that names it better is
// there already: an approval before a native flow, then the earliest, then
// the smallest reference -- so a stamp names one record whichever lookup
// chunk found it.
func keepFlowRecord(flows map[FlowPair]flowRecord, pair FlowPair, rec flowRecord) {
	cur, ok := flows[pair]
	switch {
	case !ok:
	case cur.native != rec.native:
		if rec.native {
			return
		}
	case rec.at.After(cur.at), rec.at.Equal(cur.at) && rec.ref >= cur.ref:
		return
	}
	flows[pair] = rec
}

// stampVia is the stamp word (core.StampVia*) for an approval kind; "" for a
// kind no stamp names.
func stampVia(kind string) string {
	switch kind {
	case AccessKindGrant:
		return core.StampViaGrant
	case AccessKindMove:
		return core.StampViaMove
	}
	return ""
}

// clearanceGrant is a grant row as the access layer judges it, by the holder
// the row names (AccessGrant.Holder): a conversation's grant is the
// conversation's, never the session that asked for it, and it carries the
// access the owner approved.
func clearanceGrant(g AccessGrant) access.Grant {
	out := access.Grant{ID: g.ID, Project: g.Project, From: g.FromProject, Expires: g.ExpiresAt,
		Ended: g.RevokedAt != nil, Write: g.Access == GrantAccessWrite, Account: g.Account}
	switch h := g.Holder(); h.Kind() {
	case HolderProcess:
		out.Process = h.ProcessKey()
	case HolderConversation:
		out.Conversation = conversationKey(h.Conversation())
	case HolderSession:
		out.Session = h.SessionID()
	}
	return out
}
