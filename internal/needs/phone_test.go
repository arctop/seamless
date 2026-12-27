package needs

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/jcs"
)

// phTiers is every combination of what a daemon's configuration says about
// proofs.
func phTiers() []Tier {
	var out []Tier
	for i := range 8 {
		out = append(out, Tier{PeerAuth: i&1 != 0, Advisory: i&2 != 0, AgentsBarred: i&4 != 0})
	}
	return out
}

// phSubs is every kind of thing a kind of item stands for.
func phSubs(kind string) []string {
	switch kind {
	case Access:
		return phoneAccess
	case Device:
		return phoneDevices
	}
	return []string{""}
}

// The allowlist, as the design states it (sections 5 and 6), row by row: what
// a phone signs, and the members its message names. A row that moves here is a
// change of what a phone may decide.
func TestPhoneRows_AreTheDesigns(t *testing.T) {
	const signs, page = PhoneSigns, PhonePage
	require.Equal(t, []PhoneRow{
		{"access", "approve", signs, []string{"access", "duration"}, []string{"challenge", "facts"}},
		{"access", "deny", signs, nil, []string{"challenge"}},
		{"held", "release", signs, nil, nil},
		{"held", "discard", signs, nil, nil},
		{"lock-declarations", "approve", signs, nil, nil},
		{"lock-declarations", "discard", signs, nil, nil},
		{"gates", "clear", signs, []string{"note"}, []string{"mark"}},
		{"step-approval", "approve", signs, nil, []string{"batch"}},
		{"warrant-signature", "sign", page, nil, nil},
		{"warrant-signature", "decline", signs, nil, nil},
		{"plan-approval", "approve", signs, nil, nil},
		{"claims-lapsed", "release", signs, nil, nil},
		{"claims-unclaimed", "release", signs, nil, nil},
		{"board-conversation", "open", signs, []string{"counterpart", "duration", "release"}, []string{"open"}},
		{"board-conversation", "deny", signs, nil, nil},
		{"device-pairing", "approve", signs, nil, []string{"fingerprint", "in_place", "key"}},
		{"device-pairing", "deny", signs, nil, nil},
		{"mishaps", "mark-reviewed", signs, []string{"through"}, nil},
		{"proposals", "apply", signs, []string{"entries"}, []string{"entries"}},
		{"proposals", "dismiss", signs, []string{"entries"}, []string{"entries"}},
	}, PhoneRows())
	for _, r := range PhoneRows() {
		require.True(t, slices.IsSorted(r.Params), "%s %s: params in the canonical order", r.Kind, r.Decision)
		require.True(t, slices.IsSorted(r.Bind), "%s %s: bind in the canonical order", r.Kind, r.Decision)
	}
}

// The allowlist and the table of decisions name the same rows in every tier:
// a decision the design has no word for is no phone's, and a row no item
// offers is a rule for nothing.
func TestPhoneRows_AreEveryDecisionInEveryTier(t *testing.T) {
	rows := map[string]PhoneRow{}
	for _, r := range PhoneRows() {
		name := r.Kind + " " + r.Decision
		require.NotContains(t, rows, name, "%s has two rows", name)
		rows[name] = r
	}
	for _, tier := range phTiers() {
		seen := map[string]bool{}
		for _, kind := range Kinds {
			for _, sub := range phSubs(kind) {
				for _, d := range DecisionsFor(kind, sub, tier) {
					name := kind + " " + d.Name
					row, ok := rows[name]
					require.True(t, ok, "%s (%s, %+v) has no phone row", name, sub, tier)
					require.Equal(t, row, PhoneRow{Kind: kind, Decision: d.Name, Phone: d.Phone, Params: d.Params, Bind: d.Bind},
						"%s (%s, %+v)", name, sub, tier)
					seen[name] = true
				}
			}
		}
		for name := range rows {
			require.True(t, seen[name], "%s is offered by no item in %+v", name, tier)
		}
	}
}

// What the table does not name is the page's, with no members: a decision
// nobody judged for a phone, and the pairing of a device of another kind (a
// phone's own, which enrolls an approver key).
func TestPhoneRows_WhatIsNotNamedIsThePages(t *testing.T) {
	require.Equal(t, PhoneRow{Kind: Gates, Decision: "postpone", Phone: PhonePage}, phoneRow(Gates, "", "postpone"))
	// The empty kind is a caller that does not know it, and may be a phone's.
	for _, sub := range []string{"phone", ""} {
		for _, d := range DecisionsFor(Device, sub, Tier{PeerAuth: true}) {
			require.Equal(t, PhonePage, d.Phone, "%q: %s", sub, d.Name)
			require.Nil(t, d.Bind, "%q: %s", sub, d.Name)
		}
		rw := nmRows()
		rw.devices[0].Kind = sub
		for _, d := range nmByID(t, nmItems(t, rw, Tier{PeerAuth: true}, nmNow), ItemID(Device, "01DEVICE")).Decisions {
			require.Equal(t, PhonePage, d.Phone, "the item says so of its own device: %q: %s", sub, d.Name)
		}
	}
	// The table is a copy: a caller that changes one changes nothing else's.
	PhoneRows()[0].Params[0] = "x"
	DecisionsFor(Access, accessLock, Tier{})[0].Params[0] = "x"
	require.Equal(t, ParamAccess, DecisionsFor(Access, accessLock, Tier{})[0].Params[0])
}

// Sealed is the bytes Seal hashes, for every kind, and they are canonical.
func TestSealed_IsWhatSealHashes(t *testing.T) {
	for _, tier := range phTiers() {
		for _, it := range nmItems(t, nmRows(), tier, nmNow) {
			b, err := it.Sealed()
			require.NoError(t, err)
			require.Equal(t, it.Hash, hashOf(b), it.ID)
			again, err := jcs.Canonicalize(b)
			require.NoError(t, err)
			require.Equal(t, string(again), string(b), it.ID)
		}
	}
	it := nmByID(t, nmItems(t, nmRows(), Tier{}, nmNow), "gates:01GATE")
	it.Title = "bad \xff title"
	b, err := it.Sealed()
	require.NoError(t, err)
	require.Contains(t, string(b), "bad \uFFFD title (bytes sha256:", "a phone draws the repaired text and that the bytes were others")
	it.Evidence[0].Name = "bad \xff name"
	b, err = it.Sealed()
	require.ErrorIs(t, err, jcs.ErrInvalidUTF8, "a name of this server's own is never repaired")
	require.Nil(t, b)
}

// phMutate calls try with v changed in one place at a time: every member of
// every struct v holds, by its path. try is handed the path; the value is put
// back after each.
func phMutate(v reflect.Value, path string, try func(path string)) {
	set := func(nv reflect.Value) {
		old := reflect.New(v.Type()).Elem()
		old.Set(v)
		v.Set(nv)
		try(path)
		v.Set(old)
	}
	switch x := v.Interface().(type) {
	case time.Time:
		set(reflect.ValueOf(x.Add(time.Hour)))
		return
	case *time.Time:
		moved := nmNow.Add(77 * time.Hour)
		set(reflect.ValueOf(&moved))
		return
	case []string:
		set(reflect.ValueOf(append(slices.Clone(x), "another")))
		return
	}
	switch v.Kind() {
	case reflect.String:
		set(reflect.ValueOf(v.String() + "x").Convert(v.Type()))
	case reflect.Bool:
		set(reflect.ValueOf(!v.Bool()))
	case reflect.Pointer:
		phMutate(v.Elem(), path, try)
	case reflect.Slice:
		// Its own copy: the elements are changed in place.
		own := reflect.AppendSlice(reflect.MakeSlice(v.Type(), 0, v.Len()), v)
		v.Set(own)
		phMutate(v.Index(0), path+"[0]", try)
	case reflect.Struct:
		for i := range v.NumField() {
			phMutate(v.Field(i), path+"."+v.Type().Field(i).Name, try)
		}
	default:
		panic(fmt.Sprintf("%s is a %s: say how it is changed", path, v.Kind()))
	}
}

// Everything an item can show is in the sealed bytes, member by member and by
// reflection, so a member added later and left out of the hash fails here
// rather than on a phone. What is outside is this list, and a phone signs none
// of it.
func TestSealed_WhatItLeavesOut(t *testing.T) {
	outside := map[string]bool{
		"Item.Hash":                true, // the hash itself
		"Item.Detail[0].Name":      true, // read for the one item, bound or live
		"Item.Detail[0].Value":     true,
		"Item.Detail[0].Values":    true,
		"Item.Detail[0].At":        true,
		"Item.Detail[0].Words":     true,
		"Item.Detail[0].Cut":       true,
		"Item.Detail[0].Altered":   true,
		"Item.Detail[0].Sum":       true,
		"Item.Detail[0].Live":      true,
		"Item.Question.Live":       true, // never set on what is not detail
		"Item.Evidence[0].Live":    true,
		"Item.Decisions[0].Phone":  true, // a phone goes by its own table
		"Item.Decisions[0].Params": true,
		"Item.Decisions[0].Bind":   true,
	}
	it := nmByID(t, nmItems(t, nmRows(), Tier{PeerAuth: true}, nmNow), "gates:01GATE")
	it.Detail = []Fact{{Name: "chain", Values: []string{"open a step"}, Live: true}}
	before, err := it.Sealed()
	require.NoError(t, err)
	tried := map[string]bool{}
	phMutate(reflect.ValueOf(&it).Elem(), "Item", func(path string) {
		after, err := it.Sealed()
		require.NoError(t, err, path)
		tried[path] = true
		if outside[path] {
			require.Equal(t, string(before), string(after), "%s is no part of what is signed", path)
		} else {
			require.NotEqual(t, string(before), string(after), "%s can be shown, and the sealed bytes do not say it", path)
		}
	})
	for path := range outside {
		require.True(t, tried[path], "%s is no member any more", path)
	}
	require.Greater(t, len(tried), 30, "the walk reached the item's parts")
}

// The one-item read hands out the list's sealed bytes whatever its detail
// says: a detail that changes never moves the item's hash.
func TestSealed_DetailNeverMovesIt(t *testing.T) {
	ctx := context.Background()
	db, now := nrDB(t), time.Now()
	ndSeed(t, db, now)
	reader := nrReader(t, db, now)
	listed := reader.List(ctx, nrEvery)
	for _, want := range listed.Items {
		sealed, err := want.Sealed()
		require.NoError(t, err)
		details := map[string]bool{}
		for _, plan := range []string{nrSum(ndPlanBody), "the file moved on"} {
			reader.Outside = ndOutside(plan)
			reader.Outside.Access = func(context.Context, string) ([]Fact, error) {
				return []Fact{list("warnings", []string{"a warning about " + plan})}, nil
			}
			reader.Outside.HeldDiff = func(context.Context, store.HeldWrite) ([]string, bool, error) {
				return []string{"+" + plan}, false, nil
			}
			got, ok := reader.One(ctx, nrEvery, want.ID)
			require.True(t, ok)
			b, err := got.Sealed()
			require.NoError(t, err)
			require.Equal(t, string(sealed), string(b), want.ID)
			require.Equal(t, hashOf(b), got.Hash, want.ID)
			details[fmt.Sprintf("%+v", got.Detail)] = true
		}
		if slices.Contains([]string{Access, Held, Plans}, want.Kind) {
			require.Len(t, details, 2, "%s: its detail did change", want.ID)
		}
	}
}

func phProposal() store.Proposal {
	return store.Proposal{ID: "01PROPOSAL", Kind: store.ProposalMerge, Status: store.ProposalPending, CreatedAt: nmAt(90),
		Payload: map[string]any{"key": "merge:a:b", "keep": map[string]any{"id": "01A", "name": "deploy-freeze"},
			"drop": map[string]any{"id": "01B", "name": "deploy-freeze-old"}, "score": 0.93, "outside_text": true}}
}

// A proposal's bytes are the whole of its row that a decision reads: each
// member moves its sum, and nothing else of the row does.
func TestProposalSum_MovesWithTheEntry(t *testing.T) {
	base, err := ProposalSum(phProposal())
	require.NoError(t, err)
	b, err := SealProposal(phProposal())
	require.NoError(t, err)
	require.Equal(t, `{"created":"2026-12-26T10:30:00Z","id":"01PROPOSAL","kind":"merge","payload":{`+
		`"drop":{"id":"01B","name":"deploy-freeze-old"},"keep":{"id":"01A","name":"deploy-freeze"},"key":"merge:a:b",`+
		`"outside_text":true,"score":0.93},"v":1}`, string(b))

	for name, change := range map[string]func(*store.Proposal){
		"id":            func(p *store.Proposal) { p.ID += "x" },
		"kind":          func(p *store.Proposal) { p.Kind = store.ProposalArchive },
		"created":       func(p *store.Proposal) { p.CreatedAt = nmNow },
		"a member":      func(p *store.Proposal) { p.Payload["score"] = 0.94 },
		"a deep member": func(p *store.Proposal) { p.Payload["drop"].(map[string]any)["id"] = "01C" },
		"one more":      func(p *store.Proposal) { p.Payload["proposed_by"] = "cc/1a2b" },
		"no payload":    func(p *store.Proposal) { p.Payload = nil },
	} {
		p := phProposal()
		change(&p)
		got, err := ProposalSum(p)
		require.NoError(t, err, name)
		require.NotEqual(t, base, got, name)
	}
	decided := phProposal()
	decided.ResolvedAt, decided.ResolvedBy, decided.Result = &decided.CreatedAt, "owner", map[string]any{"kept": "x"}
	same, err := ProposalSum(decided)
	require.NoError(t, err)
	require.Equal(t, base, same)

	bad := phProposal()
	bad.Payload["key"] = "bad \xff key"
	_, err = ProposalSum(bad)
	require.ErrorIs(t, err, jcs.ErrInvalidUTF8)
	bad.Payload["key"] = []int{1}
	_, err = ProposalSum(bad)
	require.ErrorIs(t, err, jcs.ErrUnsupported)
}

// The sum is one for a row the store wrote and read back.
func TestProposalSum_OfAStoredProposal(t *testing.T) {
	ctx, db := context.Background(), nrDB(t)
	made, err := store.CreateProposal(ctx, db, store.ProposalArchive, map[string]any{"key": "archive:a", "id": "01A", "days": 45,
		"sources": []string{"one", "two"}})
	require.NoError(t, err)
	var sums []string
	for range 2 {
		read, ok, err := store.ProposalByID(ctx, db, made.ID)
		require.NoError(t, err)
		require.True(t, ok)
		sum, err := ProposalSum(read)
		require.NoError(t, err)
		sums = append(sums, sum)
	}
	require.Equal(t, sums[0], sums[1])
}

func TestEntriesSum_BindsEachIDToItsSum(t *testing.T) {
	a, b := Entry{ID: "01A", Sum: "sha256:aa"}, Entry{ID: "01B", Sum: "sha256:bb"}
	base := EntriesSum([]Entry{a, b})
	require.Equal(t, Sum("01A", "sha256:aa", "01B", "sha256:bb"), base)
	in := []Entry{b, a}
	require.Equal(t, base, EntriesSum(in), "in the order of the ids, whatever order they are named in")
	require.Equal(t, []Entry{b, a}, in, "the caller's list is left as it is")
	for _, other := range [][]Entry{{a}, {b}, {}, {a, b, b}, {{ID: "01A", Sum: "sha256:bb"}, {ID: "01B", Sum: "sha256:aa"}}} {
		require.NotEqual(t, base, EntriesSum(other), "%v", other)
	}
}
