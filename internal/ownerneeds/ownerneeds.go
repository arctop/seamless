// Package ownerneeds says what waits on the owner, once for every surface
// that counts it: the console's Home and its badge (navCounts), the badge
// frame its pages take from the event stream (sse.go),
// and the NEEDS YOU line of the owner's own briefings (internal/retrieve).
//
// It holds the predicates (GateOpen, Reason, LooseClaim, PlanAwaits,
// ConversationAwaits, DeviceAwaits), the rule of which queues exist on a
// daemon (SourcesFor), and the count by kind (Reader.Count). Kinds is the one
// table of what counts: something waits on the owner for each of them, and
// Home's badge, the console's only counted one, is all of them added up. A
// count carries kinds and numbers, never a name, a title or a project.
//
// The items themselves (who asks, the evidence, the decisions and the proof
// each takes, a content hash) are internal/needs, which reads these
// predicates and is held equal to this count: a count runs on every page and
// never builds evidence.
//
// It is a leaf of the domain layer: it imports neither the console nor
// internal/retrieve, which both read it, nor internal/needs.
package ownerneeds

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// The kinds, by the keys the console's needs model has for them.
const (
	Gates     = "gates"             // gates waiting on the owner
	Access    = "access"            // access requests
	Held      = "held"              // writes held for the owner's review
	Locks     = "lock-declarations" // repo lock declarations
	Proposed  = "step-approval"     // proposed tasks
	Warrants  = "warrant-signature" // warrants waiting for a signature
	Plans     = "plan-approval"     // captured plans awaiting approval
	Lapsed    = "claims-lapsed"     // claims whose lease ran out
	Unclaimed = "claims-unclaimed"  // tasks in progress with no claim

	Conversation = "board-conversation" // board conversations requested across a fence
	Device       = "device-pairing"     // device pairings waiting for the owner's passkey
)

// Kinds is every kind.
var Kinds = []string{Gates, Access, Held, Locks, Proposed, Warrants, Plans, Lapsed, Unclaimed, Conversation, Device}

// Owner is who a gate waits on when it waits on the owner.
const Owner = "owner"

// The reasons a task waits on the owner (Reason).
const (
	ReasonGate      = "gate"      // a gate on the owner (GateOpen)
	ReasonLapsed    = "lapsed"    // a claim whose lease ran out (LooseClaim)
	ReasonClaimless = "claimless" // in progress with no claim (LooseClaim)
)

// GateOpen reports whether t waits on the owner through a gate: a gate not
// yet closed, or a step not yet closed whose own gate is open, whose gate
// names the owner. A step counts while it is open and while it is in
// progress, whatever became of its claim: an agent that needs the owner's
// answer gates the step it holds, keeps its claim and waits, and that wait is
// what the count is for. A done or dropped step never counts. A step held
// only by a gate it depends on is counted through that gate.
func GateOpen(t core.Task) bool {
	if t.Status != core.TaskOpen && t.Status != core.TaskInProgress {
		return false
	}
	return (t.IsGate() || t.Gate.Open()) && core.GateWhoMatches(t.Gate.Who, Owner)
}

// Reason says why t waits on the owner, once: the gate on the owner first
// (GateOpen), else its loose claim (LooseClaim), else "". A step in progress
// whose own gate waits on the owner is one thing to answer, whatever became
// of its holder's claim: it is a gate, and never also a lapsed or claimless
// claim.
func Reason(t core.Task, now time.Time) string {
	if GateOpen(t) {
		return ReasonGate
	}
	return LooseClaim(t, now)
}

// LooseClaim names the claim no live agent carries: "lapsed" for a task in
// progress whose holder's lease ran out, "claimless" for one in progress that
// no claim names, and "" for every other task -- a live claim is none,
// whether or not its holder is still live (core.Task.ClaimLive, the lease
// boundary included). A gate is never claimed: one someone marked in progress
// stays with the gates (GateOpen), or it would be counted twice. A step in
// progress whose own gate waits on the owner can still name a loose claim
// here; what counts takes it as the gate alone (Reason).
func LooseClaim(t core.Task, now time.Time) string {
	switch {
	case t.Status != core.TaskInProgress, t.IsGate():
		return ""
	case t.ClaimedBy == "":
		return ReasonClaimless
	case !t.ClaimLive(now):
		return ReasonLapsed
	}
	return ""
}

// PlanAwaits reports whether a captured plan waits on the owner's approval:
// it was presented, and it has a slug to approve it by.
func PlanAwaits(n core.Note) bool {
	return plans.StatusFromTags(n.Tags) == plans.StatusPresented && plans.SlugFromTags(n.Tags) != ""
}

// ConversationAwaits reports whether a board conversation waits on the owner
// at now: an agent asked for it and nobody answered yet. A message on the
// board is no such request, whoever it names.
func ConversationAwaits(c store.BoardConversation, now time.Time) bool {
	return c.StateAt(now) == store.BoardConversationRequested
}

// DeviceAwaits reports whether a paired device waits on the owner's passkey
// at now: a pairing that waits, or a relay inPlace names (one its one-time
// code alone paired, approved where it stands). A nil inPlace names none.
//
// A phone never does, whatever its state: a waiting phone is approved in a
// terminal on the server and by nothing else, so it is no item on Home and
// no number in any count. The Devices page lists it with the command.
func DeviceAwaits(d store.Device, now time.Time, inPlace func(store.Device) bool) bool {
	if d.Kind == store.DevicePhoneKind {
		return false
	}
	switch d.StatusAt(now) {
	case store.DevicePending:
		return true
	case store.DeviceActive:
		return inPlace != nil && inPlace(d)
	}
	return false
}

// Daemon is what the config and the wiring say about the owner's queues; the
// optional features say the rest (SourcesFor). The zero value is a daemon
// without peer_auth and without access requests.
type Daemon struct {
	Locked     bool // peer_auth's approvals are wired: access requests wait
	Grants     bool // read grants are wired; they are on as features.RequestsOn says
	Requests   bool // isolation.requests, from the file or the environment
	Restricted bool // restricted accounts, whose proposals are held for the owner
	Warrants   bool // warrants are wired (only under peer_auth)

	Conversations bool                    // board conversations can be decided (only under peer_auth)
	Devices       bool                    // a pairing waits for the owner's passkey (a server that pairs devices, under peer_auth)
	InPlace       func(store.Device) bool // the relays approved in place; nil names none
}

// Sources says which queues exist: one that does not is never read.
type Sources struct {
	Access    bool
	Held      bool // every held write (write screening is on)
	Proposals bool // the restricted accounts' proposals alone (it is off)
	Locks     bool
	Proposed  bool
	Warrants  bool

	Conversations bool                    // requested board conversations (the message board is on)
	Devices       bool                    // device pairings
	InPlace       func(store.Device) bool // DeviceAwaits' inPlace
}

// SourcesFor is the queues that exist on d under feats, the effective
// features of the request.
func SourcesFor(feats config.Features, d Daemon) Sources {
	held := features.Enabled(feats, features.Screening)
	return Sources{
		Access:    d.Locked || (d.Grants && features.RequestsOn(d.Requests, feats)),
		Held:      held,
		Proposals: !held && d.Restricted,
		Locks:     features.Enabled(feats, features.RepoLocks),
		Proposed:  features.Enabled(feats, features.FamilyFences),
		Warrants:  d.Warrants && features.Enabled(feats, features.Warrants),

		Conversations: d.Conversations && features.Enabled(feats, features.MessageBoard),
		Devices:       d.Devices, InPlace: d.InPlace,
	}
}

// Counts is how many things of each kind wait on the owner. A kind with
// nothing waiting is absent.
type Counts map[string]int

// Total is the kinds named added up.
func (c Counts) Total(kinds ...string) int {
	n := 0
	for _, kind := range kinds {
		n += c[kind]
	}
	return n
}

func (c Counts) add(kind string, n int) {
	if n > 0 {
		c[kind] += n
	}
}

// Reader counts.
type Reader struct {
	DB  *sql.DB
	Now time.Time
	// Visible judges a row by its project. Nil keeps every row: the console
	// reads through a handle that hides what its request may not see
	// (store.OpenView). A caller on the daemon's own handle passes its
	// view's rule (access.Visible). Access requests, lock declarations and
	// device pairings are not judged by it, as that handle does not: they are
	// the owner's own queues, and only their number is said here.
	Visible func(project string) bool
	// Failed is told of a read that failed. Its kinds count nothing: a
	// failed read costs its count, never the caller's page or briefing.
	Failed func(what string, err error)
}

// Count counts what waits on the owner in src, kind by kind, and returns when
// the next live claim's lease runs out (zero when none does): no event says
// that a claim lapsed, so a surface that stays open counts again then.
func (r Reader) Count(ctx context.Context, src Sources) (Counts, time.Time) {
	out := Counts{}
	var lapse time.Time
	if tasks, err := store.OwnerQueueTasks(ctx, r.DB); err != nil {
		r.failed("task queue", err)
	} else {
		for _, t := range tasks {
			if !r.visible(t.ProjectSlug) {
				continue
			}
			switch Reason(t, r.Now) {
			case ReasonGate:
				out.add(Gates, 1)
			case ReasonLapsed:
				out.add(Lapsed, 1)
			case ReasonClaimless:
				out.add(Unclaimed, 1)
			default:
				if end := t.LeaseExpiresAt; end != nil && t.ClaimLive(r.Now) && (lapse.IsZero() || end.Before(lapse)) {
					lapse = *end
				}
			}
		}
	}
	if src.Proposed {
		tasks, err := store.AllProposedTasks(ctx, r.DB)
		count(r, out, Proposed, "proposed tasks", tasks, err, func(t core.Task) bool { return r.visible(t.ProjectSlug) })
	}
	captures, err := store.NotesByTag(ctx, r.DB, "", plans.TagPlan)
	count(r, out, Plans, "plans awaiting approval", captures, err, func(n core.Note) bool { return PlanAwaits(n) && r.visible(n.Project) })
	switch {
	case src.Held && r.Visible == nil:
		n, err := store.CountPendingHolds(ctx, r.DB)
		r.number(out, Held, "held writes", n, err)
	case src.Held, src.Proposals:
		holds, err := store.HeldWrites(ctx, r.DB, store.HeldStatusHeld, 0)
		count(r, out, Held, "held writes", holds, err, func(h store.HeldWrite) bool {
			return (src.Held || screening.IsProposal(h.Reasons)) && r.visible(h.Project)
		})
	}
	if src.Access {
		pending, err := store.PendingAccessApprovals(ctx, r.DB, r.Now)
		r.number(out, Access, "access requests", len(pending), err)
	}
	if src.Warrants {
		rows, err := store.WarrantsAwaitingSignature(ctx, r.DB, r.Now)
		count(r, out, Warrants, "warrants awaiting a signature", rows, err, func(w store.Warrant) bool { return r.visible(w.Project) })
	}
	if src.Locks {
		_, waiting, err := store.CountRepoLocks(ctx, r.DB)
		r.number(out, Locks, "lock declarations", waiting, err)
	}
	if src.Conversations {
		asked, err := store.PendingBoardConversations(ctx, r.DB, r.Now)
		count(r, out, Conversation, "board conversations", asked, err, func(c store.BoardConversation) bool {
			return ConversationAwaits(c, r.Now) && r.visible(c.Project) && r.visible(c.Requester.Home)
		})
	}
	if src.Devices {
		devices, err := store.ListDevices(ctx, r.DB)
		count(r, out, Device, "device pairings", devices, err, func(d store.Device) bool { return DeviceAwaits(d, r.Now, src.InPlace) })
	}
	return out, lapse
}

func (r Reader) visible(project string) bool { return r.Visible == nil || r.Visible(project) }

func (r Reader) failed(what string, err error) {
	if r.Failed != nil {
		r.Failed(what, err)
	}
}

// number counts n things of kind, unless its read failed.
func (r Reader) number(out Counts, kind, what string, n int, err error) {
	if err != nil {
		r.failed(what, err)
		return
	}
	out.add(kind, n)
}

// count counts the rows of kind that waits accepts, unless its read failed.
func count[T any](r Reader, out Counts, kind, what string, rows []T, err error, waits func(T) bool) {
	r.number(out, kind, what, len(slices.DeleteFunc(rows, func(row T) bool { return !waits(row) })), err)
}
