package warrant

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/cryptotest"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/sshsig/sshsigtest"
	"github.com/arctop/seamless/jcs"
	"github.com/stretchr/testify/require"
)

// The test vectors under testdata/vectors are generated here, from fixed key
// material, so anyone can rebuild them:
//
//	WARRANT_VECTORS=write go test ./warrant -run TestVectorsGenerate -count=1
//
// Without the variable, TestVectorsGenerate rebuilds them in memory and
// holds the committed files to the generator: the same set of names, and in
// each the same inputs and expectations. The proofs are not compared byte
// for byte -- an ES256 signature is randomized, and how crypto/ecdsa draws
// its randomness may change between Go releases -- but TestVectors verifies
// every committed proof.

// vectorFile is one vector as its JSON file holds it.
type vectorFile struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Audience is the executor's own name.
	Audience string `json:"audience"`
	// Now is the executor's clock.
	Now string `json:"now"`
	// Keys is the pinned seamless.warrant-keys/1 document.
	Keys json.RawMessage `json:"keys"`
	// AllowedSigners is the executor's allowed_signers file.
	AllowedSigners string `json:"allowed_signers"`
	// Catalog is the executor's catalog document.
	Catalog json.RawMessage `json:"catalog"`
	// Canonical is the warrant's bytes in base64url (no padding): what is
	// verified. CanonicalText is the same bytes as text, for reading only,
	// when they are valid UTF-8.
	Canonical     string `json:"canonical"`
	CanonicalText string `json:"canonical_text,omitempty"`
	// Proof is the proof record, absent for an automatic warrant.
	Proof json.RawMessage `json:"proof,omitempty"`
	// Spent are nonces already in the executor's store.
	Spent []string `json:"spent,omitempty"`
	// Expect is "ok" or the refusal code.
	Expect string `json:"expect"`
	// Then, when set, is the result of verifying the same inputs a second
	// time, after the executor recorded the nonce of the first (ok) run:
	// the stateful replay pair.
	Then string `json:"then,omitempty"`
}

// jcsVectors is testdata/jcs.json: RFC 8785 cases an executor's JCS must
// meet, beside the warrant vectors.
type jcsVectors struct {
	Description string    `json:"description"`
	Canonical   []jcsCase `json:"canonical"`
	Numbers     []jcsNum  `json:"numbers"`
	Refused     []jcsCase `json:"refused"`
}

type jcsCase struct {
	Name string `json:"name"`
	// Input is the JSON text; InputB64 is used instead when it is not
	// valid UTF-8.
	Input    string `json:"input,omitempty"`
	InputB64 string `json:"input_b64,omitempty"`
	Output   string `json:"output,omitempty"`
}

type jcsNum struct {
	Bits   string `json:"ieee754"`
	Output string `json:"output"`
}

const (
	vecRPID     = "localhost"
	vecOrigin   = "http://localhost:8081"
	vecAudience = "code-host"
)

var (
	vecNow      = time.Date(2026, 12, 7, 23, 20, 0, 0, time.UTC)
	vecIssued   = time.Date(2026, 12, 7, 23, 15, 0, 0, time.UTC)
	vecExpires  = vecIssued.Add(24 * time.Hour)
	vecRSAPrime = [2]string{
		"c06fca7f0819871e78badf61d8dc6c9c42127e2b76b07f53213b95b7f7911677ce8c6709970ba9a40e8c4cec4bc991b2178654ee533350a2b63ad3a0e3d2f987d722f219df0ebfd3bd9da48f9e5e576b9da844baae8b98482cbe82db82d2cb81f0f3ebd50055c6a14fb70493ac604bc5fec799c16512c78e2e5a80a6bf6b8f27",
		"c46d1d12b1e1ec1bca665fed867561e06cdc6f58e5e46cb0663506d389857d3fda257f4a81bf41a946724027d69ee5a6ffe333e50cd6ac5dc6201b019f2a0333a534ae47223b212a7e4c7b9dff3a0ffa78282a3d13711972c77205fe229e13924d7467c3f7435509ea074338012a39d38f26d2b7743d71105b09ade715abe6ff",
	}
)

// seed is fixed key material: SHA-256 of a label.
func seed(label string) []byte {
	s := sha256.Sum256([]byte("seamless warrant test vectors: " + label))
	return s[:]
}

// vecPasskey is one software passkey of the vectors.
type vecPasskey struct {
	name   string
	key    *passkeytest.Key
	credID []byte
}

// vectorGen holds the fixed material every vector shares.
type vectorGen struct {
	t           *testing.T
	catalogJSON []byte
	catalog     *Catalog
	oldCatalog  *Catalog
	keysJSON    []byte
	passkeys    map[string]*vecPasskey
	stranger    *vecPasskey // a passkey that is not pinned
	sk, ed      *sshsigtest.Key
	sshStranger *sshsigtest.Key // an SSH key that is not listed
	signers     string
	serial      int
}

func newVectorGen(t *testing.T) *vectorGen {
	g := &vectorGen{t: t, passkeys: map[string]*vecPasskey{}}
	g.catalogJSON = mustJSON(t, vecCatalog("Opens, merges and publishes on the code host."))
	var err error
	g.catalog, err = ParseCatalog(g.catalogJSON)
	require.NoError(t, err)
	g.oldCatalog, err = ParseCatalog(mustJSON(t, vecCatalog("Opens and merges change requests.")))
	require.NoError(t, err)

	es, err := passkeytest.ES256Key(seed("es256"))
	require.NoError(t, err)
	ed, err := passkeytest.EdDSAKey(seed("eddsa"))
	require.NoError(t, err)
	p, q := new(big.Int), new(big.Int)
	p.SetString(vecRSAPrime[0], 16)
	q.SetString(vecRSAPrime[1], 16)
	rs, err := passkeytest.RS256Key(p, q)
	require.NoError(t, err)
	stranger, err := passkeytest.ES256Key(seed("stranger"))
	require.NoError(t, err)
	g.passkeys["es256"] = &vecPasskey{name: "example-laptop", key: es, credID: seed("credential es256")[:16]}
	g.passkeys["eddsa"] = &vecPasskey{name: "example-security-key", key: ed, credID: seed("credential eddsa")[:16]}
	g.passkeys["rs256"] = &vecPasskey{name: "example-platform", key: rs, credID: seed("credential rs256")[:16]}
	g.stranger = &vecPasskey{name: "example-stranger", key: stranger, credID: seed("credential stranger")[:16]}

	keys := NewKeys(vecRPID, []string{vecOrigin}, time.Date(2026, 12, 7, 23, 0, 0, 0, time.UTC))
	for _, name := range []string{"es256", "eddsa", "rs256"} {
		pk := g.passkeys[name]
		cose, err := pk.key.COSEKey()
		require.NoError(t, err)
		require.NoError(t, keys.AddPasskey(pk.name, pk.credID, cose))
	}
	g.keysJSON, err = keys.Marshal()
	require.NoError(t, err)

	g.sk, err = sshsigtest.FromEd25519Seed(sshsig.KeySKEd25519, seed("sk-ssh-ed25519"))
	require.NoError(t, err)
	g.ed, err = sshsigtest.FromEd25519Seed(sshsig.KeyEd25519, seed("ssh-ed25519"))
	require.NoError(t, err)
	g.sshStranger, err = sshsigtest.FromEd25519Seed(sshsig.KeyEd25519, seed("ssh stranger"))
	require.NoError(t, err)
	g.signers = g.sk.SignersLine("owner", Namespace) + "\n" + g.ed.SignersLine("owner-backup", Namespace) + "\n"
	return g
}

// vecCatalog is the vectors' catalog, with description making versions.
func vecCatalog(description string) map[string]any {
	str := func(max int) map[string]any { return map[string]any{"type": "string", "maxLength": max} }
	return map[string]any{
		"type":        TypeCatalog,
		"name":        vecAudience,
		"executor":    vecAudience,
		"description": description,
		"actions": []any{
			map[string]any{
				"name": "create_change", "kind": KindAction, "title": "Open a change request",
				"description": "Opens a change request from head onto base.",
				"params": map[string]any{
					"type": "object", "required": []any{"title"}, "additionalProperties": false,
					"properties": map[string]any{"title": str(200), "draft": map[string]any{"type": "boolean"}},
				},
				"target": []any{"repo"}, "objects": []any{"head", "base"},
				"preconditions": []any{map[string]any{"id": "head_unchanged", "description": "head is still at the signed commit"}},
				"tiers":         []any{TierAutomatic, ProofPasskey, ProofSSHSIG}, "batchable": true, "max_ttl_s": 86400,
			},
			map[string]any{
				"name": "merge_change", "kind": KindAction, "title": "Merge a change request",
				"description": "Merges a change request whose head is still the signed commit.",
				"params": map[string]any{
					"type": "object", "required": []any{"method"}, "additionalProperties": false,
					"properties": map[string]any{"method": map[string]any{"type": "string", "maxLength": 8, "enum": []any{"merge", "rebase", "squash"}}},
				},
				"target": []any{"repo", "change"}, "objects": []any{"head"},
				"preconditions": []any{
					map[string]any{"id": "checks_green", "description": "every required check passed"},
					map[string]any{"id": "head_unchanged", "description": "head is still at the signed commit"},
				},
				"tiers": []any{ProofPasskey, ProofSSHSIG}, "batchable": false, "max_ttl_s": 86400,
			},
			map[string]any{
				"name": "publish_release", "kind": KindAction, "title": "Publish a release",
				"description": "Tags a commit and publishes its release.",
				"params": map[string]any{
					"type": "object", "required": []any{"version"}, "additionalProperties": false,
					"properties": map[string]any{"version": map[string]any{"type": "string", "maxLength": 32, "pattern": `^v[0-9]+\.[0-9]+\.[0-9]+$`}},
				},
				"target": []any{"repo"}, "objects": []any{"commit"}, "preconditions": []any{},
				"tiers": []any{ProofSSHSIG}, "batchable": false, "max_ttl_s": 86400,
			},
			map[string]any{
				"name": "work_scope", "kind": KindScope, "title": "Work in a scope",
				"description": "Lets the listed accounts start sessions in the listed projects and plans.",
				"params":      map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
				"target":      []any{}, "objects": []any{}, "preconditions": []any{},
				"tiers": []any{ProofPasskey}, "batchable": false, "max_ttl_s": 172800, "renewal_grace_s": 86400,
			},
		},
	}
}

// mustJSON is v as indented JSON, with "<", ">" and "&" left as themselves
// so the files read as the bytes they describe.
func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	require.NoError(t, enc.Encode(v))
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

// id is a fixed ULID, distinct for each call.
func (g *vectorGen) id() string {
	g.serial++
	return fmt.Sprintf("01M9AWR4V%017d", g.serial)
}

// create is a valid create_change warrant; mut adjusts it.
func (g *vectorGen) create(label string, mut func(*Warrant)) *Warrant {
	w := &Warrant{
		ID: g.id(), Kind: KindAction, Audience: vecAudience, Catalog: vecAudience, CatalogHash: g.catalog.HashHex(),
		Action:        "create_change",
		Params:        map[string]any{"title": "Fix the flaky retry test", "draft": false},
		Target:        map[string]string{"repo": "example-org/example-repo"},
		Objects:       map[string]string{"head": "sha1:" + hex.EncodeToString(seed("head " + label)[:20]), "base": "sha1:" + hex.EncodeToString(seed("base")[:20])},
		Preconditions: []string{"head_unchanged"},
		Tier:          TierSigned, IssuedAt: vecIssued, ExpiresAt: vecExpires,
		Nonce:         b64(seed("nonce " + label)),
		Requester:     Requester{Principal: "_example_dispatcher", Session: "cc/example-session", Mission: "example-mission"},
		Justification: "The retry test fails one run in ten.\nThis change fixes its clock; it touches tests only.",
	}
	if mut != nil {
		mut(w)
	}
	return w
}

func (g *vectorGen) merge(label string, mut func(*Warrant)) *Warrant {
	return g.create(label, func(w *Warrant) {
		w.Action = "merge_change"
		w.Params = map[string]any{"method": "squash"}
		w.Target = map[string]string{"repo": "example-org/example-repo", "change": "42"}
		w.Objects = map[string]string{"head": w.Objects["head"]}
		w.Preconditions = []string{"checks_green", "head_unchanged"}
		w.Justification = "Change 42 is reviewed and green."
		if mut != nil {
			mut(w)
		}
	})
}

func (g *vectorGen) publish(label string, mut func(*Warrant)) *Warrant {
	return g.create(label, func(w *Warrant) {
		w.Action = "publish_release"
		w.Params = map[string]any{"version": "v1.4.0"}
		w.Objects = map[string]string{"commit": "sha256:" + hex.EncodeToString(seed("commit "+label))}
		w.Preconditions = []string{}
		w.Justification = "Release v1.4.0 from the reviewed commit."
		if mut != nil {
			mut(w)
		}
	})
}

func (g *vectorGen) canonical(w *Warrant) []byte {
	b, err := w.Canonical()
	require.NoError(g.t, err, w.ID)
	return b
}

// encodeRaw encodes a warrant's object after mut, without validating it:
// for the vectors whose bytes must be wrong.
func (g *vectorGen) encodeRaw(w *Warrant, mut func(map[string]any)) []byte {
	m := w.object()
	mut(m)
	b, err := jcs.Encode(m)
	require.NoError(g.t, err)
	return b
}

// passkeyOpts tampers with one part of an assertion.
type passkeyOpts struct {
	rpID, origin, typ string
	flags             *byte
	clientData        []byte // replaces the whole clientDataJSON
	authData          []byte // replaces the authenticator data
	flipSignature     bool
	counter           uint32
}

// passkeyProof is a proof record of passkey pk over challenge.
func (g *vectorGen) passkeyProof(pk *vecPasskey, challenge [32]byte, batch []byte, o passkeyOpts) []byte {
	if o.rpID == "" {
		o.rpID = vecRPID
	}
	if o.origin == "" {
		o.origin = vecOrigin
	}
	if o.typ == "" {
		o.typ = "webauthn.get"
	}
	flags := passkeytest.FlagUserPresent | passkeytest.FlagUserVerified
	if o.flags != nil {
		flags = *o.flags
	}
	ad := passkeytest.AuthenticatorData(o.rpID, flags, o.counter)
	cd := passkeytest.ClientDataJSON(o.typ, challenge[:], o.origin)
	if o.clientData != nil {
		cd = o.clientData
	}
	sig, err := pk.key.Sign(ad, cd)
	require.NoError(g.t, err)
	if o.authData != nil {
		ad = o.authData
	}
	if o.flipSignature {
		sig[len(sig)-1] ^= 0x01
	}
	p := &Proof{Kind: ProofPasskey, Covers: CoversWarrant, CredentialID: pk.credID, AuthenticatorData: ad, ClientDataJSON: cd, Signature: sig}
	if batch != nil {
		p.Covers, p.Batch = CoversBatch, batch
	}
	out, err := p.Marshal()
	require.NoError(g.t, err)
	return out
}

// sshProof is a proof record of an SSHSIG signature by k over message.
func (g *vectorGen) sshProof(k *sshsigtest.Key, namespace string, message, batch []byte, o sshsigtest.Options) []byte {
	sig, err := k.Sign(namespace, message, o)
	require.NoError(g.t, err)
	p := &Proof{Kind: ProofSSHSIG, Covers: CoversWarrant, SSHSignature: string(sig)}
	if batch != nil {
		p.Covers, p.Batch = CoversBatch, batch
	}
	out, err := p.Marshal()
	require.NoError(g.t, err)
	return out
}

// batch is the canonical bytes of a batch of the given warrants' bytes.
func (g *vectorGen) batch(members ...[]byte) []byte {
	b := &Batch{ID: g.id(), IssuedAt: vecIssued.Add(time.Minute)}
	for _, m := range members {
		b.Warrants = append(b.Warrants, HashHex(m))
	}
	out, err := b.Canonical()
	require.NoError(g.t, err)
	return out
}

func (g *vectorGen) file(name, description string, canonical, proof []byte, expect string) vectorFile {
	v := vectorFile{
		Name: name, Description: description, Audience: vecAudience, Now: FormatTime(vecNow),
		Keys: g.keysJSON, AllowedSigners: g.signers, Catalog: g.catalogJSON,
		Canonical: b64(canonical), Proof: proof, Expect: expect,
	}
	if utf8.Valid(canonical) {
		v.CanonicalText = string(canonical)
	}
	return v
}

// generateVectors builds every vector.
func generateVectors(t *testing.T) []vectorFile {
	cryptotest.SetGlobalRandom(t, 8785)
	g := newVectorGen(t)
	es, eddsa, rs := g.passkeys["es256"], g.passkeys["eddsa"], g.passkeys["rs256"]
	var out []vectorFile
	add := func(v vectorFile) { out = append(out, v) }
	flag := func(f byte) *byte { return &f }
	signed := func(name, desc string, b []byte, pk *vecPasskey, o passkeyOpts, expect string) {
		add(g.file(name, desc, b, g.passkeyProof(pk, Hash(b), nil, o), expect))
	}

	// ok
	b := g.canonical(g.create("es256", nil))
	signed("ok-passkey-es256", "A create_change warrant signed by an ES256 passkey (ECDSA P-256, ASN.1 DER signature).", b, es, passkeyOpts{}, "ok")
	b = g.canonical(g.create("eddsa", nil))
	signed("ok-passkey-eddsa", "A warrant signed by an EdDSA (Ed25519) passkey that counts its signatures (counter 7).", b, eddsa, passkeyOpts{counter: 7}, "ok")
	b = g.canonical(g.create("rs256", nil))
	signed("ok-passkey-rs256", "A warrant signed by an RS256 passkey (RSASSA-PKCS1-v1_5, SHA-256, 2048-bit modulus).", b, rs, passkeyOpts{}, "ok")

	m1 := g.canonical(g.create("batch 1", func(w *Warrant) { w.Params["title"] = "Bump the linter" }))
	m2 := g.canonical(g.create("batch 2", func(w *Warrant) { w.Params["title"] = "Fix a typo in the guide" }))
	m3 := g.canonical(g.create("batch 3", func(w *Warrant) { w.Params["title"] = "Raise a test's timeout"; w.Params["draft"] = true }))
	bb := g.batch(m1, m2, m3)
	add(g.file("ok-batch-passkey", "The second of three warrants, approved together: the passkey signed the batch's hash, and the batch lists this warrant's hash.",
		m2, g.passkeyProof(es, Hash(bb), bb, passkeyOpts{}), "ok"))
	add(g.file("ok-batch-sshsig", "The third warrant of the same batch, approved by a security key's SSHSIG signature over the batch's canonical bytes.",
		m3, g.sshProof(g.sk, Namespace, bb, bb, sshsigtest.Options{}), "ok"))

	b = g.canonical(g.publish("sk", nil))
	add(g.file("ok-sshsig-sk-ed25519", "A publish_release warrant (an action that accepts SSHSIG proofs only) signed by a security key (sk-ssh-ed25519) with flags 0x05: touched and verified.",
		b, g.sshProof(g.sk, Namespace, b, nil, sshsigtest.Options{Counter: 12}), "ok"))
	b = g.canonical(g.create("ssh ed25519", nil))
	add(g.file("ok-sshsig-ed25519", "A warrant signed by a plain ssh-ed25519 key with a sha256 message hash; a key that is not a security key carries no flags.",
		b, g.sshProof(g.ed, Namespace, b, nil, sshsigtest.Options{HashAlgorithm: "sha256"}), "ok"))
	b = g.canonical(g.create("automatic", func(w *Warrant) { w.Tier = TierAutomatic }))
	add(g.file("ok-automatic", "An automatic-tier warrant for an action whose tiers list automatic: no proof is checked.", b, nil, "ok"))
	scope := func(label string, mut func(*Warrant)) *Warrant {
		return g.create(label, func(w *Warrant) {
			w.Kind, w.Action = KindScope, "work_scope"
			w.Params, w.Target, w.Objects, w.Preconditions = map[string]any{}, map[string]string{}, map[string]string{}, []string{}
			w.Scope = &Scope{Accounts: []string{"_example_worker"}, Projects: []string{"example-project"}, Plans: []string{"example-plan"}, SessionBudget: 12, RenewalPeriodS: 86400}
			w.Chain = w.ID
			w.ExpiresAt = vecIssued.Add(48 * time.Hour) // renewal_period_s plus the action's renewal_grace_s
			w.Justification = "Daily renewal of the worker's scope."
			if mut != nil {
				mut(w)
			}
		})
	}
	first := scope("scope", nil)
	b = g.canonical(first)
	signed("ok-scope-passkey", "A scope warrant (the first of its chain) signed by an EdDSA passkey: it lives its renewal_period_s (86400) plus the action's renewal_grace_s (86400).", b, eddsa, passkeyOpts{}, "ok")
	b = g.canonical(scope("scope renewal", func(w *Warrant) {
		w.Chain, w.Renews = first.ID, first.ID
		w.Scope.SessionBudget = 8
		w.Attachments = []Attachment{{Note: g.id(), SHA256: HashHex([]byte("## Yesterday\n\nTwo sessions, both within budget.\n"))}}
		w.Justification = ""
	}))
	signed("ok-scope-renewal", "The scope warrant's renewal: the same chain, renews naming the first, a narrower session budget, and the digest note the owner was shown bound by its body's SHA-256.", b, es, passkeyOpts{}, "ok")

	// noncanonical
	base := g.canonical(g.create("noncanonical", func(w *Warrant) { w.Params["title"] = "Fix <b> in the page title" }))
	b = bytes.Replace(base, []byte(`{"action"`), []byte(`{ "action"`), 1)
	signed("noncanonical-whitespace", "The bytes carry one space JCS would not write; the passkey signed exactly these bytes.", b, es, passkeyOpts{}, CodeNoncanonical.str())
	b = swapMembers(t, base, `"action":"create_change"`, `"audience":"code-host"`)
	signed("noncanonical-key-order", "Two members out of JCS order (audience before action); the passkey signed exactly these bytes.", b, es, passkeyOpts{}, CodeNoncanonical.str())
	b = bytes.Replace(base, []byte(`<b>`), []byte(`\u003cb\u003e`), 1)
	signed("noncanonical-escape", `The title's "<" and ">" escaped as \u003c and \u003e (as encoding/json writes them), which JCS writes as themselves.`, b, es, passkeyOpts{}, CodeNoncanonical.str())
	b = bytes.Replace(base, []byte(`"tier":"signed"`), []byte(`"tier":"automatic","tier":"signed"`), 1)
	signed("noncanonical-duplicate-key", "tier appears twice: a parser that keeps the first would read automatic, one that keeps the last signed. Strict parsing refuses both.", b, es, passkeyOpts{}, CodeNoncanonical.str())
	b = g.encodeRaw(g.create("float", nil), func(m map[string]any) { m["params"].(map[string]any)["priority"] = 1.5 })
	signed("noncanonical-float-param", "params carries 1.5: canonical JCS, but a warrant's numbers are integers within +-(2^53-1).", b, es, passkeyOpts{}, CodeNoncanonical.str())

	// bad_type
	b = g.encodeRaw(g.create("version", nil), func(m map[string]any) { m["type"] = "seamless.warrant/2" })
	signed("bad-type-version", "type is seamless.warrant/2, a version this verifier does not know.", b, es, passkeyOpts{}, CodeBadType.str())
	b = g.encodeRaw(g.create("unknown field", nil), func(m map[string]any) { m["priority"] = "high" })
	signed("bad-type-unknown-field", "A field seamless.warrant/1 does not define (priority): a new field means a new type version.", b, es, passkeyOpts{}, CodeBadType.str())

	// check 4
	b = g.canonical(g.create("audience", func(w *Warrant) { w.Audience = "other-executor" }))
	signed("wrong-audience", "The warrant is addressed to another executor.", b, es, passkeyOpts{}, CodeWrongAudience.str())
	b = g.canonical(g.create("unknown action", func(w *Warrant) { w.Action = "delete_repo" }))
	signed("unknown-action", "The catalog holds no action delete_repo.", b, es, passkeyOpts{}, CodeUnknownAction.str())
	b = g.canonical(g.create("old catalog", func(w *Warrant) { w.CatalogHash = g.oldCatalog.HashHex() }))
	signed("catalog-mismatch", "catalog_hash names an earlier version of the catalog, which this executor no longer accepts.", b, es, passkeyOpts{}, CodeCatalogMismatch.str())

	// check 5
	b = g.canonical(g.create("params", func(w *Warrant) { w.Params = map[string]any{"draft": true} }))
	signed("params-invalid", "params lacks title, which the action's schema requires.", b, es, passkeyOpts{}, CodeParamsInvalid.str())

	// check 6
	b = g.canonical(g.create("expired", nil))
	v := g.file("expired", "now is 2 minutes and 1 second past expires_at: beyond the 120-second skew.", b, g.passkeyProof(es, Hash(b), nil, passkeyOpts{}), CodeExpired.str())
	v.Now = FormatTime(vecExpires.Add(121 * time.Second))
	add(v)
	b = g.canonical(g.create("future", func(w *Warrant) { w.IssuedAt = vecNow.Add(3 * time.Minute); w.ExpiresAt = w.IssuedAt.Add(time.Hour) }))
	signed("not-yet-valid", "issued_at is 3 minutes after now: beyond the 120-second skew.", b, es, passkeyOpts{}, CodeNotYetValid.str())
	b = g.canonical(g.create("ttl", func(w *Warrant) { w.ExpiresAt = vecIssued.Add(48 * time.Hour) }))
	signed("expired-ttl", "The warrant claims a 48-hour life, and the action's max_ttl_s is 86400.", b, es, passkeyOpts{}, CodeExpired.str())
	b = g.canonical(scope("scope grace", func(w *Warrant) { w.Scope.RenewalPeriodS = 3600 }))
	signed("expired-scope-grace", "A scope warrant whose renewal_period_s is 3600 claims a 48-hour life: within max_ttl_s (172800), but longer than the period plus the action's renewal_grace_s (86400).", b, eddsa, passkeyOpts{}, CodeExpired.str())

	// check 7
	b = g.canonical(g.merge("automatic merge", func(w *Warrant) { w.Tier = TierAutomatic }))
	add(g.file("tier-automatic-signed-only", "An automatic warrant for merge_change, whose tiers list passkey and sshsig only.", b, nil, CodeTierNotAccepted.str()))
	b = g.canonical(g.publish("passkey release", nil))
	signed("tier-proof-kind", "A passkey proof for publish_release, which accepts SSHSIG proofs only.", b, es, passkeyOpts{}, CodeTierNotAccepted.str())
	b = g.canonical(g.create("no proof", nil))
	add(g.file("tier-signed-without-proof", "A signed-tier warrant with no proof.", b, nil, CodeTierNotAccepted.str()))
	mm1 := g.canonical(g.merge("batched merge 1", nil))
	mm2 := g.canonical(g.merge("batched merge 2", func(w *Warrant) { w.Target["change"] = "43" }))
	bb2 := g.batch(mm1, mm2)
	add(g.file("tier-batch-not-batchable", "merge_change is not batchable, and the proof signs a batch listing it.",
		mm1, g.passkeyProof(es, Hash(bb2), bb2, passkeyOpts{}), CodeTierNotAccepted.str()))
	b = g.canonical(g.create("bad proof", nil))
	add(g.file("bad-proof", "The proof's authenticator data is 20 bytes, shorter than the 37 every assertion carries.",
		b, g.passkeyProof(es, Hash(b), nil, passkeyOpts{authData: make([]byte, 20)}), CodeBadProof.str()))

	// check 8
	add(g.file("not-in-batch", "The batch the passkey signed lists two other warrants, not this one.",
		g.canonical(g.create("outside the batch", nil)), g.passkeyProof(es, Hash(bb), g.batch(m1, m3), passkeyOpts{}), CodeNotInBatch.str()))

	// check 9, passkey
	b = g.canonical(g.create("stranger", nil))
	signed("unknown-credential", "A valid assertion by a passkey that is not pinned.", b, g.stranger, passkeyOpts{}, CodeUnknownCredential.str())
	b = g.canonical(g.create("create", nil))
	signed("client-data-create", `clientDataJSON's type is webauthn.create: a registration's, not an assertion's.`, b, es, passkeyOpts{typ: "webauthn.create"}, CodeClientData.str())
	b = g.canonical(g.create("cross origin", nil))
	cd := []byte(`{"type":"webauthn.get","challenge":"` + b64(digest(b)) + `","origin":"` + vecOrigin + `","crossOrigin":true}`)
	signed("client-data-cross-origin", "clientDataJSON says crossOrigin true: the ceremony ran in a frame of another origin.", b, es, passkeyOpts{clientData: cd}, CodeClientData.str())
	b = g.canonical(g.create("challenge", nil))
	other := g.canonical(g.create("the other warrant", nil))
	add(g.file("wrong-challenge", "A valid assertion, made for another warrant: its challenge is the other warrant's hash.",
		b, g.passkeyProof(es, Hash(other), nil, passkeyOpts{}), CodeWrongChallenge.str()))
	b = g.canonical(g.create("origin", nil))
	signed("wrong-origin", "The assertion came from http://localhost:8082, which is not a pinned origin.", b, es, passkeyOpts{origin: "http://localhost:8082"}, CodeWrongOrigin.str())
	b = g.canonical(g.create("rp", nil))
	signed("wrong-rp", "The authenticator data names relying party example.com, and the pinned rp_id is localhost.", b, es, passkeyOpts{rpID: "example.com"}, CodeWrongRP.str())
	b = g.canonical(g.create("no up", nil))
	signed("flags-no-user-presence", "The authenticator data's flags are 0x04: verified, but not touched.", b, es, passkeyOpts{flags: flag(0x04)}, CodeFlags.str())
	b = g.canonical(g.create("no uv", nil))
	signed("flags-no-user-verification", "The authenticator data's flags are 0x01: touched, but the user was not verified.", b, es, passkeyOpts{flags: flag(0x01)}, CodeFlags.str())
	b = g.canonical(g.create("forged", nil))
	signed("bad-signature-passkey", "The assertion's signature with its last bit flipped.", b, es, passkeyOpts{flipSignature: true}, CodeBadSignature.str())
	b = g.canonical(g.create("forged eddsa", nil))
	signed("bad-signature-passkey-eddsa", "An EdDSA assertion with its signature's last bit flipped.", b, eddsa, passkeyOpts{flipSignature: true}, CodeBadSignature.str())

	// check 9, sshsig
	b = g.canonical(g.create("namespace", nil))
	add(g.file("ssh-namespace", "An SSHSIG signature made for namespace warrant, not seamless-warrant.",
		b, g.sshProof(g.ed, "warrant", b, nil, sshsigtest.Options{}), CodeSSHNamespace.str()))
	b = g.canonical(g.create("ssh stranger", nil))
	add(g.file("ssh-unlisted", "A valid SSHSIG signature by a key the allowed_signers file does not list.",
		b, g.sshProof(g.sshStranger, Namespace, b, nil, sshsigtest.Options{}), CodeSSHUnlisted.str()))
	b = g.canonical(g.create("sk no uv", nil))
	add(g.file("flags-security-key-no-uv", "A security key's SSHSIG signature with flags 0x01: touched, without user verification.",
		b, g.sshProof(g.sk, Namespace, b, nil, sshsigtest.Options{Flags: sshsigtest.Flags(0x01)}), CodeFlags.str()))
	b = g.canonical(g.create("ssh forged", nil))
	forgedOver := bytes.Replace(b, []byte("Fix the flaky retry test"), []byte("Fix the flaky retry tests"), 1)
	add(g.file("bad-signature-sshsig", "A listed key's SSHSIG signature over other bytes (the title with one letter more).",
		b, g.sshProof(g.sk, Namespace, forgedOver, nil, sshsigtest.Options{}), CodeBadSignature.str()))

	// check 10
	b = g.canonical(g.create("replay", nil))
	v = g.file("replayed", "The stateful pair: the first verification passes and the executor records the nonce; the same warrant and proof again are a replay.",
		b, g.passkeyProof(eddsa, Hash(b), nil, passkeyOpts{counter: 3}), "ok")
	v.Then = CodeReplayed.str()
	add(v)
	b = g.canonical(g.create("spent", nil))
	v = g.file("replayed-spent", "A warrant whose nonce the executor's store already holds.", b, g.passkeyProof(es, Hash(b), nil, passkeyOpts{}), CodeReplayed.str())
	v.Spent = []string{b64(seed("nonce spent"))}
	add(v)
	return out
}

func (c Code) str() string { return string(c) }

func digest(b []byte) []byte {
	h := Hash(b)
	return h[:]
}

// swapMembers swaps two adjacent members' text in b.
func swapMembers(t *testing.T, b []byte, first, second string) []byte {
	pair := first + "," + second
	require.Contains(t, string(b), pair)
	return []byte(strings.Replace(string(b), pair, second+","+first, 1))
}

// generateJCSVectors is testdata/jcs.json.
func generateJCSVectors(t *testing.T) jcsVectors {
	canon := func(name, in string) jcsCase {
		out, err := jcs.Canonicalize([]byte(in))
		require.NoError(t, err, name)
		return jcsCase{Name: name, Input: in, Output: string(out)}
	}
	v := jcsVectors{
		Description: "RFC 8785 (JCS) cases a warrant verifier's canonicalization must meet: each canonical input's output, " +
			"each IEEE 754 double's ECMAScript form, and inputs a strict parser refuses.",
		Canonical: []jcsCase{
			canon("rfc8785-3.2.2-values", "{\n  \"numbers\": [333333333.33333329, 1E30, 4.50,\n              2e-3, 0.000000000000000000000000001],\n  \"string\": \"\\u20ac$\\u000F\\u000aA'\\u0042\\u0022\\u005c\\\\\\\"\\/\",\n  \"literals\": [null, true, false]\n}"),
			canon("rfc8785-3.2.3-sorting", "{\n  \"\\u20ac\": \"Euro Sign\",\n  \"\\r\": \"Carriage Return\",\n  \"\\ufb33\": \"Hebrew Letter Dalet With Dagesh\",\n  \"1\": \"One\",\n  \"\\ud83d\\ude00\": \"Emoji: Grinning Face\",\n  \"\\u0080\": \"Control\",\n  \"\\u00f6\": \"Latin Small Letter O With Diaeresis\"\n}"),
			canon("nested-and-empty", `[56, {"d": true, "10": null, "1": [ ]}]`),
			canon("no-escape-for-html-or-separators", `{"t": "<b> & \u2028 \u2029 \u007f"}`),
			canon("controls", `"\u0000\u0008\u0009\u000a\u000c\u000d\u001f"`),
			canon("minus-zero-and-exponent", `[-0, 1E2, 1e-7, 0.000001, 1e21, 100000000000000000000]`),
		},
		Refused: []jcsCase{
			{Name: "duplicate-name", Input: `{"a":1,"a":2}`},
			{Name: "duplicate-name-after-unescaping", Input: `{"a":1,"\u0061":2}`},
			{Name: "lone-high-surrogate", Input: `"\ud800"`},
			{Name: "lone-low-surrogate", Input: `"\udc00"`},
			{Name: "invalid-utf8", InputB64: b64([]byte("\"\xff\""))},
			{Name: "surrogate-encoded-in-utf8", InputB64: b64([]byte("\"\xed\xa0\x80\""))},
			{Name: "number-out-of-range", Input: `1e400`},
			{Name: "raw-control-character", Input: "\"a\tb\""},
			{Name: "trailing-bytes", Input: `{} x`},
			{Name: "leading-zero", Input: `01`},
		},
	}
	for _, n := range [][2]string{
		{"0000000000000000", "0"}, {"8000000000000000", "0"}, {"0000000000000001", "5e-324"}, {"8000000000000001", "-5e-324"},
		{"7fefffffffffffff", "1.7976931348623157e+308"}, {"ffefffffffffffff", "-1.7976931348623157e+308"},
		{"4340000000000000", "9007199254740992"}, {"c340000000000000", "-9007199254740992"}, {"4430000000000000", "295147905179352830000"},
		{"44b52d02c7e14af5", "9.999999999999997e+22"}, {"44b52d02c7e14af6", "1e+23"}, {"44b52d02c7e14af7", "1.0000000000000001e+23"},
		{"444b1ae4d6e2ef4e", "999999999999999700000"}, {"444b1ae4d6e2ef4f", "999999999999999900000"}, {"444b1ae4d6e2ef50", "1e+21"},
		{"3eb0c6f7a0b5ed8c", "9.999999999999997e-7"}, {"3eb0c6f7a0b5ed8d", "0.000001"}, {"41b3de4355555553", "333333333.3333332"},
		{"41b3de4355555554", "333333333.33333325"}, {"41b3de4355555555", "333333333.3333333"}, {"41b3de4355555556", "333333333.3333334"},
		{"41b3de4355555557", "333333333.33333343"}, {"becbf647612f3696", "-0.0000033333333333333333"}, {"43143ff3c1cb0959", "1424953923781206.2"},
	} {
		v.Numbers = append(v.Numbers, jcsNum{Bits: n[0], Output: n[1]})
	}
	return v
}

// renderVectors is every file the generator writes, by path under testdata.
func renderVectors(t *testing.T) map[string][]byte {
	files := map[string][]byte{}
	for _, v := range generateVectors(t) {
		files[filepath.Join("vectors", v.Name+".json")] = append(mustJSON(t, v), '\n')
	}
	files["jcs.json"] = append(mustJSON(t, generateJCSVectors(t)), '\n')
	return files
}

func TestVectorsGenerate(t *testing.T) {
	files := renderVectors(t)
	if os.Getenv("WARRANT_VECTORS") == "write" {
		require.NoError(t, os.RemoveAll(filepath.Join("testdata", "vectors")))
		require.NoError(t, os.MkdirAll(filepath.Join("testdata", "vectors"), 0o755))
		for path, body := range files {
			require.NoError(t, os.WriteFile(filepath.Join("testdata", path), body, 0o644))
		}
		return
	}
	committed, err := filepath.Glob(filepath.Join("testdata", "vectors", "*.json"))
	require.NoError(t, err)
	var names []string
	for _, path := range committed {
		names = append(names, filepath.Join("vectors", filepath.Base(path)))
	}
	var want []string
	for path := range files {
		if path != "jcs.json" {
			want = append(want, path)
		}
	}
	slices.Sort(want)
	require.Equal(t, want, names, "the committed vectors are the generator's: WARRANT_VECTORS=write go test ./warrant -run TestVectorsGenerate")

	jcsFile, err := os.ReadFile(filepath.Join("testdata", "jcs.json"))
	require.NoError(t, err)
	require.Equal(t, string(files["jcs.json"]), string(jcsFile), "testdata/jcs.json is the generator's")

	for path, body := range files {
		if path == "jcs.json" {
			continue
		}
		var fresh, onDisk vectorFile
		require.NoError(t, json.Unmarshal(body, &fresh))
		raw, err := os.ReadFile(filepath.Join("testdata", path))
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &onDisk))
		fresh.Proof, onDisk.Proof = nil, nil
		require.Equal(t, fresh, onDisk, "%s differs from the generator's (proofs aside)", path)
	}
}
