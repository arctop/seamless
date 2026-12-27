package phonemsg_test

// The vectors under testdata/vectors are what a phone's own tests read: the
// bytes it is handed, the bytes it must build, and the inputs it must refuse.
// They are generated here from the code the server runs, with fixed ids, clock
// and keys:
//
//	PHONE_VECTORS=write go test ./internal/phonemsg -run TestPhoneVectors_AreTheGenerators -count=1
//
// Without the variable the test rebuilds them in memory and holds the
// committed files to it byte for byte, signatures included. testdata/vectors/
// README.md says what each file holds and what a client does with it.

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

// The two test keys, both printed in public documents: they protect nothing.
const (
	pvApproverScalar  = "C9AFA9D845BA75166B5C215767B1D6934E50C3DB36E89B127B8A622B120F6721" // RFC 6979, appendix A.2.5
	pvTransportScalar = "8E9B109E719098BF980487DF1F5D77E9CB29606EBED2263B5F57C213DF84F4B2" // RFC 7515, appendix A.3
)

func pvKey(t *testing.T, scalar string) *ecdsa.PrivateKey {
	t.Helper()
	d, err := hex.DecodeString(scalar)
	require.NoError(t, err)
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), d)
	require.NoError(t, err)
	return k
}

func pvApproverKey(t *testing.T) *ecdsa.PrivateKey  { return pvKey(t, pvApproverScalar) }
func pvTransportKey(t *testing.T) *ecdsa.PrivateKey { return pvKey(t, pvTransportScalar) }

// pvPublicKey is a key's DER SubjectPublicKeyInfo, the transport key's form.
func pvPublicKey(t *testing.T, k *ecdsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	require.NoError(t, err)
	return der
}

// pvPoint is a key's raw uncompressed point, the approver key's form.
func pvPoint(t *testing.T, k *ecdsa.PrivateKey) []byte {
	t.Helper()
	b, err := k.PublicKey.Bytes()
	require.NoError(t, err)
	return b
}

// pvSign signs msg as a phone does, ECDSA P-256 over its SHA-256 in ASN.1
// DER, with the nonce of RFC 6979 so the vectors rebuild. A phone's keystore
// draws its own: its signature differs and verifies all the same.
func pvSign(t *testing.T, k *ecdsa.PrivateKey, msg []byte) []byte {
	t.Helper()
	sum := sha256.Sum256(msg)
	sig, err := k.Sign(nil, sum[:], crypto.SHA256)
	require.NoError(t, err)
	return sig
}

// The keys are the documents', and a signature with no source of randomness
// is RFC 6979's: its own example, for the message "sample".
func TestPhoneVectors_KeysAndSignaturesAreThePublishedOnes(t *testing.T) {
	require.Equal(t, "0460fed4ba255a9d31c961eb74c6356d68c049b8923b61fa6ce669622e60f29fb67903fe1008b8bc99a41ae9e95628bc64f2f1b20c2d7e9f5177a3c294d4462299",
		hex.EncodeToString(pvPoint(t, pvApproverKey(t))))
	point := pvPoint(t, pvTransportKey(t))
	require.Equal(t, "f83OJ3D2xF1Bg8vub9tLe1gHMzV76e8Tus9uPHvRVEU", phonemsg.Bytes(point[1:33]))
	require.Equal(t, "x_FEzRu9m36HLN_tue659LNpXW6pCyStikYjKIWI5a0", phonemsg.Bytes(point[33:]))

	var rs struct{ R, S *big.Int }
	_, err := asn1.Unmarshal(pvSign(t, pvApproverKey(t), []byte("sample")), &rs)
	require.NoError(t, err)
	require.Equal(t, "efd48b2aacb6a8fd1140dd9cd45e81d69d2c877b56aaf991c34d0ea84eaf3716", rs.R.Text(16))
	require.Equal(t, "f7cb1c942d657c41d436c7a1b6e29f65f3e900dbb9aff4064dc4ab2f843acda8", rs.S.Text(16))
}

// The files' shapes. Binary values are base64url without padding.
type (
	pvKeyFile struct {
		About       string    `json:"about"`
		Warning     string    `json:"warning"`
		Transport   pvKeyJSON `json:"transport"`
		Approver    pvKeyJSON `json:"approver"`
		Certificate struct {
			DER  string `json:"der"`
			Leaf string `json:"leaf"`
		} `json:"certificate"`
	}
	pvKeyJSON struct {
		Source      string `json:"source"`
		PrivateKey  string `json:"private_key"`
		PublicKey   string `json:"public_key"`
		Fingerprint string `json:"fingerprint"`
	}

	// pvSealed is bytes a phone is handed, their hash, and what they say.
	pvSealed struct {
		Name string `json:"name"`
		// Item names the item an access request's facts are about.
		Item  string          `json:"item,omitempty"`
		Bytes string          `json:"bytes"`
		Hash  string          `json:"hash"`
		Reads json.RawMessage `json:"reads"`
	}
	pvSealedFile struct {
		About string     `json:"about"`
		Cases []pvSealed `json:"cases"`
	}

	pvMember struct {
		Name string `json:"name"`
		// Form is "text" or "list".
		Form string `json:"form"`
		// From is where a phone has a bind member's value from: "phone", it
		// computes it, or "answer", the answer to decide/begin says it.
		From string `json:"from,omitempty"`
	}
	pvDecisionRow struct {
		Kind     string     `json:"kind"`
		Decision string     `json:"decision"`
		Phone    string     `json:"phone"`
		Params   []pvMember `json:"params"`
		Bind     []pvMember `json:"bind"`
	}
	pvDecisionFile struct {
		About        string          `json:"about"`
		ApprovalsMax int             `json:"approvals_max"`
		EntriesMax   int             `json:"entries_max"`
		Decisions    []pvDecisionRow `json:"decisions"`
	}

	pvItem struct {
		ID   string `json:"id"`
		Hash string `json:"hash"`
	}
	pvDigest struct {
		Name    string   `json:"name"`
		Members []string `json:"members,omitempty"`
		// Items and Bytes are a batch's: what is approved, and the canonical
		// bytes its hash is over, as text.
		Items []pvItem `json:"items,omitempty"`
		Bytes string   `json:"bytes,omitempty"`
		Hash  string   `json:"hash"`
	}
	pvDigestFile struct {
		About   string     `json:"about"`
		Sums    []pvDigest `json:"sums"`
		Batches []pvDigest `json:"batches"`
	}

	pvSigned struct {
		Name string `json:"name"`
		// Members is the object as a phone holds it before it encodes it.
		Members json.RawMessage `json:"members"`
		// Body is the canonical form of Members, as text; Message is the tag,
		// a zero byte and the body.
		Body    string `json:"body"`
		Message string `json:"message"`
		// Signature is by the key that signs this message; a pairing has the
		// transport key's as well.
		Signature          string `json:"signature"`
		TransportSignature string `json:"transport_signature,omitempty"`
	}
	pvMessages struct {
		Tag   string     `json:"tag"`
		Key   string     `json:"key"`
		Cases []pvSigned `json:"cases"`
	}
	pvMessageFile struct {
		About    string     `json:"about"`
		Pairing  pvMessages `json:"pairing"`
		Session  pvMessages `json:"session"`
		Decision pvMessages `json:"decision"`
		Unlock   pvMessages `json:"unlock"`
	}

	pvRefusal struct {
		Name string `json:"name"`
		// Reads is what the input stands in for: "item", "facts" or "entry".
		Reads string `json:"reads"`
		Why   string `json:"why"`
		Bytes string `json:"bytes"`
	}
	pvRefusalFile struct {
		About string      `json:"about"`
		Cases []pvRefusal `json:"cases"`
	}
)

// pvASCII is v as a JSON file in ASCII alone: every other character is
// escaped, so no editor, diff or tool changes one, and none is invisible.
func pvASCII(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	require.NoError(t, enc.Encode(v))
	var out strings.Builder
	for _, r := range buf.String() {
		switch {
		case r < 0x7f:
			out.WriteRune(r)
		case r > 0xffff:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, hi, lo)
		default:
			fmt.Fprintf(&out, `\u%04x`, r)
		}
	}
	return []byte(out.String())
}

func pvSealedCase(name string, b []byte) pvSealed {
	return pvSealed{Name: name, Bytes: phonemsg.Bytes(b), Hash: phonemsg.Hash(b), Reads: b}
}

// pvItems is every item the world holds under peer_auth, and again those
// another tier says otherwise about.
func pvItems(w *pvWorld) (map[string]needs.Item, []pvSealed) {
	t := w.t
	byName, cases, seen := map[string]needs.Item{}, []pvSealed{}, map[string]bool{}
	for _, tier := range []struct {
		needs.Tier
		suffix string
	}{{needs.Tier{PeerAuth: true}, ""}, {needs.Tier{Advisory: true, AgentsBarred: true}, "-without-peer-auth"}} {
		for _, it := range w.reader(tier.Tier).List(t.Context(), pvSources()).Items {
			name, ok := w.names[it.ID]
			require.True(t, ok, "%s has no name", it.ID)
			b, err := it.Sealed()
			require.NoError(t, err)
			require.Equal(t, it.Hash, phonemsg.Hash(b), "%s: the item's hash is over these bytes", name)
			if seen[it.Hash] {
				continue
			}
			seen[it.Hash] = true
			byName[name+tier.suffix] = it
			cases = append(cases, pvSealedCase(name+tier.suffix, b))
		}
	}
	return byName, cases
}

func pvFactsCases(w *pvWorld, items []pvSealed) (map[string][]byte, []pvSealed) {
	byName, cases := map[string][]byte{}, []pvSealed{}
	for _, it := range items {
		if !strings.HasPrefix(it.Name, "access-") || strings.HasSuffix(it.Name, "-without-peer-auth") {
			continue
		}
		b := w.facts(w.things[it.Name])
		c := pvSealedCase(it.Name, b)
		c.Item = it.Name
		byName[it.Name], cases = b, append(cases, c)
	}
	return byName, cases
}

func pvEntries(w *pvWorld) (map[string]needs.Entry, []pvSealed) {
	byID, cases := map[string]needs.Entry{}, []pvSealed{}
	for _, id := range w.proposals {
		p, ok, err := store.ProposalByID(w.t.Context(), w.db, id)
		require.NoError(w.t, err)
		require.True(w.t, ok)
		b, err := needs.SealProposal(p)
		require.NoError(w.t, err)
		sum, err := needs.ProposalSum(p)
		require.NoError(w.t, err)
		c := pvSealedCase("proposal-"+strings.ReplaceAll(p.Kind, "_", "-"), b)
		require.Equal(w.t, sum, c.Hash)
		byID[id], cases = needs.Entry{ID: id, Sum: sum}, append(cases, c)
	}
	return byID, cases
}

// pvFrom is where a phone has each bind member from.
var pvFrom = map[string]string{
	needs.BindBatch: "phone", needs.BindEntries: "phone", needs.BindFacts: "phone", needs.BindFingerprint: "phone",
	needs.BindInPlace: "phone", needs.BindMark: "phone",
	needs.BindChallenge: "answer", needs.BindKey: "answer", needs.BindOpen: "answer",
}

func pvDecisions(t *testing.T) pvDecisionFile {
	t.Helper()
	f := pvDecisionFile{About: "The decisions, and what a phone does with each. A phone compiles this table in: it never takes it from an answer.",
		ApprovalsMax: needs.PhoneApprovalsMax, EntriesMax: needs.PhoneEntriesMax}
	for _, r := range needs.PhoneRows() {
		row := pvDecisionRow{Kind: r.Kind, Decision: r.Decision, Phone: r.Phone, Params: []pvMember{}, Bind: []pvMember{}}
		for _, name := range r.Params {
			form := "text"
			if name == needs.ParamEntries {
				form = "list"
			}
			row.Params = append(row.Params, pvMember{Name: name, Form: form})
		}
		for _, name := range r.Bind {
			require.Contains(t, pvFrom, name)
			row.Bind = append(row.Bind, pvMember{Name: name, Form: "text", From: pvFrom[name]})
		}
		f.Decisions = append(f.Decisions, row)
	}
	return f
}

// pvSignedCase is one message with its parts, signed by key.
func pvSignedCase(t *testing.T, name, tag string, key *ecdsa.PrivateKey, message []byte, err error) pvSigned {
	t.Helper()
	require.NoError(t, err, name)
	body, ok := bytes.CutPrefix(message, append([]byte(tag), 0))
	require.True(t, ok, name)
	return pvSigned{Name: name, Members: body, Body: string(body), Message: phonemsg.Bytes(message), Signature: phonemsg.Bytes(pvSign(t, key, message))}
}

// pvDecide is one decision a phone signs: the message, and the row it is of.
type pvDecide struct {
	name     string
	items    []string // by their cases' names
	decision string
	params   phonemsg.Values
	bind     phonemsg.Values
}

func pvDecides(w *pvWorld, items map[string]needs.Item, facts map[string][]byte, entries map[string]needs.Entry) []pvDecide {
	t, ctx := w.t, w.t.Context()
	challenge := func(name string) string {
		a, err := store.AccessApprovalByID(ctx, w.db, w.things[name])
		require.NoError(t, err)
		require.Len(t, a.Challenge, store.AccessChallengeBytes)
		return phonemsg.Bytes(a.Challenge)
	}
	var out []pvDecide
	add := func(name, decision string, params, bind phonemsg.Values, on ...string) {
		out = append(out, pvDecide{name: name, items: on, decision: decision, params: params, bind: bind})
	}
	approve := func(name, on, access, duration string) {
		add(name, needs.Approve, phonemsg.Values{needs.ParamAccess: access, needs.ParamDuration: duration},
			phonemsg.Values{needs.BindChallenge: challenge(on), needs.BindFacts: phonemsg.Hash(facts[on])}, on)
	}
	approve("approve-access-lock", "access-lock", "read-write", approval.ForSession)
	approve("approve-access-lock-1h", "access-lock", "read-write", approval.For1h)
	approve("approve-access-refresh", "access-refresh", "read-write", approval.For4h)
	approve("approve-access-lock-awkward-text", "access-lock-awkward-text", "read-write", approval.For1h)
	approve("approve-access-grant-read-only", "access-grant", "read-only", approval.ForSession)
	approve("approve-access-grant-read-write", "access-grant", "read-write", approval.ForSession)
	approve("approve-access-grant-without-a-choice", "access-grant-read-only", "read-only", approval.For4h)
	approve("approve-access-move", "access-move", "read-write", approval.ForSession)
	approve("approve-access-tab", "access-tab", "read-write", approval.For1h)
	add("deny-access", needs.Deny, nil, phonemsg.Values{needs.BindChallenge: challenge("access-lock")}, "access-lock")

	add("release-held-write", needs.Release, nil, nil, "held-write")
	add("discard-held-write", needs.Discard, nil, nil, "held-write-hidden-character")
	add("approve-lock-declaration", needs.Approve, nil, nil, "lock-declaration")
	add("discard-lock-declaration", needs.Discard, nil, nil, "lock-declaration-host")

	clear := func(name, on, note string) {
		add(name, needs.Clear, phonemsg.Values{needs.ParamNote: note}, phonemsg.Values{needs.BindMark: items[on].Mark}, on)
	}
	clear("clear-gate", "gate", "Sunday morning.")
	clear("clear-gate-without-a-note", "gate-on-a-held-step", "")
	clear("clear-gate-awkward-note", "gate-on-a-held-step", pvAwkward())

	batch := func(name string, on ...string) {
		ids := make([]string, 0, len(on))
		for _, n := range on {
			ids = append(ids, w.things[n])
		}
		previews, err := store.PreviewTaskApprovals(ctx, w.db, ids)
		require.NoError(t, err)
		hash, err := store.TaskApprovalBatchHash(previews)
		require.NoError(t, err)
		add(name, needs.Approve, nil, phonemsg.Values{needs.BindBatch: hash}, on...)
	}
	batch("approve-step", "step-approval")
	batch("approve-two-steps", "step-approval", "step-approval-long-body")

	add("decline-warrant", needs.Decline, nil, nil, "warrant")
	add("approve-plan", needs.Approve, nil, nil, "plan")
	add("release-lapsed-claim", needs.Release, nil, nil, "claim-lapsed")
	add("release-unclaimed-task", needs.Release, nil, nil, "claim-unclaimed")

	open := func(name, on, duration string, release bool) {
		hash, err := w.svc.ConversationOpenHash(ctx, w.things[on], pvCounterpart, duration, release)
		require.NoError(t, err)
		add(name, needs.Open, phonemsg.Values{needs.ParamCounterpart: pvCounterpart, needs.ParamDuration: duration,
			needs.ParamRelease: approval.PhoneFlag(release)}, phonemsg.Values{needs.BindOpen: hash}, on)
	}
	open("open-conversation", "conversation", approval.For2h, false)
	open("open-conversation-with-release", "conversation", approval.ForSession, true)
	add("deny-conversation", needs.Deny, nil, nil, "conversation-converse")

	pair := func(name, on string) {
		d, err := store.DeviceByID(ctx, w.db, w.things[on])
		require.NoError(t, err)
		key := ""
		if len(d.PublicKey) > 0 {
			key = phonemsg.Hash(d.PublicKey)
		}
		add(name, needs.Approve, nil, phonemsg.Values{needs.BindFingerprint: d.Fingerprint, needs.BindKey: key,
			needs.BindInPlace: approval.PhoneFlag(d.CodeOnlyRelay())}, on)
	}
	pair("approve-relay", "relay")
	pair("approve-key-device", "key-device")
	pair("approve-relay-in-place", "relay-in-place")
	add("deny-device", needs.Deny, nil, nil, "key-device")

	add("mark-mishaps-reviewed", needs.MarkReviewed, phonemsg.Values{needs.ParamThrough: approval.PhoneTime(w.newest)}, nil, "mishaps")

	some := func(name, decision string, ids ...string) {
		var named []needs.Entry
		for _, id := range ids {
			named = append(named, entries[id])
		}
		add(name, decision, phonemsg.Values{needs.ParamEntries: ids}, phonemsg.Values{needs.BindEntries: needs.EntriesSum(named)}, "proposals")
	}
	some("apply-proposals", needs.Apply, w.proposals[0], w.proposals[1])
	some("dismiss-a-proposal", needs.Dismiss, w.proposals[2])
	return out
}

func pvMessageCases(w *pvWorld, items map[string]needs.Item, decides []pvDecide) pvMessageFile {
	t := w.t
	transport, approver := pvTransportKey(t), pvApproverKey(t)
	leaf := phonemsg.Leaf(pvCertificate)
	f := pvMessageFile{About: "Every message a phone signs, as the server verifies it. A client builds body and message from members, and verifies the signatures; it cannot reproduce them.",
		Pairing:  pvMessages{Tag: phonemsg.TagPairing, Key: "approver"},
		Session:  pvMessages{Tag: phonemsg.TagSession, Key: "transport"},
		Decision: pvMessages{Tag: phonemsg.TagDecision, Key: "approver"},
		Unlock:   pvMessages{Tag: phonemsg.TagUnlock, Key: "approver"},
	}
	for _, p := range [][2]string{{"pairing", "example-phone"}, {"pairing-awkward-name", pvAwkward()}} {
		msg, err := phonemsg.Pairing{TransportKey: pvPublicKey(t, transport), ApproverKey: pvPoint(t, approver), Leaf: leaf, Name: p[1]}.Message()
		c := pvSignedCase(t, p[0], phonemsg.TagPairing, approver, msg, err)
		c.TransportSignature = phonemsg.Bytes(pvSign(t, transport, msg))
		f.Pairing.Cases = append(f.Pairing.Cases, c)
	}
	ticket := func(label string) string {
		return fmt.Sprintf("v1.%d.%s", pvNow.Unix()+300, phonemsg.Bytes(pvBytes("ticket " + label)[:16]))
	}
	msg, err := phonemsg.Session{Challenge: pvBytes("challenge session"), Device: pvPhone, Leaf: leaf, Ticket: ticket("session")}.Message()
	f.Session.Cases = append(f.Session.Cases, pvSignedCase(t, "session", phonemsg.TagSession, transport, msg, err))
	msg, err = phonemsg.Unlock{Challenge: pvBytes("challenge unlock"), Credential: pvCredential, Device: pvPhone, Project: pvFinance, Unlock: pvUnlock}.Message()
	f.Unlock.Cases = append(f.Unlock.Cases, pvSignedCase(t, "unlock", phonemsg.TagUnlock, approver, msg, err))

	for _, d := range decides {
		list := make([]phonemsg.Item, 0, len(d.items))
		for _, name := range d.items {
			it, ok := items[name]
			require.True(t, ok, "%s: no item %s", d.name, name)
			list = append(list, phonemsg.Item{ID: it.ID, Hash: it.Hash})
		}
		require.True(t, slices.IsSortedFunc(list, func(a, b phonemsg.Item) int { return strings.Compare(a.ID, b.ID) }), "%s: sorted by id", d.name)
		msg, err := phonemsg.Decision{Bind: d.bind, Challenge: pvBytes("challenge " + d.name), Credential: pvCredential, Decision: d.decision,
			Device: pvPhone, Items: list, Params: d.params, Ticket: ticket(d.name)}.Message()
		f.Decision.Cases = append(f.Decision.Cases, pvSignedCase(t, d.name, phonemsg.TagDecision, approver, msg, err))
	}
	return f
}

// pvCertificate stands for a server certificate's DER form: a leaf is the hash
// of whatever bytes the server presents.
var pvCertificate = []byte("these bytes stand for a certificate's DER form")

func pvKeys(t *testing.T) pvKeyFile {
	t.Helper()
	f := pvKeyFile{
		About:   "The two keys the vectors are signed with, their fingerprints as both ends show them, and a certificate's leaf.",
		Warning: "Test keys. Both private keys are printed in public documents and protect nothing: never use one outside a test.",
	}
	key := func(source string, k *ecdsa.PrivateKey, public []byte) pvKeyJSON {
		d, err := k.Bytes()
		require.NoError(t, err)
		return pvKeyJSON{Source: source, PrivateKey: phonemsg.Bytes(d), PublicKey: phonemsg.Bytes(public), Fingerprint: store.ApproverKeyFingerprint(public)}
	}
	f.Transport = key("RFC 7515, appendix A.3", pvTransportKey(t), pvPublicKey(t, pvTransportKey(t)))
	f.Approver = key("RFC 6979, appendix A.2.5", pvApproverKey(t), pvPoint(t, pvApproverKey(t)))
	f.Certificate.DER, f.Certificate.Leaf = phonemsg.Bytes(pvCertificate), phonemsg.Leaf(pvCertificate)
	return f
}

func pvDigests(w *pvWorld, entries map[string]needs.Entry) pvDigestFile {
	t := w.t
	f := pvDigestFile{About: "The digests a phone computes besides a hash of bytes: a sum over members, and an approval batch's hash."}
	sum := func(name string, members ...string) {
		f.Sums = append(f.Sums, pvDigest{Name: name, Members: members, Hash: needs.Sum(members...)})
	}
	sum("one-member", "Never deploy on a Friday.")
	sum("two-members", "ab", "c")
	sum("two-members-split-elsewhere", "a", "bc")
	sum("empty-members", "", "")
	sum("length-is-in-bytes", pvAwkward())
	task, err := store.TaskByID(t.Context(), w.db, w.things["step-approval-long-body"])
	require.NoError(t, err)
	sum("a-whole-text-behind-an-item's-sum", task.Body)
	var members []string
	for _, id := range w.proposals[:2] {
		members = append(members, id, entries[id].Sum)
	}
	sum("entries", members...)
	require.Equal(t, needs.EntriesSum([]needs.Entry{entries[w.proposals[1]], entries[w.proposals[0]]}), f.Sums[len(f.Sums)-1].Hash)

	for _, names := range [][]string{{"step-approval"}, {"step-approval", "step-approval-long-body"}} {
		var ids []string
		for _, n := range names {
			ids = append(ids, w.things[n])
		}
		previews, err := store.PreviewTaskApprovals(t.Context(), w.db, ids)
		require.NoError(t, err)
		hash, err := store.TaskApprovalBatchHash(previews)
		require.NoError(t, err)
		b := pvDigest{Name: strings.Join(names, " and "), Hash: hash}
		parts := make([]string, 0, len(previews))
		for _, p := range previews {
			b.Items = append(b.Items, pvItem{ID: p.Task.ID, Hash: p.Hash})
			parts = append(parts, fmt.Sprintf(`{"hash":%q,"id":%q}`, p.Hash, p.Task.ID))
		}
		b.Bytes = `{"tasks":[` + strings.Join(parts, ",") + `],"v":1}`
		require.Equal(t, hash, phonemsg.Hash([]byte(b.Bytes)), "the batch hash is over these bytes")
		f.Batches = append(f.Batches, b)
	}
	return f
}

// pvRefusals is one fault each, in bytes that are right but for it.
func pvRefusals(t *testing.T, item, facts, entry []byte) pvRefusalFile {
	t.Helper()
	f := pvRefusalFile{About: "Inputs a client must refuse whole, showing none of it. Each is the bytes of a good item, request or entry with one fault."}
	add := func(reads, name, why string, b []byte) {
		f.Cases = append(f.Cases, pvRefusal{Name: name, Reads: reads, Why: why, Bytes: phonemsg.Bytes(b)})
	}
	swap := func(b []byte, old, now string) []byte {
		require.Equal(t, 1, bytes.Count(b, []byte(old)), "%s stands once in %s", old, b)
		return bytes.Replace(b, []byte(old), []byte(now), 1)
	}
	const reason = `"reason":"I need`
	u := func(code string) string { return `\` + "u" + code }
	add("facts", "duplicate-member", "a second reason: a parser that keeps one of the two shows what another would not", swap(facts, `"repo":`, `"reason":"Something else.","repo":`))
	add("facts", "duplicate-member-escaped", "the same name spelled with an escape is the same name", swap(facts, `"repo":`, `"`+u("0072")+`eason":"Something else.","repo":`))
	add("facts", "invalid-utf8", "a byte no UTF-8 text has: refused, never replaced", swap(facts, reason, reason+"\xff"))
	add("facts", "overlong-utf8", "a slash spelled in two bytes", swap(facts, reason, reason+"\xc0\xaf"))
	add("facts", "surrogate-in-utf8", "half of a pair, encoded as if it were a character", swap(facts, reason, reason+"\xed\xa0\x80"))
	add("facts", "lone-high-surrogate", "an escape that names half of a pair", swap(facts, reason, reason+u("d83d")))
	add("facts", "lone-low-surrogate", "the other half alone", swap(facts, reason, reason+u("de00")))
	add("facts", "trailing-bytes", "something after the object", append(slices.Clone(facts), " x"...))
	add("facts", "second-object", "an object after the object", append(slices.Clone(facts), "{}"...))
	add("facts", "byte-order-mark", "a mark before the object", append([]byte("\xef\xbb\xbf"), facts...))
	add("facts", "truncated", "the last byte is missing", facts[:len(facts)-1])
	add("facts", "raw-control-character", "a tab inside a string, not escaped", swap(facts, reason, reason+"\t"))
	add("facts", "trailing-comma", "what a lenient parser lets through", append(slices.Clone(facts[:len(facts)-1]), ",}"...))
	add("facts", "comment", "what a lenient parser lets through", swap(facts, `"repo":`, `/* */"repo":`))
	add("facts", "unquoted-name", "what a lenient parser lets through", swap(facts, `"repo":`, `repo:`))
	add("facts", "number-for-a-string", "the facts hold no number", swap(facts, `"pid":"4242"`, `"pid":4242`))
	add("facts", "boolean-for-a-string", "the facts hold no boolean", swap(facts, `"locked":"no"`, `"locked":false`))
	add("facts", "null-for-a-string", "the facts hold no null", swap(facts, `"account":""`, `"account":null`))
	add("facts", "member-missing", "no member is ever left out", swap(facts, `"account":"",`, ``))
	add("facts", "member-unknown", "a member this client does not know is one it cannot show", swap(facts, `"account":"",`, `"account":"","accounts":"",`))
	add("facts", "version-unknown", "another version of the form", swap(facts, `"v":"1"`, `"v":"2"`))
	add("item", "duplicate-member", "a second title", swap(item, `"title":`, `"title":"Something else","title":`))
	add("item", "number-for-a-string", "a title is a string", swap(item, `"title":"Storage maintenance window"`, `"title":7`))
	add("item", "string-for-a-boolean", "blocks is a boolean", swap(item, `"blocks":true`, `"blocks":"true"`))
	add("item", "member-unknown", "a member this client does not know is one it cannot show", swap(item, `"v":1`, `"v":1,"warning":"look here"`))
	add("item", "version-unknown", "another version of the form", swap(item, `"v":1`, `"v":2`))
	add("item", "trailing-bytes", "something after the object", append(slices.Clone(item), '\n', '0'))
	add("entry", "duplicate-member", "a second payload", swap(entry, `"payload":`, `"payload":{},"payload":`))
	add("entry", "version-unknown", "another version of the form", swap(entry, `"v":1`, `"v":2`))
	return f
}

// pvRender is every file of the vectors, by name.
func pvRender(t *testing.T) map[string][]byte {
	t.Helper()
	w := newPVWorld(t)
	byName, items := pvItems(w)
	factBytes, facts := pvFactsCases(w, items)
	entryOf, entries := pvEntries(w)
	decides := pvDecides(w, byName, factBytes, entryOf)
	gate, err := byName["gate"].Sealed()
	require.NoError(t, err)
	first, err := phonemsgBytes(entries[0].Bytes)
	require.NoError(t, err)
	return map[string][]byte{
		"keys.json": pvASCII(t, pvKeys(t)),
		"items.json": pvASCII(t, pvSealedFile{About: "Items as the server seals them, one of every kind and more: bytes is what a phone is handed, " +
			"hash what it computes and signs, reads what the bytes say.", Cases: items}),
		"facts.json": pvASCII(t, pvSealedFile{About: "An access request's facts, one of every kind of request: bytes is what a phone is handed beside the item, " +
			"hash the facts member of bind.", Cases: facts}),
		"entries.json": pvASCII(t, pvSealedFile{About: "The entries of the proposals review: bytes is what a phone draws one from, hash its sum, " +
			"which the entries member of bind is made of.", Cases: entries}),
		"decisions.json": pvASCII(t, pvDecisions(t)),
		"digests.json":   pvASCII(t, pvDigests(w, entryOf)),
		"messages.json":  pvASCII(t, pvMessageCases(w, byName, decides)),
		"pairing.json":   pvASCII(t, pvPairing(t)),
		"refuse.json":    pvASCII(t, pvRefusals(t, gate, factBytes["access-lock"], first)),
	}
}

const pvDir = "testdata/vectors"

func TestPhoneVectors_AreTheGenerators(t *testing.T) {
	const rebuild = "PHONE_VECTORS=write go test ./internal/phonemsg -run TestPhoneVectors_AreTheGenerators -count=1"
	files := pvRender(t)
	if os.Getenv("PHONE_VECTORS") == "write" {
		require.NoError(t, os.MkdirAll(filepath.FromSlash(pvDir), 0o755))
		for name, body := range files {
			require.NoError(t, os.WriteFile(filepath.Join(filepath.FromSlash(pvDir), name), body, 0o644))
		}
	}
	committed, err := filepath.Glob(filepath.Join(filepath.FromSlash(pvDir), "*.json"))
	require.NoError(t, err)
	for i := range committed {
		committed[i] = filepath.Base(committed[i])
	}
	var want []string
	for name := range files {
		want = append(want, name)
	}
	require.ElementsMatch(t, want, committed, "the committed files are the generator's: %s", rebuild)
	for name, body := range files {
		got, err := os.ReadFile(filepath.Join(filepath.FromSlash(pvDir), name))
		require.NoError(t, err)
		require.Equal(t, string(body), string(got), "%s is not the generator's. Phones hold what it said: once the change is meant, %s", name, rebuild)
	}
}
