package approval

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/jcs"
)

// pfFacts is a request's facts with every member filled in, more than one
// request ever has, and their digest.
func pfFacts() Facts {
	at := time.Date(2026, 12, 26, 12, 0, 0, 5_000_000, time.UTC)
	return pfDigested(Facts{
		ID: "01REQUEST", Short: "R-UEST", Project: "example-finance", Isolation: "confidential", Access: "read-only", Kind: "grant",
		Program: "/opt/claude/versions/2.1.319", Agent: "Claude Code 2.1.319", PID: 4242, UID: 501, Session: "cc/1a2b", SessionID: "01SESSION",
		CWD: "/work/legal", Repo: "legal", Model: "example-model", Reason: "reconcile the \"March\" ledger",
		Warnings:    []Warning{{Code: WarnCopyInto, Text: "content may be copied"}, {Code: WarnTainted, Text: "the session read text from outside"}},
		RequestedAt: at, ExpiresAt: at.Add(RequestTTL), From: "example-legal",
		Carry:         &CarryFacts{Home: "example-legal", Holds: []string{"example-finance", "example-legal"}, WriteTo: []string{"example-legal"}},
		AccessChoices: []string{"read-only", "read-write"}, AskedAccess: "read-write", ReadWrite: "it may change example-finance",
		Locked: true, Account: "_example_agent",
	})
}

func pfDigested(f Facts) Facts {
	f.Digest = digestOf(f)
	return f
}

// The digest every passkey, Touch ID key and terminal approval binds is what
// it was before the canonical form: these two values were taken from it then.
func TestDigestOf_IsWhatItWas(t *testing.T) {
	require.Equal(t, "7cf7b59a3db265fade2bacf2d7a01f82caeb90b3657240387e8ea7464c0f718b", pfFacts().Digest)
	require.Equal(t, "229378530cf81dd6afd31c0b1935d901d2fd156c2ba665a6e215a4e204e8f956", digestOf(Facts{ID: "01REQUEST", Kind: "request"}))
}

// The canonical form, byte for byte. A change here is a new version of it:
// phones hold the old one.
func TestCanonicalFacts_AreTheseBytes(t *testing.T) {
	b, err := CanonicalFacts(pfFacts())
	require.NoError(t, err)
	require.Equal(t, `{"access":"read-only","access_choices":["read-only","read-write"],"account":"_example_agent",`+
		`"agent":"Claude Code 2.1.319","asked_access":"read-write",`+
		`"carry":{"holds":["example-finance","example-legal"],"home":"example-legal","write_to":["example-legal"]},`+
		`"cwd":"/work/legal","digest":"`+pfFacts().Digest+`","expires_at":"2026-12-26T12:15:00.005000000Z","from":"example-legal",`+
		`"id":"01REQUEST","isolation":"confidential","kind":"grant","locked":"yes","model":"example-model","pid":"4242",`+
		`"program":"/opt/claude/versions/2.1.319","project":"example-finance","read_write":"it may change example-finance",`+
		`"reason":"reconcile the \"March\" ledger","repo":"legal","requested_at":"2026-12-26T12:00:00.005000000Z","session":"cc/1a2b",`+
		`"session_id":"01SESSION","short_id":"R-UEST","uid":"501","v":"1",`+
		`"warnings":[{"code":"copy_into","text":"content may be copied"},`+
		`{"code":"session_tainted","text":"the session read text from outside"}]}`, string(b))

	// A request that says as little as one can: no member is left out, a
	// carry nobody stated is not a carry from the global scope, and no value
	// is a number, a boolean or a null.
	b, err = CanonicalFacts(pfDigested(Facts{ID: "01REQUEST"}))
	require.NoError(t, err)
	for _, part := range []string{`"access_choices":[]`, `"carry":{}`, `"warnings":[]`, `"locked":"no"`, `"pid":"0"`, `"requested_at":""`} {
		require.Contains(t, string(b), part)
	}
	home, err := CanonicalFacts(pfDigested(Facts{ID: "01REQUEST", Carry: &CarryFacts{}}))
	require.NoError(t, err)
	require.Contains(t, string(home), `"carry":{"holds":[],"home":"","write_to":[]}`)
}

// pfParse reads canonical facts as a phone does, and refuses any value that
// is not a string, a list or an object.
func pfParse(t *testing.T, b []byte) map[string]any {
	t.Helper()
	v, err := jcs.Parse(b)
	require.NoError(t, err)
	var check func(path string, v any)
	check = func(path string, v any) {
		switch x := v.(type) {
		case string:
		case []any:
			for i, e := range x {
				check(fmt.Sprintf("%s[%d]", path, i), e)
			}
		case map[string]any:
			for name, e := range x {
				check(path+"."+name, e)
			}
		default:
			t.Errorf("%s is a %T: a value is a string, a list or an object", path, v)
		}
	}
	check("facts", v)
	m, ok := v.(map[string]any)
	require.True(t, ok)
	return m
}

// pfNames is a struct's member names, as its JSON has them.
func pfNames(typ reflect.Type) []string {
	var out []string
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func pfKeys(v any) []string {
	m, _ := v.(map[string]any)
	out := make([]string, 0, len(m))
	for name := range m {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// pfMutate calls try with v changed in one leaf at a time, by its path of
// JSON names, and puts it back after each. text, when it is set, is what every
// string becomes, and only strings are changed.
func pfMutate(v reflect.Value, path, text string, try func(path string)) {
	set := func(nv reflect.Value) {
		old := reflect.New(v.Type()).Elem()
		old.Set(v)
		v.Set(nv)
		try(path)
		v.Set(old)
	}
	if at, ok := v.Interface().(time.Time); ok {
		if text == "" {
			set(reflect.ValueOf(at.Add(time.Nanosecond)))
		}
		return
	}
	switch v.Kind() {
	case reflect.String:
		if text != "" {
			set(reflect.ValueOf(text))
		} else {
			set(reflect.ValueOf(v.String() + "x"))
		}
	case reflect.Bool:
		if text == "" {
			set(reflect.ValueOf(!v.Bool()))
		}
	case reflect.Int32:
		if text == "" {
			set(reflect.ValueOf(int32(v.Int() + 1)))
		}
	case reflect.Uint32:
		if text == "" {
			set(reflect.ValueOf(uint32(v.Uint() + 1)))
		}
	case reflect.Pointer:
		if text == "" {
			set(reflect.Zero(v.Type()))
		}
		pfMutate(v.Elem(), path, text, try)
	case reflect.Slice:
		if text == "" {
			set(v.Slice(0, v.Len()-1))
		}
		for i := range v.Len() {
			pfMutate(v.Index(i), path, text, try)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
			at := name
			if path != "" {
				at = path + "." + name
			}
			pfMutate(v.Field(i), at, text, try)
		}
	default:
		panic(fmt.Sprintf("%s is a %s: say how it is changed, and what its canonical form is", path, v.Kind()))
	}
}

// Every member of the facts is in the canonical form under its own name, by
// reflection: a member added to Facts, to a warning or to a carry and not to
// CanonicalFacts fails here. And each moves its own member of the form, not
// only the digest that covers it.
func TestCanonicalFacts_HaveEveryMember(t *testing.T) {
	f := pfFacts()
	b, err := CanonicalFacts(f)
	require.NoError(t, err)
	got := pfParse(t, b)
	require.ElementsMatch(t, append(pfNames(reflect.TypeFor[Facts]()), "v"), pfKeys(got), "v is the one member Facts has not")
	require.Equal(t, pfNames(reflect.TypeFor[CarryFacts]()), pfKeys(got["carry"]))
	warnings, _ := got["warnings"].([]any)
	require.Len(t, warnings, 2)
	require.Equal(t, pfNames(reflect.TypeFor[Warning]()), pfKeys(warnings[0]))

	hashes, tried := map[string]string{phonemsg.Hash(b): "the facts as they stand"}, 0
	pfMutate(reflect.ValueOf(&f).Elem(), "", "", func(path string) {
		moved := f
		member, _, _ := strings.Cut(path, ".")
		if member == "digest" {
			_, err := CanonicalFacts(moved)
			require.ErrorIs(t, err, ErrFactsDigest)
			return
		}
		moved = pfDigested(moved)
		b, err := CanonicalFacts(moved)
		require.NoError(t, err, path)
		now := pfParse(t, b)
		require.NotEqual(t, got[member], now[member], "%s moved and its member does not say so", path)
		require.NotEqual(t, got["digest"], now["digest"], path)
		hash := phonemsg.Hash(b)
		require.NotContains(t, hashes, hash, "%s and %s reach one hash", path, hashes[hash])
		hashes[hash] = path
		tried++
	})
	require.Greater(t, tried, 35, "the walk reached every member")
}

// Text that is not valid UTF-8 is refused wherever it stands. The digest does
// not see the difference: encoding/json writes U+FFFD for it, so two requests
// that differ there share one, and only the canonical form tells them apart.
func TestCanonicalFacts_RefuseInvalidUTF8(t *testing.T) {
	const bad = "bad \xff text"
	f, tried := pfFacts(), 0
	pfMutate(reflect.ValueOf(&f).Elem(), "", bad, func(path string) {
		if path == "digest" {
			return
		}
		b, err := CanonicalFacts(pfDigested(f))
		require.ErrorIs(t, err, jcs.ErrInvalidUTF8, path)
		require.Nil(t, b, path)
		tried++
	})
	require.Greater(t, tried, 25, "the walk reached every text")

	f.Reason = bad
	repaired := f
	repaired.Reason = strings.ToValidUTF8(bad, string(rune(0xFFFD)))
	require.Equal(t, digestOf(f), digestOf(repaired), "the reason the canonical form exists")
	_, err := CanonicalFacts(pfDigested(repaired))
	require.NoError(t, err)
}

// Facts that do not carry their own digest are nobody's to approve.
func TestCanonicalFacts_CarryTheirOwnDigest(t *testing.T) {
	f := pfFacts()
	f.Warnings = f.Warnings[:1]
	_, err := CanonicalFacts(f)
	require.ErrorIs(t, err, ErrFactsDigest, "a warning dropped after the facts were read")
	f.Digest = ""
	_, err = CanonicalFacts(f)
	require.ErrorIs(t, err, ErrFactsDigest)
}

func TestPhoneForms(t *testing.T) {
	require.Equal(t, "yes", PhoneFlag(true))
	require.Equal(t, "no", PhoneFlag(false))
	require.Empty(t, PhoneTime(time.Time{}))
	at := time.Date(2026, 12, 26, 14, 0, 0, 1, time.FixedZone("east", 2*60*60))
	require.Equal(t, "2026-12-26T12:00:00.000000001Z", PhoneTime(at), "one spelling for an instant, wherever it was read")
	require.Equal(t, "2026-12-26T12:00:00.000000000Z", PhoneTime(at.Add(-time.Nanosecond)))
}

// The facts the daemon states of a waiting request have a canonical form, and
// a warning that appears while it waits moves its hash: what the owner signs
// over is then not what stands.
func TestCanonicalFacts_ANewWarningMovesTheHash(t *testing.T) {
	f := newReqFixture(t)
	ctx := context.Background()
	sess := f.session(t, "cc/fin", "/work/ops", agent)
	a := f.request(t, lockFin, sess, bridge, agent, shell)
	read := func() (Facts, string) {
		facts, err := f.svc.Facts(ctx, a.ID)
		require.NoError(t, err)
		b, err := CanonicalFacts(facts)
		require.NoError(t, err)
		var plain map[string]any
		require.NoError(t, json.Unmarshal(b, &plain), "any JSON reader reads it")
		return facts, phonemsg.Hash(b)
	}
	before, hash := read()
	_, again := read()
	require.Equal(t, hash, again, "nothing moved, and the hash did not")

	f.request(t, lockLeg, sess, bridge, agent, shell)
	after, moved := read()
	require.Len(t, after.Warnings, len(before.Warnings)+1)
	require.True(t, slices.ContainsFunc(after.Warnings, func(w Warning) bool { return w.Code == WarnOtherPending }))
	require.NotEqual(t, hash, moved)

	_, err := store.SetSessionTaint(ctx, f.db, sess, "outside-text", "test", f.now)
	require.NoError(t, err)
	_, tainted := read()
	require.NotEqual(t, moved, tainted)
}
