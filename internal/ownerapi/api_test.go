package ownerapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/needs"
)

// ids are the ids of a list's items, in order.
func ids(n Needs) []string {
	out := []string{}
	for _, it := range n.Items {
		out = append(out, it.ID)
	}
	return out
}

func escape(id string) string { return strings.Replace(id, ":", "%3A", 1) }

// TestNeeds_ALockedProject is the section's test: what waits in a locked
// project is absent without an unlock, present with one, absent after its
// end, and absent all along for another phone.
func TestNeeds_ALockedProject(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p, other := r.pair("phone-one"), r.pair("phone-two")
	r.wake()
	inside := []string{needs.ItemID(needs.Held, apiHeld), needs.ItemID(needs.Gates, apiSecret)}
	own := []string{needs.ItemID(needs.Access, apiAccess), needs.ItemID(needs.Locks, apiLock)}

	closed := func(who *apiPhone) Needs {
		t.Helper()
		var n Needs
		r.get(who, "needs", &n)
		for _, id := range inside {
			require.NotContains(t, ids(n), id)
			r.refused(who, http.MethodGet, "item?id="+escape(id), "", wordGone)
		}
		// The owner's own queues are hidden by no lock, though the request
		// is about the locked project.
		for _, id := range own {
			require.Contains(t, ids(n), id)
		}
		require.Equal(t, []string{apiFinance}, n.Locked)
		require.Empty(t, n.Unlocked)
		require.Equal(t, 5, n.Count)
		// What waits there is told as a kind and a time, and no more.
		require.Len(t, n.Wake.Waiting, 2)
		require.Equal(t, Signal{ID: apiRow2, Kind: needs.Gates, At: "2026-12-26T11:20:00Z"}, n.Wake.Waiting[1])
		r.refused(who, http.MethodGet, "plans?project="+apiFinance, "", wordLocked)
		r.refused(who, http.MethodGet, "tasks?project="+apiFinance, "", wordLocked)
		r.refused(who, http.MethodGet, "plan?project="+apiFinance+"&plan=close-the-books", "", wordLocked)
		r.refused(who, http.MethodGet, "task?id="+apiSecret, "", wordNotFound)
		return n
	}
	before := closed(p)
	closed(other)

	r.unlock(p, apiFinance)
	var open Needs
	r.get(p, "needs", &open)
	for _, id := range inside {
		require.Contains(t, ids(open), id)
		var it Item
		r.get(p, "item?id="+escape(id), &it)
		require.Equal(t, []string{apiFinance}, it.Unlocked)
	}
	require.Empty(t, open.Locked)
	require.Equal(t, []string{apiFinance}, open.Unlocked)
	require.Equal(t, 7, open.Count)
	require.NotEqual(t, before.State, open.State)
	require.Equal(t, "gates:"+apiSecret, open.Wake.Waiting[1].Item)
	var plans Plans
	r.get(p, "plans?project="+apiFinance, &plans)
	require.Len(t, plans.Plans, 1)
	var task Task
	r.get(p, "task?id="+apiSecret, &task)
	require.Equal(t, apiFinance, task.Project)
	// The unlock is this phone's alone.
	closed(other)

	status, raw := r.do(p, http.MethodPost, "unlock/"+apiFinance+"/end", "")
	require.Equal(t, 200, status, string(raw))
	require.JSONEq(t, `{"project":"example-finance","locked":true}`, string(raw))
	after := closed(p)
	require.Equal(t, before.State, after.State)
	require.Equal(t, ids(before), ids(after))
}

// TestNeeds_SealedBytesAreTheItem: what the list and the one-item read carry
// of an item is the reader's own bytes, whose hash is the item's, and the
// decisions in them are the item's own.
func TestNeeds_SealedBytesAreTheItem(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	r.unlock(p, apiFinance)
	var n Needs
	r.get(p, "needs", &n)
	require.Len(t, n.Items, 9)
	for _, li := range n.Items {
		want := r.fake.item(li.ID)
		sealed, err := binary(string(li.Sealed), "sealed", 1, 1<<20)
		require.NoError(t, err)
		sum := sha256.Sum256(sealed)
		require.Equal(t, want.Hash, "sha256:"+hex.EncodeToString(sum[:]), li.ID)
		require.Equal(t, want.Blocks, li.Blocks)
		var parsed struct {
			Decisions []struct{ Name, Proof string }
		}
		require.NoError(t, json.Unmarshal(sealed, &parsed))
		require.Len(t, parsed.Decisions, len(want.Decisions))
		for i, d := range want.Decisions {
			require.Equal(t, d.Name, parsed.Decisions[i].Name)
		}
		// The bytes say nothing of what a phone does with a decision: no
		// answer carries that column.
		require.NotContains(t, string(sealed), `"phone"`)
		var it Item
		r.get(p, "item?id="+escape(li.ID), &it)
		require.Equal(t, li.Sealed, it.Sealed, "the one-item read is the list's item")
	}
	// An item with no canonical form waits and counts, and is not served as
	// bytes a phone would hash.
	broken := needs.Item{ID: "gates:" + apiTask, Kind: needs.Gates, Thing: apiTask, Blocks: true, Title: "bad \xff bytes"}
	require.Equal(t, ListedItem{ID: broken.ID, Blocks: true, Unsealed: true}, listed(broken))
}

// TestNeeds_PagesAndCursors: every page is bounded, the pages together are
// the list in its order, and a cursor is one this list gave.
func TestNeeds_PagesAndCursors(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	r.unlock(p, apiFinance)
	var whole Needs
	r.get(p, "needs", &whole)
	require.Empty(t, whole.Next)
	require.NotNil(t, whole.Wake)

	var got []string
	next := Cursor("")
	for pages := 0; ; pages++ {
		require.Less(t, pages, 10)
		path := "needs?limit=2"
		if next != "" {
			path += "&after=" + string(next)
		}
		var n Needs
		r.get(p, path, &n)
		require.LessOrEqual(t, len(n.Items), 2)
		require.Equal(t, whole.Count, n.Count, "the count is the whole list's on every page")
		require.Equal(t, whole.State, n.State)
		require.Equal(t, next == "", n.Wake != nil, "the wake rows come with the first page alone")
		got = append(got, ids(n)...)
		if next = n.Next; next == "" {
			break
		}
	}
	require.Equal(t, ids(whole), got)

	// A cursor whose row left: the list is started again.
	gone := cursorOf("gates:" + apiTask)
	r.refused(p, http.MethodGet, "needs?after="+string(gone), "", wordCursor)
	for _, bad := range []string{"limit=0", "limit=201", "limit=-1", "limit=2x", "limit=02", "limit=", "after=", "after=abc", "after=c1.", "after=c1.%2B%2B",
		"limit=1&limit=2", "page=2", "project=" + apiOps, "after=" + strings.Repeat("A", 600)} {
		r.refused(p, http.MethodGet, "needs?"+bad, "", wordInput)
	}
	var most Needs
	r.get(p, "needs?limit=200", &most)
	require.Len(t, most.Items, 9)

	// A review's entries page the same way, newest first.
	var first, second Item
	r.get(p, "item?id=proposals%3Areview&limit=2", &first)
	require.Len(t, first.Entries, 2)
	require.NotEmpty(t, first.Next)
	r.get(p, "item?id=proposals%3Areview&limit=2&after="+string(first.Next), &second)
	require.Len(t, second.Entries, 1)
	require.Empty(t, second.Next)
	require.Equal(t, first.Sealed, second.Sealed)
	r.refused(p, http.MethodGet, "item?id=proposals%3Areview&after="+string(cursorOf("01JPH0NE0000000000000000P9")), "", wordCursor)
	for _, bad := range []string{"", "limit=2", "id=", "id=x&limit=101", "id=x&id=y", "id=x&detail=1"} {
		r.refused(p, http.MethodGet, "item?"+bad, "", wordInput)
	}
	r.refused(p, http.MethodGet, "item?id=nothing%3Ahere", "", wordGone)
}

// TestDetail_EveryLineIsHeldOrUnsigned: a line of detail names the rule that
// holds it to the sealed item only when the rule holds; everything else is
// unsigned, and no line is both or neither.
func TestDetail_EveryLineIsHeldOrUnsigned(t *testing.T) {
	f := newAPIFake(t)
	marks := func(it needs.Item, x ItemExtra) map[string]string {
		out := map[string]string{}
		for _, d := range detailOf(it, x) {
			require.NotEqual(t, d.Check != "", d.Unsigned, "%s %s: a rule or unsigned, never both, never neither", it.ID, d.Name)
			out[d.Name] = d.Check
		}
		return out
	}
	for _, it := range f.items {
		marks(it, f.extras[it.ID])
	}
	text := func(s string) *string { return &s }

	proposed := f.item(needs.ItemID(needs.Proposed, apiProposed))
	require.Equal(t, CheckBody, marks(proposed, ItemExtra{Body: text(apiBody)})["body"])
	require.Empty(t, marks(proposed, ItemExtra{Body: text(apiBody + "and one more line")})["body"], "a body the item's sum does not name")
	require.Empty(t, marks(proposed, ItemExtra{Body: text("bad \xff bytes")})["body"])
	_, has := marks(proposed, ItemExtra{})["text"]
	require.True(t, has, "with no body read, the model's own line stays, unsigned")

	held := f.item(needs.ItemID(needs.Held, apiHeld))
	require.Equal(t, CheckContent, marks(held, ItemExtra{Content: text("The books close on the 5th.")})["content"])
	require.Empty(t, marks(held, ItemExtra{Content: text("The books close on the 5th."), Blanked: true})["content"], "a blanked content cannot match")
	require.Empty(t, marks(held, ItemExtra{Content: text("The books close on the 6th.")})["content"])

	gate := f.item(needs.ItemID(needs.Gates, apiGate))
	require.Equal(t, CheckHolds, marks(gate, ItemExtra{})["holds"])
	short := gate
	short.Detail = []needs.Fact{{Name: "holds", Values: []string{"Cut over"}}}
	require.Empty(t, marks(short, ItemExtra{})["holds"])
	cutLine := gate
	cutLine.Detail = []needs.Fact{{Name: "holds", Values: gate.Detail[0].Values, Cut: true}}
	require.Empty(t, marks(cutLine, ItemExtra{})["holds"], "a list that was cut is not the whole the sum names")
	require.Empty(t, marks(gate, ItemExtra{})["chain"], "a live line is unsigned")

	lock := f.item(needs.ItemID(needs.Locks, apiLock))
	require.Equal(t, map[string]string{"aliases": CheckDeclaration, "projects": CheckDeclaration}, marks(lock, ItemExtra{}))
	moved := lock
	moved.Detail = []needs.Fact{{Name: "aliases", Values: []string{"repo example/other"}}, {Name: "projects", Values: []string{apiOps, apiFinance}}}
	require.Equal(t, map[string]string{"aliases": "", "projects": ""}, marks(moved, ItemExtra{}), "one line moved: neither holds")

	plan := f.item(needs.ItemID(needs.Plans, apiNote))
	require.Equal(t, CheckFile, marks(plan, ItemExtra{File: []byte(apiFile)})["file"])
	require.Empty(t, marks(plan, ItemExtra{File: []byte(apiFile + "\n")})["file"])
	big := detailOf(plan, ItemExtra{File: make([]byte, wholeMax+1)})
	require.Equal(t, Detail{Name: "file", Cut: true, Unsigned: true}, big[0], "a file past the bound is not sent")

	// The access request's own account is in facts: no second telling.
	access := f.item(needs.ItemID(needs.Access, apiAccess))
	require.Empty(t, detailOf(access, f.extras[access.ID]))

	// A text past the bound is cut on a rune, and then nothing holds it.
	long := strings.Repeat("\u00e9", wholeMax)
	d, ok := whole("body", long)
	require.False(t, ok)
	require.True(t, d.Cut)
	require.LessOrEqual(t, len(d.Value), wholeMax)
	require.True(t, strings.HasSuffix(d.Value, "\u00e9"))

	// Every rule is on the reference page, once.
	require.Len(t, checks, 5)
	for _, c := range checks {
		require.Contains(t, Markdown(), "| `"+c.Name+"` | `"+c.Kind+"` |")
	}
}

// TestDecide_BodiesAreStrict: a body that is not exactly what the address
// takes is refused before anything is read, the reach included.
func TestDecide_BodiesAreStrict(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	hash := r.fake.item(needs.ItemID(needs.Gates, apiGate)).Hash
	item := `{"id":"gates:` + apiGate + `","hash":"` + hash + `"}`
	ask := func(items, decision, params string) string {
		return `{"items":` + items + `,"decision":` + decision + `,"params":` + params + `}`
	}
	many := "[" + strings.TrimSuffix(strings.Repeat(item+",", 201), ",") + "]"
	begin := map[string]string{
		"empty":                 ``,
		"no object":             `[]`,
		"a string":              `"x"`,
		"null":                  `null`,
		"not json":              `{"items":`,
		"trailing":              ask("["+item+"]", `"clear"`, `{}`) + `{}`,
		"a member twice":        `{"decision":"clear","decision":"clear","items":[` + item + `],"params":{}}`,
		"an unknown member":     `{"decision":"clear","items":[` + item + `],"params":{},"force":true}`,
		"no items":              `{"decision":"clear","params":{}}`,
		"no params":             `{"decision":"clear","items":[` + item + `]}`,
		"no decision":           `{"items":[` + item + `],"params":{}}`,
		"items empty":           ask(`[]`, `"clear"`, `{}`),
		"items no list":         ask(item, `"clear"`, `{}`),
		"items too many":        ask(many, `"approve"`, `{}`),
		"item a string":         ask(`["gates:x"]`, `"clear"`, `{}`),
		"item with more":        ask(`[{"id":"gates:`+apiGate+`","hash":"`+hash+`","kind":"gates"}]`, `"clear"`, `{}`),
		"item without a hash":   ask(`[{"id":"gates:`+apiGate+`"}]`, `"clear"`, `{}`),
		"hash empty":            ask(`[{"id":"gates:`+apiGate+`","hash":""}]`, `"clear"`, `{}`),
		"hash upper":            ask(`[{"id":"gates:`+apiGate+`","hash":"`+strings.ToUpper(hash)+`"}]`, `"clear"`, `{}`),
		"hash short":            ask(`[{"id":"gates:`+apiGate+`","hash":"sha256:abcd"}]`, `"clear"`, `{}`),
		"hash a number":         ask(`[{"id":"gates:`+apiGate+`","hash":1}]`, `"clear"`, `{}`),
		"id empty":              ask(`[{"id":"","hash":"`+hash+`"}]`, `"clear"`, `{}`),
		"id long":               ask(`[{"id":"`+strings.Repeat("a", 600)+`","hash":"`+hash+`"}]`, `"clear"`, `{}`),
		"decision a number":     ask("["+item+"]", `1`, `{}`),
		"decision a path":       ask("["+item+"]", `"../clear"`, `{}`),
		"decision upper":        ask("["+item+"]", `"Clear"`, `{}`),
		"params a list":         ask("["+item+"]", `"clear"`, `[]`),
		"params a number in it": ask("["+item+"]", `"clear"`, `{"note":1}`),
		"params an object in":   ask("["+item+"]", `"clear"`, `{"note":{"a":"b"}}`),
		"params a mixed list":   ask("["+item+"]", `"clear"`, `{"entries":["a",1]}`),
		"params too many":       ask("["+item+"]", `"clear"`, `{"a":"","b":"","c":"","d":"","e":"","f":"","g":"","h":"","i":""}`),
		"params too long":       ask("["+item+"]", `"clear"`, `{"note":"`+strings.Repeat("a", maxText+1)+`"}`),
		"too large":             ask("["+item+"]", `"clear"`, `{"note":"`+strings.Repeat("a", bodyDecide)+`"}`),
		"invalid utf-8":         ask("["+item+"]", `"clear"`, "{\"note\":\"\xff\"}"),
		"a lone surrogate":      ask("["+item+"]", `"clear"`, `{"note":"\ud800"}`),
	}
	for name, body := range begin {
		t.Run("begin/"+name, func(t *testing.T) {
			r.refused(p, http.MethodPost, "decide/begin", body, wordInput)
		})
	}
	sig := `"` + exampleSignature + `"`
	answer := func(ticket, signature, more string) string {
		return `{"items":[` + item + `],"decision":"clear","params":{"note":""},"ticket":` + ticket + `,"signature":` + signature + more + `}`
	}
	for name, body := range map[string]string{
		"no ticket":            `{"items":[` + item + `],"decision":"clear","params":{},"signature":` + sig + `}`,
		"no signature":         `{"items":[` + item + `],"decision":"clear","params":{},"ticket":"` + apiTicket + `"}`,
		"ticket empty":         answer(`""`, sig, ""),
		"ticket a number":      answer(`1`, sig, ""),
		"ticket long":          answer(`"`+strings.Repeat("a", 600)+`"`, sig, ""),
		"signature padded":     answer(`"`+apiTicket+`"`, `"`+exampleSignature+`=="`, ""),
		"signature standard":   answer(`"`+apiTicket+`"`, `"`+strings.Repeat("+/", 20)+`"`, ""),
		"signature short":      answer(`"`+apiTicket+`"`, `"AAAA"`, ""),
		"signature long":       answer(`"`+apiTicket+`"`, `"`+strings.Repeat("A", 120)+`"`, ""),
		"signature not strict": answer(`"`+apiTicket+`"`, `"`+exampleSignature[:len(exampleSignature)-1]+`h"`, ""),
		"an unknown member":    answer(`"`+apiTicket+`"`, sig, `,"proof":"passkey"`),
	} {
		t.Run("decide/"+name, func(t *testing.T) {
			r.refused(p, http.MethodPost, "decide", body, wordInput)
		})
	}
	for name, body := range map[string]string{
		"begin with a body":   `{"project":"example-finance"}`,
		"begin with a list":   `[]`,
		"begin with too much": strings.Repeat(" ", bodySmall+1),
	} {
		t.Run("unlock/"+name, func(t *testing.T) {
			r.refused(p, http.MethodPost, "unlock/"+apiFinance+"/begin", body, wordInput)
			r.refused(p, http.MethodPost, "unlock/"+apiFinance+"/end", body, wordInput)
		})
	}
	for name, body := range map[string]string{
		"empty":             ``,
		"no unlock":         `{"signature":` + sig + `}`,
		"unlock empty":      `{"unlock":"","signature":` + sig + `}`,
		"an unknown member": `{"unlock":"` + apiUnlock + `","signature":` + sig + `,"project":"example-ops"}`,
		"too large":         `{"unlock":"` + apiUnlock + `","signature":` + sig + `,"pad":"` + strings.Repeat("a", bodySmall) + `"}`,
	} {
		t.Run("unlock open/"+name, func(t *testing.T) {
			r.refused(p, http.MethodPost, "unlock/"+apiFinance, body, wordInput)
		})
	}
	// A body of another type is not read as JSON.
	for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded", "application/jsonx"} {
		status, _, raw := r.send(http.MethodPost, "decide/begin", exampleAsk, func(req *http.Request) {
			as(p)(req)
			req.Header.Set("Content-Type", ct)
			if ct == "" {
				req.Header.Del("Content-Type")
			}
		})
		require.Equal(t, 400, status, "%q: %s", ct, raw)
		require.Equal(t, "input", problem(t, raw).Reason)
	}
	require.Zero(t, r.fake.count(), "a refused body reads nothing, not even the reach")
	require.Zero(t, r.fake.writes)

	// The control: the same address takes the right body.
	status, raw := r.do(p, http.MethodPost, "decide/begin", exampleAsk)
	require.Equal(t, 200, status, string(raw))
	status, raw = r.do(p, http.MethodPost, "decide", exampleAnswer)
	require.Equal(t, 200, status, string(raw))
	require.Equal(t, 1, r.fake.writes)
	// Decided: it waits no longer, for a second answer of the same bytes too.
	r.refused(p, http.MethodPost, "decide", exampleAnswer, wordGone)
	require.Equal(t, 1, r.fake.writes)
}

// TestDecide_AsksAreHandedOnAsRead: the params a phone sends reach the
// backend as the contract types them: strings, and a list as []string.
func TestDecide_AsksAreHandedOnAsRead(t *testing.T) {
	o := &object{m: map[string]any{
		"items":    []any{map[string]any{"id": "proposals:review", "hash": "sha256:" + strings.Repeat("ab", 32)}},
		"decision": "apply",
		"params":   map[string]any{"entries": []any{"01JPH0NE0000000000000000P1", "01JPH0NE0000000000000000P2"}, "note": ""},
	}}
	ask, err := readAsk(o)
	require.NoError(t, err)
	require.NoError(t, o.done("items, decision, params"))
	require.Equal(t, []string{"01JPH0NE0000000000000000P1", "01JPH0NE0000000000000000P2"}, ask.Params["entries"])
	require.Equal(t, "", ask.Params["note"])
	require.Equal(t, "apply", ask.Decision)
	require.Equal(t, "proposals:review", ask.Items[0].ID)
}

// TestRefusals_EveryErrorHasItsWord: each error a backend can answer is one
// fixed word and status, and what the server itself got wrong is told in
// fixed words alone.
func TestRefusals_EveryErrorHasItsWord(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	until := apiNow.Add(15 * time.Minute)
	for _, c := range []struct {
		err  error
		want word
	}{
		{approval.ErrPhoneGone, wordGone},
		{approval.ErrPhoneRow, wordRow},
		{approval.ErrPhoneParams, wordParams},
		{approval.ErrPhoneTicket, wordTicket},
		{approval.ErrPhoneSignature, wordSignature},
		{approval.ErrPhoneKeptOut, wordKeptOut},
		{approval.ErrPhoneLimit, wordLimit},
		{approval.ErrPhoneNotPaired, wordSession},
		{&approval.PhonePausedError{Until: until}, wordPaused},
		{&approval.PhoneChangedError{Items: []string{"gates:" + apiGate, "gates:" + apiTask}}, wordChanged},
		{&approval.PhoneCannotError{Reason: approval.PhoneCannotHeld}, wordHeld},
		{&approval.PhoneCannotError{Reason: approval.PhoneCannotStale}, wordStale},
		{&approval.PhoneCannotError{Reason: approval.PhoneCannotNever}, wordNever},
		{&approval.PhoneCannotError{Reason: approval.PhoneCannotOff}, wordNoService},
		{&approval.PhoneCannotError{Reason: approval.PhoneCannotFailed}, wordFailed},
		{&approval.PhoneCannotError{Reason: "a reason of a later release"}, wordCannot},
		{fmt.Errorf("wrapped: %w", approval.ErrPhoneGone), wordGone},
		{errAPIBoom, wordServer},
		{context.DeadlineExceeded, wordServer},
	} {
		t.Run(c.want.Reason+"/"+fmt.Sprintf("%T", c.err), func(t *testing.T) {
			for _, path := range []string{"decide/begin", "decide"} {
				r.fake.reset(t)
				r.fake.fail(nil, c.err, nil)
				body := exampleAsk
				if path == "decide" {
					body = exampleAnswer
				}
				status, hdr, raw := r.send(http.MethodPost, path, body, as(p))
				got := problem(t, raw)
				require.Equal(t, c.want.Reason, got.Reason, string(raw))
				require.Equal(t, c.want.Status, status)
				require.NotContains(t, string(raw), "secret detail", "the server's own error never reaches a phone")
				require.Zero(t, r.fake.writes)
				switch c.want {
				case wordPaused:
					require.Equal(t, Stamp(until), got.Until)
					require.Equal(t, "901", hdr.Get("Retry-After"))
				case wordLimit:
					require.Equal(t, "60", hdr.Get("Retry-After"))
				case wordChanged:
					require.Equal(t, []string{"gates:" + apiGate, "gates:" + apiTask}, got.Changed)
					require.Len(t, got.Items, 1, "the one that still waits, as it is now")
					require.Equal(t, "gates:"+apiGate, got.Items[0].ID)
					require.NotEmpty(t, got.Items[0].Sealed)
				case wordServer:
					require.NotEmpty(t, hdr.Get("Retry-After"))
				}
			}
		})
	}
	// The reads' own errors.
	for _, c := range []struct {
		err  error
		want word
	}{{ErrNotFound, wordNotFound}, {ErrOff, wordOff}, {ErrQuery, wordInput}, {errAPIBoom, wordServer}} {
		r.fake.reset(t)
		r.fake.fail(nil, nil, c.err)
		got := r.refused(p, http.MethodGet, "diary", "", c.want)
		require.NotContains(t, got.Error, "secret detail")
	}
	// A reach that cannot be read refuses the request: nothing is read past it.
	r.fake.reset(t)
	r.fake.fail(errAPIBoom, nil, nil)
	for _, e := range apiServed() {
		if e.Path == "stream" || e.Push || strings.HasPrefix(e.Path, "unlock/") {
			continue // an unlock's own calls, and the push handler, judge the phone themselves
		}
		before := r.fake.count()
		r.refused(p, e.Method, apiPath(e), e.ExampleBody, wordServer)
		require.Equal(t, before+1, r.fake.count(), "%s: only the reach was asked", e.Path)
	}
	r.fake.reset(t)

	// The table itself: a word once, with one status, and a line on the page.
	seen := map[string]int{}
	page := Markdown()
	for _, w := range words {
		require.Zero(t, seen[w.Reason], "the word %q twice", w.Reason)
		seen[w.Reason] = w.Status
		require.NotEmpty(t, w.Text)
		require.NotEmpty(t, w.Means)
		require.Contains(t, page, fmt.Sprintf("| `%s` | %d |", w.Reason, w.Status))
	}
	edge := []string{"certificate", "leaf", "key", "pending", "denied", "expired", "revoked"}
	push := []string{"kind", "endpoint", "host", "key"}
	for _, e := range Reference() {
		for _, w := range e.Words {
			if (e.Elsewhere && slices.Contains(edge, w)) || (e.Push && slices.Contains(push, w)) {
				continue
			}
			require.Contains(t, seen, w, "%s lists a refusal the table does not have", e.Path)
		}
	}
	for _, w := range common {
		require.Contains(t, seen, w)
	}
}

// TestUnlock_RefusalsAndTheListOfWhatIsOpen covers the unlock's own answers.
func TestUnlock_RefusalsAndTheListOfWhatIsOpen(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	r.refused(p, http.MethodPost, "unlock/"+apiOps+"/begin", "", wordNotLocked)
	r.refused(p, http.MethodPost, "unlock/no-such-project/begin", "{}", wordNotLocked)
	other := strings.Replace(exampleUnlock, apiUnlock, apiTask, 1)
	r.refused(p, http.MethodPost, "unlock/"+apiFinance, other, wordTicket)
	wrong := strings.Replace(exampleUnlock, exampleSignature, strings.Repeat("A", 90), 1)
	r.refused(p, http.MethodPost, "unlock/"+apiFinance, wrong, wordSignature)
	require.Zero(t, r.fake.writes)

	var u Unlocks
	r.get(p, "unlocks", &u)
	require.Equal(t, Unlocks{Unlocks: []Unlock{}, Locked: []string{apiFinance}}, u)
	r.unlock(p, apiFinance)
	r.get(p, "unlocks", &u)
	require.Equal(t, Unlocks{Unlocks: []Unlock{{Unlock: apiUnlock, Project: apiFinance, ExpiresAt: "2026-12-26T15:00:00Z"}}, Locked: []string{}}, u)
	r.refused(p, http.MethodGet, "unlocks?project="+apiFinance, "", wordInput)
	// Ending what is not open is no error: the phone only ever takes its own
	// access away.
	status, _ := r.do(p, http.MethodPost, "unlock/"+apiOps+"/end", "{}")
	require.Equal(t, 200, status)
}

// TestWork_ParametersAndPages covers the Work board's and the Diary's reads.
func TestWork_ParametersAndPages(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	var plans Plans
	r.get(p, "plans", &plans)
	require.Len(t, plans.Plans, 2, "the locked project's plan is not there")
	require.Equal(t, []string{apiFinance}, plans.Locked)
	var one Plans
	r.get(p, "plans?limit=1", &one)
	require.Len(t, one.Plans, 1)
	require.NotEmpty(t, one.Next)
	require.Equal(t, plans.Counts, one.Counts)
	r.get(p, "plans?limit=1&after="+string(one.Next), &one)
	require.Equal(t, plans.Plans[1], one.Plans[0])
	require.Empty(t, one.Next)
	r.get(p, "plans?lens=shipped&window=30d", &one)
	require.Empty(t, one.Plans)
	r.get(p, "plans?project=global", &one)
	require.Empty(t, one.Plans)
	for _, bad := range []string{"lens=all", "window=7d", "lens=shipped&window=1y", "project=..", "project=all", "project=a%2Fb", "limit=500",
		"q=x", "lens=plans&lens=shipped", "after=" + string(cursorOf("x"))} {
		status, raw := r.do(p, http.MethodGet, "plans?"+bad, "")
		require.Contains(t, []int{400, 410}, status, "%s: %s", bad, raw)
	}
	locked := r.refused(p, http.MethodGet, "plans?project="+apiFinance, "", wordLocked)
	require.Equal(t, apiFinance, locked.Project)

	var plan Plan
	r.get(p, "plan?project="+apiOps+"&plan=ship-the-thing", &plan)
	require.Equal(t, []string{"now", "next", "then", "done"}, []string{plan.Columns[0].Key, plan.Columns[1].Key, plan.Columns[2].Key, plan.Columns[3].Key})
	require.NotNil(t, plan.Graph)
	r.refused(p, http.MethodGet, "plan?project="+apiOps+"&plan=no-such-plan", "", wordNotFound)
	for _, bad := range []string{"plan=ship-the-thing", "project=" + apiOps, "project=" + apiOps + "&plan=..", "project=" + apiOps + "&plan=a&limit=1"} {
		r.refused(p, http.MethodGet, "plan?"+bad, "", wordInput)
	}

	var tasks Tasks
	r.get(p, "tasks", &tasks)
	require.Len(t, tasks.Tasks, 3)
	var page Tasks
	r.get(p, "tasks?limit=2", &page)
	require.Len(t, page.Tasks, 2)
	r.get(p, "tasks?limit=2&after="+string(page.Next), &page)
	require.Len(t, page.Tasks, 1)
	require.Empty(t, page.Next)
	r.refused(p, http.MethodGet, "tasks?after="+string(cursorOf(apiSecret)), "", wordCursor)
	r.refused(p, http.MethodGet, "tasks?status=open", "", wordInput)

	for _, bad := range []string{"", "id=", "id=abc", "id=" + strings.ToLower(apiTask), "id=" + apiTask + "&body=1"} {
		r.refused(p, http.MethodGet, "task?"+bad, "", wordInput)
	}
	r.refused(p, http.MethodGet, "task?id=01JPH0NE0000000000000000ZZ", "", wordNotFound)

	var day Diary
	r.get(p, "diary", &day)
	require.Equal(t, Day("2026-12-24"), day.Day)
	for _, bad := range []string{"day=today", "day=2026-12-24T00:00:00Z", "day=24-12-2026", "day=2026-12-24&week=1"} {
		r.refused(p, http.MethodGet, "diary?"+bad, "", wordInput)
	}
	r.refused(p, http.MethodGet, "diary?day=2031-01-01", "", wordNotFound)
	require.Zero(t, r.fake.nakedReads())
}

// TestLimits_APhoneCannotHoldTheServer: a phone's requests in flight are
// bounded, a request that takes too long is ended, and a client that sends
// its body slowly or not at all holds nothing past the deadline.
func TestLimits_APhoneCannotHoldTheServer(t *testing.T) {
	r := newAPIRig(t, Limits{InFlight: 3, Timeout: 400 * time.Millisecond})
	p, other := r.pair("phone-one"), r.pair("phone-two")
	r.fake.stall(time.Minute)
	var wg sync.WaitGroup
	statuses := make(chan int, 8)
	for range 8 {
		wg.Go(func() {
			status, _, _ := r.send(http.MethodGet, "needs", "", as(p))
			statuses <- status
		})
	}
	// While they stand, the phone's next request is refused at once, and
	// another phone's is not its business.
	require.Eventually(t, func() bool { return r.h.running(p.id) == 3 }, 5*time.Second, time.Millisecond)
	began := time.Now()
	status, hdr, raw := r.send(http.MethodGet, "unlocks", "", as(p))
	require.Equal(t, 429, status, string(raw))
	require.Equal(t, "limit", problem(t, raw).Reason)
	require.Equal(t, "1", hdr.Get("Retry-After"))
	require.Less(t, time.Since(began), 300*time.Millisecond)
	status, _, _ = r.send(http.MethodGet, "hello", "", as(other))
	require.Equal(t, 200, status)
	wg.Wait()
	close(statuses)
	got := map[int]int{}
	for s := range statuses {
		got[s]++
	}
	// Three ran until the deadline ended them; the rest were turned away.
	require.Equal(t, map[int]int{503: 3, 429: 5}, got)
	require.Zero(t, r.h.running(p.id))
	require.Less(t, time.Since(began), 10*time.Second, "a request ends at its deadline, not at the backend's pleasure")

	// A body that never comes: the read ends with the request's deadline.
	r.fake.stall(0)
	conn := r.dial()
	fmt.Fprintf(conn, "POST %s/decide/begin HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nContent-Length: 400\r\n\r\n{\"items\":",
		Prefix, p.token)
	began = time.Now()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 4096)
	n, _ := conn.Read(buf)
	require.Less(t, time.Since(began), 5*time.Second)
	require.Contains(t, string(buf[:n]), "400 Bad Request", "the stalled body is refused when the deadline passes")
	require.Eventually(t, func() bool { return r.h.running(p.id) == 0 }, 5*time.Second, 5*time.Millisecond)
	require.Zero(t, r.fake.writes)
}
