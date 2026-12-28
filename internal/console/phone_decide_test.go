package console

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/warrants"
)

// The owner's decisions from a paired phone (phone_decide.go, phone_apply.go;
// plan:phone-app, step A7). Every test runs on a real store with the real
// services behind the console: the approval service under peer_auth with one
// project locked, read grants, device pairing with phones on, warrants, write
// screening and the gardener. The phones hold real P-256 keys in software.

// decideRig is that console, with two paired phones.
type decideRig struct {
	t       *testing.T
	ctx     context.Context // a request as the daemon hands the owner API one: the owner's view on TCP
	db      *sql.DB         // the store itself; the console reads through a handle that hides the locked project
	cs      *Service
	mgr     *files.Manager
	appr    *approval.Service
	pairing *devices.Service
	ws      *warrants.Service
	scr     *screening.Service
	policy  *access.Policy
	one     unlockPhoneDevice
	two     unlockPhoneDevice
	n       int
}

// decideNew builds the rig; mutate changes the approval service's config
// before it is built.
func decideNew(t *testing.T, mutate ...func(*approval.Config)) *decideRig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "seam.db")
	db, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(filepath.Join(dir, "data"), db, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	for _, slug := range []string{lockedSlug, openSlug, "example-co-app", "example-co-vault", wrtProject} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, store.SetProjectIsolation(ctx, db, lockedSlug, core.IsolationConfidential))

	accounts := map[string]access.Account{
		"owner":       {UID: 501, Name: "owner", Home: "/home/owner"},
		wrtDispatcher: {UID: 502, Name: wrtDispatcher, Home: "/home/d"},
		wrtExecAcct:   {UID: 503, Name: wrtExecAcct, Home: "/home/e"},
	}
	resolve := func(name string) (access.Account, error) {
		if a, ok := accounts[name]; ok {
			return a, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	}
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", ForceLocked: []string{lockedSlug},
		Restricted: config.BareRestricted(wrtDispatcher)}, resolve)
	require.NoError(t, err)
	wc := config.Warrants{
		Requesters: []config.WarrantRequester{{Account: wrtDispatcher, Catalogs: []string{wrtCatalog}}},
		Executors: []config.WarrantExecutor{{Account: wrtExecAcct, Name: wrtExecutor, Catalogs: []string{wrtCatalog},
			ClearedFor: []string{wrtProject}}},
		MaxBatch:            2,
		PendingPerRequester: config.DefaultWarrantPendingPerRequester,
		RequestsPerHour:     config.DefaultWarrantRequestsPerHour,
		DefaultTTL:          config.Duration(config.DefaultWarrantTTL),
		ExpiringLead:        config.Duration(config.DefaultWarrantExpiringLead),
	}
	policy, err = policy.WithExecutors(wc.Executors, resolve)
	require.NoError(t, err)

	views, err := store.OpenViews(path, policy.OwnerLocked())
	require.NoError(t, err)
	t.Cleanup(func() { _ = views.Close() })
	base, err := views.For(nil)
	require.NoError(t, err)
	rec := events.NewRecorder(db)
	v, err := passkey.New(passkey.Config{RPID: "localhost", Origins: []string{approverOrigin}})
	require.NoError(t, err)
	acfg := approval.Config{DB: db, Passkeys: v, Origins: []string{approverOrigin}, Events: rec, ForceLocked: []string{lockedSlug},
		BoardConversationLimits: store.BoardConversationLimits{MaxMessages: 200, MaxBytes: 262144, MaxTextBytes: 4096}}
	for _, m := range mutate {
		m(&acfg)
	}
	gcfg := approval.GrantsConfig{}
	decidePhonesOn(&acfg, &gcfg)
	appr := approval.New(acfg)
	gcfg.Approvals = appr
	approvals, err := approval.NewDeviceApprovals(appr)
	require.NoError(t, err)
	pairing := devices.New(devices.Config{DB: db, Events: rec, PeerAuth: true, Approver: approvals, LocalHost: "example-server",
		Server:      devices.ServerFacts{URL: "https://example-server:8081", TLS: true},
		RelayMapped: func(name string) bool { return name == "example-laptop" }, Phones: &devices.PhonesConfig{}})
	ws, err := warrants.New(warrants.Config{DB: db, Events: rec, Warrants: wc, ConsoleURL: approverOrigin})
	require.NoError(t, err)
	scr := screening.New(screening.Config{DB: db, Files: mgr, Events: rec})
	garden := gardener.New(db, mgr, nil, rec, gardener.FromConfig(config.Gardener{}), slog.Default())

	cs, err := New(Config{
		DB: base, WriteDB: db, Files: mgr, Events: rec.ReadingFrom(base), DataDir: filepath.Join(dir, "data"), APIKey: testKey,
		Level:    "advanced",
		Features: config.Features{Screening: true, RepoLocks: true, MessageBoard: true, Warrants: true, FamilyFences: true},
		PeerAuth: true, Approvals: appr, Views: views, ForceLocked: []string{lockedSlug},
		Grants: approval.NewGrants(gcfg), IsolationRequests: true,
		Warrants: ws, Screening: scr, Gardener: garden, Devices: pairing,
	})
	require.NoError(t, err)
	r := &decideRig{t: t, db: db, cs: cs, mgr: mgr, appr: appr, pairing: pairing, ws: ws, scr: scr, policy: policy}
	r.ctx = access.WithView(ctx, policy.OwnerView())
	_, err = ws.DeclareCatalog(r.as(wrtExecAcct), wrtCatalogDoc())
	require.NoError(t, err)
	r.one = unlockPhonePair(t, db, "phone-one")
	r.two = unlockPhonePair(t, db, "phone-two")
	return r
}

// decidePhonesOn turns the phones feature on in the approval service and the
// grants a rig builds, the one place that does. The approve core takes a
// phone's proof only in a session of that phone, which the owner API's edge
// marks and no test here can: the phone that decides stands in for the mark.
// TestOwnerAPI_AnAccessApprovalOverTheRealConsole goes through the real edge.
func decidePhonesOn(c *approval.Config, g *approval.GrantsConfig) {
	session := func(ctx context.Context) (string, bool) {
		d, ok := ctx.Value(phoneDeciderKey{}).(phoneDecider)
		return d.device, ok
	}
	c.Phones, c.PhoneSession = true, session
	g.Phones, g.PhoneSession = true, session
}

// as is a request context speaking for a restricted account, as the socket
// builds it.
func (r *decideRig) as(account string) context.Context {
	r.t.Helper()
	uids := map[string]uint32{wrtDispatcher: 502, wrtExecAcct: 503}
	v, ok := r.policy.PeerView(uids[account])
	require.True(r.t, ok, account)
	if account != wrtExecAcct {
		open, err := store.OpenProjectSlugs(context.Background(), r.db)
		require.NoError(r.t, err)
		v = v.WithOpenProjects(open)
	}
	return access.WithView(context.Background(), v)
}

// next is a number no other seed of this rig has.
func (r *decideRig) next() int { r.n++; return r.n }

// reach is the context phone p reads with now (WithPhone).
func (r *decideRig) reach(p unlockPhoneDevice) context.Context {
	r.t.Helper()
	ctx, _, err := r.cs.WithPhone(r.ctx, p.dev)
	require.NoError(r.t, err)
	return ctx
}

// item reads the waiting item id as phone one reads it.
func (r *decideRig) item(id string) needs.Item {
	r.t.Helper()
	items, err := r.cs.PhoneItems(r.reach(r.one))
	require.NoError(r.t, err)
	for _, it := range items {
		if it.ID == id {
			require.NotEmpty(r.t, it.Hash, "%s is sealed", id)
			return it
		}
	}
	r.t.Fatalf("%s does not wait for phone one", id)
	return needs.Item{}
}

// waiting is what waits for phone one: each item's id and hash.
func (r *decideRig) waiting() map[string]string {
	r.t.Helper()
	items, err := r.cs.PhoneItems(r.reach(r.one))
	require.NoError(r.t, err)
	out := map[string]string{}
	for _, it := range items {
		out[it.ID] = it.Hash
	}
	return out
}

// decideEvent is one row of the event log.
type decideEvent struct {
	Kind, Item, Project string
	Payload             map[string]any
}

// events reads the event log but for the refusals, which a refused decision
// may record.
func (r *decideRig) events() []decideEvent {
	r.t.Helper()
	rows, err := r.db.Query(`SELECT kind, item_id, project_slug, payload FROM events WHERE kind <> ? ORDER BY rowid`,
		string(devices.EventPhoneRefused))
	require.NoError(r.t, err)
	defer func() { _ = rows.Close() }()
	var out []decideEvent
	for rows.Next() {
		var e decideEvent
		var payload string
		require.NoError(r.t, rows.Scan(&e.Kind, &e.Item, &e.Project, &payload))
		require.NoError(r.t, json.Unmarshal([]byte(payload), &e.Payload))
		out = append(out, e)
	}
	require.NoError(r.t, rows.Err())
	return out
}

// decideState is what a decision may write, as a test compares it: what
// waits, and how many events there are.
type decideState struct {
	waiting map[string]string
	events  int
}

func (r *decideRig) state() decideState {
	return decideState{waiting: r.waiting(), events: len(r.events())}
}

// wroteNothing requires the store to be what it was at before.
func (r *decideRig) wroteNothing(before decideState, why string) {
	r.t.Helper()
	require.Equal(r.t, before.waiting, r.waiting(), "%s: what waits is what waited", why)
	require.Len(r.t, r.events(), before.events, "%s: no event was recorded", why)
}

// refusals counts the access.phone_refused events of reason.
func (r *decideRig) refusals(reason string) int {
	r.t.Helper()
	rows, err := r.db.Query(`SELECT payload FROM events WHERE kind = ?`, string(devices.EventPhoneRefused))
	require.NoError(r.t, err)
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		var payload string
		require.NoError(r.t, rows.Scan(&payload))
		var p map[string]any
		require.NoError(r.t, json.Unmarshal([]byte(payload), &p))
		if p["reason"] == reason {
			n++
		}
	}
	require.NoError(r.t, rows.Err())
	return n
}

// decideSign is the phone's signature over the decision ask on ticket tk,
// made as its keystore makes one: the message built from the ticket's own
// members and what the phone asked, ASN.1 ECDSA over SHA-256.
func decideSign(t *testing.T, key *ecdsa.PrivateKey, tk approval.PhoneTicket, ask approval.PhoneAsk) ([]byte, []byte) {
	t.Helper()
	msg, err := phonemsg.Decision{Bind: tk.Bind, Challenge: tk.Challenge, Credential: tk.Credential, Decision: ask.Decision,
		Device: tk.Device, Items: ask.Items, Params: ask.Params, Ticket: tk.Ticket}.Message()
	require.NoError(t, err)
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	require.NoError(t, err)
	return sig, msg
}

// begun is a decision phone p began and signed, not yet sent.
type decideBegun struct {
	ask     approval.PhoneAsk
	ticket  approval.PhoneTicket
	answer  approval.PhoneAnswer
	message []byte
}

// begin begins ask on phone p and signs the ticket.
func (r *decideRig) begin(p unlockPhoneDevice, ask approval.PhoneAsk) decideBegun {
	r.t.Helper()
	tk, err := r.cs.PhoneDecideBegin(r.reach(p), p.dev, ask)
	require.NoError(r.t, err)
	require.Equal(r.t, p.dev.DeviceID, tk.Device)
	require.Equal(r.t, p.cred.ID, tk.Credential)
	require.WithinDuration(r.t, time.Now().Add(approval.PhoneTicketTTL), tk.ExpiresAt, 5*time.Second)
	sig, msg := decideSign(r.t, p.key, tk, ask)
	return decideBegun{ask: ask, ticket: tk, message: msg,
		answer: approval.PhoneAnswer{PhoneAsk: ask, Ticket: tk.Ticket, Signature: sig}}
}

// finish sends answer as phone p.
func (r *decideRig) finish(p unlockPhoneDevice, answer approval.PhoneAnswer) (approval.PhoneDone, error) {
	return r.cs.PhoneDecide(r.reach(p), p.dev, answer)
}

// decideRow is one decision a phone signs, as the table test drives it.
type decideRow struct {
	kind, decision string
	// seed makes one more thing of the kind wait and returns its item's id.
	seed func(r *decideRig) string
	// params is what the owner chose or wrote, for the item as it stands.
	params func(r *decideRig, it needs.Item) phonemsg.Values
	// alter is another value for each param, in the param's form.
	alter func(r *decideRig, it needs.Item) phonemsg.Values
	// move changes what the item shows, so its hash; nil for a thing nothing
	// changes while it waits.
	move func(r *decideRig, it needs.Item)
	// event is the decision's own event, and own what it says of how it was
	// decided: decideFull (proof "phone", the credential and the device),
	// decideWord (the word "phone" as its proof or its by) or decideService
	// (what its service records for every owner's decision;
	// access.phone_decision names the phone beside it).
	event core.EventKind
	own   string
	// single says the kind has one item (a review): there is no other item
	// to aim a signed decision at.
	single bool
}

const (
	decideFull    = "full"
	decideWord    = "word"
	decideService = "service"
)

func decideThing(id string) string {
	_, thing, _ := strings.Cut(id, ":")
	return thing
}

func (r *decideRig) exec(query string, args ...any) {
	r.t.Helper()
	res, err := r.db.Exec(query, args...)
	require.NoError(r.t, err)
	n, err := res.RowsAffected()
	require.NoError(r.t, err)
	require.EqualValues(r.t, 1, n, query)
}

// The seeds.

func decideSeedAccess(r *decideRig) string {
	n := r.next()
	tok := access.ProcessToken{PID: int32(300 + n), Version: uint64(3000 + n), Boot: accessBoot}
	a, err := store.CreateAccessApproval(context.Background(), r.db, store.AccessRequest{
		Project: lockedSlug, Kind: store.AccessKindRequest, Lease: time.Hour, TTL: 15 * time.Minute,
		PeerUID: 501, PeerPID: tok.PID, ProcessKey: tok.Key(), Program: "/Users/owner/.local/share/claude/versions/2.1.319",
		SessionName: "cc/ledger-close", CWD: "/work/ledger", Repo: "ledger", Model: "example-model-7", Reason: "reconcile the ledger",
	}, time.Now())
	require.NoError(r.t, err)
	return needs.ItemID(needs.Access, a.ID)
}

func decideSeedHeld(r *decideRig) string {
	n := r.next()
	id := mustID(r.t)
	now := time.Now().UTC()
	name := fmt.Sprintf("held-rule-%d", n)
	mem := core.Memory{ID: id, Kind: core.KindConstraint, Name: name, Description: "a held rule", Project: openSlug,
		Body: "never deploy on a Friday", Created: now, Updated: now, ValidFrom: now}
	content, err := files.RenderMemory(mem)
	require.NoError(r.t, err)
	h, err := r.scr.Hold(context.Background(), store.HeldWrite{
		Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: id, Project: openSlug,
		Name: name, MemoryKind: core.KindConstraint, Reasons: []string{"outside-text"}, Content: content,
		Detail: map[string]string{"path": files.MemoryRelPath(openSlug, name)},
	})
	require.NoError(r.t, err)
	return needs.ItemID(needs.Held, h.ID)
}

func decideSeedLock(r *decideRig) string {
	n := r.next()
	aliases, err := store.RepoLockAliasesFor(store.CWDIdentity{Host: "example-laptop", RepoRoot: fmt.Sprintf("/work/app-%d", n),
		Origin: fmt.Sprintf("git@github.com:example/app-%d.git", n)}, "")
	require.NoError(r.t, err)
	out, err := store.DeclareRepoLock(context.Background(), r.db, store.RepoLockDeclaration{
		Name: fmt.Sprintf("main-%d", n), Aliases: aliases, Projects: []string{openSlug}, State: core.RepoLockRequested, RecordAliases: true,
	}, time.Now().UTC())
	require.NoError(r.t, err)
	return needs.ItemID(needs.Locks, out.Lock.ID)
}

func decideSeedGate(r *decideRig) string {
	id := ndTask(r.t, r.db, core.Task{ProjectSlug: openSlug, Title: fmt.Sprintf("Sign the vendor renewal %d", r.next()),
		Kind: core.TaskKindGate, Gate: core.TaskGate{Who: "owner", What: "sign the renewal", Decision: "renew for a year?"}})
	return needs.ItemID(needs.Gates, id)
}

func decideSeedProposed(r *decideRig) string {
	id := opTask(r.t, r.db, openSlug, fmt.Sprintf("a proposed step %d", r.next()), func(k *core.Task) {
		k.Approval = core.TaskApproval{State: core.TaskApprovalProposed}
		k.Body = "do the step"
	})
	return needs.ItemID(needs.Proposed, id)
}

func decideSeedWarrant(r *decideRig) string {
	id := mustID(r.t)
	now := time.Now().UTC()
	require.NoError(r.t, store.CreateSession(r.as(wrtDispatcher), r.db, core.Session{ID: id, Name: "sess/" + strings.ToLower(id[20:]),
		ProjectSlug: wrtProject, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	req := wrtCreateChange(fmt.Sprintf("change %d", r.next()))
	req.SessionID = id
	res, err := r.ws.Request(r.as(wrtDispatcher), req)
	require.NoError(r.t, err)
	return needs.ItemID(needs.Warrants, res.ID)
}

func decideSeedPlan(r *decideRig) string {
	n := ndCapture(r.t, r.mgr, openSlug, fmt.Sprintf("rate-limits-%d", r.next()), plans.StatusPresented)
	return needs.ItemID(needs.Plans, n.ID)
}

func decideSeedLapsed(r *decideRig) string {
	n := r.next()
	gone := ndSession(r.t, r.db, fmt.Sprintf("cc/gone-%d", n), openSlug, false)
	expired := time.Now().UTC().Add(-20 * time.Minute)
	id := ndTask(r.t, r.db, core.Task{ProjectSlug: openSlug, Title: fmt.Sprintf("Move the exporter %d", n), Status: core.TaskInProgress,
		ClaimedBy: gone, LeaseExpiresAt: &expired})
	return needs.ItemID(needs.Lapsed, id)
}

func decideSeedUnclaimed(r *decideRig) string {
	id := ndTask(r.t, r.db, core.Task{ProjectSlug: openSlug, Title: fmt.Sprintf("Tidy the routing table %d", r.next()),
		Status: core.TaskInProgress})
	return needs.ItemID(needs.Unclaimed, id)
}

func decideSeedConversation(r *decideRig) string {
	n := r.next()
	hub := ndSession(r.t, r.db, fmt.Sprintf("cc/hub-%d", n), "example-co-app", true)
	ndSession(r.t, r.db, fmt.Sprintf("cc/vault-%d", n), "example-co-vault", true)
	c, _, err := store.RequestBoardConversation(context.Background(), r.db, store.BoardConversationRequest{Project: "example-co-vault",
		Reason: "compare the rotation notes", Duration: approval.ForSession,
		Requester: store.BoardConversationParty{Session: hub, Home: "example-co-app"}, TTL: approval.RequestTTL}, time.Now().UTC())
	require.NoError(r.t, err)
	return needs.ItemID(needs.Conversation, c.ID)
}

// decideVault is the id of a live session working in the vault project, the
// n-th by name.
func decideVault(r *decideRig, n int) string {
	r.t.Helper()
	rows, err := r.db.Query(`SELECT id FROM sessions WHERE project_slug = 'example-co-vault' ORDER BY name`)
	require.NoError(r.t, err)
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		require.NoError(r.t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(r.t, rows.Err())
	require.Greater(r.t, len(ids), n)
	return ids[n]
}

func decideSeedDevice(r *decideRig) string {
	ctx := context.Background()
	code, err := r.pairing.MintCode(ctx, store.DeviceByConsole)
	require.NoError(r.t, err)
	secret, err := devices.NewSecret()
	require.NoError(r.t, err)
	waiting, err := r.pairing.Pair(ctx, devices.PairInput{Code: code.Code, Kind: devices.KindKey,
		Name: fmt.Sprintf("example-ci-%d", r.next()), Secret: secret})
	require.NoError(r.t, err)
	require.Equal(r.t, devices.StatusPending, waiting.Status)
	return needs.ItemID(needs.Device, waiting.Device.ID)
}

func decideSeedMishap(r *decideRig) string {
	ndMishap(r.t, r.db, openSlug, "shell-trap: a bare == died", time.Now().UTC().Add(-time.Duration(60-r.next())*time.Minute))
	return needs.ItemID(needs.Mishaps, "review")
}

func decideSeedProposal(r *decideRig) string {
	n := r.next()
	mem := writeMemory(r.t, r.mgr, core.KindReference, openSlug, fmt.Sprintf("old-note-%d", n), "went stale")
	_, err := store.CreateProposal(context.Background(), r.db, store.ProposalArchive, map[string]any{
		"key": "archive:" + mem.ID, "id": mem.ID, "name": mem.Name, "project": openSlug, "kind": "reference",
		"description": "went stale", "reason": "no activity in 90d",
	})
	require.NoError(r.t, err)
	return needs.ItemID(needs.Proposals, "review")
}

// decidePending are the ids of the pending gardener proposals, sorted.
func decidePending(r *decideRig) []string {
	r.t.Helper()
	ps, err := store.PendingProposals(context.Background(), r.db, "")
	require.NoError(r.t, err)
	var ids []string
	for _, p := range ps {
		ids = append(ids, p.ID)
	}
	slices.Sort(ids)
	return ids
}

// decideNewest is the time of the newest mishap report, as a phone names it.
func decideNewest(r *decideRig) time.Time {
	r.t.Helper()
	ms, err := store.ListMishaps(context.Background(), r.db, store.MishapFilter{Limit: 1})
	require.NoError(r.t, err)
	require.Len(r.t, ms, 1)
	return ms[0].At
}

func decideNone(*decideRig, needs.Item) phonemsg.Values { return phonemsg.Values{} }

func decideRetitle(table string) func(r *decideRig, it needs.Item) {
	return func(r *decideRig, it needs.Item) {
		r.exec(`UPDATE `+table+` SET title = title || ' (moved)' WHERE id = ?`, it.Thing)
	}
}

func decideEntries(pick int) func(r *decideRig, it needs.Item) phonemsg.Values {
	return func(r *decideRig, _ needs.Item) phonemsg.Values {
		ids := decidePending(r)
		require.Greater(r.t, len(ids), pick)
		return phonemsg.Values{needs.ParamEntries: []string{ids[pick]}}
	}
}

// decideRows is every decision a phone signs: one row for each row of
// needs.PhoneRows that says so (TestPhoneDecide_TheTableIsWhole).
var decideRows = []decideRow{
	{kind: needs.Access, decision: needs.Approve, seed: decideSeedAccess,
		params: func(r *decideRig, it needs.Item) phonemsg.Values {
			raw, err := r.cs.PhoneFacts(r.reach(r.one), it.Thing)
			require.NoError(r.t, err)
			var f struct {
				Access string `json:"access"`
			}
			require.NoError(r.t, json.Unmarshal(raw, &f))
			return phonemsg.Values{needs.ParamAccess: f.Access, needs.ParamDuration: approval.For1h}
		},
		alter: func(*decideRig, needs.Item) phonemsg.Values {
			return phonemsg.Values{needs.ParamAccess: "read-only", needs.ParamDuration: approval.For4h}
		},
		move: func(r *decideRig, it needs.Item) {
			r.exec(`UPDATE access_approvals SET reason = 'another reason' WHERE id = ?`, it.Thing)
		},
		event: core.EventAccessApproved, own: decideWord},
	{kind: needs.Access, decision: needs.Deny, seed: decideSeedAccess, params: decideNone,
		move: func(r *decideRig, it needs.Item) {
			r.exec(`UPDATE access_approvals SET reason = 'another reason' WHERE id = ?`, it.Thing)
		},
		event: core.EventAccessDenied, own: decideWord},
	{kind: needs.Held, decision: needs.Release, seed: decideSeedHeld, params: decideNone,
		move: func(r *decideRig, it needs.Item) {
			r.exec(`UPDATE held_writes SET name = name || '-moved' WHERE id = ?`, it.Thing)
		},
		event: core.EventMemoryReleased, own: decideService},
	{kind: needs.Held, decision: needs.Discard, seed: decideSeedHeld, params: decideNone,
		move: func(r *decideRig, it needs.Item) {
			r.exec(`UPDATE held_writes SET name = name || '-moved' WHERE id = ?`, it.Thing)
		},
		event: core.EventMemoryDiscarded, own: decideService},
	{kind: needs.Locks, decision: needs.Approve, seed: decideSeedLock, params: decideNone,
		move: func(r *decideRig, it needs.Item) {
			r.exec(`UPDATE repo_locks SET name = name || '-moved' WHERE id = ?`, it.Thing)
		},
		event: core.EventRepoLockChanged, own: decideFull},
	{kind: needs.Locks, decision: needs.Discard, seed: decideSeedLock, params: decideNone,
		move: func(r *decideRig, it needs.Item) {
			r.exec(`UPDATE repo_locks SET name = name || '-moved' WHERE id = ?`, it.Thing)
		},
		event: core.EventRepoLockChanged, own: decideFull},
	{kind: needs.Gates, decision: needs.Clear, seed: decideSeedGate,
		params: func(*decideRig, needs.Item) phonemsg.Values {
			return phonemsg.Values{needs.ParamNote: "renew it for a year"}
		},
		alter: func(*decideRig, needs.Item) phonemsg.Values {
			return phonemsg.Values{needs.ParamNote: "do not renew it"}
		},
		move: decideRetitle("tasks"), event: core.EventTaskTransition, own: decideFull},
	{kind: needs.Proposed, decision: needs.Approve, seed: decideSeedProposed, params: decideNone,
		move: decideRetitle("tasks"), event: core.EventTaskApproved, own: decideFull},
	{kind: needs.Warrants, decision: needs.Decline, seed: decideSeedWarrant, params: decideNone,
		event: core.EventWarrantDeclined, own: decideService},
	{kind: needs.Plans, decision: needs.Approve, seed: decideSeedPlan, params: decideNone,
		move: func(r *decideRig, it needs.Item) {
			n, _, ok, err := plans.CompositionIn(context.Background(), r.db, it.Project, it.Value("plan"))
			require.NoError(r.t, err)
			require.True(r.t, ok)
			full, err := r.mgr.Store().ReadNote(n.FilePath)
			require.NoError(r.t, err)
			full.Body += "\n\nand one more step"
			full.Updated = time.Now().UTC()
			_, err = r.mgr.WriteNote(context.Background(), full)
			require.NoError(r.t, err)
		},
		event: core.EventPlanApproved, own: decideFull},
	{kind: needs.Lapsed, decision: needs.Release, seed: decideSeedLapsed, params: decideNone,
		move: decideRetitle("tasks"), event: core.EventTaskTransition, own: decideFull},
	{kind: needs.Unclaimed, decision: needs.Release, seed: decideSeedUnclaimed, params: decideNone,
		move: decideRetitle("tasks"), event: core.EventTaskTransition, own: decideFull},
	{kind: needs.Conversation, decision: needs.Open, seed: decideSeedConversation,
		params: func(r *decideRig, _ needs.Item) phonemsg.Values {
			return phonemsg.Values{needs.ParamCounterpart: decideVault(r, 0), needs.ParamDuration: approval.For1h,
				needs.ParamRelease: approval.PhoneFlag(false)}
		},
		alter: func(r *decideRig, _ needs.Item) phonemsg.Values {
			return phonemsg.Values{needs.ParamCounterpart: decideVault(r, 1), needs.ParamDuration: approval.For2h,
				needs.ParamRelease: approval.PhoneFlag(true)}
		},
		move: func(r *decideRig, it needs.Item) {
			r.exec(`UPDATE board_conversations SET reason = 'another reason' WHERE id = ?`, it.Thing)
		},
		event: core.EventBoardConversationOpened, own: decideFull},
	{kind: needs.Conversation, decision: needs.Deny, seed: decideSeedConversation, params: decideNone,
		move: func(r *decideRig, it needs.Item) {
			r.exec(`UPDATE board_conversations SET reason = 'another reason' WHERE id = ?`, it.Thing)
		},
		event: core.EventBoardConversationClosed, own: decideService},
	{kind: needs.Device, decision: needs.Approve, seed: decideSeedDevice, params: decideNone,
		move: func(r *decideRig, it needs.Item) {
			r.exec(`UPDATE devices SET name = name || '-moved' WHERE id = ?`, it.Thing)
		},
		event: devices.EventPaired, own: decideFull},
	{kind: needs.Device, decision: needs.Deny, seed: decideSeedDevice, params: decideNone,
		move: func(r *decideRig, it needs.Item) {
			r.exec(`UPDATE devices SET name = name || '-moved' WHERE id = ?`, it.Thing)
		},
		event: devices.EventRevoked, own: decideWord},
	{kind: needs.Mishaps, decision: needs.MarkReviewed, seed: decideSeedMishap, single: true,
		params: func(r *decideRig, _ needs.Item) phonemsg.Values {
			return phonemsg.Values{needs.ParamThrough: approval.PhoneTime(decideNewest(r))}
		},
		alter: func(r *decideRig, _ needs.Item) phonemsg.Values {
			return phonemsg.Values{needs.ParamThrough: approval.PhoneTime(decideNewest(r).Add(-time.Hour))}
		},
		move:  func(r *decideRig, _ needs.Item) { decideSeedMishap(r) },
		event: store.EventMishapsReviewed, own: decideFull},
	{kind: needs.Proposals, decision: needs.Apply, seed: decideSeedProposal, single: true,
		params: decideEntries(0), alter: decideEntries(1),
		move:  func(r *decideRig, _ needs.Item) { decideSeedProposal(r) },
		event: core.EventGardenerAction, own: decideService},
	{kind: needs.Proposals, decision: needs.Dismiss, seed: decideSeedProposal, single: true,
		params: decideEntries(0), alter: decideEntries(1),
		move:  func(r *decideRig, _ needs.Item) { decideSeedProposal(r) },
		event: core.EventGardenerAction, own: decideService},
}

// ask is the decision of row on the item id, as phone one would ask it.
func (r *decideRig) ask(row decideRow, id string) approval.PhoneAsk {
	r.t.Helper()
	it := r.item(id)
	return approval.PhoneAsk{Items: []phonemsg.Item{{ID: it.ID, Hash: it.Hash}}, Decision: row.decision, Params: row.params(r, it)}
}

// The map of what applies a decision is exactly the rows a phone signs, in
// every tier, and the test table has each of them: a decision the allowlist
// gains is refused here until it has both.
func TestPhoneDecide_TheTableIsWhole(t *testing.T) {
	signs := map[string]bool{}
	for _, row := range needs.PhoneRows() {
		if row.Phone == needs.PhoneSigns {
			signs[row.Kind+" "+row.Decision] = true
		} else {
			require.Equal(t, needs.PhonePage, row.Phone)
			require.NotContains(t, phoneApply, row.Kind+" "+row.Decision, "a decision made on the console's page is applied by nothing here")
		}
	}
	require.Len(t, phoneApply, len(signs))
	for key := range phoneApply {
		require.True(t, signs[key], "%s is applied for a phone and no row says a phone signs it", key)
	}
	tested := map[string]bool{}
	for _, row := range decideRows {
		tested[row.kind+" "+row.decision] = true
	}
	require.Equal(t, signs, tested, "every decision a phone signs has its row in decideRows")

	// The table is the same in every tier: what a phone decides it signs,
	// whatever proof the desk takes. And the model offers no decision the
	// table does not rule on.
	tiers := []needs.Tier{{}, {PeerAuth: true}, {Advisory: true}, {AgentsBarred: true}, {PeerAuth: true, Advisory: true, AgentsBarred: true}}
	subs := map[string][]string{
		needs.Access: {"lock", store.AccessKindGrant, store.AccessKindMove},
		needs.Device: {store.DeviceRelayKind, store.DeviceKeyKind},
	}
	for _, kind := range needs.Kinds {
		named := subs[kind]
		if len(named) == 0 {
			named = []string{""}
		}
		for _, sub := range named {
			for _, tier := range tiers {
				for _, d := range needs.DecisionsFor(kind, sub, tier) {
					_, applied := phoneApply[kind+" "+d.Name]
					require.Equal(t, d.Phone == needs.PhoneSigns, applied, "%s %s (%q, %+v)", kind, d.Name, sub, tier)
				}
			}
		}
	}
	// A phone's own pairing is nobody's to sign, though its kind's are; nor is
	// a device or an access request whose own kind is not known.
	for _, unknown := range []struct{ kind, sub string }{{needs.Device, store.DevicePhoneKind}, {needs.Device, ""}, {needs.Device, "later"},
		{needs.Access, ""}, {needs.Access, "later"}} {
		for _, d := range needs.DecisionsFor(unknown.kind, unknown.sub, needs.Tier{PeerAuth: true}) {
			require.Equal(t, needs.PhonePage, d.Phone, "%s of kind %q: %s", unknown.kind, unknown.sub, d.Name)
		}
	}
	// A warrant's signature stays the page's.
	_, applied := phoneApply[needs.Warrants+" "+needs.Sign]
	require.False(t, applied)
}

// For every decision a phone signs: it applies, and both events exist.
func TestPhoneDecide_EachRowAppliesAndRecordsBothEvents(t *testing.T) {
	for _, row := range decideRows {
		t.Run(row.kind+" "+row.decision, func(t *testing.T) {
			r := decideNew(t)
			if row.single {
				row.seed(r) // a second entry, so the review names one of two
			}
			id := row.seed(r)
			b := r.begin(r.one, r.ask(row, id))
			before := len(r.events())
			done, err := r.finish(r.one, b.answer)
			require.NoError(t, err)
			require.Equal(t, row.kind, done.Kind)
			require.Equal(t, row.decision, done.Decision)
			require.Equal(t, []string{id}, done.Items)
			require.NotEmpty(t, done.Result)
			require.WithinDuration(t, time.Now(), done.At, time.Minute)

			// It was applied: the item no longer waits as it did.
			after := r.waiting()
			require.NotEqual(t, b.ask.Items[0].Hash, after[id], "%s was decided", id)
			if !row.single {
				require.NotContains(t, after, id)
			}

			var own, beside *decideEvent
			for _, e := range r.events()[before:] {
				switch core.EventKind(e.Kind) {
				case row.event:
					if own == nil {
						own = &e
					}
				case core.EventPhoneDecision:
					require.Nil(t, beside, "one access.phone_decision for one decision")
					beside = &e
				}
			}
			require.NotNil(t, own, "the decision's own event, %s", row.event)
			switch row.own {
			case decideFull:
				require.Equal(t, approval.ProofPhone, own.Payload["proof"])
				require.Equal(t, r.one.cred.ID, own.Payload["credential"])
				if by, said := own.Payload["by"]; said {
					// Whose decision: the owner's, as every surface that tells the
					// owner from an agent's session reads it.
					require.Contains(t, []any{"console", approval.ProofPhone}, by)
				}
			case decideWord:
				require.Contains(t, []any{own.Payload["proof"], own.Payload["by"]}, any(approval.ProofPhone))
			}
			require.NotNil(t, beside, "access.phone_decision beside it")
			require.Equal(t, r.one.dev.DeviceID, beside.Item)
			require.Equal(t, map[string]any{
				"name": "phone-one", "credential": r.one.cred.ID, "kind": row.kind, "decision": row.decision,
				"items":   []any{map[string]any{"id": id, "hash": b.ask.Items[0].Hash}},
				"message": phonemsg.Hash(b.message), "signature": phonemsg.Bytes(b.answer.Signature),
			}, beside.Payload, "ids, hashes and fixed words, and nothing else")

			// The same body again decides nothing.
			state := r.state()
			_, err = r.finish(r.one, b.answer)
			require.Error(t, err)
			require.True(t, errors.Is(err, approval.ErrPhoneGone) || errors.Is(err, approval.ErrPhoneTicket) ||
				errors.As(err, new(*approval.PhoneChangedError)), "a replay is refused: %v", err)
			r.wroteNothing(state, "the same body twice")
		})
	}
}

// For every decision a phone signs: whatever is changed after signing (the
// item, its hash, the decision, each parameter, the phone, the credential)
// is refused and writes nothing. The signed answer itself, sent unchanged
// after all of them, still applies: the refusals were the changes'.
func TestPhoneDecide_AChangeAfterSigningIsRefused(t *testing.T) {
	for _, row := range decideRows {
		t.Run(row.kind+" "+row.decision, func(t *testing.T) {
			r := decideNew(t)
			if row.single {
				row.seed(r)
			}
			id := row.seed(r)
			other := id
			if !row.single {
				other = row.seed(r)
			}
			b := r.begin(r.one, r.ask(row, id))
			state := r.state()
			refused := func(why string, answer approval.PhoneAnswer, by unlockPhoneDevice, want ...error) {
				t.Helper()
				_, err := r.finish(by, answer)
				require.Error(t, err, why)
				if len(want) > 0 {
					ok := false
					for _, w := range want {
						ok = ok || errors.Is(err, w)
					}
					require.True(t, ok, "%s: %v", why, err)
				}
				r.wroteNothing(state, why)
			}
			with := func(change func(*approval.PhoneAnswer)) approval.PhoneAnswer {
				a := b.answer
				a.Items = slices.Clone(a.Items)
				a.Params = phonemsg.Values{}
				for k, v := range b.answer.Params {
					a.Params[k] = v
				}
				change(&a)
				return a
			}

			// Another item of the kind, with its own true hash: every check of
			// the item passes, and the ticket is not for it.
			if !row.single {
				it := r.item(other)
				refused("another item", with(func(a *approval.PhoneAnswer) {
					a.Items[0] = phonemsg.Item{ID: it.ID, Hash: it.Hash}
				}), r.one, approval.ErrPhoneTicket)
			}
			refused("an item that does not wait", with(func(a *approval.PhoneAnswer) {
				a.Items[0].ID = row.kind + ":01NOSUCHTHING0000000000000"
			}), r.one, approval.ErrPhoneGone)

			// Another hash: the item is not what the phone says it showed.
			flipped := []byte(b.answer.Items[0].Hash)
			if flipped[len(flipped)-1] == '0' {
				flipped[len(flipped)-1] = '1'
			} else {
				flipped[len(flipped)-1] = '0'
			}
			_, err := r.finish(r.one, with(func(a *approval.PhoneAnswer) { a.Items[0].Hash = string(flipped) }))
			var changed *approval.PhoneChangedError
			require.ErrorAs(t, err, &changed)
			require.Equal(t, []string{id}, changed.Items)
			r.wroteNothing(state, "another hash")
			refused("no hash", with(func(a *approval.PhoneAnswer) { a.Items[0].Hash = "" }), r.one, approval.ErrPhoneParams)

			// Another decision: each other decision of the kind, and one that
			// is none.
			for _, d := range needs.DecisionsFor(row.kind, "", needs.Tier{PeerAuth: true}) {
				if d.Name != row.decision {
					refused("the decision "+d.Name, with(func(a *approval.PhoneAnswer) { a.Decision = d.Name }), r.one,
						approval.ErrPhoneTicket, approval.ErrPhoneParams, approval.ErrPhoneRow)
				}
			}
			refused("no such decision", with(func(a *approval.PhoneAnswer) { a.Decision = "settle" }), r.one, approval.ErrPhoneRow)

			// Each parameter: another value, a missing one, one too many.
			if row.alter != nil {
				for name, value := range row.alter(r, r.item(id)) {
					require.NotEqual(t, b.answer.Params[name], value, name)
					refused("the parameter "+name, with(func(a *approval.PhoneAnswer) { a.Params[name] = value }), r.one,
						approval.ErrPhoneTicket, approval.ErrPhoneParams)
					refused("without "+name, with(func(a *approval.PhoneAnswer) { delete(a.Params, name) }), r.one, approval.ErrPhoneParams)
				}
			}
			refused("a parameter the decision does not take", with(func(a *approval.PhoneAnswer) { a.Params["extra"] = "x" }), r.one,
				approval.ErrPhoneParams)

			// Another phone sends it: the ticket is the first phone's.
			refused("another phone", b.answer, r.two, approval.ErrPhoneTicket)

			// The phone's credential is another one: the ticket names the one
			// it was begun with.
			r.exec(`UPDATE approver_credentials SET id = ? WHERE id = ?`, "01REKEYED00000000000000000", r.one.cred.ID)
			refused("another credential", b.answer, r.one, approval.ErrPhoneTicket)
			r.exec(`UPDATE approver_credentials SET id = ? WHERE id = ?`, r.one.cred.ID, "01REKEYED00000000000000000")

			// None of it was a bad signature, so none of it counted.
			require.NoError(t, r.cs.phonePause.Check(r.one.dev.DeviceID))
			require.Zero(t, r.refusals(devices.RefusedSignature))

			// The control: the answer as it was signed still applies.
			_, err = r.finish(r.one, b.answer)
			require.NoError(t, err, "the unchanged answer applies after every refusal")
		})
	}
}

// For every decision a phone signs: an item that moved between the begin and
// the signature's arrival answers PhoneChangedError before the proof is
// looked at, and writes nothing; a ticket past its deadline, and one this
// process did not issue, are refused.
func TestPhoneDecide_AMovedItemAndADeadTicketAreRefused(t *testing.T) {
	for _, row := range decideRows {
		t.Run(row.kind+" "+row.decision, func(t *testing.T) {
			r := decideNew(t)
			if row.single {
				row.seed(r)
			}
			id := row.seed(r)

			// Past its deadline.
			clock := time.Now()
			tickets, err := approval.NewPhoneTickets(func() time.Time { return clock })
			require.NoError(t, err)
			r.cs.phoneTickets = tickets
			b := r.begin(r.one, r.ask(row, id))
			state := r.state()
			clock = clock.Add(approval.PhoneTicketTTL)
			_, err = r.finish(r.one, b.answer)
			require.ErrorIs(t, err, approval.ErrPhoneTicket, "a ticket at its deadline")
			r.wroteNothing(state, "an expired ticket")

			// Of another process: a daemon that restarted holds another secret.
			clock = time.Now()
			b = r.begin(r.one, r.ask(row, id))
			restarted, err := approval.NewPhoneTickets(nil)
			require.NoError(t, err)
			r.cs.phoneTickets = restarted
			_, err = r.finish(r.one, b.answer)
			require.ErrorIs(t, err, approval.ErrPhoneTicket, "a ticket from before a restart")
			r.wroteNothing(state, "another process's ticket")
			require.Zero(t, r.refusals(devices.RefusedSignature), "a dead ticket is no bad signature")
			require.Positive(t, r.refusals(devices.RefusedTicket))

			if row.move == nil {
				return
			}
			// Moved after it was signed.
			b = r.begin(r.one, r.ask(row, id))
			row.move(r, r.item(id))
			state = r.state()
			require.NotEqual(t, b.ask.Items[0].Hash, state.waiting[id], "the move moved the hash")
			_, err = r.finish(r.one, b.answer)
			var changed *approval.PhoneChangedError
			require.ErrorAs(t, err, &changed)
			require.Equal(t, []string{id}, changed.Items)
			r.wroteNothing(state, "a moved item")
			require.Positive(t, r.refusals(phoneRefusedChanged))

			// And a begin with the old hash gets no ticket either.
			_, err = r.cs.PhoneDecideBegin(r.reach(r.one), r.one.dev, b.ask)
			require.ErrorAs(t, err, &changed)
			r.wroteNothing(state, "a begin on a moved item")
		})
	}
}

// Two finishes of one ticket race: the decision is applied once, and one
// access.phone_decision is recorded.
func TestPhoneDecide_TwoFinishesOfOneTicketApplyOnce(t *testing.T) {
	for _, row := range decideRows {
		t.Run(row.kind+" "+row.decision, func(t *testing.T) {
			r := decideNew(t)
			if row.single {
				row.seed(r)
			}
			id := row.seed(r)
			b := r.begin(r.one, r.ask(row, id))
			before := len(r.events())
			const racers = 6
			var wg sync.WaitGroup
			errs := make([]error, racers)
			start := make(chan struct{})
			for i := range racers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					_, errs[i] = r.cs.PhoneDecide(r.reach(r.one), r.one.dev, b.answer)
				}()
			}
			close(start)
			wg.Wait()
			won := 0
			for _, err := range errs {
				if err == nil {
					won++
				}
			}
			require.Equal(t, 1, won, "exactly one finish applies: %v", errs)
			decisions, own := 0, 0
			for _, e := range r.events()[before:] {
				switch core.EventKind(e.Kind) {
				case core.EventPhoneDecision:
					decisions++
				case row.event:
					own++
				}
			}
			require.Equal(t, 1, decisions)
			require.Equal(t, 1, own, "the decision's own event, once")
		})
	}
}

// What a phone approved is said to be the phone's, by its name, wherever the
// console says who approved: its key is no passkey "since removed".
func TestPhoneDecide_TheConsoleNamesThePhoneThatApproved(t *testing.T) {
	r := decideNew(t)
	i := slices.IndexFunc(decideRows, func(row decideRow) bool { return row.kind == needs.Access && row.decision == needs.Approve })
	require.GreaterOrEqual(t, i, 0)
	b := r.begin(r.one, r.ask(decideRows[i], decideRows[i].seed(r)))
	_, err := r.finish(r.one, b.answer)
	require.NoError(t, err)

	creds, err := r.cs.approverCreds(r.ctx)
	require.NoError(t, err)
	leases, _, err := r.cs.accessGrants(r.ctx, creds)
	require.NoError(t, err)
	require.Len(t, leases, 1)
	require.Equal(t, "with the phone phone-one", axHowApproved(leases[0].decidedBy, creds))

	who, err := r.cs.convDecider(r.ctx, store.ConversationRecord{Grants: []store.AccessGrant{{DecidedBy: leases[0].decidedBy}}})
	require.NoError(t, err)
	require.Equal(t, "phone phone-one", who(leases[0].decidedBy))
}

// The phone's list is Home's: the same items in the same order, what ends by
// itself and then what has waited longest first within Waiting and Loose ends,
// the reviews last.
func TestPhoneItems_AreInHomesOrder(t *testing.T) {
	r := decideNew(t)
	// Seeded against the kinds' own order (needs.Kinds), each at its own
	// second: an order by kind and an order by age differ.
	for _, seed := range []func(*decideRig) string{decideSeedMishap, decideSeedPlan, decideSeedLapsed, decideSeedGate,
		decideSeedLock, decideSeedHeld} {
		seed(r)
	}
	ctx := r.reach(r.one)
	items, err := r.cs.PhoneItems(ctx)
	require.NoError(t, err)
	var phone, kinds []string
	for _, it := range items {
		if homeKinds[it.Kind].Lane != "" {
			phone = append(phone, it.ID)
		}
		kinds = append(kinds, it.Kind)
	}
	var home []string
	for _, row := range homeRows(r.cs.needsModel(ctx, time.Now().UTC(), false).Items) {
		home = append(home, row.ID)
	}
	require.Len(t, home, 5)
	require.Equal(t, home, phone)
	require.Equal(t, needs.Mishaps, kinds[len(kinds)-1], "the reviews are Housekeeping, after both lanes")
}
