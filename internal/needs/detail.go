package needs

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/jcs"
	"github.com/arctop/seamless/warrant"
)

// Outside is what the one-item read takes from outside the database, each
// from the service that owns it. A nil member leaves its detail out.
type Outside struct {
	// Access returns what the daemon says about access request id as it
	// stands now (approval.Facts: its facts, its warnings, its digest), as
	// facts. One marks every one of them live: the daemon reads them at the
	// moment it is asked, and the item's hash covers the stored request,
	// not them.
	Access func(ctx context.Context, id string) ([]Fact, error)
	// HeldDiff returns a held write's content against the file it would
	// replace, as it stands now: one line each, led by "+", "-" or a space,
	// unchanged runs folded; cut says there were more lines than it
	// returns. No lines for a write that replaces nothing or changes
	// nothing.
	HeldDiff func(ctx context.Context, h store.HeldWrite) (lines []string, cut bool, err error)
	// Note reads a note's file as it stands now.
	Note func(ctx context.Context, n core.Note) (core.Note, error)
}

// DetailMax bounds a whole text in a detail fact (a held write's content, a
// plan's body, a proposed task's body, a warrant's justification), in bytes.
const DetailMax = 16 << 10

// One reads the item id names: the item List builds, by the same reads and
// with the same hash, and its Detail, read for it alone. It is false when
// nothing by that id waits. The reads of the list are a fixed number; the
// detail adds at most three statements and one file read.
//
// Each detail fact is bound or live (Fact.Live). Bound: it is a function of
// something the hash covers through a digest, and One checks that where the
// thing is read again (a plan's body against the note's content hash, a
// warrant's bytes against its hash); what fails the check is given live.
// Live: read now, shown, bound by nothing.
//
//   - access: live, all of Outside.Access.
//   - held: "text", the whole content, secrets blanked and hidden
//     characters spelled out (bound, by "sum"); "diff", against the file as
//     it stands (live).
//   - locks: "aliases" and "projects" (bound, by "sum").
//   - gates: "holds", every task the gate holds directly (bound, by the
//     holds fact); "chain", every unfinished task further down (live).
//   - proposed: "text", the whole body (bound, by "content_hash").
//   - warrants: "target", "params", "objects", "preconditions", "scope",
//     "attachments", "issued", "nonce", "justification", from the canonical
//     bytes (bound, by "warrant_hash").
//   - plans: "body", the note's body (bound, by "sum"); "steps", the plan's
//     steps by status (live).
//   - lapsed, unclaimed: "lease_expires", "holder_status", "holder_seen",
//     "holder_last_event", "last_transition" (live).
//
// The other kinds have no detail: their evidence is the whole of them.
func (r Reader) One(ctx context.Context, src Sources, id string) (Item, bool) {
	_, it, ok := r.ListOne(ctx, src, id)
	return it, ok
}

// ListOne is List and One over one read of the queues: the list, and the
// item id names with its Detail, false when nothing by that id waits. An
// empty id reads the list alone.
func (r Reader) ListOne(ctx context.Context, src Sources, id string) (Result, Item, bool) {
	return r.ListWith(ctx, src, func(Result) string { return id })
}

// ListWith is ListOne for a surface that chooses the open item from the
// list itself (Home opens the first row of its own order when the address
// names none): pick is handed the sealed list and names the item to open,
// "" for none. The queues are read once for both, so the row and the open
// item are the same item with the same hash.
func (r Reader) ListWith(ctx context.Context, src Sources, pick func(Result) string) (Result, Item, bool) {
	rw := r.read(ctx, src)
	out := Result{Items: r.items(rw), Others: rw.others}
	for i := range out.Items {
		if err := out.Items[i].Seal(); err != nil {
			r.failed("item hash", err)
		}
	}
	id := pick(out)
	if id == "" {
		return out, Item{}, false
	}
	one, found := out.Item(id)
	if !found {
		return out, Item{}, false
	}
	one.Detail = r.detail(ctx, rw, one)
	return out, one, true
}

// Text is a whole stored text as a detail fact: as stored, lines kept, cut
// to DetailMax bytes (Cut), invalid UTF-8 replaced (Altered).
func Text(name, text string) Fact {
	f := Fact{Name: name, Words: true}
	if len(text) > DetailMax {
		cut := DetailMax
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text, f.Cut = text[:cut], true
	}
	if !utf8.ValidString(text) {
		text, f.Altered = strings.ToValidUTF8(text, "\uFFFD"), true
	}
	f.Value = text
	return f
}

// live marks facts as live.
func live(all []Fact) []Fact {
	for i := range all {
		all[i].Live = true
	}
	return all
}

func find[T any](rows []T, ok func(T) bool) (T, bool) {
	if i := slices.IndexFunc(rows, ok); i >= 0 {
		return rows[i], true
	}
	var zero T
	return zero, false
}

// detail reads it's detail. A read that fails costs its facts alone.
func (r Reader) detail(ctx context.Context, rw rows, it Item) []Fact {
	switch it.Kind {
	case Access:
		if r.Outside.Access == nil {
			return nil
		}
		all, err := r.Outside.Access(ctx, it.Thing)
		if err != nil {
			r.failed("access request facts", err)
			return nil
		}
		return live(facts(all...))
	case Held:
		h, ok := find(rw.held, func(h store.HeldWrite) bool { return h.ID == it.Thing })
		if !ok {
			return nil
		}
		return r.heldDetail(ctx, h)
	case Locks:
		l, ok := find(rw.locks, func(l core.RepoLock) bool { return l.ID == it.Thing })
		if !ok {
			return nil
		}
		aliases := make([]string, 0, len(l.Aliases))
		for _, a := range l.Aliases {
			aliases = append(aliases, string(a.Kind)+" "+a.Alias)
		}
		return facts(list("aliases", aliases), list("projects", l.Projects))
	case Gates:
		t, ok := find(rw.gates, func(t core.Task) bool { return t.ID == it.Thing })
		if !ok {
			return nil
		}
		return r.gateDetail(ctx, rw, t)
	case Proposed:
		t, ok := find(rw.proposed, func(t core.Task) bool { return t.ID == it.Thing })
		if !ok {
			return nil
		}
		return facts(Text("text", t.Body))
	case Warrants:
		w, ok := find(rw.warrants, func(w store.Warrant) bool { return w.ID == it.Thing })
		if !ok {
			return nil
		}
		return r.warrantDetail(w)
	case Plans:
		n, ok := find(rw.plans, func(n core.Note) bool { return n.ID == it.Thing })
		if !ok {
			return nil
		}
		return r.planDetail(ctx, n, it.Value("plan"))
	case Lapsed, Unclaimed:
		t, ok := find(slices.Concat(rw.lapsed, rw.unclaimed), func(t core.Task) bool { return t.ID == it.Thing })
		if !ok {
			return nil
		}
		return r.claimDetail(ctx, t)
	}
	return nil
}

func (r Reader) heldDetail(ctx context.Context, h store.HeldWrite) []Fact {
	// As the held page shows it: what looks like a secret blanked, every
	// hidden character spelled out.
	out := facts(Text("text", screening.RevealHidden(screening.RedactSecrets(h.Content))))
	out = append(out, r.heldEffect(ctx, h)...)
	if r.Outside.HeldDiff == nil {
		return out
	}
	lines, cut, err := r.Outside.HeldDiff(ctx, h)
	if err != nil {
		r.failed("held write diff", err)
		return out
	}
	for i, l := range lines {
		lines[i] = strings.ToValidUTF8(l, "\uFFFD")
	}
	diff := list("diff", lines)
	diff.Cut = cut
	return append(out, live(facts(diff))...)
}

// heldEffect is what releasing a held write does besides landing its text:
// the item it acts on, that it replaces what the item holds or moves it, the
// memory it retires, and the kind of gardener proposal it applies.
func (r Reader) heldEffect(ctx context.Context, h store.HeldWrite) []Fact {
	write := h.Op == store.HeldOpWrite
	replaces, moves := "", ""
	if write && h.BaseHash != "" {
		replaces = "yes"
	}
	if write && h.DetailValue("from_path") != "" {
		moves = cmp.Or(h.Project, "global")
	}
	retires, err := store.HeldSupersedes(ctx, r.DB, h, r.visible)
	if err != nil {
		r.failed("the memory a held write retires", err)
	}
	return facts(text("item", h.ItemID), text("replaces", replaces), text("moves_to", moves), text("supersedes", retires),
		text("proposal_kind", h.DetailValue("proposal_kind")))
}

// gateDetail names everything the gate holds directly, and the unfinished
// tasks further down: one statement (store.TaskGraph).
func (r Reader) gateDetail(ctx context.Context, rw rows, t core.Task) []Fact {
	out := facts(list("holds", rw.holds[t.ID]))
	graph, err := store.TaskGraph(ctx, r.DB, []string{t.ID})
	if err != nil {
		r.failed("gate chain", err)
		return out
	}
	// Down from the gate: every task that waits on it, through the tasks
	// that wait on those. The read returns them oldest first, so a pass per
	// level reaches all of them.
	reached := map[string]bool{t.ID: true}
	for grew := true; grew; {
		grew = false
		for _, g := range graph {
			if reached[g.ID] || g.Status.Closed() || !slices.ContainsFunc(g.DependsOn, func(id string) bool { return reached[id] }) {
				continue
			}
			reached[g.ID], grew = true, true
		}
	}
	var chain []string
	for _, g := range graph {
		if g.ID != t.ID && reached[g.ID] && r.visible(g.ProjectSlug) {
			chain = append(chain, string(g.Status)+" "+oneLine(g.Title))
		}
	}
	return append(out, live(facts(list("chain", chain)))...)
}

// oneLine is a title on one line of plain text.
func oneLine(title string) string {
	clean, _, _ := plain(title, WordsMax)
	return clean
}

// warrantDetail reads the warrant's own bytes. They are bound by the
// warrant's hash, which the item carries; bytes that are not what the hash
// names, or that do not parse, give no detail.
func (r Reader) warrantDetail(w store.Warrant) []Fact {
	sum := sha256.Sum256(w.Canonical)
	if hex.EncodeToString(sum[:]) != w.Hash {
		r.failed("warrant detail", fmt.Errorf("warrant %s: the stored bytes are not what its hash names", w.ID))
		return nil
	}
	p, err := warrant.ParseWarrant(w.Canonical)
	if err != nil {
		r.failed("warrant detail", err)
		return nil
	}
	pairs := func(m map[string]string) []string {
		out := make([]string, 0, len(m))
		for k, v := range m {
			out = append(out, k+"="+v)
		}
		slices.Sort(out)
		return out
	}
	params := make([]string, 0, len(p.Params))
	for k, v := range p.Params {
		b, err := jcs.Encode(map[string]any{"v": v})
		if err != nil {
			continue
		}
		params = append(params, k+"="+strings.TrimSuffix(strings.TrimPrefix(string(b), `{"v":`), "}"))
	}
	slices.Sort(params)
	var scope, attachments []string
	if s := p.Scope; s != nil {
		for _, a := range s.Accounts {
			scope = append(scope, "account="+a)
		}
		for _, a := range s.Projects {
			scope = append(scope, "project="+a)
		}
		for _, a := range s.Plans {
			scope = append(scope, "plan="+a)
		}
		scope = append(scope, "session_budget="+strconv.FormatInt(s.SessionBudget, 10),
			"urgent="+strconv.FormatBool(s.Urgent), "renewal_period_s="+strconv.FormatInt(s.RenewalPeriodS, 10))
	}
	for _, a := range p.Attachments {
		attachments = append(attachments, a.Note+" sha256:"+a.SHA256)
	}
	return facts(
		list("target", pairs(p.Target)), list("params", params), list("objects", pairs(p.Objects)),
		list("preconditions", p.Preconditions), list("scope", scope), text("chain", p.Chain), text("renews", p.Renews),
		list("attachments", attachments), at("issued", p.IssuedAt), text("nonce", p.Nonce),
		text("principal", p.Requester.Principal), Text("justification", p.Justification),
	)
}

func (r Reader) planDetail(ctx context.Context, n core.Note, slug string) []Fact {
	var out []Fact
	if r.Outside.Note != nil {
		full, err := r.Outside.Note(ctx, n)
		switch {
		case err != nil:
			r.failed("plan note", err)
		case full.ContentHash == n.ContentHash:
			out = facts(Text("body", full.Body))
		default:
			// The file moved on since the index read it: the body is the
			// file's, and the item's sum does not name it.
			out = live(facts(Text("body", full.Body)))
		}
	}
	graph, err := store.PlanGraph(ctx, r.DB, n.Project, slug)
	if err != nil {
		r.failed("plan steps", err)
		return out
	}
	count := map[core.TaskStatus]int{}
	for _, t := range graph {
		if t.ProjectSlug == n.Project && t.PlanSlug == slug {
			count[t.Status]++
		}
	}
	var steps []string
	for _, st := range core.TaskStatuses {
		if count[st] > 0 {
			steps = append(steps, string(st)+" "+strconv.Itoa(count[st]))
		}
	}
	return append(out, live(facts(list("steps", steps)))...)
}

// claimDetail reads the holder's session, its last event and the task's last
// transition: three statements.
func (r Reader) claimDetail(ctx context.Context, t core.Task) []Fact {
	var out []Fact
	if t.LeaseExpiresAt != nil {
		out = append(out, at("lease_expires", *t.LeaseExpiresAt))
	}
	if t.ClaimedBy != "" {
		if s, ok, err := store.SessionByID(ctx, r.DB, t.ClaimedBy); err != nil {
			r.failed("claim holder", err)
		} else if ok {
			out = append(out, text("holder_status", string(s.Status)), at("holder_seen", s.UpdatedAt))
		}
		last, err := events.NewRecorder(r.DB).LatestBySession(ctx, t.ClaimedBy, nil, 1)
		if err != nil {
			r.failed("claim holder's last event", err)
		} else if len(last) == 1 {
			e := at("holder_last_event", last[0].TS)
			e.Value = string(last[0].Kind)
			out = append(out, e)
		}
	}
	moves, err := store.TaskTransitions(ctx, r.DB, t.ID, 1)
	if err != nil {
		r.failed("task history", err)
	} else if len(moves) == 1 {
		out = append(out, at("last_transition", moves[0].TS))
	}
	return live(facts(out...))
}
