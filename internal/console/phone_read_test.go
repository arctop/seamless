package console

// The owner API over the real console (phone_read.go, phone_read_item.go;
// plan:phone-app, step A8): a real edge, a real session, the real reach and a
// real unlock signed by the phone's own key. internal/ownerapi's own tests
// run against a fake of this package; these are the ones that say the two
// fit.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/notify"
	"github.com/arctop/seamless/internal/ownerapi"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// apiServer is the owner API as the daemon serves it: the edge with the
// phones feature on, the handler behind it, and the locked console as its
// backend.
type apiServer struct {
	t *testing.T
	// lc is the locked console behind it, nil for a server over another
	// console (apiServe).
	lc  *lockedConsole
	db  *sql.DB
	srv *httptest.Server
	api *ownerapi.Handler
}

// apiPhone is a paired phone with an open session and both its keys.
type apiPhone struct {
	id       string
	approver *ecdsa.PrivateKey
	token    string
}

func newAPIServer(t *testing.T, feats ...config.Features) *apiServer {
	t.Helper()
	lc := unlockPhoneConsole(t, feats...)
	// Under peer_auth every TCP request carries the owner's view, outside
	// the edge (cmd/seamlessd's ownerHandler).
	s := apiServe(t, lc.db, lc.rec, lc.cs, func(ctx context.Context) context.Context {
		return access.WithView(ctx, lc.policy.OwnerView())
	})
	s.lc = lc
	return s
}

// apiServe serves the owner API over the console cs, as the daemon does: the
// edge with the phones feature on, the handler behind it, one watch of the
// wake signals. view, when set, is what the daemon puts on every TCP request
// outside the edge.
func apiServe(t *testing.T, db *sql.DB, rec *events.Recorder, cs *Service, view func(context.Context) context.Context) *apiServer {
	t.Helper()
	quiet := slog.New(slog.DiscardHandler)
	ctx, stop := context.WithCancel(context.Background())
	watch := notify.New(ctx, notify.Config{DB: db, Events: rec, Sources: cs.PhoneSources, Logger: quiet})
	edge := devices.New(devices.Config{DB: db, Events: rec, Phones: &devices.PhonesConfig{}, Logger: quiet})
	api, err := ownerapi.New(ownerapi.Config{Backend: cs, Watch: watch, Paired: edge.PhonePaired, Logger: quiet})
	require.NoError(t, err)
	mux := http.NewServeMux()
	api.Register(mux)
	routes := edge.Edge(mux)
	s := &apiServer{t: t, db: db, api: api}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if view != nil {
			r = r.WithContext(view(r.Context()))
		}
		routes.ServeHTTP(w, r)
	}))
	s.srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert}
	s.srv.StartTLS()
	edge.ServeLeaf(s.srv.Certificate().Raw)
	t.Cleanup(func() {
		s.srv.Close()
		stop()
		watch.Wait()
	})
	return s
}

// send makes one request, as p when p is not nil.
func (s *apiServer) send(p *apiPhone, method, path, body string) (int, []byte) {
	s.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, s.srv.URL+ownerapi.Prefix+"/"+path, rd)
	require.NoError(s.t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if p != nil {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	resp, err := s.srv.Client().Do(req)
	require.NoError(s.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(s.t, err)
	return resp.StatusCode, raw
}

// get reads an answer as p into out, and returns its bytes.
func (s *apiServer) get(p *apiPhone, path string, out any) string {
	s.t.Helper()
	status, raw := s.send(p, http.MethodGet, path, "")
	require.Equal(s.t, 200, status, "%s: %s", path, raw)
	if out != nil {
		require.NoError(s.t, json.Unmarshal(raw, out), string(raw))
	}
	return string(raw)
}

// refused requires that the request is refused with the word.
func (s *apiServer) refused(p *apiPhone, method, path string, status int, reason string) string {
	s.t.Helper()
	got, raw := s.send(p, method, path, "")
	var problem ownerapi.Problem
	require.NoError(s.t, json.Unmarshal(raw, &problem), string(raw))
	require.Equal(s.t, reason, problem.Reason, "%s: %s", path, raw)
	require.Equal(s.t, status, got, "%s: %s", path, raw)
	return string(raw)
}

func apiB64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// pair pairs a phone as the terminal step does and opens its session through
// the edge.
func (s *apiServer) pair(name string) *apiPhone {
	s.t.Helper()
	ctx := context.Background()
	gen := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(s.t, err)
		return k
	}
	transport, approver := gen(), gen()
	transportSPKI, err := x509.MarshalPKIXPublicKey(&transport.PublicKey)
	require.NoError(s.t, err)
	approverSPKI, err := x509.MarshalPKIXPublicKey(&approver.PublicKey)
	require.NoError(s.t, err)
	transportPoint, err := transport.PublicKey.Bytes()
	require.NoError(s.t, err)
	approverPoint, err := approver.PublicKey.Bytes()
	require.NoError(s.t, err)
	now := time.Now()
	waiting, code, err := store.BeginPhonePairing(ctx, s.db, store.NewPhone{Name: name, TransportKey: transportSPKI,
		TransportPoint: transportPoint, ApproverKey: approverPoint, ApproverSPKI: approverSPKI, From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}, now)
	require.NoError(s.t, err)
	active, _, err := store.ActivatePhone(ctx, s.db, code, waiting, now)
	require.NoError(s.t, err)
	p := &apiPhone{id: active.ID, approver: approver}

	status, raw := s.send(nil, http.MethodPost, "session/begin", `{"device":"`+p.id+`"}`)
	require.Equal(s.t, 200, status, string(raw))
	var begun struct{ Ticket, Challenge string }
	require.NoError(s.t, json.Unmarshal(raw, &begun))
	challenge, err := base64.RawURLEncoding.DecodeString(begun.Challenge)
	require.NoError(s.t, err)
	leaf := phonemsg.Leaf(s.srv.Certificate().Raw)
	msg, err := phonemsg.Session{Challenge: challenge, Device: p.id, Leaf: leaf, Ticket: begun.Ticket}.Message()
	require.NoError(s.t, err)
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, transport, digest[:])
	require.NoError(s.t, err)
	open, err := json.Marshal(map[string]string{"device": p.id, "ticket": begun.Ticket, "leaf": leaf, "sig": apiB64(sig)})
	require.NoError(s.t, err)
	status, raw = s.send(nil, http.MethodPost, "session", string(open))
	require.Equal(s.t, 200, status, string(raw))
	var opened struct{ Token string }
	require.NoError(s.t, json.Unmarshal(raw, &opened))
	p.token = opened.Token
	return p
}

// unlock opens the locked project for p through the API: begin, the phone's
// own signature over the unlock message, finish.
func (s *apiServer) unlock(p *apiPhone) ownerapi.Unlock {
	s.t.Helper()
	status, raw := s.send(p, http.MethodPost, "unlock/"+lockedSlug+"/begin", "")
	require.Equal(s.t, 200, status, string(raw))
	var tk ownerapi.UnlockTicket
	require.NoError(s.t, json.Unmarshal(raw, &tk))
	challenge, err := base64.RawURLEncoding.DecodeString(string(tk.Challenge))
	require.NoError(s.t, err)
	sig := unlockPhoneSign(s.t, p.approver, approval.PhoneUnlockTicket{Unlock: tk.Unlock, Project: tk.Project, Challenge: challenge,
		Credential: tk.Credential, Device: tk.Device})
	body, err := json.Marshal(map[string]string{"unlock": tk.Unlock, "signature": apiB64(sig)})
	require.NoError(s.t, err)
	status, raw = s.send(p, http.MethodPost, "unlock/"+lockedSlug, string(body))
	require.Equal(s.t, 200, status, string(raw))
	var u ownerapi.Unlock
	require.NoError(s.t, json.Unmarshal(raw, &u))
	return u
}

func apiIDs(n ownerapi.Needs) []string {
	out := []string{}
	for _, it := range n.Items {
		out = append(out, it.ID)
	}
	return out
}

// apiSealed is every item's sealed bytes of a list, decoded and joined: what
// a phone would draw.
func apiSealed(t *testing.T, n ownerapi.Needs) string {
	t.Helper()
	var b bytes.Buffer
	for _, it := range n.Items {
		raw, err := base64.RawURLEncoding.DecodeString(string(it.Sealed))
		require.NoError(t, err)
		sum := sha256.Sum256(raw)
		var parsed struct{ ID string }
		require.NoError(t, json.Unmarshal(raw, &parsed))
		require.Equal(t, it.ID, parsed.ID)
		require.NotZero(t, sum)
		b.Write(raw)
	}
	return b.String()
}

// The section's test, on the real console: what is in a locked project is
// absent without an unlock, present with the phone's own, absent after its
// end, and absent all along for another phone and for a browser. The count
// and the order are the desk's, from the same call.
func TestOwnerAPI_ALockedProjectOverTheRealReach(t *testing.T) {
	s := newAPIServer(t)
	lc := s.lc
	lockedGate := opTask(t, lc.db, lockedSlug, "sign "+lockedSecret, func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign " + lockedSecret, Decision: lockedSecret + "?"}
	})
	openGate := opTask(t, lc.db, openSlug, "sign the open one", func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign", Decision: "now or later?"}
	})
	openTask := opTask(t, lc.db, openSlug, "rotate the staging key", nil)
	one, two := s.pair("phone-one"), s.pair("phone-two")

	// desk is the console's own list for a browser, unlocked or not.
	desk := func(unlock string) niList {
		t.Helper()
		rr := lc.do(lc.browser(http.MethodGet, needsPath+"?format=json", unlock, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var l niList
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &l))
		return l
	}
	deskIDs := func(l niList) []string {
		out := []string{}
		for _, it := range l.Items {
			out = append(out, it.ID)
		}
		return out
	}
	closed := func(p *apiPhone) {
		t.Helper()
		var n ownerapi.Needs
		raw := s.get(p, "needs", &n)
		require.Contains(t, apiIDs(n), needs.ItemID(needs.Gates, openGate))
		require.NotContains(t, apiIDs(n), needs.ItemID(needs.Gates, lockedGate))
		require.NotContains(t, raw, lockedGate)
		require.NotContains(t, apiSealed(t, n), lockedSecret)
		require.Equal(t, []string{lockedSlug}, n.Locked, "the locked project is named, and nothing of it")
		require.Empty(t, n.Unlocked)
		want := desk("")
		require.Equal(t, deskIDs(want), apiIDs(n), "the desk's list, in the desk's order")
		require.Equal(t, want.Count, n.Count, "the desk's count")
		require.NotNil(t, n.Wake, "the real watch answers")

		s.refused(p, http.MethodGet, "item?id=gates%3A"+lockedGate, 404, "gone")
		s.refused(p, http.MethodGet, "task?id="+lockedGate, 404, "not_found")
		s.refused(p, http.MethodGet, "task?id="+lc.taskID, 404, "not_found")
		for _, path := range []string{"tasks?project=" + lockedSlug, "plans?project=" + lockedSlug, "plan?project=" + lockedSlug + "&plan=" + lc.plan} {
			raw := s.refused(p, http.MethodGet, path, 403, "locked")
			require.NotContains(t, raw, lockedSecret)
		}
		for _, path := range []string{"tasks", "plans", "plans?lens=shipped&window=all", "unlocks", "task?id=" + openTask, "item?id=gates%3A" + openGate} {
			raw := s.get(p, path, nil)
			require.NotContains(t, raw, lockedSecret, path)
			require.NotContains(t, raw, lockedGate, path)
			require.NotContains(t, raw, lc.taskID, path)
		}
	}
	closed(one)
	closed(two)

	u := s.unlock(one)
	require.Equal(t, lockedSlug, u.Project)
	var open ownerapi.Needs
	s.get(one, "needs", &open)
	require.Contains(t, apiIDs(open), needs.ItemID(needs.Gates, lockedGate))
	require.Contains(t, apiSealed(t, open), lockedSecret, "the phone now reads the project's own words")
	require.Empty(t, open.Locked)
	require.Equal(t, []string{lockedSlug}, open.Unlocked)
	var item ownerapi.Item
	s.get(one, "item?id=gates%3A"+lockedGate, &item)
	require.Equal(t, []string{lockedSlug}, item.Unlocked)
	var task ownerapi.Task
	s.get(one, "task?id="+lc.taskID, &task)
	require.Equal(t, lockedSlug, task.Project)
	require.Contains(t, task.Title, lockedSecret)
	var tasks ownerapi.Tasks
	require.Contains(t, s.get(one, "tasks?project="+lockedSlug, &tasks), lc.taskID)
	var plan ownerapi.Plan
	s.get(one, "plan?project="+lockedSlug+"&plan="+lc.plan, &plan)
	require.Equal(t, lc.plan, plan.Plan.Plan)
	var unlocks ownerapi.Unlocks
	s.get(one, "unlocks", &unlocks)
	require.Len(t, unlocks.Unlocks, 1)
	require.Equal(t, u, unlocks.Unlocks[0])

	// It is this phone's alone: not the other phone's, not a browser's.
	closed(two)
	require.NotContains(t, deskIDs(desk("")), needs.ItemID(needs.Gates, lockedGate))
	// And no lease: nothing an agent reads opened.
	var leases int
	require.NoError(t, lc.db.QueryRow(`SELECT COUNT(*) FROM access_leases`).Scan(&leases))
	require.Zero(t, leases)

	status, raw := s.send(one, http.MethodPost, "unlock/"+lockedSlug+"/end", "")
	require.Equal(t, 200, status, string(raw))
	closed(one)
}

// What Work says beside a task and a plan: the gate's question, whether the
// claim is live, the item of the needs list that waits for the owner, and the
// project of a task that is elsewhere. Each is what the phone's own list and
// reads say: of a locked project it has not opened none of them says a word,
// and with an unlock they say it all.
func TestOwnerAPI_WhatWorkSaysOfWhatWaits(t *testing.T) {
	s := newAPIServer(t, config.Features{FamilyFences: true})
	lc := s.lc
	now := time.Now().UTC()
	inPlan := func(k *core.Task) { k.PlanSlug = "cutover" }
	gateOn := func(who, words string) func(*core.Task) {
		return func(k *core.Task) {
			k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: who, What: "sign " + words, Decision: words + "?"}
		}
	}
	proposed := func(k *core.Task) { k.Approval = core.TaskApproval{State: core.TaskApprovalProposed} }
	claimed := func(lease time.Duration) func(*core.Task) {
		return func(k *core.Task) {
			until := now.Add(lease)
			k.Status, k.ClaimedBy, k.LeaseExpiresAt = core.TaskInProgress, opSession(t, lc.db, openSlug, "cc/"+k.ID), &until
		}
	}
	all := func(muts ...func(*core.Task)) func(*core.Task) {
		return func(k *core.Task) {
			for _, m := range muts {
				m(k)
			}
		}
	}
	needing := func(ids ...string) func(*core.Task) { return func(k *core.Task) { k.DependsOn = ids } }

	lockedGate := opTask(t, lc.db, lockedSlug, "sign "+lockedSecret, gateOn("owner", lockedSecret))
	lockedLapsed := opTask(t, lc.db, lockedSlug, "count "+lockedSecret, all(claimed(-time.Minute), func(k *core.Task) { k.PlanSlug = lc.plan }))
	lockedNote := ndCapture(t, lc.mgr, lockedSlug, "ledger-"+strings.ToLower(lockedSecret), plans.StatusPresented)
	gate := opTask(t, lc.db, openSlug, "pick the day", all(inPlan, gateOn("owner", "Friday or Monday")))
	other := opTask(t, lc.db, openSlug, "wait for legal", all(inPlan, gateOn("legal", "which clause")))
	held := opTask(t, lc.db, openSlug, "cut over", all(inPlan, needing(gate, lockedGate)))
	live := opTask(t, lc.db, openSlug, "copy the data", all(inPlan, claimed(time.Hour)))
	lapsed := opTask(t, lc.db, openSlug, "warm the cache", all(inPlan, claimed(-time.Minute)))
	loose := opTask(t, lc.db, openSlug, "tell the team", all(inPlan, func(k *core.Task) { k.Status = core.TaskInProgress }))
	asked := opTask(t, lc.db, openSlug, "drop the old one", all(inPlan, proposed))
	both := opTask(t, lc.db, openSlug, "a proposal with a gate", all(inPlan, proposed, func(k *core.Task) {
		k.Gate = core.TaskGate{Who: "owner", What: "say so", Decision: "at all?"}
	}))
	beside := opTask(t, lc.db, openSlug, "read the docs", nil)
	site := opTask(t, lc.db, "example-site", "write the docs", nil)
	everywhere := opTask(t, lc.db, "", "name the style", nil)
	off := opTask(t, lc.db, openSlug, "publish the page", needing(beside, site, everywhere, lockedGate))
	capture := ndCapture(t, lc.mgr, openSlug, "rate-limits", plans.StatusPresented)
	one := s.pair("phone-one")

	// The needs list is what every item member is held to.
	listed := func() map[string]string {
		t.Helper()
		var n ownerapi.Needs
		s.get(one, "needs?limit=200", &n)
		out := map[string]string{}
		for _, id := range apiIDs(n) {
			_, thing, _ := strings.Cut(id, ":")
			require.True(t, out[thing] == "" || thing == "review", "%s and %s", out[thing], id)
			out[thing] = id
		}
		return out
	}
	// silent requires that an answer holds nothing of the locked project but
	// its name.
	silent := func(raw, path string) {
		t.Helper()
		for _, word := range []string{lockedSecret, strings.ToLower(lockedSecret), lockedGate, lockedLapsed, lockedNote.ID, lc.taskID, lc.noteID} {
			require.NotContains(t, raw, word, path)
		}
	}
	work := func(open bool) {
		t.Helper()
		items := listed()
		var plan ownerapi.Plan
		raw := s.get(one, "plan?project="+openSlug+"&plan=cutover", &plan)
		steps := map[string]ownerapi.Step{}
		for _, col := range plan.Columns {
			for _, st := range col.Steps {
				steps[st.ID] = st
				require.Equal(t, items[st.ID], st.Item, st.Title)
			}
		}
		require.Len(t, steps, 8)
		require.Equal(t, needs.ItemID(needs.Gates, gate), steps[gate].Item)
		require.Empty(t, steps[other].Item, "it waits on somebody else")
		require.Empty(t, steps[held].Item, "it waits on the gate, whose own step names the item")
		require.Empty(t, steps[live].Item)
		require.Equal(t, needs.ItemID(needs.Lapsed, lapsed), steps[lapsed].Item)
		require.Equal(t, needs.ItemID(needs.Unclaimed, loose), steps[loose].Item)
		require.Equal(t, needs.ItemID(needs.Proposed, asked), steps[asked].Item)
		require.Equal(t, needs.ItemID(needs.Proposed, both), steps[both].Item, "its approval comes before its gate")
		yes, no := true, false
		require.Equal(t, &yes, steps[live].ClaimLive)
		require.Equal(t, &no, steps[lapsed].ClaimLive, "said, not left out: an app must tell it from a server that does not say")
		require.NotNil(t, steps[lapsed].Holder, "the holder of the lapsed claim is still named")
		require.Nil(t, steps[loose].ClaimLive, "nobody holds it")
		waits := []ownerapi.Wait{{Who: "owner", What: "sign Friday or Monday", Decision: "Friday or Monday?"}}
		require.Equal(t, waits, steps[gate].Waits)
		require.Equal(t, []ownerapi.Wait{{Who: "legal", What: "sign which clause", Decision: "which clause?"}}, steps[other].Waits)
		for _, b := range steps[held].BlockedBy {
			if b.ID == gate {
				require.Equal(t, openSlug, b.Project)
			}
		}
		if open {
			waits = append(waits, ownerapi.Wait{Who: "owner", What: "sign " + lockedSecret, Decision: lockedSecret + "?"})
			require.Empty(t, steps[held].LockedBlockers)
		} else {
			silent(raw, "plan")
			require.Equal(t, []string{lockedSlug}, steps[held].LockedBlockers, "that something is there, by the project's name")
		}
		require.ElementsMatch(t, waits, steps[held].Waits)

		var board ownerapi.Plans
		raw = s.get(one, "plans", &board)
		rows := map[string]ownerapi.PlanRow{}
		for _, r := range board.Plans {
			rows[r.Plan] = r
		}
		require.True(t, rows["rate-limits"].CanApprove)
		require.Equal(t, needs.ItemID(needs.Plans, capture.ID), rows["rate-limits"].Item)
		require.Equal(t, items[capture.ID], rows["rate-limits"].Item)
		require.Empty(t, rows["cutover"].Item, "its steps wait, and it does not")

		var tasks ownerapi.Tasks
		rawTasks := s.get(one, "tasks?limit=200", &tasks)
		byID := map[string]ownerapi.TaskRow{}
		for _, r := range tasks.Tasks {
			byID[r.ID] = r
			require.Equal(t, items[r.ID], r.Item, r.Title)
		}
		require.Equal(t, needs.ItemID(needs.Gates, gate), byID[gate].Item)
		require.Equal(t, needs.ItemID(needs.Proposed, asked), byID[asked].Item)
		from := func(refs []ownerapi.TaskRef) map[string]string {
			out := map[string]string{}
			for _, r := range refs {
				out[r.ID] = r.Project
			}
			return out
		}
		want := map[string]string{beside: "", site: "example-site", everywhere: "global"}
		if open {
			want[lockedGate] = lockedSlug
		}
		require.Equal(t, want, from(byID[off].BlockedBy), "a project only where it is another one")

		var task ownerapi.Task
		rawTask := s.get(one, "task?id="+off, &task)
		require.Equal(t, want, from(task.DependsOn))
		require.Empty(t, task.Item)
		rawBack := s.get(one, "task?id="+site, &task)
		require.Equal(t, map[string]string{off: openSlug}, from(task.Blocks))
		for id, item := range map[string]string{gate: needs.Gates, asked: needs.Proposed, lapsed: needs.Lapsed} {
			var t1 ownerapi.Task
			s.get(one, "task?id="+id, &t1)
			require.Equal(t, needs.ItemID(item, id), t1.Item)
		}
		if open {
			require.Equal(t, needs.ItemID(needs.Gates, lockedGate), byID[lockedGate].Item)
			require.Equal(t, needs.ItemID(needs.Lapsed, lockedLapsed), byID[lockedLapsed].Item)
			return
		}
		for path, answer := range map[string]string{"plans": raw, "tasks": rawTasks, "task": rawTask, "task, the other way": rawBack} {
			silent(answer, path)
		}
	}
	work(false)
	s.unlock(one)
	work(true)
	status, raw := s.send(one, http.MethodPost, "unlock/"+lockedSlug+"/end", "")
	require.Equal(t, 200, status, string(raw))
	work(false)
}

// What the Diary says of a day beside its threads: the tasks that closed on
// it, the short sessions, and which sessions are shared, have no token record
// or lead with their agent time. A locked project's are in none of them.
func TestOwnerAPI_WhatTheDiarySaysOfADay(t *testing.T) {
	s := newAPIServer(t, config.Features{Diary: true})
	lc := s.lc
	ctx := context.Background()
	noon := dyMidnight(time.Now()).AddDate(0, 0, -1).Add(12 * time.Hour)
	day := noon.Format("2006-01-02")
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := lc.db.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	session := func(project, name, findings string, minutes int) string {
		t.Helper()
		id := mustID(t)
		require.NoError(t, store.CreateSession(ctx, lc.db, core.Session{ID: id, Name: name, ProjectSlug: project, Status: core.SessionCompleted,
			Findings: findings, CreatedAt: noon.UTC(), UpdatedAt: noon.Add(time.Hour).UTC()}))
		for left, at := minutes, noon; left > 0; left, at = left-core.UsageMinutes, at.Add(core.UsageBucketWidth) {
			exec(`INSERT INTO session_usage (session_id, bucket, model, thread, input_tokens, cached_input_tokens, cache_creation_tokens,
				output_tokens, messages, minute_mask) VALUES (?, ?, 'example-model', 'main', 10, 0, 0, 5000, 1, ?)`,
				id, core.FormatTime(core.UsageBucketStart(at.UTC())), 1<<min(left, core.UsageMinutes)-1)
			exec(`UPDATE sessions SET input_tokens = input_tokens + 10, output_tokens = output_tokens + 5000, total_tokens = total_tokens + 5010
				WHERE id = ?`, id)
		}
		return id
	}
	closes := func(session, project, plan, title string, at time.Time) string {
		t.Helper()
		id := opTask(t, lc.db, project, title, func(k *core.Task) {
			k.PlanSlug, k.Status, k.CreatedAt, k.UpdatedAt = plan, core.TaskDone, noon.AddDate(0, 0, -1).UTC(), at.UTC()
			when := at.UTC()
			k.ClosedAt = &when
		})
		_, err := lc.rec.Record(ctx, core.Event{Kind: core.EventTaskTransition, TS: at.UTC(), SessionID: session, ProjectSlug: project, ItemID: id,
			Payload: map[string]any{"from": "open", "to": "done"}})
		require.NoError(t, err)
		return id
	}
	builder := session(openSlug, "cc/builder", "Built both halves", 30)
	first := closes(builder, openSlug, "cutover", "copy the data", noon.Add(10*time.Minute))
	third := closes(builder, openSlug, "tidy", "sweep the logs", noon.Add(30*time.Minute))
	silent := session(openSlug, "cc/silent", "Reported nothing", 0)
	second := closes(silent, openSlug, "tidy", "sweep the cache", noon.Add(20*time.Minute))
	asked := session(openSlug, "cc/asked", "", 1)
	lockedLong := session(lockedSlug, "cc/"+lockedSecret, "Closed "+lockedSecret, 40)
	lockedDone := closes(lockedLong, lockedSlug, lc.plan, "close "+lockedSecret, noon.Add(15*time.Minute))
	lockedAsked := session(lockedSlug, "cc/short-"+lockedSecret, "", 1)
	one := s.pair("phone-one")

	read := func() (ownerapi.Diary, string) {
		t.Helper()
		var d ownerapi.Diary
		raw := s.get(one, "diary?day="+day, &d)
		require.Equal(t, d.Facts["tasks_closed"], len(d.TasksClosed), "the count's own tasks")
		require.Equal(t, d.Short.Sessions, len(d.ShortSessions))
		require.Equal(t, d.Facts["short_sessions"], len(d.ShortSessions))
		_, offset := dyMidnight(noon).Zone()
		require.Equal(t, offset, d.UTCOffset, "the daemon's zone")
		return d, raw
	}
	closed := func(d ownerapi.Diary) []string {
		var out []string
		for _, m := range d.TasksClosed {
			out = append(out, m.Task.ID)
		}
		return out
	}
	short := func(d ownerapi.Diary) []string {
		var out []string
		for _, m := range d.ShortSessions {
			out = append(out, m.Session.ID)
		}
		return out
	}
	shut := func() {
		t.Helper()
		d, raw := read()
		require.Equal(t, []string{first, second, third}, closed(d), "in the order they closed, over the threads")
		require.Equal(t, []string{asked}, short(d))
		require.Equal(t, ownerapi.Day(day), d.First, "the open project's first day, and no word of an older one")
		require.True(t, d.ShortSessions[0].BusyFromAgent)
		require.Positive(t, d.ShortSessions[0].Use.Tokens)
		require.False(t, d.ShortSessions[0].Unreported)
		for _, word := range []string{lockedSecret, lockedLong, lockedDone, lockedAsked, lc.plan} {
			require.NotContains(t, raw, word)
		}
		threads := map[string]ownerapi.DiaryThread{}
		for _, th := range append(d.Spotlight, d.Also...) {
			threads[th.Plan] = th
		}
		tidy, cutover := threads["tidy"], threads["cutover"]
		require.Equal(t, []int{1, 1}, []int{tidy.Shared, tidy.Unreported})
		require.Equal(t, []int{1, 0}, []int{cutover.Shared, cutover.Unreported})
		marks := map[string][3]bool{}
		for _, m := range tidy.Sessions {
			marks[m.Session.ID] = [3]bool{m.Shared, m.Unreported, m.BusyFromAgent}
		}
		require.Equal(t, map[string][3]bool{builder: {true, false, true}, silent: {false, true, false}}, marks)
	}
	// The locked project's work began long before everything else, and moves
	// the day going back ends at only for the phone that opened it.
	old := session(lockedSlug, "cc/first-"+lockedSecret, "", 0)
	exec(`UPDATE sessions SET created_at = ?, updated_at = ?, id = '00000000000000000000000001' WHERE id = ?`,
		core.FormatTime(noon.AddDate(-1, 0, 0).UTC()), core.FormatTime(noon.AddDate(-1, 0, 0).UTC()), old)
	_, err := lc.rec.Record(ctx, core.Event{Kind: core.EventTaskTransition, TS: noon.AddDate(-1, 0, 1).UTC(), ProjectSlug: lockedSlug,
		ItemID: lockedDone, Payload: map[string]any{"to": "open", "created": true}})
	require.NoError(t, err)
	shut()
	s.unlock(one)
	d, _ := read()
	require.Equal(t, ownerapi.Day(noon.AddDate(-1, 0, 0).Format("2006-01-02")), d.First)
	require.Equal(t, []string{first, lockedDone, second, third}, closed(d))
	require.ElementsMatch(t, []string{asked, lockedAsked}, short(d))
	status, raw := s.send(one, http.MethodPost, "unlock/"+lockedSlug+"/end", "")
	require.Equal(t, 200, status, string(raw))
	shut()
}

// A waiting phone's pairing is no item, for a phone or for anyone: only the
// terminal step on the server pairs a phone, so nothing offers a decision on
// it. A waiting computer's pairing is one, and what it offers is the
// reader's own row for that device.
func TestPhoneRead_AWaitingPhoneIsNoItem(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	v, err := passkey.New(passkey.Config{RPID: "localhost", Origins: []string{approverOrigin}})
	require.NoError(t, err)
	rec := events.NewRecorder(db)
	appr := approval.New(approval.Config{DB: db, Passkeys: v, Origins: []string{approverOrigin}, Events: rec})
	approvals, err := approval.NewDeviceApprovals(appr)
	require.NoError(t, err)
	pairing := devices.New(devices.Config{DB: db, Events: rec, PeerAuth: true, Approver: approvals, LocalHost: "example-server",
		Server:      devices.ServerFacts{URL: "https://example-server:8081", TLS: true},
		RelayMapped: func(name string) bool { return name == "example-laptop" }, Phones: &devices.PhonesConfig{}})
	svc, err := New(Config{DB: db, Events: rec, APIKey: testKey, Approvals: appr, Devices: pairing})
	require.NoError(t, err)

	laptop := ipCodeOnly(t, db, "example-laptop")
	one := unlockPhonePair(t, db, "phone-one")
	waiting := apiWaitingPhone(t, db, "phone-two")

	ctx, _, err := svc.WithPhone(context.Background(), one.dev)
	require.NoError(t, err)
	items, err := svc.PhoneItems(ctx)
	require.NoError(t, err)
	var kinds []string
	for _, it := range items {
		kinds = append(kinds, it.Kind)
		require.NotEqual(t, waiting.ID, it.Thing, "a waiting phone is no item")
		require.NotEqual(t, one.dev.DeviceID, it.Thing)
		sealed, err := it.Sealed()
		require.NoError(t, err)
		require.NotContains(t, string(sealed), waiting.ID)
		require.NotContains(t, string(sealed), "phone-two")
	}
	require.Equal(t, []string{needs.Device}, kinds, "the control: the computer's pairing waits")
	require.Equal(t, laptop.ID, items[0].Thing)
	_, err = svc.PhoneItem(ctx, needs.ItemID(needs.Device, waiting.ID))
	require.ErrorIs(t, err, approval.ErrPhoneGone)
	// And asked to decide it all the same, the server refuses: it does not
	// wait.
	_, err = svc.PhoneDecideBegin(ctx, one.dev, approval.PhoneAsk{
		Items:    []phonemsg.Item{{ID: needs.ItemID(needs.Device, waiting.ID), Hash: "sha256:" + strings.Repeat("0", 64)}},
		Decision: needs.Approve, Params: phonemsg.Values{}})
	require.ErrorIs(t, err, approval.ErrPhoneGone)
	still, err := store.DeviceByID(context.Background(), db, waiting.ID)
	require.NoError(t, err)
	require.Equal(t, store.DevicePending, still.Status)
}

// apiWaitingPhone begins a phone's pairing and leaves it waiting for the
// terminal step.
func apiWaitingPhone(t *testing.T, db *sql.DB, name string) store.Phone {
	t.Helper()
	gen := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		return k
	}
	transport, approver := gen(), gen()
	transportSPKI, err := x509.MarshalPKIXPublicKey(&transport.PublicKey)
	require.NoError(t, err)
	approverSPKI, err := x509.MarshalPKIXPublicKey(&approver.PublicKey)
	require.NoError(t, err)
	transportPoint, err := transport.PublicKey.Bytes()
	require.NoError(t, err)
	approverPoint, err := approver.PublicKey.Bytes()
	require.NoError(t, err)
	waiting, _, err := store.BeginPhonePairing(context.Background(), db, store.NewPhone{Name: name, TransportKey: transportSPKI,
		TransportPoint: transportPoint, ApproverKey: approverPoint, ApproverSPKI: approverSPKI, From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}, time.Now())
	require.NoError(t, err)
	return waiting
}

// apiHashOf is the content hash of an item's sealed bytes, as a phone
// computes it from what it was served.
func apiHashOf(t *testing.T, sealed ownerapi.Bytes) string {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(string(sealed))
	require.NoError(t, err)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// decide makes a signed decision through the API as the phone does: begin,
// the approver key's signature over the decision message built from the
// ticket's own members, then the answer. sign may spoil the signature.
func (s *apiServer) decide(p *apiPhone, id, hash, decision string, params map[string]string, spoil bool) (int, []byte) {
	s.t.Helper()
	ask := map[string]any{"items": []map[string]string{{"id": id, "hash": hash}}, "decision": decision, "params": params}
	body, err := json.Marshal(ask)
	require.NoError(s.t, err)
	status, raw := s.send(p, http.MethodPost, "decide/begin", string(body))
	if status != 200 {
		return status, raw
	}
	var tk ownerapi.Ticket
	require.NoError(s.t, json.Unmarshal(raw, &tk))
	challenge, err := base64.RawURLEncoding.DecodeString(string(tk.Challenge))
	require.NoError(s.t, err)
	bind, values := phonemsg.Values{}, phonemsg.Values{}
	for name, v := range tk.Bind {
		bind[name] = v
	}
	for name, v := range params {
		values[name] = v
	}
	msg, err := phonemsg.Decision{Bind: bind, Challenge: challenge, Credential: tk.Credential, Decision: decision, Device: tk.Device,
		Items: []phonemsg.Item{{ID: id, Hash: hash}}, Params: values, Ticket: tk.Ticket}.Message()
	require.NoError(s.t, err)
	if spoil {
		msg = append(msg, '!')
	}
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, p.approver, digest[:])
	require.NoError(s.t, err)
	ask["ticket"], ask["signature"] = tk.Ticket, apiB64(sig)
	body, err = json.Marshal(ask)
	require.NoError(s.t, err)
	return s.send(p, http.MethodPost, "decide", string(body))
}

// An access approval from the first byte to the lease: an agent's request on a
// locked project, drawn by the phone from the canonical facts it was served,
// signed over the ticket's own bind, taken by the approve core in that
// phone's session, and a live lease in the store. The same proof is nobody
// else's: a spoiled signature and the same ask from another phone write
// nothing.
func TestOwnerAPI_AnAccessApprovalOverTheRealConsole(t *testing.T) {
	s := newAPIServer(t)
	ctx := context.Background()
	tok := access.ProcessToken{PID: 341, Version: 3041, Boot: accessBoot}
	a, err := store.CreateAccessApproval(ctx, s.db, store.AccessRequest{
		Project: lockedSlug, Kind: store.AccessKindRequest, Lease: time.Hour, TTL: 15 * time.Minute,
		PeerUID: 501, PeerPID: tok.PID, ProcessKey: tok.Key(), Program: "/Users/owner/.local/share/claude/versions/2.1.319",
		SessionName: "cc/ledger-close", CWD: "/work/ledger", Repo: "ledger", Model: "example-model-7", Reason: "reconcile the ledger",
	}, time.Now())
	require.NoError(t, err)
	one, two := s.pair("phone-one"), s.pair("phone-two")
	id := needs.ItemID(needs.Access, a.ID)
	draw := func(p *apiPhone) (hash string, params map[string]string) {
		var it ownerapi.Item
		s.get(p, "item?id="+strings.Replace(id, ":", "%3A", 1), &it)
		raw, err := base64.RawURLEncoding.DecodeString(string(it.Facts))
		require.NoError(t, err)
		var f struct{ Access string }
		require.NoError(t, json.Unmarshal(raw, &f))
		return apiHashOf(t, it.Sealed), map[string]string{needs.ParamAccess: f.Access, needs.ParamDuration: approval.For1h}
	}
	leases := func() int {
		var n int
		require.NoError(t, s.db.QueryRow(`SELECT COUNT(*) FROM access_leases`).Scan(&n))
		return n
	}
	hash, params := draw(one)

	status, raw := s.decide(one, id, hash, needs.Approve, params, true)
	require.Equal(t, 403, status, string(raw))
	require.Contains(t, string(raw), `"reason":"signature"`)
	require.Zero(t, leases())

	status, raw = s.decide(one, id, hash, needs.Approve, params, false)
	require.Equal(t, 200, status, string(raw))
	var done ownerapi.Done
	require.NoError(t, json.Unmarshal(raw, &done))
	require.Equal(t, needs.Approve, done.Decision)
	lease, err := store.AccessLeaseByID(ctx, s.db, done.Result["lease"])
	require.NoError(t, err)
	require.Equal(t, a.ID, lease.ApprovalID)
	require.Nil(t, lease.RevokedAt)
	require.Equal(t, 1, leases())
	cred, err := store.PhoneApprover(ctx, s.db, one.id)
	require.NoError(t, err)
	decided, err := store.AccessApprovalByID(ctx, s.db, a.ID)
	require.NoError(t, err)
	require.Equal(t, cred.ID, decided.DecidedBy, "the phone's own key approved it")

	// Made once, and not by another phone either.
	status, raw = s.decide(two, id, hash, needs.Approve, params, false)
	require.Equal(t, 404, status, string(raw))
	require.Equal(t, 1, leases())
}

// The mishaps review holds the newest hundred reports and says how many older
// ones it left out, because one signature marks them all: an agent cannot
// bury a report under newer ones. What a lock hides is in no number.
func TestOwnerAPI_TheMishapsReviewSaysHowManyMoreThereAre(t *testing.T) {
	s := newAPIServer(t)
	lc := s.lc
	start := time.Now().UTC().Add(-10 * time.Hour).Truncate(time.Second)
	at := func(i int) time.Time { return start.Add(time.Duration(i) * time.Minute) }
	for i := range 120 {
		ndMishap(t, lc.db, openSlug, "shell-trap: number "+strconv.Itoa(i), at(i))
	}
	for i := range 30 {
		ndMishap(t, lc.db, lockedSlug, "wrong-target: "+lockedSecret, at(200+i))
	}
	one := s.pair("phone-one")
	read := func() (it ownerapi.Item, raw string) {
		t.Helper()
		raw = s.get(one, "item?id="+strings.Replace(needs.ItemID(needs.Mishaps, "review"), ":", "%3A", 1), &it)
		return it, raw
	}
	it, raw := read()
	require.Len(t, it.Reports, 100)
	require.Equal(t, "shell-trap: number 119", it.Reports[0].Text)
	require.Equal(t, "shell-trap: number 20", it.Reports[99].Text)
	require.Equal(t, 20, it.ReportsMore)
	require.NotContains(t, raw, lockedSecret)
	require.NotContains(t, raw, `"project":"`+lockedSlug+`"`)

	s.unlock(one)
	it, _ = read()
	require.Len(t, it.Reports, 100)
	require.Contains(t, it.Reports[0].Text, lockedSecret)
	require.Equal(t, 50, it.ReportsMore, "with the project open its reports count")

	// A list that ends at the bound was not cut, and says nothing.
	_, err := store.MarkMishapsReviewed(context.Background(), lc.db, at(49))
	require.NoError(t, err)
	it, raw = read()
	require.Len(t, it.Reports, 100)
	require.Zero(t, it.ReportsMore)
	require.NotContains(t, raw, "reports_more")
}

// A decision over the real console: the phone hashes the bytes it was
// served, signs the message it builds from the ticket, and the gate clears.
// A hash that is not the item's answers 409 with the item as it is; a
// signature over other bytes is refused and writes nothing; a decision made
// is not made twice.
func TestOwnerAPI_ADecisionOverTheRealConsole(t *testing.T) {
	s := newAPIServer(t)
	lc := s.lc
	gate := opTask(t, lc.db, openSlug, "sign the open one", func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign", Decision: "now or later?"}
	})
	one := s.pair("phone-one")
	id := needs.ItemID(needs.Gates, gate)
	var it ownerapi.Item
	s.get(one, "item?id="+strings.Replace(id, ":", "%3A", 1), &it)
	hash := apiHashOf(t, it.Sealed)
	open := func() bool {
		t.Helper()
		task, err := store.TaskByID(context.Background(), lc.db, gate)
		require.NoError(t, err)
		return ownerGateOpen(task)
	}
	require.True(t, open())

	// Not what the phone showed: nothing is written, and the fresh item comes back.
	status, raw := s.decide(one, id, "sha256:"+strings.Repeat("0", 64), needs.Clear, map[string]string{"note": "Go ahead."}, false)
	require.Equal(t, 409, status, string(raw))
	var changed ownerapi.Problem
	require.NoError(t, json.Unmarshal(raw, &changed))
	require.Equal(t, "changed", changed.Reason)
	require.Equal(t, []string{id}, changed.Changed)
	require.Len(t, changed.Items, 1)
	require.Equal(t, hash, apiHashOf(t, changed.Items[0].Sealed), "the item as it is now, with the hash a phone computes")

	// Params that are not the row's.
	status, raw = s.decide(one, id, hash, needs.Clear, map[string]string{}, false)
	require.Equal(t, 400, status, string(raw))
	require.Contains(t, string(raw), `"reason":"params"`)
	// A decision the item does not offer.
	status, raw = s.decide(one, id, hash, needs.Approve, map[string]string{}, false)
	require.Contains(t, []int{400, 403}, status, string(raw))

	// A signature over other bytes.
	status, raw = s.decide(one, id, hash, needs.Clear, map[string]string{"note": "Go ahead."}, true)
	require.Equal(t, 403, status, string(raw))
	require.Contains(t, string(raw), `"reason":"signature"`)
	require.True(t, open(), "a refused signature writes nothing")

	status, raw = s.decide(one, id, hash, needs.Clear, map[string]string{"note": "Go ahead."}, false)
	require.Equal(t, 200, status, string(raw))
	var done ownerapi.Done
	require.NoError(t, json.Unmarshal(raw, &done))
	require.Equal(t, needs.Gates, done.Kind)
	require.Equal(t, needs.Clear, done.Decision)
	require.Equal(t, []string{id}, done.Items)
	require.False(t, open(), "the gate is cleared")
	var n ownerapi.Needs
	s.get(one, "needs", &n)
	require.NotContains(t, apiIDs(n), id)

	// Made once: the item no longer waits.
	status, raw = s.decide(one, id, hash, needs.Clear, map[string]string{"note": "Go ahead."}, false)
	require.Equal(t, 404, status, string(raw))
	require.Contains(t, string(raw), `"reason":"gone"`)
}

// The ids a Work answer names its items by are read through the phone's own
// handle. Every row looks up its own id alone, so no answer shows which
// handle the ids came from: this holds the ids themselves to the reach.
func TestPhoneItemIDs_AreTheReachsOwn(t *testing.T) {
	r := decideNew(t)
	gate := func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign it", Decision: "now?"}
	}
	locked := opTask(t, r.db, lockedSlug, "sign the ledger", gate)
	open := opTask(t, r.db, openSlug, "pick the day", gate)
	ids := r.cs.phoneItemIDs(r.reach(r.one))
	require.Equal(t, needs.ItemID(needs.Gates, open), ids[open])
	require.NotContains(t, ids, locked, "a locked project's gate has no id for a phone that has not opened it")
}
