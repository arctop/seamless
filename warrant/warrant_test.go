package warrant

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/sshsig/sshsigtest"
	"github.com/arctop/seamless/jcs"
	"github.com/stretchr/testify/require"
)

// fixture is a verifier over the vectors' fixed material, with the
// generator at hand to sign more.
func fixture(t *testing.T) (*vectorGen, *Verifier) {
	t.Helper()
	g := newVectorGen(t)
	keys, err := ParseKeys(g.keysJSON)
	require.NoError(t, err)
	signers, err := ParseSSHSigners([]byte(g.signers))
	require.NoError(t, err)
	return g, &Verifier{Audience: vecAudience, Catalogs: []*Catalog{g.catalog}, Keys: keys, Signers: signers, Nonces: &MemoryNonces{}}
}

func TestWarrant_CanonicalRoundTrip(t *testing.T) {
	g := newVectorGen(t)
	w := g.create("round trip", func(w *Warrant) {
		w.Attachments = []Attachment{{Note: g.id(), SHA256: HashHex([]byte("digest"))}}
	})
	b, err := w.Canonical()
	require.NoError(t, err)
	got, err := ParseWarrant(b)
	require.NoError(t, err)
	require.Equal(t, w, got)
	again, err := got.Canonical()
	require.NoError(t, err)
	require.Equal(t, b, again)
	require.True(t, bytes.HasPrefix(b, []byte(`{"action":"create_change","attachments":[`)), "members sort, and the canonical form starts with {\"")

	scope := g.create("scope round trip", func(w *Warrant) {
		w.Kind, w.Action, w.Chain, w.Renews = KindScope, "work_scope", g.id(), g.id()
		w.Params, w.Target, w.Objects, w.Preconditions = map[string]any{}, map[string]string{}, map[string]string{}, []string{}
		w.Scope = &Scope{Accounts: []string{"_example_worker"}, Projects: []string{}, Plans: []string{}, Urgent: true}
	})
	b, err = scope.Canonical()
	require.NoError(t, err)
	got, err = ParseWarrant(b)
	require.NoError(t, err)
	require.Equal(t, scope, got)
}

// The value rules: each mutation of a valid warrant's object, encoded
// canonically, is refused as bad_type (or noncanonical, where check 1
// decides).
func TestParseWarrant_Rules(t *testing.T) {
	g := newVectorGen(t)
	cases := []struct {
		name string
		mut  func(m map[string]any)
		want Code
	}{
		{"control character in params", func(m map[string]any) { m["params"].(map[string]any)["title"] = "a\x07b" }, CodeBadType},
		{"newline in params", func(m map[string]any) { m["params"].(map[string]any)["title"] = "a\nb" }, CodeBadType},
		{"DEL", func(m map[string]any) { m["params"].(map[string]any)["title"] = "a\x7fb" }, CodeBadType},
		{"C1 control", func(m map[string]any) { m["params"].(map[string]any)["title"] = "a\u0085b" }, CodeBadType},
		{"bidi override in target", func(m map[string]any) { m["target"] = map[string]any{"repo": "a\u202eb"} }, CodeBadType},
		{"bidi isolate in justification", func(m map[string]any) { m["justification"] = "a\u2066b" }, CodeBadType},
		{"tab in justification", func(m map[string]any) { m["justification"] = "a\tb" }, CodeBadType},
		{"non-ASCII member name", func(m map[string]any) { m["params"].(map[string]any)["tïtle"] = "x" }, CodeBadType},
		{"empty member name", func(m map[string]any) { m["params"].(map[string]any)[""] = "x" }, CodeBadType},
		{"missing field", func(m map[string]any) { delete(m, "justification") }, CodeBadType},
		{"null field", func(m map[string]any) { m["renews"] = nil }, CodeBadType},
		{"wrong JSON type", func(m map[string]any) { m["preconditions"] = "head_unchanged" }, CodeBadType},
		{"bad id", func(m map[string]any) { m["id"] = "01M9AWR4V0000000000000000L" }, CodeBadType},
		{"bad kind", func(m map[string]any) { m["kind"] = "job" }, CodeBadType},
		{"bad tier", func(m map[string]any) { m["tier"] = "passkey" }, CodeBadType},
		{"uppercase catalog hash", func(m map[string]any) { m["catalog_hash"] = strings.ToUpper(m["catalog_hash"].(string)) }, CodeBadType},
		{"audience pattern", func(m map[string]any) { m["audience"] = "Code_Host" }, CodeBadType},
		{"object hash algorithm", func(m map[string]any) { m["objects"] = map[string]any{"head": "md5:00", "base": "sha1:00"} }, CodeBadType},
		{"object hash case", func(m map[string]any) {
			m["objects"].(map[string]string)["head"] = strings.ToUpper(m["objects"].(map[string]string)["head"])
		}, CodeBadType},
		{"short nonce", func(m map[string]any) { m["nonce"] = b64(make([]byte, 16)) }, CodeBadType},
		{"padded nonce", func(m map[string]any) { m["nonce"] = b64(make([]byte, 32)) + "=" }, CodeBadType},
		{"time with an offset", func(m map[string]any) { m["issued_at"] = "2026-12-07T23:15:00+00:00" }, CodeBadType},
		{"time with fractions", func(m map[string]any) { m["issued_at"] = "2026-12-07T23:15:00.5Z" }, CodeBadType},
		{"expires before issued", func(m map[string]any) { m["expires_at"] = m["issued_at"] }, CodeBadType},
		{"empty mission", func(m map[string]any) { m["requester"].(map[string]any)["mission"] = "" }, CodeBadType},
		{"long mission", func(m map[string]any) { m["requester"].(map[string]any)["mission"] = strings.Repeat("m", 129) }, CodeBadType},
		{"unknown requester field", func(m map[string]any) { m["requester"].(map[string]any)["uid"] = "501" }, CodeBadType},
		{"long justification", func(m map[string]any) { m["justification"] = strings.Repeat("j", 2001) }, CodeBadType},
		{"scope on an action warrant", func(m map[string]any) { m["chain"] = "01M9AWR4V00000000000000099" }, CodeBadType},
		{"renews on an action warrant", func(m map[string]any) { m["renews"] = "01M9AWR4V00000000000000099" }, CodeBadType},
		{"scope warrant without chain", func(m map[string]any) {
			m["kind"] = KindScope
			m["scope"] = map[string]any{"accounts": []string{}, "projects": []string{}, "plans": []string{}, "session_budget": 0, "urgent": false, "renewal_period_s": 0}
		}, CodeBadType},
		{"empty attachments", func(m map[string]any) { m["attachments"] = []any{} }, CodeBadType},
		{"attachment hash", func(m map[string]any) {
			m["attachments"] = []any{map[string]any{"note": "01M9AWR4V00000000000000099", "sha256": "00"}}
		}, CodeBadType},
		{"params over 16 KiB", func(m map[string]any) { m["params"].(map[string]any)["title"] = strings.Repeat("x", 17<<10) }, CodeBadType},
		{"not an object", nil, CodeBadType},
		{"integer past 2^53-1", func(m map[string]any) { m["params"].(map[string]any)["n"] = int64(1 << 53) }, CodeNoncanonical},
		{"over 64 KiB", func(m map[string]any) { m["justification"] = strings.Repeat("x", 65<<10) }, CodeNoncanonical},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var b []byte
			if tc.mut == nil {
				b = []byte(`["seamless.warrant/1"]`)
			} else {
				b = g.encodeRaw(g.create(tc.name, nil), tc.mut)
			}
			_, err := ParseWarrant(b)
			require.Equal(t, tc.want, CodeOf(err), "%v", err)
		})
	}
	// The one newline a warrant may carry, and the largest integers.
	b := g.encodeRaw(g.create("newline", nil), func(m map[string]any) {
		m["justification"] = "line one\nline two"
		m["params"].(map[string]any)["n"] = int64(MaxSafeInteger)
		m["params"].(map[string]any)["m"] = int64(-MaxSafeInteger)
	})
	_, err := ParseWarrant(b)
	require.NoError(t, err)
}

func TestParseBatch_Rules(t *testing.T) {
	h1, h2 := HashHex([]byte("1")), HashHex([]byte("2"))
	ok := &Batch{ID: "01M9AWR4V00000000000000001", IssuedAt: vecIssued, Warrants: []string{h1, h2}}
	b, err := ok.Canonical()
	require.NoError(t, err)
	got, err := ParseBatch(b)
	require.NoError(t, err)
	require.Equal(t, ok, got)
	require.True(t, got.Contains(h2))
	require.False(t, got.Contains(HashHex([]byte("3"))))

	for name, w := range map[string][]string{"empty": {}, "duplicate": {h1, h1}, "not a hash": {"abc"}} {
		bad := &Batch{ID: ok.ID, IssuedAt: vecIssued, Warrants: w}
		_, err := bad.Canonical()
		require.Equal(t, CodeBadType, CodeOf(err), name)
	}
	_, err = ParseBatch([]byte(`{"id":"01M9AWR4V00000000000000001","issued_at":"2026-12-07T23:15:00Z","type":"seamless.warrant/1","warrants":["` + h1 + `"]}`))
	require.Equal(t, CodeBadType, CodeOf(err), "a warrant's type never passes for a batch")
	_, err = ParseBatch([]byte(`{"type":"seamless.warrant-batch/1", "id":"x"}`))
	require.Equal(t, CodeNoncanonical, CodeOf(err))
}

func TestParseCatalog_Refuses(t *testing.T) {
	cases := []struct {
		name string
		mut  func(c map[string]any, a map[string]any)
	}{
		{"unknown catalog field", func(c, _ map[string]any) { c["version"] = 2 }},
		{"wrong type", func(c, _ map[string]any) { c["type"] = "seamless.catalog/1" }},
		{"bad name", func(c, _ map[string]any) { c["name"] = "Code Host" }},
		{"no actions", func(c, _ map[string]any) { c["actions"] = []any{} }},
		{"unknown action field", func(_, a map[string]any) { a["cost"] = 1 }},
		{"bad action name", func(_, a map[string]any) { a["name"] = "create-change" }},
		{"unknown tier", func(_, a map[string]any) { a["tiers"] = []any{"touchid"} }},
		{"no tier", func(_, a map[string]any) { a["tiers"] = []any{} }},
		{"repeated tier", func(_, a map[string]any) { a["tiers"] = []any{"passkey", "passkey"} }},
		{"ttl over seven days", func(_, a map[string]any) { a["max_ttl_s"] = 7*24*3600 + 1 }},
		{"zero ttl", func(_, a map[string]any) { a["max_ttl_s"] = 0 }},
		{"repeated target", func(_, a map[string]any) { a["target"] = []any{"repo", "repo"} }},
		{"bad object key", func(_, a map[string]any) { a["objects"] = []any{"Head"} }},
		{"repeated precondition", func(_, a map[string]any) {
			a["preconditions"] = []any{map[string]any{"id": "x", "description": ""}, map[string]any{"id": "x", "description": ""}}
		}},
		{"params not an object schema", func(_, a map[string]any) { a["params"] = map[string]any{"type": "string", "maxLength": 3} }},
		{"additionalProperties true", func(_, a map[string]any) { a["params"].(map[string]any)["additionalProperties"] = true }},
		{"additionalProperties missing", func(_, a map[string]any) { delete(a["params"].(map[string]any), "additionalProperties") }},
		{"unsupported schema type", func(_, a map[string]any) { props(a)["n"] = map[string]any{"type": "number"} }},
		{"unsupported keyword", func(_, a map[string]any) { props(a)["title"].(map[string]any)["format"] = "email" }},
		{"string without maxLength", func(_, a map[string]any) { props(a)["s"] = map[string]any{"type": "string"} }},
		{"maxLength over 4096", func(_, a map[string]any) { props(a)["s"] = map[string]any{"type": "string", "maxLength": 4097} }},
		{"invalid pattern", func(_, a map[string]any) {
			props(a)["s"] = map[string]any{"type": "string", "maxLength": 9, "pattern": "(?<=x)"}
		}},
		{"empty enum", func(_, a map[string]any) {
			props(a)["s"] = map[string]any{"type": "string", "maxLength": 9, "enum": []any{}}
		}},
		{"repeated enum", func(_, a map[string]any) {
			props(a)["s"] = map[string]any{"type": "string", "maxLength": 9, "enum": []any{"a", "a"}}
		}},
		{"minimum above maximum", func(_, a map[string]any) {
			props(a)["n"] = map[string]any{"type": "integer", "minimum": 2, "maximum": 1}
		}},
		{"array without maxItems", func(_, a map[string]any) {
			props(a)["l"] = map[string]any{"type": "array", "items": map[string]any{"type": "boolean"}}
		}},
		{"required not declared", func(_, a map[string]any) { a["params"].(map[string]any)["required"] = []any{"missing"} }},
		{"bad property name", func(_, a map[string]any) { props(a)["Title"] = map[string]any{"type": "boolean"} }},
		{"a float", func(_, a map[string]any) { a["max_ttl_s"] = 1.5 }},
		{"renewal grace on an action", func(_, a map[string]any) { a["renewal_grace_s"] = 3600 }},
		{"negative renewal grace", func(c, _ map[string]any) { scopeAction(c)["renewal_grace_s"] = -1 }},
		{"renewal grace over seven days", func(c, _ map[string]any) { scopeAction(c)["renewal_grace_s"] = 7*24*3600 + 1 }},
		{"renewal grace not an integer", func(c, _ map[string]any) { scopeAction(c)["renewal_grace_s"] = "1h" }},
		{"control in a title", func(_, a map[string]any) { a["title"] = "Open\na change" }},
		{"nested too deep", func(_, a map[string]any) {
			s := map[string]any{"type": "boolean"}
			for range 9 {
				s = map[string]any{"type": "array", "maxItems": 1, "items": s}
			}
			props(a)["deep"] = s
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := vecCatalog("x")
			tc.mut(c, c["actions"].([]any)[0].(map[string]any))
			_, err := ParseCatalog(mustJSON(t, c))
			require.ErrorIs(t, err, ErrCatalog)
		})
	}
	// Duplicates and invalid UTF-8 are the strict parser's.
	_, err := ParseCatalog([]byte(`{"type":"seamless.warrant-catalog/1","name":"a","name":"b"}`))
	require.ErrorIs(t, err, ErrCatalog)
	require.ErrorIs(t, err, jcs.ErrDuplicateKey)
}

func props(a map[string]any) map[string]any {
	return a["params"].(map[string]any)["properties"].(map[string]any)
}

// The catalog hash is over the canonical form, whatever the file's layout.
// scopeAction is the vectors' catalog's scope action (work_scope).
func scopeAction(c map[string]any) map[string]any {
	for _, a := range c["actions"].([]any) {
		if m := a.(map[string]any); m["kind"] == KindScope {
			return m
		}
	}
	panic("the vectors' catalog has no scope action")
}

// A scope action's renewal_grace_s is optional: absent it is 0, and a
// scope warrant then lives its renewal period and no more.
func TestParseCatalog_RenewalGrace(t *testing.T) {
	c := vecCatalog("x")
	cat, err := ParseCatalog(mustJSON(t, c))
	require.NoError(t, err)
	a, ok := cat.Action("work_scope")
	require.True(t, ok)
	require.Equal(t, int64(86400), a.RenewalGraceSeconds)
	create, _ := cat.Action("create_change")
	require.Zero(t, create.RenewalGraceSeconds)

	delete(scopeAction(c), "renewal_grace_s")
	cat, err = ParseCatalog(mustJSON(t, c))
	require.NoError(t, err)
	a, _ = cat.Action("work_scope")
	require.Zero(t, a.RenewalGraceSeconds)
}

func TestParseCatalog_HashIsOverTheCanonicalForm(t *testing.T) {
	c := vecCatalog("x")
	indented, err := ParseCatalog(mustJSON(t, c))
	require.NoError(t, err)
	compact, err := json.Marshal(c)
	require.NoError(t, err)
	flat, err := ParseCatalog(compact)
	require.NoError(t, err)
	require.Equal(t, indented.HashHex(), flat.HashHex())
	canonical, err := jcs.Canonicalize(compact)
	require.NoError(t, err)
	require.Equal(t, HashHex(canonical), flat.HashHex())
	require.Equal(t, canonical, flat.Canonical())
}

func TestSchema_Validate(t *testing.T) {
	c := vecCatalog("x")
	a := c["actions"].([]any)[0].(map[string]any)
	props(a)["count"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 3}
	props(a)["labels"] = map[string]any{"type": "array", "maxItems": 2, "items": map[string]any{"type": "string", "maxLength": 4, "enum": []any{"bug", "docs"}}}
	props(a)["branch"] = map[string]any{"type": "string", "maxLength": 20, "pattern": "^[a-z-]+$"}
	cat, err := ParseCatalog(mustJSON(t, c))
	require.NoError(t, err)
	action, ok := cat.Action("create_change")
	require.True(t, ok)
	good := map[string]any{"title": "ok", "draft": true, "count": 2.0, "labels": []any{"bug"}, "branch": "fix-it"}
	require.NoError(t, action.ValidateParams(good))
	bad := []map[string]any{
		{"draft": true},
		{"title": strings.Repeat("é", 201)},
		{"title": "ok", "extra": "x"},
		{"title": 1.0},
		{"title": "ok", "draft": "yes"},
		{"title": "ok", "count": 0.0},
		{"title": "ok", "count": 4.0},
		{"title": "ok", "labels": []any{"bug", "docs", "bug"}},
		{"title": "ok", "labels": []any{"feature"}},
		{"title": "ok", "labels": "bug"},
		{"title": "ok", "branch": "Fix"},
	}
	for _, p := range bad {
		require.Error(t, action.ValidateParams(p), "%v", p)
	}
	// maxLength counts characters, not bytes.
	require.NoError(t, action.ValidateParams(map[string]any{"title": strings.Repeat("é", 200)}))
}

func TestParseKeys_Refuses(t *testing.T) {
	g := newVectorGen(t)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(g.keysJSON, &doc))
	first := func(d map[string]any) map[string]any { return d["passkeys"].([]any)[0].(map[string]any) }
	second := func(d map[string]any) map[string]any { return d["passkeys"].([]any)[1].(map[string]any) }
	cases := map[string]func(d map[string]any){
		"tampered fingerprint":   func(d map[string]any) { first(d)["fingerprint"] = "0000-0000-0000-0000" },
		"another key's spki":     func(d map[string]any) { first(d)["spki"] = second(d)["spki"] },
		"alg disagrees":          func(d map[string]any) { first(d)["alg"] = -8 },
		"another key's cose":     func(d map[string]any) { first(d)["cose_key"] = second(d)["cose_key"] },
		"repeated credential":    func(d map[string]any) { second(d)["credential_id"] = first(d)["credential_id"] },
		"padded credential id":   func(d map[string]any) { first(d)["credential_id"] = first(d)["credential_id"].(string) + "==" },
		"origin with a path":     func(d map[string]any) { d["origins"] = []any{"http://localhost:8081/console"} },
		"origin of another kind": func(d map[string]any) { d["origins"] = []any{"ftp://localhost"} },
		"no origin":              func(d map[string]any) { d["origins"] = []any{} },
		"no rp_id":               func(d map[string]any) { d["rp_id"] = "" },
		"unknown field":          func(d map[string]any) { d["note"] = "x" },
		"unknown passkey field":  func(d map[string]any) { first(d)["sign_count"] = 3 },
		"wrong type":             func(d map[string]any) { d["type"] = "seamless.warrant-keys/2" },
		"control in a name":      func(d map[string]any) { first(d)["name"] = "a\u202eb" },
	}
	for name, mut := range cases {
		var d map[string]any
		require.NoError(t, json.Unmarshal(g.keysJSON, &d))
		mut(d)
		_, err := ParseKeys(mustJSON(t, d))
		require.ErrorIs(t, err, ErrKeys, name)
	}
	keys, err := ParseKeys(g.keysJSON)
	require.NoError(t, err)
	require.Len(t, keys.Passkeys, 3)
	require.Equal(t, doc["rp_id"], keys.RPID)
}

// The COSE keys this package refuses: a private part, a curve or algorithm
// Seamless does not enroll, a short RSA modulus, and CBOR it does not read.
func TestParseCOSEKey_Refuses(t *testing.T) {
	es, err := passkeytest.ES256Key(seed("es256"))
	require.NoError(t, err)
	good, err := es.COSEKey()
	require.NoError(t, err)
	_, err = parseCOSEKey(good)
	require.NoError(t, err)

	small, err := rsa.GenerateKey(rand.Reader, 1024)
	require.NoError(t, err)
	cases := map[string][]byte{
		"trailing byte":    append(append([]byte(nil), good...), 0),
		"truncated":        good[:len(good)-1],
		"empty":            {},
		"not a map":        {0x80},
		"indefinite map":   {0xbf, 0xff},
		"a tag":            {0xc0, 0xa0},
		"a float":          {0xa1, 0x01, 0xf9, 0x3c, 0x00},
		"text map key":     {0xa1, 0x61, 'a', 0x01},
		"duplicate label":  {0xa2, 0x01, 0x02, 0x01, 0x02},
		"private part":     coseMap(t, map[int]any{1: 2, 3: -7, -1: 1, -2: make([]byte, 32), -3: make([]byte, 32), -4: make([]byte, 32)}),
		"P-384":            coseMap(t, map[int]any{1: 2, 3: -7, -1: 2, -2: make([]byte, 48), -3: make([]byte, 48)}),
		"ES384":            coseMap(t, map[int]any{1: 2, 3: -35, -1: 1, -2: make([]byte, 32), -3: make([]byte, 32)}),
		"point off curve":  coseMap(t, map[int]any{1: 2, 3: -7, -1: 1, -2: make([]byte, 32), -3: make([]byte, 32)}),
		"compressed point": coseMap(t, map[int]any{1: 2, 3: -7, -1: 1, -2: make([]byte, 32), -3: true}),
		"X25519":           coseMap(t, map[int]any{1: 1, 3: -8, -1: 4, -2: make([]byte, 32)}),
		"RSA 1024":         coseMap(t, map[int]any{1: 3, 3: -257, -1: small.N.Bytes(), -2: []byte{1, 0, 1}}),
		"RSA PS256":        coseMap(t, map[int]any{1: 3, 3: -37, -1: make([]byte, 256), -2: []byte{1, 0, 1}}),
		"symmetric key":    coseMap(t, map[int]any{1: 4, 3: 5, -1: make([]byte, 32)}),
	}
	for name, b := range cases {
		_, err := parseCOSEKey(b)
		require.ErrorIs(t, err, errCOSE, name)
	}
}

// coseMap encodes a COSE_Key the way the test authenticator does.
func coseMap(t *testing.T, m map[int]any) []byte {
	t.Helper()
	var b bytes.Buffer
	head := func(major byte, n uint64) {
		switch {
		case n < 24:
			b.WriteByte(major<<5 | byte(n))
		case n < 256:
			b.WriteByte(major<<5 | 24)
			b.WriteByte(byte(n))
		default:
			b.WriteByte(major<<5 | 25)
			b.WriteByte(byte(n >> 8))
			b.WriteByte(byte(n))
		}
	}
	integer := func(v int) {
		if v >= 0 {
			head(0, uint64(v))
		} else {
			head(1, uint64(-1-v))
		}
	}
	head(5, uint64(len(m)))
	for k, v := range m {
		integer(k)
		switch x := v.(type) {
		case int:
			integer(x)
		case []byte:
			head(2, uint64(len(x)))
			b.Write(x)
		case bool:
			if x {
				b.WriteByte(0xf5)
			} else {
				b.WriteByte(0xf4)
			}
		}
	}
	return b.Bytes()
}

// KeyFingerprint's form: 16 Crockford base32 symbols in four groups, over
// the first 80 bits of SHA-256.
func TestKeyFingerprint(t *testing.T) {
	fp := KeyFingerprint([]byte("key"))
	require.Regexp(t, `^[0-9A-HJKMNP-TV-Z]{4}(-[0-9A-HJKMNP-TV-Z]{4}){3}$`, fp)
	require.NotEqual(t, fp, KeyFingerprint([]byte("key2")))
	// SHA-256("") starts e3 b0 c4 42 98 fc 1c 14 9a fb.
	require.Equal(t, "WERC-8GMR-ZGE1-96QV", KeyFingerprint(nil))
}

func TestVerify_ConfigErrors(t *testing.T) {
	g, v := fixture(t)
	b := g.canonical(g.create("config", func(w *Warrant) { w.Tier = TierAutomatic }))
	req := Request{Canonical: b, Now: vecNow}
	cases := map[string]*Verifier{
		"no audience":       {Catalogs: v.Catalogs, Nonces: v.Nonces},
		"no catalog":        {Audience: vecAudience, Nonces: v.Nonces},
		"no nonce store":    {Audience: vecAudience, Catalogs: v.Catalogs},
		"another executor":  {Audience: "other", Catalogs: v.Catalogs, Nonces: v.Nonces},
		"a nil verifier":    nil,
		"a nil catalog":     {Audience: vecAudience, Catalogs: []*Catalog{nil}, Nonces: v.Nonces},
		"the zero verifier": {},
	}
	for name, bad := range cases {
		_, err := bad.Verify(t.Context(), req)
		require.ErrorIs(t, err, ErrVerifier, name)
		require.Empty(t, CodeOf(err), "a misconfigured verifier refuses nothing: %s", name)
	}
	_, err := v.Verify(t.Context(), Request{Canonical: b})
	require.ErrorIs(t, err, ErrVerifier, "a request needs its clock")
	got, err := v.Verify(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, HashHex(b), got.HashHex())
	require.Empty(t, got.Proof)
	require.Equal(t, vecExpires.Add(DefaultSkew), got.KeepNonceUntil)
}

type brokenNonces struct{}

func (brokenNonces) Spent(context.Context, string) (bool, error) {
	return false, errors.New("disk on fire")
}
func (brokenNonces) Spend(context.Context, string, time.Time) error {
	return errors.New("disk on fire")
}

func TestVerify_NonceStoreFailureIsNotARefusal(t *testing.T) {
	g, v := fixture(t)
	v.Nonces = brokenNonces{}
	b := g.canonical(g.create("broken store", func(w *Warrant) { w.Tier = TierAutomatic }))
	_, err := v.Verify(t.Context(), Request{Canonical: b, Now: vecNow})
	require.ErrorContains(t, err, "disk on fire")
	require.Empty(t, CodeOf(err))
}

func TestMemoryNonces(t *testing.T) {
	var m MemoryNonces
	ctx := t.Context()
	spent, err := m.Spent(ctx, "n")
	require.NoError(t, err)
	require.False(t, spent)
	require.NoError(t, m.Spend(ctx, "n", vecNow))
	require.Equal(t, CodeReplayed, CodeOf(m.Spend(ctx, "n", vecNow)))
	spent, err = m.Spent(ctx, "n")
	require.NoError(t, err)
	require.True(t, spent)
	m.Prune(vecNow)
	spent, _ = m.Spent(ctx, "n")
	require.True(t, spent, "kept until the moment itself")
	m.Prune(vecNow.Add(time.Second))
	spent, _ = m.Spent(ctx, "n")
	require.False(t, spent)
}

// An executor that still honors an older catalog version keeps it beside
// the current one, and its warrants are judged against that version.
func TestVerify_OlderCatalogVersion(t *testing.T) {
	g, v := fixture(t)
	b := g.canonical(g.create("old version", func(w *Warrant) { w.CatalogHash = g.oldCatalog.HashHex(); w.Tier = TierAutomatic }))
	_, err := v.Verify(t.Context(), Request{Canonical: b, Now: vecNow})
	require.Equal(t, CodeCatalogMismatch, CodeOf(err))
	v.Catalogs = append(v.Catalogs, g.oldCatalog)
	_, err = v.Verify(t.Context(), Request{Canonical: b, Now: vecNow})
	require.NoError(t, err)
}

// The skew is inclusive at both ends: issued 120 s ahead passes, 121 s does
// not; now 119 s past expiry passes, 120 s does not.
func TestVerify_SkewEdges(t *testing.T) {
	g, v := fixture(t)
	auto := func(label string, issued time.Time) []byte {
		return g.canonical(g.create(label, func(w *Warrant) { w.Tier, w.IssuedAt, w.ExpiresAt = TierAutomatic, issued, issued.Add(time.Hour) }))
	}
	_, err := v.Verify(t.Context(), Request{Canonical: auto("edge 1", vecNow.Add(120*time.Second)), Now: vecNow})
	require.NoError(t, err)
	_, err = v.Verify(t.Context(), Request{Canonical: auto("edge 2", vecNow.Add(121*time.Second)), Now: vecNow})
	require.Equal(t, CodeNotYetValid, CodeOf(err))
	b := auto("edge 3", vecIssued)
	_, err = v.Verify(t.Context(), Request{Canonical: b, Now: vecIssued.Add(time.Hour + 119*time.Second)})
	require.NoError(t, err)
	_, err = v.Verify(t.Context(), Request{Canonical: b, Now: vecIssued.Add(time.Hour + 120*time.Second)})
	require.Equal(t, CodeExpired, CodeOf(err))
}

// A proof record of either kind, with a field missing, an unknown field or
// the wrong covers, is bad_proof.
func TestParseProof_Refuses(t *testing.T) {
	cases := []string{
		`not json`,
		`[]`,
		`{"type":"seamless.warrant-proof/2","kind":"passkey"}`,
		`{"type":"seamless.warrant-proof/1","kind":"touchid","covers":"warrant"}`,
		`{"type":"seamless.warrant-proof/1","kind":"sshsig","covers":"warrant"}`,
		`{"type":"seamless.warrant-proof/1","kind":"sshsig","covers":"all","signature":"x"}`,
		`{"type":"seamless.warrant-proof/1","kind":"sshsig","covers":"batch","signature":"x"}`,
		`{"type":"seamless.warrant-proof/1","kind":"sshsig","covers":"warrant","batch":"AA","signature":"x"}`,
		`{"type":"seamless.warrant-proof/1","kind":"sshsig","covers":"warrant","signature":"x","extra":1}`,
		`{"type":"seamless.warrant-proof/1","kind":"passkey","covers":"warrant","credential_id":"AA","authenticator_data":"AA","client_data_json":"AA","signature":"AA"}`,
		`{"type":"seamless.warrant-proof/1","kind":"passkey","covers":"warrant","credential_id":"A+","authenticator_data":"AA","client_data_json":"AA","signature":"AA"}`,
		`{"type":"seamless.warrant-proof/1","kind":"passkey","covers":"warrant","credential_id":"","authenticator_data":"` + b64(make([]byte, 37)) + `","client_data_json":"AA","signature":"AA"}`,
		`{"type":"seamless.warrant-proof/1","type":"seamless.warrant-proof/1","kind":"sshsig","covers":"warrant","signature":"x"}`,
	}
	for _, c := range cases {
		_, err := ParseProof([]byte(c))
		require.Equal(t, CodeBadProof, CodeOf(err), "%s: %v", c, err)
	}
}

// A proof made the way the console makes one -- Seamless's own passkey
// ceremony (internal/passkey) over the warrant's hash, the browser's
// response kept as the proof -- verifies against the export of the stored
// credential.
func TestVerify_ProofFromSeamlessCeremony(t *testing.T) {
	g, v := fixture(t)
	pv, err := passkey.New(passkey.Config{RPID: vecRPID, Origins: []string{vecOrigin}})
	require.NoError(t, err)
	user := passkey.User{Handle: seed("owner handle")[:16], Name: "owner", DisplayName: "Owner"}
	auth, err := passkeytest.New(true)
	require.NoError(t, err)
	options, state, err := pv.BeginRegistration(user, nil)
	require.NoError(t, err)
	created, err := auth.Create(options, vecOrigin)
	require.NoError(t, err)
	cred, err := pv.FinishRegistration(user, state, created)
	require.NoError(t, err)

	// The export, as `seamlessd approvers export --warrants` makes it from
	// the stored credential.
	keys := NewKeys(vecRPID, []string{vecOrigin}, vecNow)
	require.NoError(t, keys.AddPasskey("example-ceremony", cred.ID, cred.PublicKey))
	doc, err := keys.Marshal()
	require.NoError(t, err)
	v.Keys, err = ParseKeys(doc)
	require.NoError(t, err)

	b := g.canonical(g.create("ceremony", nil))
	h := Hash(b)
	assertOptions, err := pv.BeginAssertion(h[:], []passkey.Credential{cred})
	require.NoError(t, err)
	response, err := auth.Get(assertOptions, vecOrigin)
	require.NoError(t, err)
	_, err = pv.FinishAssertion(h[:], []passkey.Credential{cred}, response)
	require.NoError(t, err, "Seamless accepts the assertion")

	proof, err := ProofFromAssertion(response, CoversWarrant, nil)
	require.NoError(t, err)
	record, err := proof.Marshal()
	require.NoError(t, err)
	got, err := v.Verify(t.Context(), Request{Canonical: b, Proof: record, Now: vecNow})
	require.NoError(t, err)
	require.Equal(t, KeyFingerprint(cred.PublicKey), got.Signer)
	require.Equal(t, "example-ceremony", got.SignerName)
	require.Equal(t, uint32(1), got.SignCount)

	// The same ceremony over another warrant's hash is that warrant's.
	other := g.canonical(g.create("ceremony other", nil))
	_, err = v.Verify(t.Context(), Request{Canonical: other, Proof: record, Now: vecNow})
	require.Equal(t, CodeWrongChallenge, CodeOf(err))

	_, err = ProofFromAssertion(response, "everything", nil)
	require.Error(t, err)
	_, err = ProofFromAssertion([]byte(`{"rawId":"AA","response":{}}`), CoversWarrant, nil)
	require.Error(t, err)
}

// A batch's members are bound by hash: a proof for the batch verifies each
// member, and no warrant outside it.
func TestVerify_BatchMembers(t *testing.T) {
	g, v := fixture(t)
	members := [][]byte{
		g.canonical(g.create("member a", nil)),
		g.canonical(g.create("member b", nil)),
	}
	bb := g.batch(members...)
	proof := g.passkeyProof(g.passkeys["es256"], Hash(bb), bb, passkeyOpts{})
	for _, m := range members {
		got, err := v.Verify(t.Context(), Request{Canonical: m, Proof: proof, Now: vecNow})
		require.NoError(t, err)
		require.Equal(t, CoversBatch, got.Covers)
		require.Equal(t, Hash(bb), got.BatchHash)
	}
	outsider := g.canonical(g.create("outsider", nil))
	_, err := v.Verify(t.Context(), Request{Canonical: outsider, Proof: proof, Now: vecNow})
	require.Equal(t, CodeNotInBatch, CodeOf(err))
	// A warrant's own bytes passed off as a batch are not a batch.
	selfProof := g.passkeyProof(g.passkeys["es256"], Hash(outsider), outsider, passkeyOpts{})
	_, err = v.Verify(t.Context(), Request{Canonical: outsider, Proof: selfProof, Now: vecNow})
	require.Equal(t, CodeBadType, CodeOf(err))
}

// With no passkeys or no SSH signers pinned, proofs of that kind find no
// key.
func TestVerify_NothingPinned(t *testing.T) {
	g, v := fixture(t)
	v.Keys, v.Signers = nil, nil
	b := g.canonical(g.create("unpinned", nil))
	_, err := v.Verify(t.Context(), Request{Canonical: b, Proof: g.passkeyProof(g.passkeys["es256"], Hash(b), nil, passkeyOpts{}), Now: vecNow})
	require.Equal(t, CodeUnknownCredential, CodeOf(err))
	_, err = v.Verify(t.Context(), Request{Canonical: b, Proof: g.sshProof(g.ed, Namespace, b, nil, sshsigtest.Options{}), Now: vecNow})
	require.Equal(t, CodeSSHUnlisted, CodeOf(err))
}

// A key listed in allowed_signers for other namespaces only is unlisted for
// warrants.
func TestVerify_SSHKeyListedForAnotherNamespace(t *testing.T) {
	g, v := fixture(t)
	signers, err := ParseSSHSigners([]byte(g.signers + g.sshStranger.SignersLine("release", "seamless-release") + "\n"))
	require.NoError(t, err)
	v.Signers = signers
	b := g.canonical(g.create("other namespace", nil))
	_, err = v.Verify(t.Context(), Request{Canonical: b, Proof: g.sshProof(g.sshStranger, Namespace, b, nil, sshsigtest.Options{}), Now: vecNow})
	require.Equal(t, CodeSSHUnlisted, CodeOf(err))
	_, err = ParseSSHSigners([]byte(g.sshStranger.SignersLine("release", "seamless-release") + "\n"))
	require.Error(t, err, "a file that allows no key for seamless-warrant is refused")
	require.Len(t, v.Signers.Keys(), 2)
}

// warrant is public: it may import the standard library, jcs, and
// Seamless's SSHSIG verifier, which must itself stay standard library only.
// Anything more would hand an executor's build a dependency it did not
// choose.
func TestImports_Pinned(t *testing.T) {
	const module = "github.com/arctop/seamless/"
	allowed := map[string]string{
		module + "jcs":             filepath.Join("..", "jcs"),
		module + "internal/sshsig": filepath.Join("..", "internal", "sshsig"),
	}
	seen := map[string]bool{}
	var walk func(dir, pkg string)
	walk = func(dir, pkg string) {
		if seen[pkg] {
			return
		}
		seen[pkg] = true
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		require.NotEmpty(t, files, dir)
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			src, err := os.ReadFile(name)
			require.NoError(t, err)
			f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
			require.NoError(t, err)
			for _, imp := range f.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				require.NoError(t, err)
				if sub, ok := allowed[path]; ok && pkg == module+"warrant" {
					walk(sub, path)
					continue
				}
				first, _, _ := strings.Cut(path, "/")
				require.NotContains(t, first, ".", "%s imports %s: only the standard library, jcs and internal/sshsig", name, path)
			}
		}
	}
	walk(".", module+"warrant")
	require.True(t, seen[module+"jcs"])
	require.True(t, seen[module+"internal/sshsig"])
}
