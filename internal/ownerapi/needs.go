package ownerapi

// What waits on the owner: the list, and one item.
//
// The list is the console's own (Backend.PhoneItems, through the phone's
// reach), in its order, and count is its blocking items: the number Home
// shows for the same reach, from the same call. An item is served as its
// sealed bytes and nothing a signature does not cover: a phone draws "what
// you sign" from those bytes alone.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/notify"
)

const (
	// needsPage and needsPageMax bound a page of the list.
	needsPage, needsPageMax = 50, 200
	// entriesPage and entriesPageMax bound a page of a review's entries: one
	// decision names at most needs.PhoneEntriesMax of them.
	entriesPage, entriesPageMax = needs.PhoneEntriesMax, 100
	// wholeMax bounds a whole text or file an item's detail carries. A longer
	// one is cut, and then no digest holds it.
	wholeMax = 256 << 10
	// wakeWait bounds the read of the wake rows inside a list.
	wakeWait = 5 * time.Second
	// reportsMax bounds the mishap reports an item carries.
	reportsMax = 100
)

// see is the rule of the phone's own view for a wake signal: an item in a
// locked project the phone has not opened is told reduced.
func see(rc approval.PhoneReach) func(project string) bool {
	locked := slices.Clone(rc.Locked)
	return func(project string) bool { return !slices.Contains(locked, project) }
}

// listed is an item as the list carries it.
func listed(it needs.Item) ListedItem {
	out := ListedItem{ID: it.ID, Blocks: it.Blocks}
	sealed, err := it.Sealed()
	if err != nil || it.Hash == "" {
		// No canonical form (invalid UTF-8): it waits and counts, and a phone
		// can neither draw nor decide it.
		out.Unsealed = true
		return out
	}
	out.Sealed = bytesOf(sealed)
	return out
}

// stateOf is one digest of the whole list: every id and hash, in order.
func stateOf(items []needs.Item) Hash {
	members := make([]string, 0, 2*len(items))
	for _, it := range items {
		members = append(members, it.ID, it.Hash)
	}
	return Hash(needs.Sum(members...))
}

// serveNeeds is GET needs.
func (h *Handler) serveNeeds(q *request) {
	params, err := query(q.r, "limit", "after")
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	pg, err := paging(params, needsPage, needsPageMax)
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	rc, ok := h.reach(q)
	if !ok {
		return
	}
	items, err := h.cfg.Backend.PhoneItems(q.ctx)
	if err != nil {
		h.failed(q, "needs", err)
		return
	}
	out := Needs{State: stateOf(items), Items: []ListedItem{}, Locked: list(rc.Locked), Unlocked: list(rc.Open)}
	for _, it := range items {
		if it.Blocks {
			out.Count++
		}
	}
	rows, next, err := cut(items, pg, func(it needs.Item) string { return it.ID })
	if err != nil {
		refuse(q.w, wordCursor, "")
		return
	}
	for _, it := range rows {
		out.Items = append(out.Items, listed(it))
	}
	out.Next = next
	if pg.after == "" {
		out.Wake = h.wake(q.ctx, rc)
	}
	answer(q.w, 200, out)
}

// wake reads the wake rows as they stand, for the phone's reach. It costs
// the list nothing when it fails: the member is left out.
func (h *Handler) wake(ctx context.Context, rc approval.PhoneReach) *Wake {
	if h.cfg.Wakes == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, wakeWait)
	defer cancel()
	f := h.cfg.Wakes.Follow(see(rc))
	defer f.Close()
	m, err := f.Now(ctx)
	if err != nil {
		if !errors.Is(err, notify.ErrStopped) {
			h.cfg.Logger.Warn("ownerapi: wake rows", "error", err)
		}
		return nil
	}
	waiting, more := newest(m.Waiting, wakeMax)
	out := &Wake{Cursor: m.Cursor, Waiting: make([]Signal, 0, len(waiting)), More: more}
	for _, s := range waiting {
		out.Waiting = append(out.Waiting, signalOf(s))
	}
	return out
}

func signalOf(s notify.Signal) Signal {
	return Signal{ID: s.ID, Kind: s.Kind, At: Stamp(s.Time), Item: s.Item}
}

// itemHead is an item without its detail: what a refused decision carries.
func itemHead(it needs.Item) Item {
	l := listed(it)
	return Item{ID: l.ID, Blocks: l.Blocks, Sealed: l.Sealed, Unsealed: l.Unsealed, Detail: []Detail{}, Unlocked: []string{}}
}

// serveItem is GET item.
func (h *Handler) serveItem(q *request) {
	params, err := query(q.r, "id", "limit", "after")
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	id := params["id"]
	if id == "" {
		refuseInput(q.w, bad(`"id" names the item`))
		return
	}
	pg, err := paging(params, entriesPage, entriesPageMax)
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	rc, ok := h.reach(q)
	if !ok {
		return
	}
	it, err := h.cfg.Backend.PhoneItem(q.ctx, id)
	if err != nil {
		h.failed(q, "item", err)
		return
	}
	out := itemHead(it)
	out.Unlocked = list(rc.Open)
	if it.Kind == needs.Access {
		// The request as the daemon judges it now: what the phone draws it
		// from, and binds. Without it the item cannot be shown truthfully.
		facts, err := h.cfg.Backend.PhoneFacts(q.ctx, it.Thing)
		if err != nil {
			h.failed(q, "facts", err)
			return
		}
		out.Facts = bytesOf(facts)
	}
	extra, err := h.cfg.Backend.PhoneItemExtra(q.ctx, it, pg.after, pg.limit)
	if err != nil {
		if errors.Is(err, errCursor) {
			refuse(q.w, wordCursor, "")
			return
		}
		h.failed(q, "item detail", err)
		return
	}
	out.Detail = detailOf(it, extra)
	out.Entries, out.Choices, out.Page = extra.Entries, extra.Choices, extra.Page
	out.Advisory = extra.Advisory
	// One signature marks every report as reviewed, so an answer that holds
	// only the newest says how many stand behind them.
	var cut int
	out.Reports, cut = capped(extra.Reports, reportsMax)
	out.ReportsMore = cut + extra.ReportsMore
	if c := out.Choices; c != nil {
		c.Counterparts, c.CounterpartsMore = capped(c.Counterparts, refsMax)
	}
	if len(out.Entries) > pg.limit {
		// A backend that answers more than the page asked for is cut here.
		out.Entries, extra.More = out.Entries[:pg.limit], true
	}
	if extra.More && len(extra.Entries) > 0 {
		out.Next = cursorOf(extra.Entries[len(extra.Entries)-1].ID)
	}
	answer(q.w, 200, out)
}

// ErrCursor is what Backend.PhoneItemExtra answers for an entry cursor whose
// entry is no longer in the review.
var ErrCursor = errCursor

// The rules by which a phone holds a detail line to the sealed item
// (Detail.Check). The reference page states each; the vectors of
// internal/phonemsg (digests.json) hold the sum they use.
const (
	// CheckBody: a proposed task's whole body, against the sealed line
	// "body": its sum, or its value when it carries no sum.
	CheckBody = "body"
	// CheckContent: a held write's whole content with nothing blanked,
	// against the sealed line "content", the same way.
	CheckContent = "content"
	// CheckHolds: every title a gate holds, in order, against the sealed line
	// "holds": the sum over the titles, or its values when it carries no sum.
	CheckHolds = "holds"
	// CheckDeclaration: a lock's aliases and projects, both lines together,
	// against the sealed line "sum".
	CheckDeclaration = "declaration"
	// CheckFile: a plan's note file, against the sealed line "sum": the
	// lowercase hex of the file's SHA-256.
	CheckFile = "file"
)

// checks is every rule, with its line on the reference page.
var checks = []struct{ Name, Kind, Rule string }{
	{CheckBody, needs.Proposed, "`value` is the task's whole body. It holds when the sum over the one member `value` is the `sum` of the sealed line `body`; when that line has no `sum`, when `value` is that line's `value`; when the item has no such line, when `value` is empty."},
	{CheckContent, needs.Held, "`value` is the write's whole content, nothing blanked. It holds against the sealed line `content` as a body does against `body`. A content with something blanked is served `blanked` and unsigned: it cannot match."},
	{CheckHolds, needs.Gates, "`values` is every title the gate holds, in order. It holds when the sum over the titles, each a member, is the `sum` of the sealed line `holds`; when that line has no `sum`, when `values` is that line's `values`."},
	{CheckDeclaration, needs.Locks, "The lines `aliases` (each value an alias's kind, one space, the alias) and `projects` hold together, a missing one as an empty list: when the sealed line `sum` is the sum over the lines `lock`, `name` and `host`, the sum of `refs`, `slots` (`1` when the item has no such line), the sum over each alias's kind and alias in turn, and the sum of the projects."},
	{CheckFile, needs.Plans, "`bytes` is the plan's note file. It holds when the lowercase hex of its SHA-256 is the `value` of the sealed line `sum`."},
}

// holdsLine reports whether whole is what the sealed line name stands for:
// the line's digest names it, or the line shows it byte for byte.
func holdsLine(it needs.Item, name string, whole ...string) bool {
	f, ok := it.Fact(name)
	if !ok {
		// A line that says nothing is left out of the item.
		return len(whole) == 0 || (len(whole) == 1 && whole[0] == "")
	}
	if f.Sum != "" {
		return needs.Sum(whole...) == f.Sum
	}
	if f.Values != nil || len(whole) != 1 {
		return slices.Equal(f.Values, whole)
	}
	return f.Value == whole[0]
}

// whole is text as a detail line carries it whole: ok is false when it is
// too long or not valid UTF-8, and the line then says which.
func whole(name, text string) (Detail, bool) {
	d := Detail{Name: name}
	ok := true
	if len(text) > wholeMax {
		end := wholeMax
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		text, d.Cut, ok = text[:end], true, false
	}
	if !utf8.ValidString(text) {
		// JSON cannot carry these bytes: what is shown is not what is stored.
		text, d.Altered, ok = strings.ToValidUTF8(text, "\uFFFD"), true, false
	}
	d.Value = text
	return d, ok
}

// unsigned is a line of the model's detail as one no signature covers.
func unsigned(f needs.Fact) Detail {
	d := Detail{Name: f.Name, Value: strings.ToValidUTF8(f.Value, "\uFFFD"), Cut: f.Cut, Altered: f.Altered, Unsigned: true}
	if f.At != nil {
		d.At = Stamp(*f.At)
	}
	for _, v := range f.Values {
		d.Values = append(d.Values, strings.ToValidUTF8(v, "\uFFFD"))
	}
	return d
}

// marked sets the line's mark: the rule when it holds, unsigned otherwise.
// The server checks each rule itself first, so a phone is never handed a
// line marked as held that its own check would refuse.
func marked(d Detail, rule string, holds bool) Detail {
	if holds {
		d.Check, d.Unsigned = rule, false
	} else {
		d.Check, d.Unsigned = "", true
	}
	return d
}

// detailOf is an item's detail as the API serves it: the model's own lines
// and what the backend read beside them, each marked by what a phone can hold
// it to. Every line has a rule or is unsigned, never both and never neither.
func detailOf(it needs.Item, x ItemExtra) []Detail {
	out := []Detail{}
	line := func(name string) (needs.Fact, bool) {
		for _, f := range it.Detail {
			if f.Name == name {
				return f, true
			}
		}
		return needs.Fact{}, false
	}
	// rest adds the model's lines but the ones named, as unsigned.
	rest := func(skip ...string) {
		for _, f := range it.Detail {
			if !slices.Contains(skip, f.Name) {
				out = append(out, unsigned(f))
			}
		}
	}
	switch it.Kind {
	case needs.Access:
		// The daemon's account of the request is in facts, whose hash the
		// decision binds: the model's live copy of it would be a second,
		// unsigned telling of the same lines.
	case needs.Proposed:
		// The model's "text" is the body cut for a page; this is all of it.
		if x.Body != nil {
			d, ok := whole("body", *x.Body)
			out = append(out, marked(d, CheckBody, ok && holdsLine(it, "body", *x.Body)))
			rest("text")
		} else {
			rest()
		}
	case needs.Held:
		// The model's "text" spells hidden characters out, which a phone does
		// itself; this is the content as stored, but for what was blanked.
		if x.Content != nil {
			d, ok := whole("content", *x.Content)
			d.Blanked = x.Blanked
			out = append(out, marked(d, CheckContent, ok && !x.Blanked && holdsLine(it, "content", *x.Content)))
			rest("text")
		} else {
			rest()
		}
	case needs.Gates:
		if f, ok := line("holds"); ok {
			d := unsigned(f)
			out = append(out, marked(d, CheckHolds, !f.Cut && holdsLine(it, "holds", f.Values...)))
		}
		rest("holds")
	case needs.Locks:
		aliases, _ := line("aliases")
		projects, _ := line("projects")
		holds := lockHolds(it, aliases.Values, projects.Values)
		for _, f := range []needs.Fact{aliases, projects} {
			if f.Name != "" {
				out = append(out, marked(unsigned(f), CheckDeclaration, holds))
			}
		}
		rest("aliases", "projects")
	case needs.Plans:
		sum := sha256.Sum256(x.File)
		switch {
		case x.File == nil:
			rest()
		case len(x.File) > wholeMax:
			out = append(out, Detail{Name: "file", Cut: true, Unsigned: true})
			rest()
		default:
			// The file holds the body: the model's copy of it would be the
			// same text twice, once unsigned.
			out = append(out, marked(Detail{Name: "file", File: bytesOf(x.File)}, CheckFile,
				hex.EncodeToString(sum[:]) == it.Value("sum")))
			rest("body")
		}
	default:
		rest()
	}
	return out
}

// lockHolds reports whether aliases and projects are the ones the lock
// item's sum names (needs' lockSum, from the item's own lines).
func lockHolds(it needs.Item, aliases, projects []string) bool {
	pairs := make([]string, 0, 2*len(aliases))
	for _, a := range aliases {
		kind, alias, ok := strings.Cut(a, " ")
		if !ok {
			return false
		}
		pairs = append(pairs, kind, alias)
	}
	refs, _ := it.Fact("refs")
	slots := it.Value("slots")
	if slots == "" {
		slots = "1"
	}
	want := needs.Sum(it.Value("lock"), it.Value("name"), it.Value("host"), needs.Sum(refs.Values...), slots,
		needs.Sum(pairs...), needs.Sum(projects...))
	return want == it.Value("sum")
}
