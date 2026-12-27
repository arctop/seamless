package needs

import (
	"context"
	"database/sql"
	"encoding/hex"
	"slices"
	"strconv"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// Sources says which queues exist: one that does not is never read. The
// blocking queues are ownerneeds.Sources, as the count reads them.
type Sources struct {
	ownerneeds.Sources
	// Mishaps and Gardener ask for the two review items. A surface that
	// draws those reviews itself leaves them off.
	Mishaps  bool
	Gardener bool
}

// Reader builds the items.
type Reader struct {
	DB  *sql.DB
	Now time.Time
	// Tier is what the daemon's configuration says about proofs.
	Tier Tier
	// Visible judges a row by its project, as ownerneeds.Reader.Visible
	// does: nil keeps every row, for a caller whose handle already hides
	// what it may not see. Access requests, lock declarations and device
	// pairings are the owner's own queues and are not judged by it.
	Visible func(project string) bool
	// Failed is told of a read that failed. Its kinds have no items: a
	// failed read costs its kind, never the caller's page.
	Failed func(what string, err error)
	// Outside is what One reads from outside the database. List reads none
	// of it.
	Outside Outside
}

// Result is what waits, as items, and what the same reads say beside them.
type Result struct {
	// Items is every item, in the order of Kinds; within a kind, in its
	// queue's own order.
	Items []Item
	// Others is the gates that wait on someone else, oldest queue order:
	// not items (they do not wait on the owner), named for the surfaces
	// that list them beside the owner's.
	Others []core.Task
}

// Blocking counts the blocking items by kind: what ownerneeds.Reader.Count
// says, from the items themselves.
func (r Result) Blocking() ownerneeds.Counts {
	out := ownerneeds.Counts{}
	for _, it := range r.Items {
		if it.Blocks {
			out[it.Kind]++
		}
	}
	return out
}

// Of returns the items of kind, in order.
func (r Result) Of(kind string) []Item {
	var out []Item
	for _, it := range r.Items {
		if it.Kind == kind {
			out = append(out, it)
		}
	}
	return out
}

// Item returns the item id names, and whether it waits.
func (r Result) Item(id string) (Item, bool) {
	for _, it := range r.Items {
		if it.ID == id {
			return it, true
		}
	}
	return Item{}, false
}

// rows is what the queues hold, as read.
type rows struct {
	access        []store.AccessApproval
	held          []store.HeldWrite
	locks         []core.RepoLock
	gates         []core.Task // on the owner, oldest first
	holds         map[string][]string
	others        []core.Task
	proposed      []core.Task
	warrants      []store.Warrant
	plans         []core.Note
	lapsed        []core.Task
	unclaimed     []core.Task
	conversations []store.BoardConversation
	devices       []store.Device
	inPlace       map[string]bool
	mishaps       int
	mishapsSince  time.Time
	proposals     int
	names         map[string]store.SessionRef
}

// List reads what waits on the owner in src and builds its items, each
// sealed. It takes a fixed number of reads, whatever waits: one or two per
// queue, and one for the names of every session the items name.
func (r Reader) List(ctx context.Context, src Sources) Result {
	rw := r.read(ctx, src)
	out := Result{Items: r.items(rw), Others: rw.others}
	for i := range out.Items {
		if err := out.Items[i].Seal(); err != nil {
			r.failed("item hash", err)
		}
	}
	return out
}

func (r Reader) visible(project string) bool { return r.Visible == nil || r.Visible(project) }

func (r Reader) failed(what string, err error) {
	if r.Failed != nil {
		r.Failed(what, err)
	}
}

func keep[T any](rows []T, ok func(T) bool) []T {
	return slices.DeleteFunc(rows, func(row T) bool { return !ok(row) })
}

func (r Reader) read(ctx context.Context, src Sources) rows {
	var rw rows
	db := r.DB
	if src.Access {
		pending, err := store.PendingAccessApprovals(ctx, db, r.Now)
		if err != nil {
			r.failed("access requests", err)
		}
		rw.access = pending
	}
	if src.Held || src.Proposals {
		holds, err := store.HeldWrites(ctx, db, store.HeldStatusHeld, 0)
		if err != nil {
			r.failed("held writes", err)
		}
		rw.held = keep(holds, func(h store.HeldWrite) bool {
			return (src.Held || screening.IsProposal(h.Reasons)) && r.visible(h.Project)
		})
	}
	if src.Locks {
		locks, err := store.ListRepoLocks(ctx, db)
		if err != nil {
			r.failed("lock declarations", err)
		}
		rw.locks = keep(locks, func(l core.RepoLock) bool { return l.State == core.RepoLockRequested })
	}
	r.readTasks(ctx, &rw)
	if src.Proposed {
		tasks, err := store.AllProposedTasks(ctx, db)
		if err != nil {
			r.failed("proposed tasks", err)
		}
		rw.proposed = keep(tasks, func(t core.Task) bool { return r.visible(t.ProjectSlug) })
	}
	if src.Warrants {
		ws, err := store.WarrantsAwaitingSignature(ctx, db, r.Now)
		if err != nil {
			r.failed("warrants awaiting a signature", err)
		}
		rw.warrants = keep(ws, func(w store.Warrant) bool { return r.visible(w.Project) })
	}
	captures, err := store.NotesByTag(ctx, db, "", plans.TagPlan)
	if err != nil {
		r.failed("plans awaiting approval", err)
	}
	rw.plans = keep(captures, func(n core.Note) bool { return ownerneeds.PlanAwaits(n) && r.visible(n.Project) })
	if src.Conversations {
		cs, err := store.ListBoardConversations(ctx, db, 0)
		if err != nil {
			r.failed("board conversations", err)
		}
		rw.conversations = keep(cs, func(c store.BoardConversation) bool {
			return ownerneeds.ConversationAwaits(c, r.Now) && r.visible(c.Project) && r.visible(c.Requester.Home)
		})
	}
	if src.Devices {
		ds, err := store.ListDevices(ctx, db)
		if err != nil {
			r.failed("device pairings", err)
		}
		rw.inPlace = map[string]bool{}
		rw.devices = keep(ds, func(d store.Device) bool {
			waits := ownerneeds.DeviceAwaits(d, r.Now, src.InPlace)
			if waits && d.StatusAt(r.Now) == store.DeviceActive {
				rw.inPlace[d.ID] = true
			}
			return waits
		})
	}
	if src.Mishaps {
		since, _, err := store.MishapsReviewedAt(ctx, db)
		if err != nil {
			since = time.Time{}
		}
		n, err := store.CountMishapsAfter(ctx, db, since)
		if err != nil {
			r.failed("mishaps to review", err)
		}
		rw.mishaps, rw.mishapsSince = n, since
	}
	if src.Gardener {
		n, err := store.CountPendingProposals(ctx, db)
		if err != nil {
			r.failed("gardener proposals", err)
		}
		rw.proposals = n
	}
	r.readNames(ctx, &rw)
	return rw
}

// readTasks reads the three sets a task can wait on the owner from (the ones
// store.OwnerQueueTasks counts over) and sorts each task once, as
// ownerneeds.Reason does: the gate on the owner first, else its loose claim.
func (r Reader) readTasks(ctx context.Context, rw *rows) {
	gates, err := store.AllGateTasks(ctx, r.DB)
	if err != nil {
		r.failed("task queue", err)
		return
	}
	gated, err := store.AllGatedTasks(ctx, r.DB)
	if err != nil {
		r.failed("task queue", err)
		return
	}
	started, err := store.AllTasksByStatus(ctx, r.DB, core.TaskInProgress)
	if err != nil {
		r.failed("task queue", err)
		return
	}
	rw.holds = map[string][]string{}
	for _, b := range gated {
		if !r.visible(b.Task.ProjectSlug) {
			continue
		}
		for _, by := range b.Blockers {
			rw.holds[by.ID] = append(rw.holds[by.ID], b.Task.Title)
		}
	}
	for _, b := range slices.Concat(gates, gated) {
		t := b.Task
		// A gate is open until it closes; a step waits on its own gate only
		// while that gate is open.
		if (!t.IsGate() && !t.Gate.Open()) || !r.visible(t.ProjectSlug) {
			continue
		}
		if ownerneeds.GateOpen(t) {
			rw.gates = append(rw.gates, t)
		} else {
			rw.others = append(rw.others, t)
		}
	}
	for _, t := range started {
		if !r.visible(t.ProjectSlug) {
			continue
		}
		// The gates in progress are among gates already.
		switch ownerneeds.Reason(t, r.Now) {
		case ownerneeds.ReasonGate:
			if !t.IsGate() {
				rw.gates = append(rw.gates, t)
			}
		case ownerneeds.ReasonLapsed:
			rw.lapsed = append(rw.lapsed, t)
		case ownerneeds.ReasonClaimless:
			rw.unclaimed = append(rw.unclaimed, t)
		}
	}
	slices.SortStableFunc(rw.gates, func(a, b core.Task) int { return a.CreatedAt.Compare(b.CreatedAt) })
}

// readNames reads, once, the name of every session the rows name. A session
// the handle does not show stays unnamed.
func (r Reader) readNames(ctx context.Context, rw *rows) {
	var ids []string
	add := func(id string) {
		if id != "" {
			ids = append(ids, id)
		}
	}
	for _, a := range rw.access {
		add(a.SessionID)
	}
	for _, h := range rw.held {
		add(h.SessionID)
	}
	for _, l := range rw.locks {
		add(l.CreatedBy)
	}
	for _, t := range slices.Concat(rw.gates, rw.lapsed) {
		add(t.ClaimedBy)
	}
	for _, w := range rw.warrants {
		add(w.RequesterSession)
	}
	for _, c := range rw.conversations {
		add(c.Requester.Session)
		add(c.Suggested)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) == 0 {
		return
	}
	names, err := store.SessionRefs(ctx, r.DB, ids)
	if err != nil {
		r.failed("session names", err)
		return
	}
	rw.names = names
}

// items builds every item of rw, unsealed.
func (r Reader) items(rw rows) []Item {
	var out []Item
	asker := func(session, account string) Asker {
		return Asker{Session: session, Name: rw.names[session].Name, Account: account}
	}
	item := func(kind, sub, thing, project, title string, since time.Time, who Asker, evidence []Fact) Item {
		return Item{
			ID: ItemID(kind, thing), Kind: kind, Thing: thing, Project: project, Blocks: Blocks(kind),
			Since: second(since), Asker: who, Title: title, Evidence: evidence,
			Decisions: DecisionsFor(kind, sub, r.Tier),
		}
	}
	for _, a := range rw.access {
		// A lock's request and its refresh are the lock's; a kind this code
		// does not know keeps its own name, and so no row of a phone's.
		sub := a.Kind
		if a.Kind == store.AccessKindRequest || a.Kind == store.AccessKindRefresh {
			sub = accessLock
		}
		who := asker(a.SessionID, a.Account)
		who.Program = a.Program
		asked := ""
		if sub == store.AccessKindGrant {
			// A lock's request and a move ask no access of their own: a lock
			// and a move open the project to read and write, and a move's row
			// holds the column's default, which says nothing about it.
			asked = a.RequestedAccess
		}
		lease := ""
		if a.Lease > 0 {
			lease = a.Lease.String()
		}
		out = append(out, item(Access, sub, a.ID, a.Project, a.Project, a.RequestedAt, who, facts(
			text("request", sub), text("project", a.Project), text("from_project", a.FromProject),
			text("access", asked), text("lease", lease), text("repo", a.Repo), text("model", a.Model),
			at("expires", a.ExpiresAt), Words("reason", a.Reason), text("sum", accessSum(a)),
		)))
	}
	for _, h := range rw.held {
		proposal := ""
		if screening.IsProposal(h.Reasons) {
			proposal = "yes"
		}
		out = append(out, item(Held, "", h.ID, h.Project, h.Name, h.CreatedAt,
			asker(h.SessionID, h.DetailValue(screening.DetailAccount)), facts(
				text("op", h.Op), text("tool", h.Tool), text("item_kind", h.ItemKind), text("name", h.Name),
				text("memory_kind", string(h.MemoryKind)), list("reasons", h.Reasons), text("proposal", proposal),
				heldWords(h.Content), text("sum", heldSum(h)),
			)))
	}
	for _, l := range rw.locks {
		slots := ""
		if l.Slots > 1 {
			slots = strconv.Itoa(l.Slots)
		}
		out = append(out, item(Locks, "", l.ID, "", l.Title(), l.CreatedAt, asker(l.CreatedBy, l.Account), facts(
			text("lock", string(l.Kind)), text("name", l.Name), text("host", l.Host), list("refs", l.Refs), text("slots", slots),
			text("sum", lockSum(l)),
		)))
	}
	for _, t := range rw.gates {
		who := Asker{Name: t.CreatedBy, Account: t.Account}
		claim := ""
		if t.Status == core.TaskInProgress && !t.IsGate() {
			switch {
			case t.ClaimLive(r.Now):
				claim = "live"
			case t.ClaimedBy != "":
				claim = "lapsed"
			default:
				claim = "none"
			}
			if t.ClaimedBy != "" {
				// The agent that holds the step is the one that waits.
				who = asker(t.ClaimedBy, t.Account)
			}
		}
		holds := rw.holds[t.ID]
		count := ""
		if len(holds) > 0 {
			count = strconv.Itoa(len(holds))
		}
		it := item(Gates, "", t.ID, t.ProjectSlug, t.Title, t.CreatedAt, who, facts(
			text("who", t.Gate.Who), text("what", t.Gate.What), text("status", string(t.Status)), text("claim", claim),
			text("plan", t.PlanSlug), text("holds_count", count), holdsFact(holds),
		))
		if q := Words("question", t.Gate.Decision); q.Value != "" || q.Sum != "" { // words of hidden characters alone are said to be there
			it.Question = &q
		}
		it.Mark = store.GateMark(t.Gate)
		out = append(out, it)
	}
	for _, t := range rw.proposed {
		hash, err := store.TaskContentHash(t)
		if err != nil {
			r.failed("proposed task hash", err)
		}
		out = append(out, item(Proposed, "", t.ID, t.ProjectSlug, t.Title, t.CreatedAt,
			Asker{Name: t.CreatedBy, Account: t.Account}, facts(
				text("plan", t.PlanSlug), list("depends_on", t.DependsOn), text("filed_for", t.Filed.For),
				text("filed_via", t.Filed.Via), text("content_hash", hash), Words("body", t.Body),
			)))
	}
	for _, w := range rw.warrants {
		out = append(out, item(Warrants, "", w.ID, w.Project, w.Action, w.CreatedAt,
			asker(w.RequesterSession, w.RequesterAccount), facts(
				text("warrant", w.Kind), text("catalog", w.Catalog), text("action", w.Action), text("executor", w.Executor),
				text("tier", w.Tier), at("expires", w.ExpiresAt), list("held", w.Held), text("warrant_hash", w.Hash),
				Words("mission", w.Mission),
			)))
	}
	for _, n := range rw.plans {
		slug := plans.SlugFromTags(n.Tags)
		out = append(out, item(Plans, "", n.ID, n.Project, "plan:"+slug, n.Updated, Asker{Account: n.Account}, facts(
			text("plan", slug), text("note", n.Title), Words("opening", n.Description), text("sum", n.ContentHash),
		)))
	}
	claim := func(kind string, t core.Task, since time.Time) Item {
		return item(kind, "", t.ID, t.ProjectSlug, t.Title, since, asker(t.ClaimedBy, t.Account), facts(
			text("plan", t.PlanSlug), at("created", t.CreatedAt),
		))
	}
	for _, t := range rw.lapsed {
		since := t.UpdatedAt
		if t.LeaseExpiresAt != nil {
			since = *t.LeaseExpiresAt
		}
		out = append(out, claim(Lapsed, t, since))
	}
	for _, t := range rw.unclaimed {
		out = append(out, claim(Unclaimed, t, t.UpdatedAt))
	}
	for _, c := range rw.conversations {
		out = append(out, item(Conversation, "", c.ID, c.Project, c.Project, c.RequestedAt,
			asker(c.Requester.Session, c.Requester.Account), facts(
				text("project", c.Project), text("requester_home", c.Requester.Home), text("duration", c.Duration),
				text("suggested", c.Suggested), text("suggested_name", rw.names[c.Suggested].Name), text("reach", c.Reach),
				at("expires", c.RequestExpiresAt), Words("reason", c.Reason), text("sum", conversationSum(c)),
			)))
	}
	for _, d := range rw.devices {
		inPlace, expires := "", at("expires", d.PendingUntil)
		if rw.inPlace[d.ID] {
			inPlace, expires = "yes", Fact{}
		}
		it := item(Device, d.Kind, d.ID, "", d.Name, d.CreatedAt, Asker{}, facts(
			text("device", d.Kind), text("name", d.Name), text("fingerprint", d.Fingerprint), text("in_place", inPlace), expires,
		))
		if rw.inPlace[d.ID] {
			// It is paired already: its denial revokes it, which is the page's.
			onThePage(it.Decisions, Deny)
		}
		out = append(out, it)
	}
	if rw.mishaps > 0 {
		out = append(out, item(Mishaps, "", reviewThing, "", "", rw.mishapsSince, Asker{}, facts(
			text("count", strconv.Itoa(rw.mishaps)), at("reviewed", rw.mishapsSince),
		)))
	}
	if rw.proposals > 0 {
		out = append(out, item(Proposals, "", reviewThing, "", "", time.Time{}, Asker{}, facts(
			text("count", strconv.Itoa(rw.proposals)),
		)))
	}
	return out
}

// What the hash covers, kind by kind. Every fact an item shows is in it, and
// every requester's words in full (Fact.Sum). Beyond that:
//
//   - access: "sum" is the stored request (accessSum): what was asked, for
//     whom, from which process, session, directory and repository, its
//     challenge and what it carries. Outside: the peer's process id, and
//     everything the daemon reads at decision time and the row does not hold
//     (approval.Facts: the project's isolation, the warnings, the relay, the
//     choices offered, and so approval's own digest, which takes a read per
//     request and is a detail of the one-item read, marked live).
//   - held: "sum" is every stored member a release writes or names (heldSum):
//     the operation, the tool, the item, its project, name and kind, the
//     base it was made on, the whole content (a memory's or note's file:
//     description and tags are in it) and the operation's detail (the path,
//     what it supersedes, the account). Outside: nothing a release acts on;
//     the file as it stands now is not the row's (the base hash is).
//   - locks: "sum" is the whole declaration (lockSum): with the facts, every
//     alias and every project whose accounts may hold it. Outside: the
//     lock's holds, queue and landing, which a declaration awaiting approval
//     has none of.
//   - gates: the mark covers who, what and the decision line; the question
//     and the names of everything held are covered in full by their sums.
//     Outside: the task's body and the steps further down the chain (the
//     one-item read shows them, live).
//   - proposed: "content_hash" is the task's content (store.TaskContentHash).
//     Outside: nothing an approval acts on.
//   - warrants: "warrant_hash" is the warrant's canonical bytes. Outside:
//     the catalog it names (by its hash, inside those bytes) and the proofs.
//   - plans: "sum" is the note's stored content hash, the whole file, header
//     and body, as the index holds it (no file read). Outside: the plan's
//     steps and the other notes of its composition.
//   - lapsed, unclaimed: the task's title, plan, holder and when it lapsed
//     or was last written. Outside: the body and the holder's session; the
//     one decision opens the task, and acts on nothing.
//   - board-conversation: "sum" is the request's own members
//     (conversationSum), its challenge and the requester's process with
//     them. Outside: what the owner chooses while approving.
//   - device-pairing: the device's kind, name and key fingerprint. Outside:
//     the pairing code and the account the relay runs as.
//   - mishaps, proposals: a count. Outside: the entries themselves, which
//     their own screens show.

// accessSum is the digest of a stored access request.
func accessSum(a store.AccessApproval) string {
	return Sum(a.ID, a.Kind, a.Project, a.FromProject, a.RequestedAccess, a.Lease.String(),
		hex.EncodeToString(a.Challenge), strconv.FormatUint(uint64(a.PeerUID), 10), a.ProcessKey, a.Program,
		a.SessionID, a.SessionName, a.CWD, a.Repo, a.Model, a.Reason, a.Carry.Home, Sum(a.Carry.Holds...),
		Sum(a.Carry.WriteTo...), a.ConversationClient, a.ConversationID, a.Account, stamp(&a.ExpiresAt))
}

// heldSum is the digest of every stored member of a held write that a
// release writes or names.
func heldSum(h store.HeldWrite) string {
	return Sum(h.Op, h.Tool, h.ItemKind, h.ItemID, h.Project, h.Name, string(h.MemoryKind), h.BaseHash, h.Content,
		sumMap(h.Detail))
}

// heldWords is a held write's content as the item shows it: what looks like
// a secret blanked, as every surface that shows a held write does
// (screening.RedactSecrets), then Words. The digests are of the stored
// content.
func heldWords(content string) Fact {
	f := Words("content", screening.RedactSecrets(content))
	if f.Value != content {
		f.Sum = Sum(content)
	}
	return f
}

// lockSum is the digest of a lock's declaration.
func lockSum(l core.RepoLock) string {
	aliases := make([]string, 0, 2*len(l.Aliases))
	for _, a := range l.Aliases {
		aliases = append(aliases, string(a.Kind), a.Alias)
	}
	return Sum(string(l.Kind), l.Name, l.Host, Sum(l.Refs...), strconv.Itoa(l.Slots), Sum(aliases...), Sum(l.Projects...))
}

// conversationSum is the digest of a conversation request's own members.
func conversationSum(c store.BoardConversation) string {
	return Sum(c.ID, hex.EncodeToString(c.Challenge), c.Project, c.Reason, c.Duration, c.Suggested, c.Reach,
		c.Requester.Session, c.Requester.Account, c.Requester.Home, c.RequesterProcess)
}

// holdsFact names what a gate holds: the first holdsNamed, and when there
// are more, the digest of every name.
func holdsFact(holds []string) Fact {
	f := list("holds", holds[:min(len(holds), holdsNamed)])
	if len(holds) > holdsNamed {
		f.Cut, f.Sum = true, Sum(holds...)
	}
	return f
}

// holdsNamed is how many of the tasks a gate holds an item names; its
// holds_count says how many there are.
const holdsNamed = 5

// reviewThing is the thing a review item stands for: the whole queue.
const reviewThing = "review"
