package phonemsg_test

// The world the vectors are taken from: one database with something of every
// kind waiting on the owner, filed through the store as the daemon files it,
// then given fixed ids and challenges. The items and the facts are read from
// it by the code the daemon reads them with, so a vector is never a hand's
// idea of an item.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

const (
	pvOps     = "example-ops"     // open
	pvFinance = "example-finance" // confidential, locked
	pvLegal   = "example-legal"   // confidential, locked
	pvVault   = "example-vault"   // sealed
	pvAgent   = "_example_agent"  // a restricted account
	pvClaude  = "/opt/claude/versions/2.1.319"
)

// pvNow is the clock of every vector.
var pvNow = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

func pvAt(minutes int) time.Time { return pvNow.Add(-time.Duration(minutes) * time.Minute) }

// pvID is a fixed id with an id's shape.
func pvID(n int) string { return fmt.Sprintf("01MA%022d", n) }

// The ids that more than one place names. The rest are pvWorld's.
var (
	pvSession     = pvID(1) // the asking session, in example-ops
	pvCounterpart = pvID(2) // a session that works in example-finance
	pvTainted     = pvID(3) // one that read text from outside
	pvPhone       = pvID(4) // the phone's device id
	pvCredential  = pvID(5) // its approver credential
	pvUnlock      = pvID(6) // an unlock that waits
)

// pvBytes is 32 fixed bytes: the SHA-256 of a label.
func pvBytes(label string) []byte {
	sum := sha256.Sum256([]byte("seamless phone vectors: " + label))
	return sum[:]
}

func pvHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// pvAwkward is text a hand-written encoder or a lenient parser gets wrong:
// both escapes, controls with a short form and without, characters some
// encoders escape and RFC 8785 does not, two- to four-byte characters, a
// character that turns the reading direction round, and one accent written
// both ways. It is spelled out, so no invisible character is in this file.
func pvAwkward() string {
	r := func(codes ...rune) string { return string(codes) }
	return `quote " backslash \ slash / <b>&` + "\t\n" + r(0x01, 0x1f, 0x7f) + " " + r(0xe9) + " e" + r(0x301) + " " + r(0x20ac) +
		" " + r(0x1f600) + " " + r(0x2028) + r(0x202e) + "edispu" + r(0x202c) + "."
}

type pvWorld struct {
	t   *testing.T
	db  *sql.DB
	svc *approval.Service
	// names is each case's name by the item's id; order is the names as made.
	names map[string]string
	// things is each thing's id by its case's name.
	things map[string]string
	// proposals is the ids of the waiting proposals, sorted.
	proposals []string
	// newest is the newest mishap report's time.
	newest time.Time
}

func (w *pvWorld) exec(query string, args ...any) {
	w.t.Helper()
	_, err := w.db.ExecContext(w.t.Context(), query, args...)
	require.NoError(w.t, err, query)
}

// name gives the thing of kind a case's name.
func (w *pvWorld) name(kind, thing, name string) {
	w.names[needs.ItemID(kind, thing)] = name
	require.NotContains(w.t, w.things, name)
	w.things[name] = thing
}

func newPVWorld(t *testing.T) *pvWorld {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	w := &pvWorld{t: t, db: db, names: map[string]string{}, things: map[string]string{}}
	ctx := t.Context()
	for slug, level := range map[string]core.Isolation{pvOps: "", pvFinance: core.IsolationConfidential,
		pvLegal: core.IsolationConfidential, pvVault: core.IsolationSealed} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		if level != "" {
			require.NoError(t, store.SetProjectIsolation(ctx, db, slug, level))
		}
	}
	for id, s := range map[string]core.Session{pvSession: {Name: "cc/1a2b", ProjectSlug: pvOps}, pvCounterpart: {Name: "cc/3c4d", ProjectSlug: pvFinance},
		pvTainted: {Name: "cc/5e6f", ProjectSlug: pvLegal}} {
		s.ID, s.Status, s.CreatedAt, s.UpdatedAt = id, core.SessionActive, pvAt(60), pvAt(1)
		require.NoError(t, store.CreateSession(ctx, db, s))
	}
	_, err = store.SetSessionTaint(ctx, db, pvTainted, "outside-text", "test", pvAt(20))
	require.NoError(t, err)

	w.access()
	w.tasks()
	w.writes()
	w.queues()
	w.svc = approval.New(approval.Config{DB: db, Host: "example-server", LeaseCap: 8 * time.Hour, ForceLocked: []string{pvFinance, pvLegal},
		BoardConversationLimits: store.BoardConversationLimits{MaxMessages: 40, MaxBytes: 64 << 10, MaxTextBytes: 4 << 10},
		Now:                     func() time.Time { return pvNow }})
	return w
}

// access files a request of every kind. Each asks from a process of its own,
// but for the first two, so a request says the same agent asks elsewhere too.
func (w *pvWorld) access() {
	ctx, t := w.t.Context(), w.t
	process := func(pid int32) string {
		return access.ProcessToken{PID: pid, Version: uint64(pid) * 10, Boot: "6c2f1a3e-0b7d-4c55-9a51-3d8f00a1b2c3"}.Key()
	}
	file := func(n int, name string, a store.AccessApproval, err error) {
		require.NoError(t, err, name)
		w.exec(`UPDATE access_approvals SET id = ?, challenge = ? WHERE id = ?`, pvID(n), pvBytes("request "+name), a.ID)
		w.name(needs.Access, pvID(n), name)
	}
	lock := store.AccessRequest{Kind: store.AccessKindRequest, Lease: 8 * time.Hour, TTL: approval.RequestTTL, PeerUID: 501, PeerPID: 4242,
		ProcessKey: process(4242), Program: pvClaude, SessionID: pvSession, SessionName: "cc/1a2b", CWD: "/work/ops", Repo: "ops", Model: "example-model"}

	first := lock
	first.Project, first.Reason = pvFinance, "I need the invoices to reconcile the March ledger."
	a, err := store.CreateAccessApproval(ctx, w.db, first, pvAt(5))
	file(101, "access-lock", a, err)

	second := lock
	second.Project, second.Kind = pvLegal, store.AccessKindRefresh
	a, err = store.CreateAccessApproval(ctx, w.db, second, pvAt(4))
	file(102, "access-refresh", a, err)

	// Nobody's session, a program that is no agent the server knows, and
	// words that are hard to write twice the same way.
	odd := store.AccessRequest{Project: pvFinance, Kind: store.AccessKindRequest, Lease: time.Hour, TTL: approval.RequestTTL, PeerUID: 501,
		PeerPID: 4343, ProcessKey: process(4343), Program: "/usr/local/bin/example-tool", Reason: pvAwkward()}
	a, err = store.CreateAccessApproval(ctx, w.db, odd, pvAt(3))
	file(103, "access-lock-awkward-text", a, err)

	grant := store.GrantRequest{Lease: 8 * time.Hour, TTL: approval.RequestTTL, PeerUID: 501, Program: pvClaude, Model: "example-model"}
	carry := func(home string, holds, writeTo []string) store.Carry {
		c, err := store.CarryOf(home, holds, writeTo)
		require.NoError(t, err)
		return c
	}
	choice := grant
	choice.Project, choice.From, choice.PeerPID, choice.ProcessKey = pvFinance, pvLegal, 4444, process(4444)
	choice.SessionID, choice.SessionName, choice.CWD, choice.Repo = pvTainted, "cc/5e6f", "/work/legal", "legal"
	choice.Access, choice.Reason = store.GrantAccessWrite, "Copy the contract numbers into the ledger."
	choice.Carry = carry(pvLegal, []string{pvFinance, pvLegal}, []string{pvFinance, pvLegal})
	a, err = store.CreateGrantRequest(ctx, w.db, choice, pvAt(3))
	file(104, "access-grant", a, err)

	plain := grant
	plain.Project, plain.From, plain.PeerPID, plain.ProcessKey = pvLegal, pvOps, 4545, process(4545)
	plain.SessionID, plain.SessionName, plain.Reason = pvSession, "cc/1a2b", "Read the retention rules."
	a, err = store.CreateGrantRequest(ctx, w.db, plain, pvAt(2))
	file(105, "access-grant-read-only", a, err)

	a, err = store.MoveRequestCreate(ctx, w.db, store.MoveRequest{Project: pvVault, Lease: 8 * time.Hour, TTL: approval.RequestTTL, PeerUID: 501,
		PeerPID: 4646, ProcessKey: process(4646), Program: pvClaude, SessionID: pvSession, SessionName: "cc/1a2b", Model: "example-model",
		Reason: "Work on the key ceremony from here on.", Carry: carry("", []string{pvLegal, pvVault}, []string{pvVault})}, pvAt(2))
	file(106, "access-move", a, err)

	tab := grant
	tab.Project, tab.From, tab.PeerUID, tab.PeerPID, tab.ProcessKey = pvLegal, pvOps, 502, 4747, process(4747)
	tab.SessionID, tab.SessionName, tab.CWD, tab.Repo = pvSession, "cc/1a2b", "/work/ops", "ops"
	tab.Access, tab.Account, tab.Reason = store.GrantAccessWrite, pvAgent, "File the audit's open points."
	tab.Carry = carry(pvOps, []string{pvLegal}, []string{pvLegal})
	a, err = store.CreateGrantRequest(ctx, w.db, tab, pvAt(1))
	file(107, "access-tab", a, err)
}

func (w *pvWorld) tasks() {
	n := 200
	task := func(kind, name string, minutes int, k core.Task) string {
		w.t.Helper()
		n++
		k.ID, k.CreatedAt, k.UpdatedAt = pvID(n), pvAt(minutes), pvAt(minutes)
		if k.ProjectSlug == "" {
			k.ProjectSlug = pvOps
		}
		if k.Status == "" {
			k.Status = core.TaskOpen
		}
		if k.CreatedBy == "" {
			k.CreatedBy = "cc/1a2b"
		}
		require.NoError(w.t, store.CreateTask(w.t.Context(), w.db, k))
		if name != "" {
			w.name(kind, k.ID, name)
		}
		return k.ID
	}
	gate := func(what, decision string) core.TaskGate {
		return core.TaskGate{Who: ownerneeds.Owner, What: what, Decision: decision}
	}
	lapsed, live := pvAt(6), pvNow.Add(10*time.Minute)

	many := task(needs.Gates, "gate", 120, core.Task{Title: "Storage maintenance window", Kind: core.TaskKindGate, PlanSlug: "storage",
		Gate: gate("approve the storage maintenance window", "Saturday night or Sunday morning?")})
	for _, title := range []string{"Resize the volume", "Move the archive", "Verify the archive", "Drop the old volume", "Update the runbook",
		"Tell the team"} {
		task("", "", 110, core.Task{Title: title, PlanSlug: "storage", DependsOn: []string{many}})
	}
	task(needs.Gates, "gate-on-a-held-step", 60, core.Task{Title: "Rotate the backup key", Status: core.TaskInProgress, ClaimedBy: pvSession,
		LeaseExpiresAt: &live, Gate: gate("say which key", "")})
	long := strings.Repeat("Keep 30 days of logs, then drop the rest. ", 20) + "\nThe last line is past what the item shows."
	task(needs.Proposed, "step-approval", 15, core.Task{Title: "Add a retention policy", Body: "Keep 30 days.", PlanSlug: "storage",
		Account: "_example_dispatch", CreatedBy: "cx/9f", Approval: core.TaskApproval{State: core.TaskApprovalProposed}})
	task(needs.Proposed, "step-approval-long-body", 14, core.Task{Title: "Apply the retention policy", Body: long, PlanSlug: "storage",
		DependsOn: []string{pvID(n)}, Account: "_example_dispatch", CreatedBy: "cx/9f", Approval: core.TaskApproval{State: core.TaskApprovalProposed}})
	task(needs.Lapsed, "claim-lapsed", 300, core.Task{Title: "Tune the index", Status: core.TaskInProgress, ClaimedBy: pvSession,
		LeaseExpiresAt: &lapsed, PlanSlug: "storage"})
	task(needs.Unclaimed, "claim-unclaimed", 400, core.Task{Title: "Write the runbook", Status: core.TaskInProgress})
}

func (w *pvWorld) writes() {
	ctx, t := w.t.Context(), w.t
	hold := func(n int, name string, h store.HeldWrite) {
		h.ID, h.Op, h.Tool, h.ItemKind, h.Project, h.SessionID = pvID(n), store.HeldOpWrite, "memory_write", core.ItemKindMemory, pvOps, pvSession
		h.ItemID = pvID(n + 50)
		require.NoError(t, store.InsertHeldWrite(ctx, w.db, h))
		w.name(needs.Held, h.ID, name)
	}
	hold(301, "held-write", store.HeldWrite{CreatedAt: pvAt(30), Name: "deploy-freeze", MemoryKind: core.KindConstraint,
		Reasons: []string{string(screening.ReasonRestrictedAccount)}, BaseHash: pvHex([]byte("before")), Content: "Never deploy on a Friday.",
		Detail: map[string]string{screening.DetailAccount: pvAgent, "path": "memory/example-ops/deploy-freeze.md"}})
	hold(302, "held-write-hidden-character", store.HeldWrite{CreatedAt: pvAt(29), Name: "release-window", MemoryKind: core.KindConvention,
		Reasons: []string{"outside-text"}, Content: "Release on\nTuesday" + string(rune(0x200b)) + " only. " + strings.Repeat("Ask first. ", 80)})

	w.exec(`INSERT INTO notes_index (id, title, slug, project, description, file_path, tags, content_hash, created_at, updated_at)
		VALUES (?, 'Plan rate-limits', 'cc-plan-rate-limits', ?, 'Limit each key to 60 requests a minute.',
		'notes/example-ops/cc-plan-rate-limits.md', ?, ?, ?, ?)`, pvID(311), pvOps,
		`["`+plans.TagPlan+`","`+plans.SlugTag("rate-limits")+`","plan-status:`+plans.StatusPresented+`"]`, pvHex([]byte("the note's file")),
		core.FormatTime(pvAt(200)), core.FormatTime(pvAt(50)))
	w.name(needs.Plans, pvID(311), "plan")

	const warrant = `{"action":"create_change","id":"example"}`
	require.NoError(t, store.InsertWarrant(ctx, w.db, store.Warrant{ID: pvID(321), Hash: pvHex([]byte(warrant)), Canonical: []byte(warrant),
		Kind: "action", Catalog: "example-deploy", Action: "deploy", Executor: "example-deploy", CatalogHash: "c0",
		Tier: store.WarrantTierSigned, State: store.WarrantRequested, Project: pvOps, RequesterAccount: pvAgent, RequesterSession: pvSession,
		Mission: "ship the fix", CreatedAt: pvAt(9), ExpiresAt: pvNow.Add(51 * time.Minute)},
		store.WarrantActor{Kind: store.WarrantByRequester, ID: pvAgent}))
	w.name(needs.Warrants, pvID(321), "warrant")

	rec := events.NewRecorder(w.db)
	require.NoError(t, func() error { _, err := store.MarkMishapsReviewed(ctx, w.db, pvAt(1440)); return err }())
	for _, minutes := range []int{1500, 90, 30} {
		w.newest = pvAt(minutes).Add(123456789 * time.Nanosecond)
		_, err := rec.Record(ctx, core.Event{Kind: core.EventAgentMishap, SessionID: pvSession, ProjectSlug: pvOps, TS: w.newest,
			Payload: map[string]any{"text": "shell-trap: a report"}})
		require.NoError(t, err)
	}
	w.name(needs.Mishaps, "review", "mishaps")

	for i, p := range []struct {
		kind    string
		payload map[string]any
	}{
		{store.ProposalMerge, map[string]any{"key": "merge:a:b", "keep": map[string]any{"id": pvID(351), "name": "deploy-freeze"},
			"drop": map[string]any{"id": pvID(352), "name": "deploy-freeze-old"}, "similarity": 0.93, "outside_text": true}},
		{store.ProposalArchive, map[string]any{"key": "archive:c", "id": pvID(353), "name": "old-host", "reason": pvAwkward(), "days_idle": 120}},
		{store.ProposalStaleTask, map[string]any{"key": "stale:d", "task": pvID(354), "title": "Try the new cache", "commits": []string{}, "by": nil}},
	} {
		made, err := store.CreateProposal(ctx, w.db, p.kind, p.payload)
		require.NoError(t, err)
		w.exec(`UPDATE gardener_proposals SET id = ?, created_at = ? WHERE id = ?`, pvID(331+i), core.FormatTime(pvAt(700-i)), made.ID)
		w.proposals = append(w.proposals, pvID(331+i))
	}
	w.name(needs.Proposals, "review", "proposals")
}

func (w *pvWorld) queues() {
	ctx, t := w.t.Context(), w.t
	lock := func(n int, name string, got store.RepoLockDeclared, err error) {
		require.NoError(t, err, name)
		w.exec(`UPDATE repo_locks SET id = ? WHERE id = ?`, pvID(n), got.Lock.ID)
		w.exec(`UPDATE repo_lock_aliases SET lock_id = ? WHERE lock_id = ?`, pvID(n), got.Lock.ID)
		w.exec(`UPDATE repo_lock_projects SET lock_id = ? WHERE lock_id = ?`, pvID(n), got.Lock.ID)
		w.name(needs.Locks, pvID(n), name)
	}
	repo, err := store.DeclareRepoLock(ctx, w.db, store.RepoLockDeclaration{Name: "main", Projects: []string{pvOps, pvFinance},
		Aliases: []core.RepoLockAlias{{Kind: core.RepoLockAliasOrigin, Alias: "git.example.com/example/app"}},
		State:   core.RepoLockRequested, CreatedBy: pvSession, Account: pvAgent}, pvAt(45))
	lock(401, "lock-declaration", repo, err)
	host, err := store.DeclareHostLock(ctx, w.db, store.HostLockDeclaration{Name: "gate", Host: "example-server", Slots: 3, Projects: []string{pvOps},
		State: core.RepoLockRequested, CreatedBy: pvSession, Account: pvAgent}, pvAt(44))
	lock(402, "lock-declaration-host", host, err)

	talk := func(n int, name string, in store.BoardConversationRequest) {
		in.TTL, in.Requester, in.RequesterProcess = 10*time.Minute, store.BoardConversationParty{Session: pvSession, Home: pvOps}, "process-"+name
		c, _, err := store.RequestBoardConversation(ctx, w.db, in, pvAt(1))
		require.NoError(t, err, name)
		w.exec(`UPDATE board_conversations SET id = ?, challenge = ? WHERE id = ?`, pvID(n), pvBytes("request "+name), c.ID)
		w.name(needs.Conversation, pvID(n), name)
	}
	talk(411, "conversation", store.BoardConversationRequest{Project: pvFinance, Reason: "Ask finance which ledger is final.", Duration: "2h",
		Suggested: pvCounterpart})
	talk(412, "conversation-converse", store.BoardConversationRequest{Project: pvLegal, Reason: "Settle the wording together.", Duration: "1h",
		Reach: store.BoardConversationReachConverse})

	pair := func(n int, name, kind string, key []byte, pending bool) {
		code, _, err := store.MintPairingCode(ctx, w.db, store.DeviceByConsole, pvAt(3))
		require.NoError(t, err)
		d := store.NewDevice{Kind: kind, Name: "example-" + name, SecretHash: pvHex([]byte("secret " + name)), Pending: pending}
		if kind == store.DeviceRelayKind {
			d.PublicKey, d.KeyHash, d.Fingerprint, d.OwnerUID = key, pvHex(key), store.ApproverKeyFingerprint(key), 501
		} else {
			d.Fingerprint = store.ApproverKeyFingerprint(pvBytes("secret " + name))
		}
		made, err := store.PairDevice(ctx, w.db, code, d, pvAt(2))
		require.NoError(t, err, name)
		w.exec(`UPDATE devices SET id = ? WHERE id = ?`, pvID(n), made.ID)
		w.name(needs.Device, pvID(n), name)
	}
	pair(421, "relay", store.DeviceRelayKind, pvPublicKey(t, pvTransportKey(t)), true)
	pair(422, "key-device", store.DeviceKeyKind, nil, true)
	pair(423, "relay-in-place", store.DeviceRelayKind, pvBytes("stands for a public key"), false)
}

// reader reads the items as the daemon does on tier.
func (w *pvWorld) reader(tier needs.Tier) needs.Reader {
	return needs.Reader{DB: w.db, Now: pvNow, Tier: tier, Failed: func(what string, err error) { w.t.Errorf("%s: %v", what, err) }}
}

func pvSources() needs.Sources {
	return needs.Sources{Sources: ownerneeds.Sources{Access: true, Held: true, Locks: true, Proposed: true, Warrants: true, Conversations: true,
		Devices: true, InPlace: store.Device.CodeOnlyRelay}, Mishaps: true, Gardener: true}
}

// facts is the canonical facts of the request thing.
func (w *pvWorld) facts(thing string) []byte {
	w.t.Helper()
	f, err := w.svc.Facts(w.t.Context(), thing)
	require.NoError(w.t, err)
	b, err := approval.CanonicalFacts(f)
	require.NoError(w.t, err)
	return b
}
