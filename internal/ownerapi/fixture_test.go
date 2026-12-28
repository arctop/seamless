package ownerapi

// The fixture of this package's tests: a real edge (internal/devices, the
// phones feature on, over TLS), real paired phones with real sessions, and
// behind the handler a fake of the console (apiFake) and of the wake signals
// (apiWakes) whose answers are fixed, so the golden files do not move.
//
// The fake stands where three other steps of the plan land (the decisions,
// the unlocks, the reach). The tests that must run again on the real console
// are in internal/console/phone_read_test.go; the final report names them.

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
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/notify"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/jcs"
)

// The fixture's names. example-finance is locked, example-ops is open.
const (
	apiOps     = "example-ops"
	apiFinance = "example-finance"

	apiAccess   = "01JPH0NE0000000000000000A1"
	apiGate     = "01JPH0NE0000000000000000G1"
	apiProposed = "01JPH0NE0000000000000000T1"
	apiTask     = "01JPH0NE0000000000000000T2"
	apiHeld     = "01JPH0NE0000000000000000H1"
	apiLock     = "01JPH0NE0000000000000000K1"
	apiNote     = "01JPH0NE0000000000000000N1"
	apiSecret   = "01JPH0NE0000000000000000F1" // a gate in the locked project
	apiUnlock   = "01JPH0NE0000000000000000W1"
	apiCred     = "01JPH0NE0000000000000000C1"
	apiDevice   = "01JPH0NE0000000000000000D1"
	apiTicket   = "v1.1798286700.AAECAwQFBgcICQoLDA0ODw"
)

// apiNow is the fixture's clock.
var apiNow = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

// apiSignature is the one signature the fake takes: the reference's example.
var apiSignature = func() []byte {
	b, err := binary(exampleSignature, "signature", signatureMin, signatureMax)
	if err != nil {
		panic(err)
	}
	return b
}()

type apiReachKey struct{}

// apiFake is the console as the owner API reads it, with fixed answers.
type apiFake struct {
	mu     sync.Mutex
	locked []string
	// open is each device's unlocks: project and when it ends.
	open map[string]map[string]time.Time
	// items is everything that waits, whoever may see it.
	items  []needs.Item
	extras map[string]ItemExtra
	// calls counts every method called; naked the reads that came without
	// WithPhone's context; writes the decisions and unlocks made.
	calls, naked, writes int
	failReach            error
	failDecide           error
	failRead             error
	slow                 time.Duration
	entry                diary.Entry
	// first is the Diary's first recorded day, firstErr why it cannot be read.
	first    string
	firstErr error
}

func (f *apiFake) called() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
}

// reachOf is the reach WithPhone put on ctx; a read without one is counted.
func (f *apiFake) reachOf(ctx context.Context) approval.PhoneReach {
	f.called()
	rc, ok := ctx.Value(apiReachKey{}).(approval.PhoneReach)
	if !ok {
		f.mu.Lock()
		f.naked++
		f.mu.Unlock()
		return approval.PhoneReach{Locked: slices.Clone(f.locked)}
	}
	f.mu.Lock()
	slow := f.slow
	f.mu.Unlock()
	if slow > 0 {
		select {
		case <-time.After(slow):
		case <-ctx.Done():
		}
	}
	return rc
}

// stall makes every read of the fake take d, or until its request ends.
func (f *apiFake) stall(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.slow = d
}

func (f *apiFake) WithPhone(ctx context.Context, p devices.Phone) (context.Context, approval.PhoneReach, error) {
	f.called()
	f.mu.Lock()
	defer f.mu.Unlock()
	rc := approval.PhoneReach{}
	for _, project := range f.locked {
		until, ok := f.open[p.DeviceID][project]
		if !ok || f.failReach != nil {
			rc.Locked = append(rc.Locked, project)
			continue
		}
		rc.Open = append(rc.Open, project)
		if rc.Until.IsZero() || until.Before(rc.Until) {
			rc.Until = until
		}
	}
	return context.WithValue(ctx, apiReachKey{}, rc), rc, f.failReach
}

// ownQueues are the kinds no lock hides (needs.Reader.Visible).
var ownQueues = []string{needs.Access, needs.Locks, needs.Device}

func (f *apiFake) visible(rc approval.PhoneReach, it needs.Item) bool {
	return slices.Contains(ownQueues, it.Kind) || !slices.Contains(rc.Locked, it.Project)
}

// failing is the error the fake's reads were told to answer.
func (f *apiFake) failing() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failRead
}

// fail sets the errors the fake answers: reach for WithPhone, decide for a
// decision's two calls, read for the reads.
func (f *apiFake) fail(reach, decide, read error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failReach, f.failDecide, f.failRead = reach, decide, read
}

func (f *apiFake) PhoneItems(ctx context.Context) ([]needs.Item, error) {
	rc := f.reachOf(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := f.failing(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []needs.Item{}
	for _, it := range f.items {
		if f.visible(rc, it) {
			out = append(out, it)
		}
	}
	return out, nil
}

func (f *apiFake) PhoneItem(ctx context.Context, id string) (needs.Item, error) {
	rc := f.reachOf(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, it := range f.items {
		if it.ID == id && f.visible(rc, it) {
			return it, nil
		}
	}
	return needs.Item{}, approval.ErrPhoneGone
}

// PhoneFacts answers the vectors' own facts of a lock's access request under
// this fixture's id, so the golden answer carries every member the real
// server sends and an app reads.
func (f *apiFake) PhoneFacts(ctx context.Context, requestID string) ([]byte, error) {
	f.reachOf(ctx)
	raw, err := os.ReadFile(filepath.Join("..", "phonemsg", "testdata", "vectors", "facts.json"))
	if err != nil {
		return nil, err
	}
	var file struct {
		Cases []struct {
			Name  string `json:"name"`
			Bytes string `json:"bytes"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, err
	}
	for _, c := range file.Cases {
		if c.Name != "access-lock" {
			continue
		}
		b, err := base64.RawURLEncoding.DecodeString(c.Bytes)
		if err != nil {
			return nil, err
		}
		var facts map[string]any
		if err := json.Unmarshal(b, &facts); err != nil {
			return nil, err
		}
		facts["id"], facts["project"] = requestID, apiFinance
		return jcs.Encode(facts)
	}
	return nil, errors.New("the vectors hold no access-lock facts")
}

func (f *apiFake) PhoneItemExtra(ctx context.Context, it needs.Item, after string, limit int) (ItemExtra, error) {
	f.reachOf(ctx)
	x := f.extras[it.ID]
	if it.Kind != needs.Proposals {
		return x, nil
	}
	all := x.Entries
	start := 0
	if after != "" {
		i := slices.IndexFunc(all, func(e Entry) bool { return e.ID == after })
		if i < 0 {
			return x, ErrCursor
		}
		start = i + 1
	}
	end := min(start+limit, len(all))
	x.Entries, x.More = all[start:end], end < len(all)
	return x, nil
}

// check is what the fake's decision checks of an ask: the items wait, and
// each hash is the item's.
func (f *apiFake) check(ctx context.Context, ask approval.PhoneAsk) error {
	rc := f.reachOf(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failDecide != nil {
		return f.failDecide
	}
	var changed []string
	for _, a := range ask.Items {
		i := slices.IndexFunc(f.items, func(it needs.Item) bool { return it.ID == a.ID && f.visible(rc, it) })
		if i < 0 {
			return approval.ErrPhoneGone
		}
		if f.items[i].Hash != a.Hash {
			changed = append(changed, a.ID)
		}
		if f.items[i].Kind == needs.Warrants {
			return approval.ErrPhoneRow
		}
	}
	if changed != nil {
		return &approval.PhoneChangedError{Items: changed}
	}
	return nil
}

func (f *apiFake) PhoneDecideBegin(ctx context.Context, p devices.Phone, ask approval.PhoneAsk) (approval.PhoneTicket, error) {
	if err := f.check(ctx, ask); err != nil {
		return approval.PhoneTicket{}, err
	}
	return approval.PhoneTicket{Ticket: apiTicket, Challenge: []byte("0123456789abcdef0123456789abcdef"),
		Bind: phonemsg.Values{"mark": "sha256:" + strings.Repeat("ab", 32)}, Credential: apiCred, Device: apiDevice,
		ExpiresAt: apiNow.Add(5 * time.Minute)}, nil
}

func (f *apiFake) PhoneDecide(ctx context.Context, p devices.Phone, in approval.PhoneAnswer) (approval.PhoneDone, error) {
	if err := f.check(ctx, in.PhoneAsk); err != nil {
		return approval.PhoneDone{}, err
	}
	if in.Ticket != apiTicket {
		return approval.PhoneDone{}, approval.ErrPhoneTicket
	}
	if !bytes.Equal(in.Signature, apiSignature) {
		return approval.PhoneDone{}, approval.ErrPhoneSignature
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	done := approval.PhoneDone{Decision: in.Decision, At: apiNow, Result: map[string]string{"cleared": "1"}}
	for _, a := range in.Items {
		done.Items = append(done.Items, a.ID)
		done.Kind, _, _ = strings.Cut(a.ID, ":")
		f.items = slices.DeleteFunc(f.items, func(it needs.Item) bool { return it.ID == a.ID })
	}
	return done, nil
}

func (f *apiFake) PhoneUnlockBegin(_ context.Context, p devices.Phone, project string) (approval.PhoneUnlockTicket, error) {
	f.called()
	if !slices.Contains(f.locked, project) {
		return approval.PhoneUnlockTicket{}, approval.ErrPhoneNotLocked
	}
	return approval.PhoneUnlockTicket{Unlock: apiUnlock, Project: project, Challenge: []byte("fedcba9876543210fedcba9876543210"),
		Credential: apiCred, Device: apiDevice, ExpiresAt: apiNow.Add(5 * time.Minute)}, nil
}

func (f *apiFake) PhoneUnlockFinish(_ context.Context, p devices.Phone, project, unlock string, sig []byte) (approval.PhoneUnlocked, error) {
	f.called()
	switch {
	case !slices.Contains(f.locked, project):
		return approval.PhoneUnlocked{}, approval.ErrPhoneNotLocked
	case unlock != apiUnlock:
		return approval.PhoneUnlocked{}, approval.ErrPhoneTicket
	case !bytes.Equal(sig, apiSignature):
		return approval.PhoneUnlocked{}, approval.ErrPhoneSignature
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	if f.open[p.DeviceID] == nil {
		f.open[p.DeviceID] = map[string]time.Time{}
	}
	until := apiNow.Add(3 * time.Hour)
	f.open[p.DeviceID][project] = until
	return approval.PhoneUnlocked{Unlock: unlock, Project: project, ExpiresAt: until}, nil
}

func (f *apiFake) PhoneUnlockEnd(_ context.Context, p devices.Phone, project string) error {
	f.called()
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.open[p.DeviceID], project)
	return nil
}

func (f *apiFake) PhoneUnlocks(_ context.Context, p devices.Phone) ([]approval.PhoneUnlocked, error) {
	f.called()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []approval.PhoneUnlocked
	for project, until := range f.open[p.DeviceID] {
		out = append(out, approval.PhoneUnlocked{Unlock: apiUnlock, Project: project, ExpiresAt: until})
	}
	return out, nil
}

// apiPlanRows is the fixture's board: two plans of the open project, one of
// the locked one.
func apiPlanRows() []PlanRow {
	row := func(project, plan, title, state, lead string, total, done int) PlanRow {
		return PlanRow{Project: project, Plan: plan, Title: title, Source: "composed", State: state, Answer: Answer{Lead: lead},
			Steps: Steps{Total: total, Done: done, Open: total - done}, Note: apiNote, Updated: Stamp(apiNow.Add(-time.Hour))}
	}
	return []PlanRow{
		row(apiOps, "ship-the-thing", "Ship the thing", "needs_you", "1 step waits on you.", 3, 1),
		row(apiOps, "tidy-the-logs", "Tidy the logs", "ready", "2 steps can start now.", 2, 0),
		row(apiFinance, "close-the-books", "Close the books", "in_progress", "1 step is in progress.", 4, 2),
	}
}

func (f *apiFake) PhonePlans(ctx context.Context, project, lens, window string) (Plans, error) {
	rc := f.reachOf(ctx)
	out := Plans{Counts: map[string]int{"needs_you": 1, "in_progress": 0, "stalled": 0, "ready": 1, "shipped": 0, "shipped_all": 4}}
	menu := map[string]int{}
	for _, r := range apiPlanRows() {
		if slices.Contains(rc.Locked, r.Project) || lens == lensShipped {
			continue
		}
		menu[r.Project]++
		if project == "" || project == r.Project {
			out.Plans = append(out.Plans, r)
		}
	}
	for _, p := range []string{apiFinance, apiOps} {
		if menu[p] > 0 {
			out.Projects = append(out.Projects, ProjectCount{Project: p, Count: menu[p]})
		}
	}
	return out, nil
}

func (f *apiFake) PhonePlan(ctx context.Context, project, plan string) (Plan, error) {
	rc := f.reachOf(ctx)
	for _, r := range apiPlanRows() {
		if r.Project != project || r.Plan != plan || slices.Contains(rc.Locked, r.Project) {
			continue
		}
		word := func(key, text string) Word { return Word{Key: key, Text: text} }
		ready := word("ready", "ready")
		return Plan{Plan: r, Pace: "1 step closed in 2 days", Body: "# " + r.Title + "\n\nWhy, and in what order.\n",
			Columns: []Column{
				{Key: "now", Steps: []Step{{ID: apiGate, Title: "Decide the cutover day", Kind: "gate", Status: "open",
					Word: word("waiting", "waiting on the owner"), Waits: []Wait{{Who: "owner", What: "the cutover day", Decision: "Friday or Monday?"}},
					Unblocks: 1, Created: Stamp(apiNow.Add(-48 * time.Hour)), Item: needs.ItemID(needs.Gates, apiGate)}}},
				{Key: "next", Steps: []Step{{ID: apiTask, Title: "Cut over", Kind: "step", Status: "open", Word: word("waiting", "waiting on the owner"),
					BlockedBy: []TaskRef{{ID: apiGate, Title: "Decide the cutover day", Project: apiOps, Status: "open", Gate: true}},
					Created:   Stamp(apiNow.Add(-47 * time.Hour))}}},
				{Key: "then", Steps: []Step{}},
				{Key: "done", Steps: []Step{{ID: apiProposed, Title: "Write the runbook", Kind: "step", Status: "done", Word: word("done", "done"),
					Created: Stamp(apiNow.Add(-72 * time.Hour)), Closed: Stamp(apiNow.Add(-24 * time.Hour))}}},
			},
			Graph: &Graph{
				Edges: []GraphEdge{{Task: apiTask, DependsOn: apiGate}}, Layers: [][]string{{apiGate}, {apiTask}}, Start: []string{},
				NoDependencyBetween: []string{}, StartPaths: []GraphPath{},
				Steps: []GraphFact{{ID: apiGate, Layer: 0, Column: "now", Unblocks: 1, HeldBy: []string{apiGate}},
					{ID: apiTask, Layer: 1, Column: "next", HeldBy: []string{apiGate}}},
				Gates: []GraphGate{{ID: apiGate, Holds: []string{apiTask}}}, LongestChain: []string{apiGate, apiTask}, Cycle: []string{},
				Outside: []TaskRef{{ID: apiLock, Title: "A task elsewhere", Project: apiOps, Status: "open", Word: &ready}},
			}}, nil
	}
	return Plan{}, ErrNotFound
}

func apiTaskRows() []TaskRow {
	row := func(id, project, group, title, key string) TaskRow {
		return TaskRow{ID: id, Title: title, Project: project, Group: group, Kind: "step", Status: "open", Word: Word{Key: key, Text: key},
			Created: Stamp(apiNow.Add(-3 * time.Hour)), Updated: Stamp(apiNow.Add(-2 * time.Hour))}
	}
	gate := row(apiGate, apiOps, "needs", "Decide the cutover day", "waiting")
	gate.Kind, gate.Plan = "gate", "ship-the-thing"
	gate.Gate = &Gate{Who: "owner", What: "the cutover day", Decision: "Friday or Monday?", Open: true}
	gate.Item = needs.ItemID(needs.Gates, apiGate)
	return []TaskRow{gate,
		row(apiTask, apiOps, "ready", "Rotate the staging key", "ready"),
		row(apiLock, apiOps, "ready", "Update the changelog", "ready"),
		row(apiSecret, apiFinance, "ready", "Reconcile the ledger", "ready"),
	}
}

func (f *apiFake) PhoneTasks(ctx context.Context, project string) (Tasks, error) {
	rc := f.reachOf(ctx)
	out := Tasks{Counts: map[string]int{"open": 3, "in_progress": 0, "lapsed": 0, "unclaimed": 0, "ready": 2, "blocked": 0,
		"waiting": 1, "proposed": 0, "closed_recent": 5}, Projects: []ProjectCount{{Project: apiOps, Count: 3}}}
	for _, r := range apiTaskRows() {
		if !slices.Contains(rc.Locked, r.Project) && (project == "" || project == r.Project) {
			out.Tasks = append(out.Tasks, r)
		}
	}
	return out, nil
}

func (f *apiFake) PhoneTask(ctx context.Context, id string) (Task, error) {
	rc := f.reachOf(ctx)
	for _, r := range apiTaskRows() {
		if r.ID != id || slices.Contains(rc.Locked, r.Project) {
			continue
		}
		return Task{ID: r.ID, Title: r.Title, Project: r.Project, Plan: r.Plan, Kind: r.Kind, Status: r.Status, Word: r.Word,
			Body: "Rotate it, then tell the on-call.\n", Gate: r.Gate, Creator: &Session{ID: "01JPH0NE0000000000000000S1", Name: "planner"},
			DependsOn: []TaskRef{}, Blocks: []TaskRef{{ID: apiLock, Title: "Update the changelog", Status: "open"}},
			History: []HistoryEntry{{Verb: "created", At: r.Created, Who: &Session{ID: "01JPH0NE0000000000000000S1", Name: "planner"}}},
			Created: r.Created, Updated: r.Updated, Item: r.Item}, nil
	}
	return Task{}, ErrNotFound
}

func (f *apiFake) PhoneDiary(ctx context.Context, day string) (diary.Entry, error) {
	f.reachOf(ctx)
	if err := f.failing(); err != nil {
		return diary.Entry{}, err
	}
	if day == "2031-01-01" {
		return diary.Entry{}, ErrNotFound
	}
	return f.entry, nil
}

func (f *apiFake) PhoneDiaryFirst(ctx context.Context) (string, error) {
	f.reachOf(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.first, f.firstErr
}

// apiEntry is the fixture's Diary day.
func apiEntry() diary.Entry {
	start := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	task := diary.Ref{Kind: diary.RefTask, ID: apiTask, Title: "Rotate the staging key", Project: apiOps, Resolved: true, Status: "done"}
	sess := diary.Ref{Kind: diary.RefSession, ID: "01JPH0NE0000000000000000S1", Title: "planner", Project: apiOps, Resolved: true, Status: "completed"}
	mem := diary.Ref{Kind: diary.RefMemory, ID: "01JPH0NE0000000000000000M1", Title: "staging-key-rotation", Project: apiOps, Resolved: true, Status: "active"}
	plan := diary.Ref{Kind: diary.RefPlan, ID: "ship-the-thing", Title: "ship-the-thing", Project: apiOps, Resolved: true}
	tokens := core.TokenUsage{Input: 1200, Output: 800, Total: 2000}
	asked := diary.SessionDay{Session: diary.Ref{Kind: diary.RefSession, ID: "01JPH0NE0000000000000000S2", Title: "cc/2b3c", Project: apiOps,
		Resolved: true, Status: "completed"}, Harness: "codex", Minutes: 1, Busy: 60, BusyFromAgent: true, Unreported: true,
		About: "Asked what the runbook says", Started: true, Ended: true, Minor: true}
	day := diary.SessionDay{Session: sess, Harness: "claude-code", Model: "example-model", Minutes: 42, Busy: 1800, Tokens: tokens,
		About: "Rotated the staging key", Started: true, Ended: true}
	thread := diary.Thread{Key: "plan:" + apiOps + ":ship-the-thing", Kind: diary.ThreadPlan, Label: "ship-the-thing", Project: apiOps,
		Plan: &plan, Moved: []diary.Move{{Task: task, From: "open", To: "done", At: start.Add(15 * time.Hour), Closed: true}},
		Progress: &diary.Progress{Start: diary.Count{Closed: 0, Total: 3}, End: diary.Count{Closed: 1, Total: 3}},
		Sessions: []diary.SessionDay{day}, Minutes: 42, Busy: 1800, Tokens: tokens, Kept: []diary.Ref{mem},
		Reasons: []diary.Reason{{Kind: diary.ReasonClosed, Count: 1, Points: 3}}}
	return diary.Entry{
		Day: "2026-12-24", Start: start, End: start.AddDate(0, 0, 1), Hours: 24, Headline: "One step of ship-the-thing closed.",
		Character: diary.Tag{Word: "steady", Rule: "one plan moved"},
		Facts: diary.Facts{Minutes: 43, Busy: 1860, BusyFromAgent: 1, Tokens: 2000, Output: 800, Sessions: 2, Short: 1, Projects: 1,
			TasksClosed: 1, Kept: 1, Unreported: 1},
		Usage: diary.Usage{
			Agents: []diary.AgentUsage{{Harness: "claude-code", Model: "example-model", Minutes: 42, Busy: 1800, Tokens: tokens, Sessions: 1},
				{Harness: "codex", Minutes: 1, Busy: 60, Sessions: 1}},
			Projects: []diary.ProjectUsage{{Project: apiOps, Label: apiOps, Minutes: 43, Busy: 1860, Tokens: tokens, Sessions: 2}},
			Hours:    []diary.HourUsage{{Start: start.Add(15 * time.Hour), Label: "15:00", Minutes: 43, Busy: 1860, Tokens: 2000}},
		},
		Spotlight: []diary.Thread{thread},
		Short:     diary.Short{Count: 1, Minutes: 1, Busy: 60, Sessions: []diary.SessionDay{asked}},
		Kept:      diary.Kept{Memories: []diary.KeptItem{{Item: mem, New: true, Writes: 1, At: start.Add(15 * time.Hour)}}, New: 1},
		Moments: diary.Moments{Mishaps: []diary.Mishap{{Event: diary.Ref{Kind: diary.RefEvent, ID: "01JPH0NE0000000000000000E1",
			Title: "ran the wrong target once", Project: apiOps, Resolved: true}, Session: sess, At: start.Add(14 * time.Hour), Type: "wrong-target"}}},
	}
}

// apiItem builds and seals one item of the fixture.
func apiItem(t testing.TB, kind, thing, project, title string, evidence ...needs.Fact) needs.Item {
	t.Helper()
	it := needs.Item{ID: needs.ItemID(kind, thing), Kind: kind, Thing: thing, Project: project, Blocks: needs.Blocks(kind),
		Since: apiNow.Add(-time.Hour), Title: title, Evidence: evidence, Decisions: apiDecisions[kind]}
	require.NoError(t, it.Seal())
	return it
}

// apiDecisions is what the fixture's items offer, spelled out: the real
// ones are the reader's, built per item (a device's by its kind), and
// nothing here or in the package reads needs.DecisionsFor for them.
var apiDecisions = map[string][]needs.Decision{
	needs.Access:    {{Name: needs.Approve, Proof: needs.ProofApproverKey, Over: "the request's digest", Takes: []string{"duration", "access"}}, {Name: needs.Deny, Proof: needs.ProofHands}},
	needs.Held:      {{Name: needs.Release, Proof: needs.ProofHands}, {Name: needs.Discard, Proof: needs.ProofHands}},
	needs.Locks:     {{Name: needs.Approve, Proof: needs.ProofHands}, {Name: needs.Discard, Proof: needs.ProofHands}},
	needs.Gates:     {{Name: needs.Clear, Proof: needs.ProofHands, Over: "the gate's mark", Takes: []string{"note"}}},
	needs.Proposed:  {{Name: needs.Approve, Proof: needs.ProofPasskey, Over: "the batch's hash"}},
	needs.Plans:     {{Name: needs.Approve, Proof: needs.ProofNone}},
	needs.Mishaps:   {{Name: needs.MarkReviewed, Proof: needs.ProofHands}},
	needs.Proposals: {{Name: needs.Apply, Proof: needs.ProofNone}, {Name: needs.Dismiss, Proof: needs.ProofNone}},
	needs.Warrants:  {{Name: needs.Sign, Proof: needs.ProofPasskey, Over: "the warrant's hash"}, {Name: needs.Decline, Proof: needs.ProofHands}},
	needs.Device:    {{Name: needs.Approve, Proof: needs.ProofPasskey}, {Name: needs.Deny, Proof: needs.ProofHands}},
}

func apiText(name, value string) needs.Fact { return needs.Fact{Name: name, Value: value} }

// apiBody is a proposed task's body, longer than an item shows.
var apiBody = strings.Repeat("Keep 30 days of logs, then drop the rest. ", 20)

// apiFile is a captured plan's note file.
const apiFile = "---\nid: " + apiNote + "\ntitle: Ship the thing\n---\n# Ship the thing\n\nWhy, and in what order.\n"

// newAPIFake is the fixture's console.
func newAPIFake(t testing.TB) *apiFake {
	t.Helper()
	sum := sha256.Sum256([]byte(apiFile))
	holds := []string{"Cut over", "Tell the on-call", "Close the old pool", "Archive the runbook", "Remove the flag", "Write the note"}
	holdsLine := needs.Fact{Name: "holds", Values: holds[:5], Cut: true, Sum: needs.Sum(holds...)}
	aliases, projects := []string{"repo example/app", "path /srv/app"}, []string{apiOps, apiFinance}
	lockSum := needs.Sum("repo", "app", "", needs.Sum("main"), "1", needs.Sum("repo", "example/app", "path", "/srv/app"), needs.Sum(projects...))
	gate := apiItem(t, needs.Gates, apiGate, apiOps, "Decide the cutover day", apiText("who", "owner"), apiText("what", "the cutover day"),
		apiText("holds_count", "6"), holdsLine)
	gate.Detail = []needs.Fact{{Name: "holds", Values: holds}, {Name: "chain", Values: []string{"open Cut over"}, Live: true}}
	proposed := apiItem(t, needs.Proposed, apiProposed, apiOps, "Tidy the logs", apiText("content_hash", "sha256:"+strings.Repeat("cd", 32)),
		needs.Words("body", apiBody))
	proposed.Detail = []needs.Fact{needs.Text("text", apiBody)}
	lock := apiItem(t, needs.Locks, apiLock, "", "repo app", apiText("lock", "repo"), apiText("name", "app"),
		needs.Fact{Name: "refs", Values: []string{"main"}}, apiText("sum", lockSum))
	lock.Detail = []needs.Fact{{Name: "aliases", Values: aliases}, {Name: "projects", Values: projects}}
	held := apiItem(t, needs.Held, apiHeld, apiFinance, "quarter-close", apiText("op", "write"), needs.Words("content", "The books close on the 5th."))
	plan := apiItem(t, needs.Plans, apiNote, apiOps, "plan:ship-the-thing", apiText("plan", "ship-the-thing"),
		apiText("sum", strings.ToLower(hexOf(sum[:]))))
	plan.Detail = []needs.Fact{needs.Text("body", "# Ship the thing\n\nWhy, and in what order.\n"), {Name: "steps", Values: []string{"open 2", "done 1"}, Live: true}}
	access := apiItem(t, needs.Access, apiAccess, apiFinance, apiFinance, apiText("request", "lock"), apiText("project", apiFinance))
	access.Detail = []needs.Fact{{Name: "digest", Value: "abc", Live: true}}
	secret := apiItem(t, needs.Gates, apiSecret, apiFinance, "Sign off the quarter", apiText("who", "owner"), apiText("what", "sign off"))
	mishaps := apiItem(t, needs.Mishaps, "review", "", "", apiText("count", "2"))
	proposals := apiItem(t, needs.Proposals, "review", "", "", apiText("count", "3"))
	content := "The books close on the 5th."
	body := apiBody
	entry := func(id string) Entry {
		sealed, err := needs.SealProposal(store.Proposal{ID: id, Kind: "dedup", CreatedAt: apiNow.Add(-2 * time.Hour),
			Payload: map[string]any{"keep": "staging-key-rotation", "retire": "staging-key"}})
		require.NoError(t, err)
		return Entry{ID: id, Sealed: bytesOf(sealed)}
	}
	return &apiFake{
		locked: []string{apiFinance}, open: map[string]map[string]time.Time{},
		items: []needs.Item{access, held, lock, gate, secret, proposed, plan, mishaps, proposals},
		extras: map[string]ItemExtra{
			proposed.ID: {Body: &body, Page: "/console/tasks/" + apiProposed},
			held.ID:     {Content: &content, Page: "/console/held/" + apiHeld},
			plan.ID:     {File: []byte(apiFile), Page: "/console/plans/ship-the-thing?project=" + apiOps},
			gate.ID:     {Page: "/console/tasks/" + apiGate},
			lock.ID:     {Page: "/console/locks/" + apiLock},
			access.ID: {Choices: &Choices{Durations: []string{"session", "1h", "4h"}, Cap: "8h0m0s"},
				Page: "/console/access/" + apiAccess},
			mishaps.ID: {Reports: []Report{{At: approval.PhoneTime(apiNow.Add(-30 * time.Minute)), Type: "wrong-target",
				Project: apiOps, Session: "planner", Text: "wrong-target: ran the staging job against the wrong pool"}},
				ReportsMore: 1, Page: "/console/mishaps"},
			proposals.ID: {Entries: []Entry{entry("01JPH0NE0000000000000000P3"), entry("01JPH0NE0000000000000000P2"),
				entry("01JPH0NE0000000000000000P1")}, Page: "/console/gardener"},
		},
		entry: apiEntry(), first: "2026-03-02",
	}
}

func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&15])
	}
	return string(out)
}

// apiSig is a wake signal of the fake, with the project its item is in.
type apiSig struct {
	notify.Signal
	project string
}

// apiWakes is the wake signals with fixed rows.
type apiWakes struct {
	mu        sync.Mutex
	sigs      []apiSig
	followers map[*apiFollower]struct{}
	follows   int
	// batch runs at every After, once its rows are chosen: what happens while
	// a stream writes them.
	batch func()
}

type apiFollower struct {
	w    *apiWakes
	see  func(string) bool
	more chan struct{}
}

func (w *apiWakes) Follow(see func(project string) bool) Follower {
	f := &apiFollower{w: w, see: see, more: make(chan struct{}, 1)}
	f.more <- struct{}{}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.followers == nil {
		w.followers = map[*apiFollower]struct{}{}
	}
	w.followers[f] = struct{}{}
	w.follows++
	return f
}

// add records a signal and wakes every follower.
func (w *apiWakes) add(id, kind, thing, project string, at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sigs = append(w.sigs, apiSig{Signal: notify.Signal{ID: id, Kind: kind, Item: needs.ItemID(kind, thing), Time: at}, project: project})
	for f := range w.followers {
		select {
		case f.more <- struct{}{}:
		default:
		}
	}
}

// open is how many followers have not closed.
func (w *apiWakes) open() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.followers)
}

func (f *apiFollower) More() <-chan struct{} { return f.more }

func (f *apiFollower) told(s apiSig) notify.Signal {
	if s.project != "" && !slices.Contains(ownQueues, s.Kind) && !f.see(s.project) {
		return s.Reduced()
	}
	return s.Signal
}

func (f *apiFollower) Now(context.Context) (notify.Moment, error) {
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	m := notify.Moment{Cursor: notify.Beginning}
	for _, s := range f.w.sigs {
		m.Cursor = s.ID
		m.Waiting = append(m.Waiting, f.told(s))
	}
	return m, nil
}

// during sets what runs while a stream writes a batch.
func (w *apiWakes) during(batch func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.batch = batch
}

func (f *apiFollower) After(_ context.Context, cursor string, limit int) ([]notify.Signal, error) {
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	if f.w.batch != nil {
		defer f.w.batch()
	}
	start := 0
	if cursor != notify.Beginning {
		i := slices.IndexFunc(f.w.sigs, func(s apiSig) bool { return s.ID == cursor })
		if i < 0 {
			return nil, notify.ErrUnknownCursor
		}
		start = i + 1
	}
	var out []notify.Signal
	for _, s := range f.w.sigs[start:min(start+limit, len(f.w.sigs))] {
		out = append(out, f.told(s))
	}
	return out, nil
}

func (f *apiFollower) Close() {
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	delete(f.w.followers, f)
}

// apiPhone is a paired phone as a test holds it: its device id, its
// transport key and its open session.
type apiPhone struct {
	id    string
	key   *ecdsa.PrivateKey
	token string
}

// apiRig is a server: the edge, the handler behind it, and what they read.
type apiRig struct {
	t     testing.TB
	db    *sql.DB
	svc   *devices.Service
	fake  *apiFake
	wakes *apiWakes
	h     *Handler
	srv   *httptest.Server
	now   func() time.Time
	push  *apiPush
	// ahead is how far the handler's clock is ahead of the edge's, which
	// stands at apiNow: a test moves it to bring a session's end near.
	ahead atomic.Int64
	// paired is what the store says of every phone (Config.Paired).
	paired atomic.Bool
}

// newAPIRig starts a server with the phones feature on. The clock stands at
// apiNow, for the edge and the handler alike.
func newAPIRig(t testing.TB, lim Limits) *apiRig {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := func() time.Time { return apiNow }
	quiet := slog.New(slog.DiscardHandler)
	r := &apiRig{t: t, db: db, fake: newAPIFake(t), wakes: &apiWakes{}, now: now, push: &apiPush{}}
	r.svc = devices.New(devices.Config{DB: db, Events: events.NewRecorder(db), Phones: &devices.PhonesConfig{}, Now: now, Logger: quiet})
	r.h, err = New(Config{Backend: r.fake, Wakes: r.wakes, Push: r.push, Logger: quiet, Limits: lim,
		Now:    func() time.Time { return apiNow.Add(time.Duration(r.ahead.Load())) },
		Paired: func(context.Context, devices.Phone) bool { return r.paired.Load() }})
	require.NoError(t, err)
	r.paired.Store(true)
	mux := http.NewServeMux()
	r.h.Register(mux)
	r.srv = httptest.NewUnstartedServer(r.svc.Edge(mux))
	r.srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert}
	// A client that hangs up is the point of some tests, not news.
	r.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	r.srv.StartTLS()
	t.Cleanup(r.srv.Close)
	r.svc.ServeLeaf(r.srv.Certificate().Raw)
	return r
}

// pair pairs a phone all the way, as the terminal step does, and opens a
// session for it through the edge's own routes.
func (r *apiRig) pair(name string) *apiPhone {
	r.t.Helper()
	ctx := context.Background()
	gen := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(r.t, err)
		return k
	}
	transport, approver := gen(), gen()
	transportSPKI, err := x509.MarshalPKIXPublicKey(&transport.PublicKey)
	require.NoError(r.t, err)
	approverSPKI, err := x509.MarshalPKIXPublicKey(&approver.PublicKey)
	require.NoError(r.t, err)
	transportPoint, err := transport.PublicKey.Bytes()
	require.NoError(r.t, err)
	approverPoint, err := approver.PublicKey.Bytes()
	require.NoError(r.t, err)
	waiting, code, err := store.BeginPhonePairing(ctx, r.db, store.NewPhone{Name: name, TransportKey: transportSPKI,
		TransportPoint: transportPoint, ApproverKey: approverPoint, ApproverSPKI: approverSPKI, From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}, apiNow)
	require.NoError(r.t, err)
	active, _, err := store.ActivatePhone(ctx, r.db, code, waiting, apiNow)
	require.NoError(r.t, err)
	p := &apiPhone{id: active.ID, key: transport}
	p.token = r.session(p)
	return p
}

// session opens a session for p: a ticket, and the transport key's signature
// over the session message.
func (r *apiRig) session(p *apiPhone) string {
	r.t.Helper()
	status, _, body := r.send(http.MethodPost, "session/begin", `{"device":"`+p.id+`"}`, nil)
	require.Equal(r.t, 200, status, string(body))
	var begun struct{ Ticket, Challenge string }
	require.NoError(r.t, json.Unmarshal(body, &begun))
	challenge, err := binary(begun.Challenge, "challenge", 1, 64)
	require.NoError(r.t, err)
	leaf := phonemsg.Leaf(r.srv.Certificate().Raw)
	msg, err := phonemsg.Session{Challenge: challenge, Device: p.id, Leaf: leaf, Ticket: begun.Ticket}.Message()
	require.NoError(r.t, err)
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, p.key, digest[:])
	require.NoError(r.t, err)
	open, err := json.Marshal(map[string]string{"device": p.id, "ticket": begun.Ticket, "leaf": leaf, "sig": string(bytesOf(sig))})
	require.NoError(r.t, err)
	status, _, body = r.send(http.MethodPost, "session", string(open), nil)
	require.Equal(r.t, 200, status, string(body))
	var opened struct{ Token string }
	require.NoError(r.t, json.Unmarshal(body, &opened))
	require.True(r.t, strings.HasPrefix(opened.Token, devices.SessionTokenPrefix))
	return opened.Token
}

// send makes one request to the server: path is below the prefix, and edit
// may change the request before it goes (its credential).
func (r *apiRig) send(method, path, body string, edit func(*http.Request)) (int, http.Header, []byte) {
	r.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, r.srv.URL+Prefix+"/"+path, rd)
	require.NoError(r.t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if edit != nil {
		edit(req)
	}
	resp, err := r.srv.Client().Do(req)
	require.NoError(r.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(r.t, err)
	return resp.StatusCode, resp.Header, raw
}

// as is the edit that sends a request as p.
func as(p *apiPhone) func(*http.Request) {
	return func(req *http.Request) { req.Header.Set("Authorization", "Bearer "+p.token) }
}

// do makes a request as p and returns its status and body.
func (r *apiRig) do(p *apiPhone, method, path, body string) (int, []byte) {
	r.t.Helper()
	status, hdr, raw := r.send(method, path, body, as(p))
	// On every answer, whatever it says.
	require.Equal(r.t, "no-store", hdr.Get("Cache-Control"), path)
	require.Equal(r.t, "nosniff", hdr.Get("X-Content-Type-Options"), path)
	return status, raw
}

// get reads a JSON answer as p into out, and requires a 200. out is set to
// its zero value first: a member the answer leaves out is not the last one's.
func (r *apiRig) get(p *apiPhone, path string, out any) {
	r.t.Helper()
	status, raw := r.do(p, http.MethodGet, path, "")
	require.Equal(r.t, 200, status, "%s: %s", path, raw)
	v := reflect.ValueOf(out).Elem()
	v.Set(reflect.Zero(v.Type()))
	require.NoError(r.t, json.Unmarshal(raw, out), string(raw))
}

// problem reads a refusal.
func problem(t testing.TB, raw []byte) Problem {
	t.Helper()
	var p Problem
	require.NoError(t, json.Unmarshal(raw, &p), string(raw))
	require.NotEmpty(t, p.Reason, string(raw))
	return p
}

// refused requires that a request as p is refused with the word.
func (r *apiRig) refused(p *apiPhone, method, path, body string, want word) Problem {
	r.t.Helper()
	status, raw := r.do(p, method, path, body)
	got := problem(r.t, raw)
	require.Equal(r.t, want.Reason, got.Reason, "%s %s: %s", method, path, raw)
	require.Equal(r.t, want.Status, status, "%s %s: %s", method, path, raw)
	return got
}

var errAPIBoom = errors.New("the fixture's store fell over: secret detail a phone must never read")

// running is how many requests of the phone are in flight.
func (h *Handler) running(device string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.inFlight[device]
}

// dial opens a TLS connection to the server, for a client that speaks HTTP
// badly on purpose.
func (r *apiRig) dial() *tls.Conn {
	r.t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(r.srv.Certificate())
	conn, err := tls.Dial("tcp", r.srv.Listener.Addr().String(), &tls.Config{RootCAs: pool, ServerName: "example.com"})
	require.NoError(r.t, err)
	r.t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// devicesPhone is p as the edge marks its requests.
func devicesPhone(p *apiPhone) devices.Phone { return devices.Phone{DeviceID: p.id} }

// apiPush stands where the push package's handler does: it answers the three
// methods in that handler's shapes and records who asked.
type apiPush struct {
	mu    sync.Mutex
	calls int
	// phones are the devices the handler saw, as devices.PhoneOf named them.
	phones []string
	// deadline says whether the last request carried the door's deadline.
	deadline bool
}

func (a *apiPush) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, _ := devices.PhoneOf(r.Context())
	_, bounded := r.Context().Deadline()
	a.mu.Lock()
	a.calls++
	a.phones = append(a.phones, p.DeviceID)
	a.deadline = bounded
	a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodGet:
		_, _ = w.Write([]byte(`{"registration":null,"last":null,"public_key":"BExample","kinds":["fcm","unifiedpush"]}` + "\n"))
	case http.MethodPost:
		_, _ = w.Write([]byte(`{"kind":"unifiedpush","host":"push.example.org"}` + "\n"))
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *apiPush) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}
